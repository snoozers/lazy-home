package permcheck

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// 静的に比べるだけなので、アカウント ID は実物を使わず決まった値にする。
const (
	placeholderAccount = "123456789012"
	partition          = "aws"
	urlSuffix          = "amazonaws.com"
	// maxResolveDepth は、参照が輪になったテンプレートで止まらなくなるのを防ぐ上限。
	maxResolveDepth = 20
)

// resource はテンプレートのリソース 1 つ。
type resource struct {
	id    string
	typ   string
	props *yaml.Node // Properties。無ければ nil
}

// template は読み込んだ CloudFormation のテンプレート。
type template struct {
	path      string
	stack     string
	region    string
	params    *yaml.Node
	resources []resource
	types     map[string]typeRule
}

// parseTemplate はテンプレートを読む。data が nil（master 側にまだ無い）なら空のテンプレートを返す。
func parseTemplate(path, stack string, data []byte, cfg *config) (*template, error) {
	t := &template{path: path, stack: stack, region: cfg.Region, types: cfg.Types}
	if data == nil {
		return t, nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s を読めません: %w", path, err)
	}
	if len(doc.Content) == 0 {
		return nil, fmt.Errorf("%s が空です", path)
	}
	root := doc.Content[0]
	t.params = child(root, "Parameters")
	res := child(root, "Resources")
	if res == nil || res.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s に Resources がありません", path)
	}
	for i := 0; i+1 < len(res.Content); i += 2 {
		typ := child(res.Content[i+1], "Type")
		if typ == nil {
			return nil, fmt.Errorf("%s の %s に Type がありません", path, res.Content[i].Value)
		}
		t.resources = append(t.resources, resource{id: res.Content[i].Value, typ: typ.Value, props: child(res.Content[i+1], "Properties")})
	}
	return t, nil
}

func (t *template) find(id string) *resource {
	i := slices.IndexFunc(t.resources, func(r resource) bool { return r.id == id })
	if i < 0 {
		return nil
	}
	return &t.resources[i]
}

// child はマッピングの値を返す。無ければ nil。
func child(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

// property は "Code.S3ObjectVersion" のような道筋でプロパティを探す。無ければ nil。
func (r resource) property(path string) *yaml.Node {
	n := r.props
	for key := range strings.SplitSeq(path, ".") {
		if n = child(n, key); n == nil {
			return nil
		}
	}
	return n
}

// sameNode は、位置・コメント・書式を無視して、値が同じかを返す。
func sameNode(a, b *yaml.Node) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Kind == b.Kind && a.Tag == b.Tag && a.Value == b.Value &&
		slices.EqualFunc(a.Content, b.Content, sameNode)
}

// strings は、文字列またはその一覧を解決して返す。
func (t *template) strings(n *yaml.Node, depth int) ([]string, error) {
	if depth > maxResolveDepth {
		return nil, fmt.Errorf("%s の %d 行目: 参照が深すぎます（輪になっていないか確かめてください）", t.path, n.Line)
	}
	fail := func(err error) error { return fmt.Errorf("%s の %d 行目: %w", t.path, n.Line, err) }
	switch {
	case n.Tag == "!Ref":
		return wrap(t.ref(n.Value, depth+1))(fail)
	case n.Tag == "!GetAtt" && n.Kind == yaml.ScalarNode:
		return wrap(t.getAtt(n.Value, depth+1))(fail)
	case n.Tag == "!Sub" && n.Kind == yaml.ScalarNode:
		return wrap(t.sub(n.Value, depth+1))(fail)
	case strings.HasPrefix(n.Tag, "!") && !strings.HasPrefix(n.Tag, "!!"):
		return nil, fail(fmt.Errorf("%s のこの書き方は解決できません", n.Tag))
	case n.Kind == yaml.ScalarNode:
		return []string{n.Value}, nil
	case n.Kind == yaml.SequenceNode:
		var out []string
		for _, item := range n.Content {
			vs, err := t.strings(item, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, vs...)
		}
		return out, nil
	}
	return nil, fail(errors.New("文字列として解決できません（関数は !Ref / !Sub / !GetAtt の短い書き方だけに対応しています）"))
}

func wrap(vs []string, err error) func(func(error) error) ([]string, error) {
	return func(fail func(error) error) ([]string, error) {
		if err != nil {
			return nil, fail(err)
		}
		return vs, nil
	}
}

func (t *template) ref(name string, depth int) ([]string, error) {
	switch name {
	case "AWS::Partition":
		return []string{partition}, nil
	case "AWS::Region":
		return []string{t.region}, nil
	case "AWS::AccountId":
		return []string{placeholderAccount}, nil
	case "AWS::StackName":
		return []string{t.stack}, nil
	case "AWS::URLSuffix":
		return []string{urlSuffix}, nil
	}
	if p := child(t.params, name); p != nil {
		def := child(p, "Default")
		if def == nil {
			return nil, fmt.Errorf("パラメータ %s に既定値がないので、値が決まりません", name)
		}
		return []string{def.Value}, nil
	}
	r := t.find(name)
	if r == nil {
		return nil, fmt.Errorf("%s というパラメータもリソースもありません", name)
	}
	rule, err := t.rule(*r)
	if err != nil {
		return nil, err
	}
	return t.expand(rule.Ref, *r, depth)
}

func (t *template) getAtt(expr string, depth int) ([]string, error) {
	id, attr, _ := strings.Cut(expr, ".")
	r := t.find(id)
	if r == nil || attr != "Arn" {
		return nil, fmt.Errorf("%s は解決できません（リソースの Arn だけに対応しています）", expr)
	}
	rule, err := t.rule(*r)
	if err != nil {
		return nil, err
	}
	return t.expand(rule.ARNs[0], *r, depth)
}

func (t *template) rule(r resource) (typeRule, error) {
	rule, ok := t.types[r.typ]
	if !ok {
		return typeRule{}, fmt.Errorf("%s の %s: 種類 %s が %s の types にありません。足し方は docs/permission-check.md（監査用ロールと cmd/audit の見直しも）", t.path, r.id, r.typ, ConfigPath)
	}
	return rule, nil
}

var subPattern = regexp.MustCompile(`\$\{(!?)([^}]+)\}`)

func (t *template) sub(s string, depth int) ([]string, error) {
	return substitute(s, subPattern, func(m []string) ([]string, error) {
		name := strings.TrimSpace(m[2])
		switch {
		case m[1] == "!": // ${!x} は ${x} という文字そのもの
			return []string{"${" + name + "}"}, nil
		case strings.Contains(name, "."):
			return t.getAtt(name, depth)
		}
		return t.ref(name, depth)
	})
}

var placeholderPattern = regexp.MustCompile(`\{([A-Za-z0-9.]+)\}`)

// expand は、設定に書いた ARN のひな形を展開する。{partition} / {region} / {account} / {stack} のほかはプロパティ名で、
// そのプロパティが無ければ、CloudFormation が付ける名前（スタック名-論理 ID-*）にする。
func (t *template) expand(pattern string, r resource, depth int) ([]string, error) {
	return substitute(pattern, placeholderPattern, func(m []string) ([]string, error) {
		switch m[1] {
		case "partition":
			return []string{partition}, nil
		case "region":
			return []string{t.region}, nil
		case "account":
			return []string{placeholderAccount}, nil
		case "stack":
			return []string{t.stack}, nil
		}
		n := r.property(m[1])
		if n == nil {
			return []string{t.stack + "-" + r.id + "-*"}, nil
		}
		return t.strings(n, depth+1)
	})
}

// expandAll は、複数のひな形を展開してつなげる。
func (t *template) expandAll(patterns []string, r resource) ([]string, error) {
	var out []string
	for _, p := range patterns {
		vs, err := t.expand(p, r, 0)
		if err != nil {
			return nil, err
		}
		out = append(out, vs...)
	}
	return out, nil
}

// substitute は、パターンに当てはまる部分を値で置き換える。値が複数あれば、その数だけ文字列を作る。
func substitute(s string, re *regexp.Regexp, value func(match []string) ([]string, error)) ([]string, error) {
	out := []string{""}
	last := 0
	for _, loc := range re.FindAllStringSubmatchIndex(s, -1) {
		match := make([]string, 0, len(loc)/2)
		for i := 0; i < len(loc); i += 2 {
			match = append(match, s[loc[i]:loc[i+1]])
		}
		vs, err := value(match)
		if err != nil {
			return nil, err
		}
		next := make([]string, 0, len(out)*len(vs))
		for _, head := range out {
			for _, v := range vs {
				next = append(next, head+s[last:loc[0]]+v)
			}
		}
		out, last = next, loc[1]
	}
	for i := range out {
		out[i] += s[last:]
	}
	return out, nil
}

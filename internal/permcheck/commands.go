package permcheck

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// CommandsPath は、手順書のコマンドと IAM の操作の対応表の場所。
const CommandsPath = "tools/permcheck/commands.yaml"

// commandTable は tools/permcheck/commands.yaml の中身。書き方は docs/permission-check.md 8 節。
type commandTable struct {
	Runbooks      []string               `yaml:"runbooks"`
	Roles         map[string]runbookRole `yaml:"roles"`
	GlobalOptions []string               `yaml:"global_options"`
	LocalCommands []string               `yaml:"local_commands"`
	Commands      []commandRule          `yaml:"commands"`
}

// runbookRole は、手順書の目印に書くロール。比べるロールの場所か、比べない理由のどちらかを持つ。
type runbookRole struct {
	roleRef `yaml:",inline"`
	// Profile は、このロールを引き受ける AWS CLI のプロファイル。
	Profile string `yaml:"profile"`
	// Unchecked は比べなくてよい理由、Unverified は比べられない理由。
	Unchecked  string `yaml:"unchecked"`
	Unverified string `yaml:"unverified"`
}

// commandRule は、aws のサブコマンド 1 つに要る操作。
type commandRule struct {
	Command string `yaml:"command"`
	Source  string `yaml:"source"` // 対応の根拠
	// Options は、要る操作が増えないことを確かめたオプション。
	Options []string `yaml:"options"`
	// NoPermission は、権限が要らない理由。
	NoPermission string  `yaml:"no_permission"`
	Grants       []grant `yaml:"grants"`
	// OptionGrants は、そのオプションを付けたときだけ要る操作。
	OptionGrants map[string][]grant `yaml:"option_grants"`
	// TemplateOption は、デプロイするテンプレートを渡すオプション。リソースに要る操作を足す。
	TemplateOption string `yaml:"template_option"`
}

// grant は、要る操作と対象の ARN のひな形。{--オプション名} はその値になる。
type grant struct {
	Actions   []string `yaml:"actions"`
	Resources []string `yaml:"resources"`
}

const stackOption = "--stack-name"

func parseCommands(data []byte) (*commandTable, error) {
	if data == nil {
		return nil, fmt.Errorf("%s がありません", CommandsPath)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var t commandTable
	if err := dec.Decode(&t); err != nil {
		return nil, fmt.Errorf("%s を読めません: %w", CommandsPath, err)
	}
	if err := t.validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", CommandsPath, err)
	}
	return &t, nil
}

func (t *commandTable) validate() error {
	for _, name := range slices.Sorted(maps.Keys(t.Roles)) {
		r := t.Roles[name]
		forms := 0
		for _, used := range []bool{r.Template != "" && r.Resource != "" && r.Stack != "", r.Unchecked != "", r.Unverified != ""} {
			if used {
				forms++
			}
		}
		if forms != 1 {
			return fmt.Errorf("roles の %s: template / resource / stack の組、unchecked、unverified のどれか 1 つを書いてください", name)
		}
	}
	seen := map[string]bool{}
	for _, c := range t.Commands {
		if seen[c.Command] {
			return fmt.Errorf("commands の %q が 2 つあります", c.Command)
		}
		seen[c.Command] = true
		if err := c.validate(t.GlobalOptions); err != nil {
			return fmt.Errorf("commands の %q: %w", c.Command, err)
		}
	}
	return nil
}

func (c commandRule) validate(global []string) error {
	if c.Command == "" || c.Source == "" {
		return errors.New("command と source をそろえてください")
	}
	if (len(c.Grants) == 0) != (c.NoPermission != "") {
		return errors.New("grants か no_permission のどちらかを書いてください")
	}
	grants := slices.Clone(c.Grants)
	for _, gs := range c.OptionGrants {
		grants = append(grants, gs...)
	}
	for _, g := range grants {
		if len(g.Actions) == 0 || len(g.Resources) == 0 {
			return errors.New("actions と resources をそろえてください")
		}
		for _, pattern := range g.Resources {
			for _, m := range grantPlaceholder.FindAllStringSubmatch(pattern, -1) {
				if !slices.Contains([]string{"partition", "region", "account"}, m[1]) && !c.accepts(m[1], global) {
					return fmt.Errorf("%s は、options に無いので置き換えられません", m[0])
				}
			}
		}
	}
	return nil
}

func (c commandRule) accepts(option string, global []string) bool {
	_, extra := c.OptionGrants[option]
	return extra || slices.Contains(c.Options, option) || slices.Contains(global, option)
}

func (t *commandTable) find(name string) *commandRule {
	i := slices.IndexFunc(t.Commands, func(c commandRule) bool { return c.Command == name })
	if i < 0 {
		return nil
	}
	return &t.Commands[i]
}

// isLocal は、AWS の権限が要らないと分かっているコマンドかを返す。一覧には「make test」のように引数まで書ける。
func (t *commandTable) isLocal(c shellCommand) bool {
	return slices.ContainsFunc(t.LocalCommands, func(entry string) bool {
		want := strings.Fields(entry)
		if len(c.words) < len(want) {
			return false
		}
		for i, w := range want {
			if !c.words[i].known() || c.words[i].text != w {
				return false
			}
		}
		return true
	})
}

// invocation は、読み取った aws コマンド。
type invocation struct {
	name    string // サブコマンド（例: cloudformation describe-stacks）
	options map[string][]shellValue
	problem string // 読み取れなかった理由
}

// サービス名の前に書けるオプションのうち、値を 1 つ取るもの。
var leadingOptions = []string{"--region", "--profile", "--output", "--query"}

func parseInvocation(c shellCommand) invocation {
	inv := invocation{options: map[string][]shellValue{}}
	var names []string
	current := ""
	for _, w := range c.words[1:] {
		if w.splits {
			inv.problem = fmt.Sprintf("%s が複数の引数に分かれるかもしれない（引用符で囲む）", strings.Join(w.unknown, " "))
			return inv
		}
		switch leading := len(names) == 0; {
		case strings.HasPrefix(w.text, "--"):
			name, val, hasValue := strings.Cut(w.text, "=")
			if leading && !slices.Contains(leadingOptions, name) {
				inv.problem = fmt.Sprintf("サービス名の前の %s は読めない", name)
				return inv
			}
			current = name
			inv.options[name] = append(inv.options[name], []shellValue{}...)
			if hasValue {
				inv.options[name] = append(inv.options[name], shellValue{text: val, unknown: w.unknown})
			}
			if leading && hasValue {
				current = ""
			}
		case current != "":
			inv.options[current] = append(inv.options[current], w)
			if leading {
				current = ""
			}
		default:
			names = append(names, w.text)
		}
	}
	inv.name = strings.Join(names, " ")
	return inv
}

// commandNeed は、コマンドに要る操作 1 つ。
type commandNeed struct {
	Requirement
	unknown []string // 対象の ARN のうち、値の決まらない部分
}

var grantPlaceholder = regexp.MustCompile(`\{([^{}]+)\}`)

// needs は、コマンドに要る操作を返す。確かめられなければ、その理由を返す。テンプレートのリソースの分は含まない。
func (c commandRule) needs(inv invocation, t *commandTable, region string) ([]commandNeed, string) {
	grants := slices.Clone(c.Grants)
	for _, option := range slices.Sorted(maps.Keys(inv.options)) {
		if !c.accepts(option, t.GlobalOptions) {
			return nil, fmt.Sprintf("%s を付けたときに要る操作を調べていない（%s の %q に足す）", option, CommandsPath, c.Command)
		}
		grants = append(grants, c.OptionGrants[option]...)
	}
	var out []commandNeed
	for _, g := range grants {
		for _, pattern := range g.Resources {
			targets, problem := expandGrant(pattern, inv, region)
			if problem != "" {
				return nil, problem
			}
			for _, target := range targets {
				for _, action := range g.Actions {
					out = append(out, commandNeed{
						Requirement: Requirement{Action: action, ARNs: []string{target.text}, Source: c.Command},
						unknown:     target.unknown,
					})
				}
			}
		}
	}
	return out, ""
}

// expandGrant は、ARN のひな形をオプションの値で置き換える。値が複数あれば、その数だけ作る。
func expandGrant(pattern string, inv invocation, region string) ([]shellValue, string) {
	out := []shellValue{{}}
	last := 0
	for _, loc := range grantPlaceholder.FindAllStringSubmatchIndex(pattern, -1) {
		var vals []shellValue
		switch name := pattern[loc[2]:loc[3]]; name {
		case "partition":
			vals = []shellValue{{text: partition}}
		case "account":
			vals = []shellValue{{text: placeholderAccount}}
		case "region":
			if vals = inv.options["--region"]; len(vals) == 0 {
				vals = []shellValue{{text: region}}
			}
		default:
			if vals = inv.options[name]; len(vals) == 0 {
				return nil, name + " の値が無いので、対象が決まらない"
			}
		}
		next := make([]shellValue, 0, len(out)*len(vals))
		for _, head := range out {
			for _, v := range vals {
				next = append(next, shellValue{
					text:    head.text + pattern[last:loc[0]] + v.text,
					unknown: slices.Concat(head.unknown, v.unknown),
				})
			}
		}
		out, last = next, loc[1]
	}
	for i := range out {
		out[i].text += pattern[last:]
	}
	return out, ""
}

// deployCheck は、デプロイするテンプレートとスタックに合う checks の項目を返す。
func (c commandRule) deployCheck(inv invocation, cfg *config) (check, string) {
	file, stack := inv.options[c.TemplateOption], inv.options[stackOption]
	if len(file) != 1 || len(stack) != 1 || !file[0].known() || !stack[0].known() {
		return check{}, fmt.Sprintf("%s と %s の値が決まらない", c.TemplateOption, stackOption)
	}
	for _, ch := range cfg.Checks {
		if ch.Template == path.Clean(file[0].text) && ch.Stack == stack[0].text {
			return ch, ""
		}
	}
	return check{}, fmt.Sprintf("テンプレート %s とスタック %s の組が %s の checks に無い", file[0].text, stack[0].text, ConfigPath)
}

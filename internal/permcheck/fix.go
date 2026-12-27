package permcheck

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// maxFixes は自動修正の回数の上限。直しても指摘が減らない不具合で、止まらなくなるのを防ぐ。
const maxFixes = 1000

// FixResult は自動修正の結果。
type FixResult struct {
	// Changed は変わったファイル。中身が nil なら消すファイル。
	Changed Files
	// Fixed は直した指摘、Remaining は人が直す指摘。
	Fixed, Remaining []Finding
}

// Apply は、修正を反映した写しを返す。
func (r FixResult) Apply(files Files) Files {
	out := maps.Clone(files)
	for name, data := range r.Changed {
		if data == nil {
			delete(out, name)
			continue
		}
		out[name] = data
	}
	return out
}

// Fix は、直し方が 1 つに決まる指摘を直す。編集ごとに調べ直すので、行の位置のずれは起きない。
func Fix(cur, base Files) (FixResult, error) {
	res := FixResult{Changed: Files{}}
	for range maxFixes {
		findings, err := Evaluate(res.Apply(cur), base)
		if err != nil {
			return FixResult{}, err
		}
		i := slices.IndexFunc(findings, func(f Finding) bool { return f.fix != nil })
		if i < 0 {
			res.Remaining = findings
			return res, nil
		}
		if err := findings[i].fix.apply(res.Apply(cur), res.Changed); err != nil {
			return FixResult{}, err
		}
		res.Fixed = append(res.Fixed, findings[i])
	}
	return FixResult{}, errors.New("自動修正が終わりません（permcheck の不具合の可能性があります）")
}

// change は、1 つのファイルへの行単位の編集。YAML を書き出し直すとコメントと書式が変わるので、行だけを触る。
type change struct {
	path string
	// 1 から数えた from 行目から to 行目まで（to が from より小さければ from の前）を lines に置き換える。
	from, to int
	lines    []string
	// withComments なら、直前の説明のコメントもいっしょに消す（見出し「# ----」は残す）。
	withComments bool

	// removeType は、使わなくなった種類。設定の項目とスキーマのファイルを消す。
	removeType string
}

func (c change) apply(files, changed Files) error {
	if c.removeType != "" {
		resolved, err := typeRemoval(files, c.removeType)
		if err != nil {
			return err
		}
		if _, ok := files[schemaPath(c.removeType)]; ok {
			changed[schemaPath(c.removeType)] = nil
		}
		c = resolved
	}
	lines := strings.Split(string(files[c.path]), "\n")
	from := c.from
	for c.withComments && from > 1 && isDescription(lines[from-2]) {
		from--
	}
	out := slices.Concat(lines[:from-1], c.lines, lines[max(c.to, from-1):])
	changed[c.path] = []byte(strings.Join(out, "\n"))
	return nil
}

func isDescription(line string) bool {
	s := strings.TrimSpace(line)
	return strings.HasPrefix(s, "#") && !strings.HasPrefix(s, "# ----")
}

func typeRemoval(files Files, typ string) (change, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(files[ConfigPath], &doc); err != nil {
		return change{}, fmt.Errorf("%s を読めません: %w", ConfigPath, err)
	}
	types := child(doc.Content[0], "types")
	for i := 0; i+1 < len(types.Content); i += 2 {
		if key := types.Content[i]; key.Value == typ {
			return change{path: ConfigPath, from: key.Line, to: lastLine(types.Content[i+1]), withComments: true}, nil
		}
	}
	return change{}, fmt.Errorf("%s の types に %s がありません", ConfigPath, typ)
}

func lastLine(n *yaml.Node) int {
	last := n.Line
	for _, c := range n.Content {
		last = max(last, lastLine(c))
	}
	return last
}

const manual = "手で直す"

// planRevoke は、過剰な許可の消し方と、その説明を返す。
func planRevoke(path string, s Surplus) (*change, string) {
	pos := s.stmt.pos
	switch {
	case s.stmt.Conditional:
		return nil, "条件付きの文なので" + manual
	case s.Kind == SurplusResource:
		return nil, "Resource は" + manual
	case s.Kind == SurplusStatement:
		return &change{path: path, from: pos.node.Line, to: lastLine(pos.node), withComments: true}, "文ごと消す"
	case pos.action.Kind == yaml.ScalarNode:
		return replaceScalarAction(path, pos, s.Needed), "列挙に置き換える"
	case pos.action.Style&yaml.FlowStyle != 0:
		return nil, "1 行の一覧（[a, b]）なので" + manual
	}
	i := slices.IndexFunc(pos.action.Content, func(n *yaml.Node) bool { return n.Value == s.Value })
	if i < 0 {
		return nil, "関数で書いた操作なので" + manual
	}
	item := pos.action.Content[i]
	var lines []string
	for _, action := range s.Needed {
		if !containsAction(s.stmt.Actions, action) {
			lines = append(lines, listItem(pos.action, action))
		}
	}
	advice := "消す"
	if s.Kind == SurplusWildcard {
		advice = "列挙に置き換える"
	}
	return &change{path: path, from: item.Line, to: item.Line, lines: lines}, advice
}

// planGrant は、足りない許可の足し方と、その説明を返す。足すのは、強い権限ではなく、足す先の文が 1 つに決まるときだけ。
func planGrant(path string, s Shortage, stmts []Statement) (*change, string) {
	service, _, _ := strings.Cut(strings.ToLower(s.Action), ":")
	switch {
	case s.Kind == ShortageDenied:
		return nil, "Deny は" + manual
	case service == "iam" || service == "sts":
		return nil, "強い権限なので" + manual
	case len(s.ARNs) == 0 || slices.Contains(s.ARNs, anyResource):
		return nil, "対象を絞れないので" + manual + "（使わない設定のための操作なら " + ConfigPath + " の exclusions に理由を書く）"
	}
	var target *Statement
	for i := range stmts {
		if !stmts[i].accepts(service, s.Requirement) {
			continue
		}
		if target != nil {
			return nil, fmt.Sprintf("足す先の文が %s と %s のどちらか決まらないので%s", target.Sid, stmts[i].Sid, manual)
		}
		target = &stmts[i]
	}
	if target == nil {
		return nil, "この対象を許可している文が無いので" + manual
	}
	advice := "文 " + target.Sid + " に足す"
	action := target.pos.action
	if action.Kind == yaml.ScalarNode {
		return replaceScalarAction(path, target.pos, []string{action.Value, s.Action}), advice
	}
	after := lastLine(action)
	return &change{path: path, from: after + 1, to: after, lines: []string{listItem(action, s.Action)}}, advice
}

// accepts は、この文に操作を足してよいか（同じサービスの操作を、同じ対象に、条件なしで許可している）を返す。
func (s *Statement) accepts(service string, req Requirement) bool {
	return s.Effect == effectAllow && !s.Conditional && s.pos != nil &&
		s.pos.action.Style&yaml.FlowStyle == 0 &&
		!slices.Contains(s.Resources, anyResource) && s.covers(req) &&
		slices.ContainsFunc(s.Actions, func(a string) bool { return strings.HasPrefix(strings.ToLower(a), service+":") })
}

// listItem は、一覧の既にある項目と字下げをそろえた 1 行を作る。
func listItem(list *yaml.Node, action string) string {
	return strings.Repeat(" ", list.Column-1) + "- " + action
}

// replaceScalarAction は、「Action: x」を一覧の書き方にする。
func replaceScalarAction(path string, pos *statementPos, actions []string) *change {
	indent := strings.Repeat(" ", pos.node.Column-1)
	lines := []string{indent + "Action:"}
	for _, a := range actions {
		lines = append(lines, indent+"  - "+a)
	}
	return &change{path: path, from: pos.action.Line, to: pos.action.Line, lines: lines}
}

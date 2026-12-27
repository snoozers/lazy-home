package permcheck

import (
	"fmt"

	"go.yaml.in/yaml/v3"
)

// statementPos は、文のテンプレートの中の位置（自動修正用）。
type statementPos struct {
	node   *yaml.Node // 文のマッピング
	action *yaml.Node // Action の値
}

// roleStatements は、ロールのインラインポリシーの文を返す。判定できない書き方は、見落とさないようエラーにする。
func roleStatements(t *template, id string) ([]Statement, error) {
	r := t.find(id)
	if r == nil || r.typ != typeRole {
		return nil, fmt.Errorf("%s に %s のロールがありません", t.path, id)
	}
	if r.property("ManagedPolicyArns") != nil {
		return nil, fmt.Errorf("%s の %s: ManagedPolicyArns の権限は判定できません。インラインポリシーに書いてください", t.path, id)
	}
	for _, other := range t.resources {
		if other.typ != typeRole && other.property("Roles") != nil {
			return nil, fmt.Errorf("%s の %s: Roles で付けたポリシーの権限は判定できません。ロールのインラインポリシーに書いてください", t.path, other.id)
		}
	}
	policies := r.property("Policies")
	if policies == nil {
		return nil, fmt.Errorf("%s の %s にインラインポリシーがありません", t.path, id)
	}
	var out []Statement
	for _, p := range policies.Content {
		stmts := child(child(p, "PolicyDocument"), "Statement")
		if stmts == nil || stmts.Kind != yaml.SequenceNode {
			return nil, fmt.Errorf("%s の %d 行目: Statement を一覧で書いてください", t.path, p.Line)
		}
		for _, n := range stmts.Content {
			s, err := parseStatement(t, n)
			if err != nil {
				return nil, err
			}
			out = append(out, s)
		}
	}
	return out, nil
}

func parseStatement(t *template, n *yaml.Node) (Statement, error) {
	for _, key := range []string{"NotAction", "NotResource", "NotPrincipal"} {
		if child(n, key) != nil {
			return Statement{}, fmt.Errorf("%s の %d 行目: %s は判定できません", t.path, n.Line, key)
		}
	}
	sid, effect, action, res := child(n, "Sid"), child(n, "Effect"), child(n, "Action"), child(n, "Resource")
	if sid == nil || effect == nil || action == nil || res == nil {
		return Statement{}, fmt.Errorf("%s の %d 行目: 文に Sid / Effect / Action / Resource をそろえてください", t.path, n.Line)
	}
	actions, err := t.strings(action, 0)
	if err != nil {
		return Statement{}, err
	}
	resources, err := t.strings(res, 0)
	if err != nil {
		return Statement{}, err
	}
	return Statement{
		Sid:         sid.Value,
		Effect:      effect.Value,
		Actions:     actions,
		Resources:   resources,
		Conditional: child(n, "Condition") != nil,
		pos:         &statementPos{node: n, action: action},
	}, nil
}

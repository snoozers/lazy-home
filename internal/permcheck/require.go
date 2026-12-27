package permcheck

import (
	"fmt"
	"slices"
	"strings"
)

// requirer は、テンプレートをデプロイするのに要る操作を集める。
//
//	要る操作 = 各リソースの create / read / update / delete のハンドラーの権限（スキーマ）
//	         + この変更で消える（または名前が変わって作り直しになる）リソースの read / delete の権限
//	         + 種類ごとの extra と、デプロイの道具・手作業の operations
//	         - 種類ごとの exclusions
type requirer struct {
	files   Files
	current *template
	base    *template // master との分岐点のテンプレート
	out     []Requirement
}

func (q *requirer) collect() ([]Requirement, error) {
	for _, r := range q.current.resources {
		var before *resource
		if b := q.base.find(r.id); b != nil && b.typ == r.typ {
			before = b
		}
		if err := q.add(q.current, r, before, deployHandlers); err != nil {
			return nil, err
		}
	}
	for _, b := range q.base.resources {
		gone, err := q.disappears(b)
		if err != nil {
			return nil, err
		}
		if gone {
			if err := q.add(q.base, b, &b, removeHandlers); err != nil {
				return nil, err
			}
		}
	}
	return q.out, nil
}

// disappears は、この変更で今のリソースが消えるか（消す、種類を変える、名前が変わって作り直しになる）を返す。
func (q *requirer) disappears(b resource) (bool, error) {
	now := q.current.find(b.id)
	if now == nil || now.typ != b.typ {
		return true, nil
	}
	before, err := q.targets(q.base, b)
	if err != nil {
		return false, err
	}
	after, err := q.targets(q.current, *now)
	if err != nil {
		return false, err
	}
	return !slices.Equal(before, after), nil
}

func (q *requirer) targets(t *template, r resource) ([]string, error) {
	rule, err := t.rule(r)
	if err != nil {
		return nil, err
	}
	return t.expandAll(rule.ARNs, r)
}

func (q *requirer) add(t *template, r resource, before *resource, handlers []string) error {
	rule, err := t.rule(r)
	if err != nil {
		return err
	}
	s, err := loadSchema(q.files, r.typ)
	if err != nil {
		return err
	}
	label := func(what string) string { return fmt.Sprintf("%s（%s の %s）", r.id, r.typ, what) }
	for _, p := range s.permissions(handlers) {
		if rule.excludes(p.action, r, before) {
			continue
		}
		if err := q.require(t, r, rule, p.action, label(strings.Join(p.handlers, "/"))); err != nil {
			return err
		}
	}
	for _, x := range rule.Extra {
		for _, action := range x.Actions {
			if err := q.require(t, r, rule, action, label(x.Reason)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (q *requirer) require(t *template, r resource, rule typeRule, action, source string) error {
	arns, err := rule.arnsFor(t, r, action)
	if err != nil {
		return err
	}
	q.out = append(q.out, Requirement{Action: action, ARNs: arns, Source: source})
	return nil
}

// arnsFor は、操作の対象の ARN を返す。分からなければ nil。
func (rule typeRule) arnsFor(t *template, r resource, action string) ([]string, error) {
	for _, u := range rule.Unscoped {
		if containsAction(u.Actions, action) {
			return []string{anyResource}, nil
		}
	}
	for name, patterns := range rule.ActionARNs {
		if strings.EqualFold(name, action) {
			return t.expandAll(patterns, r)
		}
	}
	if service, _, _ := strings.Cut(action, ":"); service == rule.Service {
		return t.expandAll(rule.ARNs, r)
	}
	return nil, nil
}

// excludes は、この操作を要るものから除くかを返す。
func (rule typeRule) excludes(action string, r resource, before *resource) bool {
	for _, e := range rule.Exclusions {
		if containsAction(e.Actions, action) {
			return !e.lapsed(r, before)
		}
	}
	return false
}

// lapsed は、除外の条件が崩れたか（その権限が要るようになったか）を返す。
func (e exclusion) lapsed(r resource, before *resource) bool {
	for _, path := range e.UnlessProperty {
		// 使っていた設定を外す変更にも権限が要るので、master 側も見る。
		if r.property(path) != nil || (before != nil && before.property(path) != nil) {
			return true
		}
	}
	for _, path := range e.UnlessChanged {
		if before != nil && !sameNode(r.property(path), before.property(path)) {
			return true
		}
	}
	return false
}

func containsAction(actions []string, action string) bool {
	return slices.ContainsFunc(actions, func(a string) bool { return strings.EqualFold(a, action) })
}

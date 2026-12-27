// Package permcheck は、IAM ロールの権限が、そのロールで行う操作に対して過不足がないかを確かめる。
//
// 比べる部分（FindShortages / FindSurpluses）は、要る操作の一覧（Requirement）とポリシーの文（Statement）だけを受け取る。
// CloudFormation のテンプレートからの一覧は require.go が作るが、手順書などほかの入力から作った一覧も同じように比べられる。
// 仕組みの全体は docs/permission-check.md。
package permcheck

import (
	"slices"
	"strings"
)

const (
	effectAllow = "Allow"
	effectDeny  = "Deny"
	anyResource = "*"
)

// Requirement は要る操作 1 つ。
type Requirement struct {
	// Action は IAM の操作名（例: sns:CreateTopic）。
	Action string
	// ARNs は対象の候補で、どれか 1 つに許可があればよい。"*" は全体への許可が要ることを表す。
	// 名前が決まらない部分は * で書く（ポリシー側の * にだけ当てはまる）。空なら対象が分からないので、操作だけを確かめる。
	ARNs []string
	// Source は何のために要るか（表示用）。
	Source string
}

// Statement は IAM ポリシーの文 1 つ。値は解決済みの文字列。
type Statement struct {
	Sid         string
	Effect      string
	Actions     []string
	Resources   []string
	Conditional bool

	// テンプレートの中の位置（自動修正用）。一覧から作った文では nil。
	pos *statementPos
}

// ShortageKind は不足の種類。
type ShortageKind string

// 不足の種類。
const (
	ShortageAction   ShortageKind = "action"   // 操作がどこにも許可されていない
	ShortageResource ShortageKind = "resource" // 操作は許可されているが、対象の ARN に当てはまらない
	ShortageDenied   ShortageKind = "denied"   // 条件のない Deny で拒否されている
)

// Shortage は不足 1 つ。
type Shortage struct {
	Requirement
	Kind ShortageKind
	// Sids は関係する文（Kind が resource なら操作を許可している文、denied なら拒否している文）。
	Sids []string
}

// SurplusKind は過剰の種類。
type SurplusKind string

// 過剰の種類。
const (
	SurplusAction    SurplusKind = "action"    // 使わない操作
	SurplusWildcard  SurplusKind = "wildcard"  // 操作のワイルドカード。使わない操作まで許可する
	SurplusStatement SurplusKind = "statement" // どの操作も使わない文
	SurplusResource  SurplusKind = "resource"  // どのリソースにも当てはまらない、または絞れるのに "*"
)

// Surplus は過剰 1 つ。
type Surplus struct {
	Kind  SurplusKind
	Sid   string
	Value string // 過剰な操作または ARN（文ごと過剰なら操作の一覧）
	// Needed は、ワイルドカードなら代わりに列挙する操作、"*" なら ARN で絞れる操作。
	Needed []string

	stmt *Statement
}

// FindShortages は、文の集まりで許可されていない操作を返す。
// 条件付きの Allow は許可、条件付きの Deny は拒否なしとみなす（条件が満たされるかは見ない）。
func FindShortages(reqs []Requirement, stmts []Statement) []Shortage {
	var out []Shortage
	for _, req := range reqs {
		if s, ok := shortageOf(req, stmts); ok {
			out = append(out, s)
		}
	}
	return out
}

func shortageOf(req Requirement, stmts []Statement) (Shortage, bool) {
	var granting, denying []string
	granted := false
	for i := range stmts {
		s := &stmts[i]
		if !s.matchesAction(req.Action) {
			continue
		}
		switch {
		case s.Effect == effectAllow:
			granting = append(granting, s.Sid)
			granted = granted || s.covers(req)
		case s.Effect == effectDeny && !s.Conditional && s.covers(req):
			denying = append(denying, s.Sid)
		}
	}
	switch {
	case len(granting) == 0:
		return Shortage{Requirement: req, Kind: ShortageAction}, true
	case !granted:
		return Shortage{Requirement: req, Kind: ShortageResource, Sids: granting}, true
	case len(denying) > 0:
		return Shortage{Requirement: req, Kind: ShortageDenied, Sids: denying}, true
	}
	return Shortage{}, false
}

// FindSurpluses は、要る操作の一覧に無い許可を返す。一覧は、そのロールで行う操作をすべて含んでいること。
func FindSurpluses(reqs []Requirement, stmts []Statement) []Surplus {
	var out []Surplus
	for i := range stmts {
		if stmts[i].Effect == effectAllow {
			out = append(out, surplusesOf(reqs, &stmts[i])...)
		}
	}
	return out
}

func surplusesOf(reqs []Requirement, s *Statement) []Surplus {
	var used []Requirement
	for _, r := range reqs {
		if s.matchesAction(r.Action) && s.covers(r) {
			used = append(used, r)
		}
	}
	if len(used) == 0 {
		return []Surplus{{Kind: SurplusStatement, Sid: s.Sid, Value: strings.Join(s.Actions, ", "), stmt: s}}
	}
	var out []Surplus
	for _, pattern := range s.Actions {
		needed := actionsMatching(used, pattern)
		switch {
		case hasWildcard(pattern):
			out = append(out, Surplus{Kind: SurplusWildcard, Sid: s.Sid, Value: pattern, Needed: needed, stmt: s})
		case len(needed) == 0:
			out = append(out, Surplus{Kind: SurplusAction, Sid: s.Sid, Value: pattern, stmt: s})
		}
	}
	for _, pattern := range s.Resources {
		if narrowable, surplus := surplusResource(used, pattern); surplus {
			out = append(out, Surplus{Kind: SurplusResource, Sid: s.Sid, Value: pattern, Needed: narrowable, stmt: s})
		}
	}
	return out
}

// surplusResource は、Resource の 1 項目が過剰かと、"*" のときに ARN で絞れる操作を返す。
func surplusResource(used []Requirement, pattern string) ([]string, bool) {
	if pattern != anyResource {
		// 対象が分からない操作（ARNs が空）は、この Resource を使うかもしれないので、過剰とは言わない。
		hit := slices.ContainsFunc(used, func(r Requirement) bool {
			return len(r.ARNs) == 0 || slices.ContainsFunc(r.ARNs, func(arn string) bool { return matchGlob(pattern, arn) })
		})
		return nil, !hit
	}
	// 絞れない使い方が 1 つでもある操作は、全体への許可が要る。
	unscoped := map[string]bool{}
	for _, r := range used {
		if len(r.ARNs) == 0 || slices.Contains(r.ARNs, anyResource) {
			unscoped[strings.ToLower(r.Action)] = true
		}
	}
	var narrowable []Requirement
	for _, r := range used {
		if !unscoped[strings.ToLower(r.Action)] {
			narrowable = append(narrowable, r)
		}
	}
	return actionsMatching(narrowable, anyResource), len(narrowable) > 0
}

// actionsMatching は、パターンに当てはまる操作名を重複なしで名前順に返す。
func actionsMatching(reqs []Requirement, pattern string) []string {
	byKey := map[string]string{}
	for _, r := range reqs {
		key := strings.ToLower(r.Action)
		if _, seen := byKey[key]; !seen && matchGlob(strings.ToLower(pattern), key) {
			byKey[key] = r.Action
		}
	}
	names := make([]string, 0, len(byKey))
	for _, name := range byKey {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func (s *Statement) matchesAction(action string) bool {
	return slices.ContainsFunc(s.Actions, func(p string) bool {
		return matchGlob(strings.ToLower(p), strings.ToLower(action))
	})
}

func (s *Statement) covers(r Requirement) bool {
	if len(r.ARNs) == 0 {
		return true
	}
	return slices.ContainsFunc(r.ARNs, func(arn string) bool {
		return slices.ContainsFunc(s.Resources, func(p string) bool { return matchGlob(p, arn) })
	})
}

func hasWildcard(s string) bool { return strings.ContainsAny(s, "*?") }

// matchGlob は IAM のワイルドカード（* と ?）だけを特別扱いして、文字列全体が当てはまるかを返す。
func matchGlob(pattern, text string) bool {
	p, t := 0, 0
	star, mark := -1, 0 // 直前の * の位置と、そこで読み進めた位置
	for t < len(text) {
		switch {
		case p < len(pattern) && pattern[p] == '*':
			star, mark = p, t
			p++
		case p < len(pattern) && (pattern[p] == '?' || pattern[p] == text[t]):
			p++
			t++
		case star >= 0:
			mark++
			p, t = star+1, mark
		default:
			return false
		}
	}
	return strings.Trim(pattern[p:], "*") == ""
}

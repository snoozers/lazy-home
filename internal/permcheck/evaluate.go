package permcheck

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
)

// Files は、リポジトリの直下からのパスと中身。
type Files map[string][]byte

// FindingKind は指摘の種類。
type FindingKind string

// 指摘の種類。
const (
	KindShortage FindingKind = "不足"
	KindSurplus  FindingKind = "過剰"
	KindConfig   FindingKind = "設定"
	// 手順書の検証だけで出る種類。
	KindUnverified   FindingKind = "未検証" // 足りているかを確かめられない
	KindPrerequisite FindingKind = "前提"  // ロールの変更を先に反映すれば足りる
)

// Finding は指摘 1 つ。
type Finding struct {
	Kind FindingKind
	Text string

	// fix は自動で直す編集。nil なら人が直す。
	fix *change
}

func (f Finding) String() string { return fmt.Sprintf("[%s] %s", f.Kind, f.Text) }

// Evaluate は、cur のテンプレートとロールを比べて指摘を返す。base は master との分岐点の中身。
func Evaluate(cur, base Files) ([]Finding, error) {
	cfg, err := parseConfig(cur[ConfigPath])
	if err != nil {
		return nil, err
	}
	if err := cfg.checkCoverage(cur); err != nil {
		return nil, err
	}
	var out []Finding
	used := map[string]bool{} // 今のテンプレートか master 側で使っている種類
	for _, ch := range cfg.Checks {
		fs, err := evaluateCheck(cfg, ch, cur, base, used)
		if err != nil {
			return nil, err
		}
		out = append(out, fs...)
	}
	stale, err := staleTypes(cfg, cur, used)
	if err != nil {
		return nil, err
	}
	return append(out, stale...), nil
}

// checkCoverage は、どのロールでデプロイするかが書かれていないテンプレートが無いことを確かめる。
func (c *config) checkCoverage(files Files) error {
	known := map[string]bool{}
	for _, ch := range c.Checks {
		known[ch.Template] = true
	}
	for _, u := range c.UncheckedTemplates {
		known[u.Template] = true
	}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if IsTemplate(name) && !known[name] {
			return fmt.Errorf("%s: %s をどのロールでデプロイするかが書かれていません。checks か unchecked_templates に足してください", ConfigPath, name)
		}
	}
	for name := range known {
		if files[name] == nil {
			return fmt.Errorf("%s: %s がありません", ConfigPath, name)
		}
	}
	return nil
}

// IsTemplate は、CloudFormation のテンプレートの置き場にあるファイルかを返す。
func IsTemplate(name string) bool {
	return name == "template.yaml" || (path.Dir(name) == "infra" && path.Ext(name) == ".yaml")
}

func evaluateCheck(cfg *config, ch check, cur, base Files, used map[string]bool) ([]Finding, error) {
	req, err := templateRequirements(cfg, ch, cur, base)
	if err != nil {
		return nil, err
	}
	for _, r := range slices.Concat(req.current.resources, req.before.resources) {
		used[r.typ] = true
	}
	stmts, err := loadRole(cfg, ch.Role, cur)
	if err != nil {
		return nil, err
	}
	reqs := req.reqs
	for _, op := range ch.Operations {
		arns, err := req.current.expandAll(op.Resources, resource{})
		if err != nil {
			return nil, err
		}
		for _, action := range op.Actions {
			reqs = append(reqs, operationRequirements(action, arns, op.Reason)...)
		}
	}
	r := reporter{cfg: cfg, check: ch, stmts: stmts, reqs: reqs}
	return r.findings(), nil
}

// loadRole は、ロールのポリシーの文を読む。
func loadRole(cfg *config, ref roleRef, files Files) ([]Statement, error) {
	t, err := parseTemplate(ref.Template, ref.Stack, files[ref.Template], cfg)
	if err != nil {
		return nil, err
	}
	return roleStatements(t, ref.Resource)
}

// templateNeeds は、テンプレートをデプロイするのに要る操作と、そのもとになったテンプレート。
type templateNeeds struct {
	current, before *template
	reqs            []Requirement
}

// templateRequirements は、ch のテンプレートのリソースに要る操作を集める（ch.Operations は含まない）。
func templateRequirements(cfg *config, ch check, cur, base Files) (templateNeeds, error) {
	current, err := parseTemplate(ch.Template, ch.Stack, cur[ch.Template], cfg)
	if err != nil {
		return templateNeeds{}, err
	}
	before, err := parseTemplate(ch.Template, ch.Stack, base[ch.Template], cfg)
	if err != nil {
		return templateNeeds{}, fmt.Errorf("master 側の %w", err)
	}
	q := &requirer{files: cur, current: current, base: before}
	reqs, err := q.collect()
	if err != nil {
		return templateNeeds{}, err
	}
	return templateNeeds{current: current, before: before, reqs: reqs}, nil
}

// operationRequirements は、対象ごとに 1 つずつ要る操作を作る（手で書いた対象は、すべてに許可が要る）。
func operationRequirements(action string, arns []string, reason string) []Requirement {
	out := make([]Requirement, 0, len(arns))
	for _, arn := range arns {
		out = append(out, Requirement{Action: action, ARNs: []string{arn}, Source: reason})
	}
	return out
}

// staleTypes は、使わなくなった種類の設定とスキーマ、スキーマに無い操作の除外を調べる。
func staleTypes(cfg *config, files Files, used map[string]bool) ([]Finding, error) {
	var out []Finding
	for _, typ := range slices.Sorted(maps.Keys(cfg.Types)) {
		if !used[typ] {
			out = append(out, Finding{
				Kind: KindConfig,
				Text: fmt.Sprintf("%s はどのテンプレートでも使っていないので、%s の設定とスキーマは要らない", typ, ConfigPath),
				fix:  &change{removeType: typ},
			})
			continue
		}
		s, err := loadSchema(files, typ)
		if err != nil {
			return nil, err
		}
		if err := s.checkExclusions(cfg.Types[typ].Exclusions); err != nil {
			return nil, fmt.Errorf("%s の %s: %w", ConfigPath, typ, err)
		}
	}
	return out, nil
}

// reporter は、1 つのロールの過不足を指摘にする。
type reporter struct {
	cfg   *config
	check check
	stmts []Statement
	reqs  []Requirement
}

func (r reporter) findings() []Finding {
	return append(r.shortages(), r.surpluses()...)
}

func (r reporter) roleName() string {
	return fmt.Sprintf("%s の %s", r.check.Role.Template, r.check.Role.Resource)
}

func (r reporter) shortages() []Finding {
	type group struct {
		first   Shortage
		sources []string
	}
	groups := map[string]*group{}
	var order []string
	for _, s := range FindShortages(r.reqs, r.stmts) {
		key := strings.ToLower(s.Action) + " " + strings.Join(s.ARNs, " ")
		g, ok := groups[key]
		if !ok {
			g = &group{first: s}
			groups[key] = g
			order = append(order, key)
		}
		if !slices.Contains(g.sources, s.Source) {
			g.sources = append(g.sources, s.Source)
		}
	}
	slices.Sort(order)
	out := make([]Finding, 0, len(order))
	for _, key := range order {
		g := groups[key]
		target := "対象の ARN は不明"
		if len(g.first.ARNs) > 0 {
			target = strings.Join(g.first.ARNs, " か ")
		}
		fix, advice := planGrant(r.check.Role.Template, g.first, r.stmts)
		out = append(out, Finding{
			Kind: KindShortage,
			Text: fmt.Sprintf("%s（%s）: %s に要るが、%s%s。%s", g.first.Action, target, strings.Join(g.sources, "、"), r.roleName(), g.first.problem(), advice),
			fix:  fix,
		})
	}
	return out
}

func (s Shortage) problem() string {
	switch s.Kind {
	case ShortageResource:
		return fmt.Sprintf(" の文 %s は別の対象にだけ許可している", strings.Join(s.Sids, " / "))
	case ShortageDenied:
		return fmt.Sprintf(" の文 %s が拒否している", strings.Join(s.Sids, " / "))
	case ShortageAction:
	}
	return " に許可が無い"
}

func (r reporter) surpluses() []Finding {
	// 操作は足りているが対象が違う文。消すのではなく、対象を書き換える場面かもしれない。
	var outdated []string
	for _, s := range FindShortages(r.reqs, r.stmts) {
		if s.Kind == ShortageResource {
			outdated = append(outdated, s.Sids...)
		}
	}
	var out []Finding
	for _, s := range FindSurpluses(r.reqs, r.stmts) {
		fix, advice := planRevoke(r.check.Role.Template, s)
		if fix != nil && slices.Contains(outdated, s.Sid) {
			fix, advice = nil, "対象の書き換えが要るかもしれないので"+manual
		}
		out = append(out, Finding{
			Kind: KindSurplus,
			Text: fmt.Sprintf("%s: %s の文 %s%s。%s", s.Value, r.roleName(), s.Sid, s.problem(r.cfg), advice),
			fix:  fix,
		})
	}
	return out
}

func (s Surplus) problem(cfg *config) string {
	switch s.Kind {
	case SurplusWildcard:
		return " は使わない操作まで許可している。要るのは " + strings.Join(s.Needed, ", ")
	case SurplusStatement:
		return " の操作はどれも使わない"
	case SurplusResource:
		if s.Value == anyResource {
			return " は、対象を絞れる操作（" + strings.Join(s.Needed, ", ") + "）を全体に許可している"
		}
		return " の対象は、どのリソースにも当てはまらない"
	case SurplusAction:
	}
	if reason := cfg.neverReason(s.Value); reason != "" {
		return " にあるが、与えない決まり（" + reason + "）"
	}
	return " にあるが、使わない"
}

// neverReason は、与えないと決めた操作ならその理由を返す。
func (c *config) neverReason(action string) string {
	for _, typ := range slices.Sorted(maps.Keys(c.Types)) {
		for _, e := range c.Types[typ].Exclusions {
			if e.Never && containsAction(e.Actions, action) {
				return e.Reason
			}
		}
	}
	return ""
}

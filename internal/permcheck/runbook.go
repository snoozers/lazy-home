package permcheck

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
)

// RunbookResult は、手順書の検証の結果。
type RunbookResult struct {
	// Findings は直すもの。Notes は、手順書に書いてある未検証と、先に反映するロールの変更（失敗にしない）。
	Findings, Notes []Finding
	// Commands はロールと比べる対象にした aws コマンドの数、Skipped は比べなくてよいロールのもの。
	Commands, Skipped int
}

// IsDocument は、手順書の置き場にあるファイルかを返す。
func IsDocument(name string) bool {
	return name == "README.md" || (path.Dir(name) == "docs" && path.Ext(name) == ".md")
}

// CheckRunbooks は、対応表の runbooks の手順書のコマンドを、実行するロールの権限と比べる。
// base は master との分岐点のテンプレート（まだ反映していないロールの変更を見つけるため）。
func CheckRunbooks(cur, base Files) (RunbookResult, error) {
	c, err := newRunbookChecker(cur, base)
	if err != nil {
		return RunbookResult{}, err
	}
	for _, name := range c.table.Runbooks {
		if cur[name] == nil {
			return RunbookResult{}, fmt.Errorf("%s: %s がありません", CommandsPath, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(cur)) {
		switch {
		case slices.Contains(c.table.Runbooks, name):
			err = c.check(name, cur[name])
		case IsDocument(name):
			c.checkUnlisted(name, cur[name])
		}
		if err != nil {
			return RunbookResult{}, err
		}
	}
	return c.result, nil
}

// CheckDraft は、リポジトリに入れない下書き（ユーザーへの案内など）を、手順書と同じように調べる。
func CheckDraft(cur, base Files, name string, data []byte) (RunbookResult, error) {
	c, err := newRunbookChecker(cur, base)
	if err != nil {
		return RunbookResult{}, err
	}
	if err := c.check(name, data); err != nil {
		return RunbookResult{}, err
	}
	return c.result, nil
}

type runbookChecker struct {
	cfg       *config
	table     *commandTable
	cur, base Files
	roles     map[string]loadedRole
	result    RunbookResult
}

// loadedRole は、今のロールの文と、master のロールの文。
type loadedRole struct {
	runbookRole
	current, before []Statement
}

func newRunbookChecker(cur, base Files) (*runbookChecker, error) {
	cfg, err := parseConfig(cur[ConfigPath])
	if err != nil {
		return nil, err
	}
	table, err := parseCommands(cur[CommandsPath])
	if err != nil {
		return nil, err
	}
	return &runbookChecker{cfg: cfg, table: table, cur: cur, base: base, roles: map[string]loadedRole{}}, nil
}

// place は、指摘する場所（手順書の行とコマンド）。
type place struct {
	file         string
	line         int
	what         string
	acknowledged bool
}

func (c *runbookChecker) add(kind FindingKind, p place, text string) {
	where := fmt.Sprintf("%s:%d", p.file, p.line)
	if p.what != "" {
		where += " " + p.what
	}
	f := Finding{Kind: kind, Text: where + ": " + text}
	if kind == KindPrerequisite || (kind == KindUnverified && p.acknowledged) {
		c.result.Notes = append(c.result.Notes, f)
		return
	}
	c.result.Findings = append(c.result.Findings, f)
}

// checkUnlisted は、一覧に無い文書に aws コマンドがあれば指摘する。
func (c *runbookChecker) checkUnlisted(name string, data []byte) {
	for _, b := range parseDocument(data).blocks {
		script, err := parseShell(b.code, nil)
		if (b.isShell() && err == nil && script.usesAWS()) || (err != nil && awsLine.MatchString(b.code)) || b.hidesCommand() {
			c.add(KindConfig, place{file: name, line: b.line}, "aws コマンドがあるのに、"+CommandsPath+" の runbooks に無い")
			return
		}
	}
}

func (c *runbookChecker) check(name string, data []byte) error {
	doc := parseDocument(data)
	for _, m := range doc.mistakes {
		c.add(KindConfig, place{file: name, line: m.line}, m.text)
	}
	for _, op := range doc.consoles {
		if err := c.checkConsole(name, op); err != nil {
			return err
		}
	}
	for _, b := range doc.blocks {
		if err := c.checkBlock(name, b); err != nil {
			return err
		}
	}
	return nil
}

// role は、目印のロールを読む。対応表に無ければ指摘して false を返す。
func (c *runbookChecker) role(p place, name string) (loadedRole, bool, error) {
	if r, ok := c.roles[name]; ok {
		return r, true, nil
	}
	entry, ok := c.table.Roles[name]
	if !ok {
		c.add(KindConfig, p, fmt.Sprintf("目印のロール %s は %s の roles に無い", name, CommandsPath))
		return loadedRole{}, false, nil
	}
	r := loadedRole{runbookRole: entry}
	if entry.Template != "" {
		var err error
		if r.current, err = loadRole(c.cfg, entry.roleRef, c.cur); err != nil {
			return loadedRole{}, false, err
		}
		if r.before, err = c.masterRole(entry.roleRef); err != nil {
			return loadedRole{}, false, err
		}
	}
	c.roles[name] = r
	return r, true, nil
}

// masterRole は、master のロールの文を返す。まだ無いロールなら空。
func (c *runbookChecker) masterRole(ref roleRef) ([]Statement, error) {
	t, err := parseTemplate(ref.Template, ref.Stack, c.base[ref.Template], c.cfg)
	if err != nil {
		return nil, fmt.Errorf("master 側の %w", err)
	}
	if t.find(ref.Resource) == nil {
		return nil, nil
	}
	return roleStatements(t, ref.Resource)
}

func (c *runbookChecker) checkConsole(name string, op consoleOperation) error {
	p := place{file: name, line: op.marker.line, what: "コンソール操作", acknowledged: op.acknowledged}
	role, ok, err := c.role(p, op.marker.role)
	if err != nil || !ok || role.Unchecked != "" {
		return err
	}
	if role.Unverified != "" {
		c.add(KindUnverified, p, role.Unverified)
		return nil
	}
	for _, pattern := range op.marker.resources {
		arns, problem := expandGrant(pattern, invocation{}, c.cfg.Region)
		if problem != "" {
			c.add(KindUnverified, p, problem)
			continue
		}
		for _, action := range op.marker.actions {
			for _, arn := range arns {
				c.compare(p, role, commandNeed{Requirement: Requirement{Action: action, ARNs: []string{arn.text}}})
			}
		}
	}
	return nil
}

func (c *runbookChecker) checkBlock(name string, b codeBlock) error {
	p := place{file: name, line: b.line, acknowledged: b.acknowledged}
	if !b.isShell() {
		if b.hidesCommand() {
			c.add(KindUnverified, p, "aws コマンドがあるのに、コードブロックの言語が bash でない")
		}
		return nil
	}
	var role loadedRole
	if b.marker != nil {
		var ok bool
		var err error
		if role, ok, err = c.role(p, b.marker.role); err != nil || !ok {
			return err
		}
	}
	script, err := parseShell(b.code, c.markerVariables(b))
	if err != nil {
		c.add(KindUnverified, p, fmt.Sprintf("シェルとして読めません（%v）", err))
		return nil
	}
	if role.Unchecked != "" {
		c.result.Skipped += countAWS(script)
		return nil
	}
	c.checkLocalCommands(p, script)
	if !script.usesAWS() {
		return nil
	}
	c.result.Commands += countAWS(script)
	if reason := blockProblem(b, role, script); reason != "" {
		c.add(KindUnverified, p, reason)
		return nil
	}
	for _, cmd := range script.commands {
		if cmd.isAWS() {
			if err := c.checkCommand(p, role, cmd); err != nil {
				return err
			}
		}
	}
	return nil
}

func countAWS(s shellScript) int {
	n := 0
	for _, cmd := range s.commands {
		if cmd.isAWS() {
			n++
		}
	}
	return n
}

// markerVariables は、目印の変数の {region} などを置き換える。
func (c *runbookChecker) markerVariables(b codeBlock) map[string]string {
	vars := b.variables()
	for name, text := range vars {
		vars[name] = strings.NewReplacer("{partition}", partition, "{region}", c.cfg.Region, "{account}", placeholderAccount).Replace(text)
	}
	return vars
}

// checkLocalCommands は、AWS を使わないと分かっていないコマンドを未検証にする。
func (c *runbookChecker) checkLocalCommands(p place, script shellScript) {
	for _, cmd := range script.commands {
		if cmd.isAWS() || c.table.isLocal(cmd) {
			continue
		}
		c.add(KindUnverified, p.at(cmd, commandText(cmd)),
			"中で AWS を操作するかが分からない（しないなら "+CommandsPath+" の local_commands に足す）")
	}
}

func (p place) at(cmd shellCommand, what string) place {
	p.line += cmd.line - 1
	p.what = what
	return p
}

// commandText は、表示用にコマンドの先頭の 2 語を返す。値の決まらない語は、もとの書き方で出す。
func commandText(cmd shellCommand) string {
	var words []string
	for _, w := range cmd.words[:min(len(cmd.words), 2)] {
		if w.known() {
			words = append(words, w.text)
		} else {
			words = append(words, strings.Join(w.unknown, ""))
		}
	}
	return strings.Join(words, " ")
}

// blockProblem は、ブロックの aws コマンドを、目印のロールで実行すると言えない理由を返す。
func blockProblem(b codeBlock, role loadedRole, script shellScript) string {
	if b.marker == nil {
		return "実行するロールの目印（<!-- permcheck: role=… -->）がコードブロックの前に無い"
	}
	if role.Unverified != "" {
		return role.Unverified
	}
	for _, name := range slices.Sorted(maps.Keys(script.awsEnv)) {
		v := script.awsEnv[name]
		if name != "AWS_PROFILE" || !v.known() || v.text != role.Profile {
			return fmt.Sprintf("%s を変えているので、目印のロール %s で実行するか分からない", name, b.marker.role)
		}
	}
	return ""
}

func (c *runbookChecker) checkCommand(p place, role loadedRole, cmd shellCommand) error {
	inv := parseInvocation(cmd)
	p = p.at(cmd, strings.TrimSpace("aws "+inv.name))
	unverified := func(reason string) error {
		c.add(KindUnverified, p, reason)
		return nil
	}
	if inv.problem != "" {
		return unverified(inv.problem)
	}
	for _, v := range inv.options["--profile"] {
		if !v.known() || v.text != role.Profile {
			return unverified(fmt.Sprintf("--profile %s が目印のロールのプロファイルと違う", v.text))
		}
	}
	rule := c.table.find(inv.name)
	if rule == nil {
		return unverified("要る操作の対応が " + CommandsPath + " に無い")
	}
	needs, problem := rule.needs(inv, c.table, c.cfg.Region)
	if problem != "" {
		return unverified(problem)
	}
	if rule.TemplateOption != "" {
		ch, problem := rule.deployCheck(inv, c.cfg)
		if problem != "" {
			return unverified(problem)
		}
		req, err := templateRequirements(c.cfg, ch, c.cur, c.base)
		if err != nil {
			return err
		}
		for _, r := range req.reqs {
			needs = append(needs, commandNeed{Requirement: r})
		}
	}
	seen := map[string]bool{}
	for _, n := range needs {
		key := strings.ToLower(n.Action) + " " + strings.Join(n.ARNs, " ")
		if !seen[key] {
			seen[key] = true
			c.compare(p, role, n)
		}
	}
	return nil
}

// compare は、要る操作 1 つをロールの文と比べる。
func (c *runbookChecker) compare(p place, role loadedRole, n commandNeed) {
	need := n.Action
	if len(n.ARNs) > 0 {
		need += "（" + strings.Join(n.ARNs, " か ") + "）"
	}
	roleName := fmt.Sprintf("%s の %s", role.Template, role.Resource)
	shortage, short := shortageOf(n.Requirement, role.current)
	switch {
	case short && shortage.Kind == ShortageResource && len(n.unknown) > 0:
		c.add(KindUnverified, p, fmt.Sprintf("%s: %s の値が決まらないので、対象を比べられない（変数なら目印に 名前=値 を足す）", need, strings.Join(n.unknown, " ")))
	case short:
		c.add(KindShortage, p, fmt.Sprintf("%s が要るが、%s%s。この権限でできる手順に直すか、ロールの変更を先に反映する手順にする", need, roleName, shortage.problem()))
	default:
		if reason := uncertainty(n, role.current); reason != "" {
			c.add(KindUnverified, p, fmt.Sprintf("%s: %s%s", need, roleName, reason))
			return
		}
		if _, missing := shortageOf(n.Requirement, role.before); missing {
			c.add(KindPrerequisite, p, fmt.Sprintf("%s は、master の %s にまだ無い。このロールの変更を先に反映する", need, roleName))
		}
	}
}

// uncertainty は、許可があっても、足りていると言い切れない理由を返す。
func uncertainty(n commandNeed, stmts []Statement) string {
	var unconditional []Statement
	for _, s := range stmts {
		if s.Effect == effectDeny && s.matchesAction(n.Action) && (s.Conditional || len(n.unknown) > 0) {
			return fmt.Sprintf(" の文 %s の拒否に当たるかが分からない", s.Sid)
		}
		if !s.Conditional {
			unconditional = append(unconditional, s)
		}
	}
	if _, short := shortageOf(n.Requirement, unconditional); short {
		return " の許可は条件（Condition）付きで、条件を満たすかは見ていない"
	}
	return ""
}

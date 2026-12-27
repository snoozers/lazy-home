package permcheck

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// unverifiedTag は、確かめられない操作があることを手順書の読み手に見せる印。続けて理由を書く。
const unverifiedTag = "【権限は未検証】"

// document は、手順書（Markdown）から取り出した検証の対象。
type document struct {
	blocks   []codeBlock
	consoles []consoleOperation
	mistakes []mistake
}

// codeBlock はコードブロック 1 つ。
type codeBlock struct {
	line   int // 中身の最初の行（1 から数える）
	lang   string
	code   string
	marker *marker // 直前の目印。無ければ nil
	// acknowledged は、未検証であることが直前の段落に書かれているか。
	acknowledged bool
}

// consoleOperation は、目印に操作を書いたコンソールなどでの作業。
type consoleOperation struct {
	marker       marker
	acknowledged bool
}

// marker は、表示されない目印 <!-- permcheck: role=… --> の中身。
type marker struct {
	line      int
	role      string
	vars      map[string]string // シェルの変数の値
	actions   []string
	resources []string
}

// mistake は、目印やコードブロックの書き間違い。
type mistake struct {
	line int
	text string
}

var (
	fencePattern   = regexp.MustCompile("^([\\s>]*(?:(?:[-*+]|\\d+[.)])\\s+)?)(`{3,}|~{3,})\\s*([A-Za-z0-9_+-]*)")
	markerPattern  = regexp.MustCompile(`^[\s>]*<!--\s*permcheck:\s+(.*?)\s*-->\s*$`)
	markerLike     = regexp.MustCompile(`<!--\s*permcheck`)
	varNamePattern = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)
)

// documentParser は、手順書を 1 行ずつ読むときの途中の状態。
type documentParser struct {
	doc          document
	marker       *marker // まだコードブロックに付いていない目印
	acknowledged bool
	afterBlank   bool
}

func parseDocument(data []byte) document {
	p := documentParser{afterBlank: true}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		if m := fencePattern.FindStringSubmatch(lines[i]); m != nil {
			i = p.readBlock(lines, i, m[1], m[2], strings.ToLower(m[3]))
			continue
		}
		p.readLine(lines[i], i+1)
	}
	p.dropMarker()
	return p.doc
}

// readBlock は start 行目から始まるコードブロックを読み、最後の行の位置を返す。
func (p *documentParser) readBlock(lines []string, start int, prefix, fence, lang string) int {
	b := codeBlock{line: start + 2, lang: lang, marker: p.marker, acknowledged: p.acknowledged}
	p.marker, p.acknowledged, p.afterBlank = nil, false, false
	var code []string
	for i := start + 1; i < len(lines); i++ {
		line := trimPrefix(lines[i], len(prefix))
		if end := strings.TrimSpace(line); len(end) >= len(fence) && strings.Trim(end, fence[:1]) == "" {
			b.code = strings.Join(code, "\n")
			p.doc.blocks = append(p.doc.blocks, b)
			return i
		}
		code = append(code, line)
	}
	p.mistake(start+1, "コードブロックが閉じていない")
	return len(lines)
}

// trimPrefix は、リストの字下げと引用の > を、コードブロックの始まりと同じ幅まで取り除く。
func trimPrefix(line string, width int) string {
	for n := 0; n < width && line != "" && strings.ContainsAny(line[:1], " \t>"); n++ {
		line = line[1:]
	}
	return line
}

func (p *documentParser) readLine(line string, number int) {
	text := strings.TrimSpace(line)
	if text == "" {
		p.afterBlank = true
		return
	}
	if markerLike.MatchString(text) {
		p.dropMarker()
		p.readMarker(text, number)
		return
	}
	p.dropMarker()
	if bareAWSLine.MatchString(line) {
		p.mistake(number, "aws コマンドがコードブロックの外にある（```bash で囲む）")
	}
	if _, reason, ok := strings.Cut(text, unverifiedTag); ok {
		p.acknowledged = strings.Trim(reason, " 　:：。") != ""
	} else if p.afterBlank {
		p.acknowledged = false // 別の段落に入った
	}
	p.afterBlank = false
}

func (p *documentParser) readMarker(text string, number int) {
	m := markerPattern.FindStringSubmatch(text)
	if m == nil {
		p.mistake(number, "目印の書き方が違う（<!-- permcheck: role=… --> の 1 行にする）")
		return
	}
	mk, err := parseMarker(m[1])
	if err != nil {
		p.mistake(number, err.Error())
		return
	}
	mk.line = number
	if len(mk.actions) > 0 {
		p.doc.consoles = append(p.doc.consoles, consoleOperation{marker: mk, acknowledged: p.acknowledged})
		return
	}
	p.marker = &mk
}

// dropMarker は、コードブロックに付かなかった目印を書き間違いとして残す。
func (p *documentParser) dropMarker() {
	if p.marker != nil {
		p.mistake(p.marker.line, "目印のすぐ後にコードブロックが無い")
		p.marker = nil
	}
}

func (p *documentParser) mistake(line int, text string) {
	p.doc.mistakes = append(p.doc.mistakes, mistake{line: line, text: text})
}

func parseMarker(text string) (marker, error) {
	m := marker{vars: map[string]string{}}
	for field := range strings.FieldsSeq(text) {
		key, val, ok := strings.Cut(field, "=")
		if !ok || val == "" {
			return marker{}, fmt.Errorf("目印の %s に値が無い", field)
		}
		switch {
		case key == "role":
			m.role = val
		case key == "actions":
			m.actions = strings.Split(val, ",")
		case key == "resources":
			m.resources = strings.Split(val, ",")
		case varNamePattern.MatchString(key):
			m.vars[key] = val
		default:
			return marker{}, fmt.Errorf("目印の %s は使えない（role / actions / resources か、大文字の変数名）", key)
		}
	}
	switch {
	case m.role == "":
		return marker{}, fmt.Errorf("目印に role が無い")
	case (len(m.actions) == 0) != (len(m.resources) == 0):
		return marker{}, fmt.Errorf("目印の actions と resources はそろえて書く")
	}
	return m, nil
}

// isShell は、中身をシェルとして読むコードブロックかを返す。
func (b codeBlock) isShell() bool {
	return slices.Contains([]string{"bash", "sh", "shell", "zsh"}, b.lang)
}

// bareAWSLine は、コードブロックの外にある aws コマンドらしい行。
var bareAWSLine = regexp.MustCompile(`^[\s>]*(?:[$%]\s+)?aws\s+[a-z0-9-]`)

var awsLine = regexp.MustCompile(`(?m)^\s*(?:[$%#]\s+)?aws\s`)

// hidesCommand は、シェルと書かれていないのに、aws コマンドらしい行があるかを返す。
func (b codeBlock) hidesCommand() bool {
	return !b.isShell() && b.lang != "ini" && awsLine.MatchString(b.code)
}

// variables は、目印に書かれた変数の写しを返す。目印が無ければ空。
func (b codeBlock) variables() map[string]string {
	if b.marker == nil {
		return map[string]string{}
	}
	return maps.Clone(b.marker.vars)
}

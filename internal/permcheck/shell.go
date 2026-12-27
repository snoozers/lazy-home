package permcheck

import (
	"regexp"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// unknownText は、値が決まらない部分の代わりに置く文字。ポリシー側の * にだけ当てはまる。
const unknownText = "*"

// shellValue は、シェルの語を分かる範囲で展開したもの。
type shellValue struct {
	text string
	// unknown は、値の決まらない部分のもとの書き方（$NAME など）。
	unknown []string
	// splits は、引用符の無い展開などで、複数の語（別のオプション）に分かれるかもしれないこと。
	splits bool
}

func (v shellValue) known() bool { return len(v.unknown) == 0 && !v.splits }

// shellCommand は、コマンドの呼び出し 1 つ。
type shellCommand struct {
	line  int // コードブロックの中の行（1 から数える）
	words []shellValue
}

func (c shellCommand) isAWS() bool { return c.words[0].text == "aws" }

// shellScript は、コードブロックの中のコマンドと、変わる AWS_ の環境変数。
type shellScript struct {
	commands []shellCommand
	awsEnv   map[string]shellValue
}

func (s shellScript) usesAWS() bool { return slices.ContainsFunc(s.commands, shellCommand.isAWS) }

// parseShell は、コマンド置換・パイプ・ループの中も含めて、呼び出すコマンドをすべて取り出す。
// vars は、スクリプトからは値の決まらない変数を補う。
func parseShell(code string, vars map[string]string) (shellScript, error) {
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(code), "")
	if err != nil {
		return shellScript{}, err
	}
	r := &shellResolver{printer: syntax.NewPrinter(), given: vars, assigned: map[string]*syntax.Word{}}
	r.collectAssignments(file)
	s := shellScript{awsEnv: map[string]shellValue{}}
	syntax.Walk(file, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.Assign:
			if n.Name != nil && !n.Naked && strings.HasPrefix(n.Name.Value, "AWS_") {
				s.awsEnv[n.Name.Value] = r.variable(n.Name.Value)
			}
		case *syntax.CallExpr:
			if len(n.Args) > 0 {
				c := shellCommand{line: int(n.Args[0].Pos().Line())}
				for _, w := range n.Args {
					c.words = append(c.words, r.word(w))
				}
				s.commands = append(s.commands, c)
			}
		}
		return true
	})
	return s, nil
}

// shellResolver は、変数の値を求める。値が 1 つに決まるのは、決まった値を 1 回だけ代入した変数だけ。
type shellResolver struct {
	printer *syntax.Printer
	given   map[string]string
	// assigned は変数に代入する語。代入が 2 回以上あるなど、決まらない変数は nil。
	assigned map[string]*syntax.Word
	depth    int
}

func (r *shellResolver) collectAssignments(file *syntax.File) {
	set := func(name string, w *syntax.Word) {
		if _, seen := r.assigned[name]; seen {
			w = nil
		}
		r.assigned[name] = w
	}
	syntax.Walk(file, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.Assign:
			if n.Name == nil || n.Naked {
				break
			}
			w := n.Value
			if n.Append || n.Index != nil {
				w = nil
			}
			set(n.Name.Value, w)
		case *syntax.WordIter:
			set(n.Name.Value, nil)
		case *syntax.CallExpr:
			// read / printf -v / mapfile などは、引数の名前の変数を書き換える。
			if len(n.Args) > 0 && slices.Contains([]string{"read", "printf", "mapfile", "readarray", "getopts"}, n.Args[0].Lit()) {
				for _, w := range n.Args[1:] {
					if name := w.Lit(); syntax.ValidName(name) {
						set(name, nil)
					}
				}
			}
		}
		return true
	})
}

const maxVariableDepth = 10

func (r *shellResolver) variable(name string) shellValue {
	if w := r.assigned[name]; w != nil && r.depth < maxVariableDepth {
		r.depth++
		v := r.word(w)
		r.depth--
		if len(v.unknown) == 0 {
			return shellValue{text: v.text} // 代入の右辺は、語に分かれない
		}
	}
	if text, ok := r.given[name]; ok {
		return shellValue{text: text}
	}
	return shellValue{text: unknownText, unknown: []string{"$" + name}}
}

var (
	placeholderText = regexp.MustCompile(`<[^<>]+>`)
	accountText     = "<ACCOUNT_ID>"
)

func (r *shellResolver) word(w *syntax.Word) shellValue {
	v := shellValue{}
	r.parts(&v, w.Parts, false)
	// 手順書の <…> は、読み手が置き換える仮の値。
	v.text = strings.ReplaceAll(v.text, accountText, placeholderAccount)
	if found := placeholderText.FindAllString(v.text, -1); len(found) > 0 {
		v.unknown = append(v.unknown, found...)
		v.text = placeholderText.ReplaceAllString(v.text, unknownText)
	}
	return v
}

func (r *shellResolver) parts(v *shellValue, parts []syntax.WordPart, quoted bool) {
	for _, part := range parts {
		switch part := part.(type) {
		case *syntax.Lit:
			v.text += unescape(part.Value, quoted)
		case *syntax.SglQuoted:
			if part.Dollar {
				r.unknown(v, part, true)
				continue
			}
			v.text += part.Value
		case *syntax.DblQuoted:
			r.parts(v, part.Parts, true)
		case *syntax.ParamExp:
			r.parameter(v, part, quoted)
		default:
			r.unknown(v, part, quoted)
		}
	}
}

func (r *shellResolver) parameter(v *shellValue, p *syntax.ParamExp, quoted bool) {
	source := r.source(p)
	if p.Param == nil || (source != "$"+p.Param.Value && source != "${"+p.Param.Value+"}") {
		r.unknown(v, p, quoted)
		v.splits = v.splits || p.Index != nil || strings.Contains(source, "@")
		return
	}
	name := p.Param.Value
	got := r.variable(name)
	v.text += got.text
	v.unknown = append(v.unknown, got.unknown...)
	// "$@" は引用符があっても、複数の語に分かれる。
	if name == "@" || (!quoted && (len(got.unknown) > 0 || strings.ContainsAny(got.text, " \t\n*?["))) {
		v.splits = true
		if len(got.unknown) == 0 {
			v.unknown = append(v.unknown, source)
		}
	}
}

func (r *shellResolver) unknown(v *shellValue, part syntax.WordPart, quoted bool) {
	v.text += unknownText
	v.unknown = append(v.unknown, r.source(part))
	v.splits = v.splits || !quoted
}

// source は、もとの書き方を返す（表示用）。
func (r *shellResolver) source(n syntax.Node) string {
	var b strings.Builder
	if err := r.printer.Print(&b, n); err != nil {
		return "読めない式"
	}
	return b.String()
}

// unescape は、シェルのバックスラッシュを外す。二重引用符の中では、特別な文字の前だけで働く。
func unescape(s string, quoted bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && (!quoted || strings.IndexByte("$`\"\\", s[i+1]) >= 0) {
			i++
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

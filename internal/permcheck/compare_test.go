package permcheck

import (
	"reflect"
	"testing"
)

const (
	topicARN = "arn:aws:sns:ap-northeast-1:123456789012:alerts"
	fnARN    = "arn:aws:lambda:ap-northeast-1:123456789012:function:wake"
)

func allow(sid string, actions, resources []string) Statement {
	return Statement{Sid: sid, Effect: effectAllow, Actions: actions, Resources: resources}
}

// テンプレートを使わず、要る操作の一覧だけから比べられること（手順書の検証でも使うため）。
func TestFindShortages(t *testing.T) {
	t.Parallel()

	deny := Statement{Sid: "Deny", Effect: effectDeny, Actions: []string{"sns:*"}, Resources: []string{"*"}}
	conditionalDeny := deny
	conditionalDeny.Conditional = true

	tests := map[string]struct {
		req   Requirement
		stmts []Statement
		want  ShortageKind
	}{
		"許可があれば不足なし":           {Requirement{Action: "sns:CreateTopic", ARNs: []string{topicARN}}, []Statement{allow("A", []string{"sns:CreateTopic"}, []string{topicARN})}, ""},
		"操作名の大文字と小文字は区別しない":    {Requirement{Action: "s3:getObject"}, []Statement{allow("A", []string{"s3:GetObject"}, []string{"*"})}, ""},
		"ワイルドカードの許可に当てはまる":     {Requirement{Action: "sns:CreateTopic", ARNs: []string{topicARN}}, []Statement{allow("A", []string{"sns:*"}, []string{"arn:aws:sns:*:*:al*"})}, ""},
		"ARN の候補のどれかに許可があればよい": {Requirement{Action: "sns:Publish", ARNs: []string{"arn:other", topicARN}}, []Statement{allow("A", []string{"sns:Publish"}, []string{topicARN})}, ""},
		"操作の許可がない":             {Requirement{Action: "sns:DeleteTopic", ARNs: []string{topicARN}}, []Statement{allow("A", []string{"sns:CreateTopic"}, []string{topicARN})}, ShortageAction},
		"別の ARN にしか許可がない":      {Requirement{Action: "sns:CreateTopic", ARNs: []string{topicARN}}, []Statement{allow("A", []string{"sns:CreateTopic"}, []string{topicARN + "-old"})}, ShortageResource},
		"全体への許可が要るのに絞っている":     {Requirement{Action: "sns:ListTopics", ARNs: []string{"*"}}, []Statement{allow("A", []string{"sns:ListTopics"}, []string{topicARN})}, ShortageResource},
		"条件のない Deny で拒否される":    {Requirement{Action: "sns:CreateTopic", ARNs: []string{topicARN}}, []Statement{allow("A", []string{"sns:*"}, []string{"*"}), deny}, ShortageDenied},
		"条件付きの Deny は拒否とみなさない": {Requirement{Action: "sns:CreateTopic", ARNs: []string{topicARN}}, []Statement{allow("A", []string{"sns:*"}, []string{"*"}), conditionalDeny}, ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := FindShortages([]Requirement{tt.req}, tt.stmts)

			if tt.want == "" {
				if len(got) != 0 {
					t.Fatalf("不足 = %+v, want なし", got)
				}
				return
			}
			if len(got) != 1 || got[0].Kind != tt.want {
				t.Fatalf("不足 = %+v, want %s", got, tt.want)
			}
		})
	}
}

func TestFindSurpluses(t *testing.T) {
	t.Parallel()

	reqs := []Requirement{
		{Action: "lambda:GetFunction", ARNs: []string{fnARN}},
		{Action: "lambda:CreateFunction", ARNs: []string{fnARN}},
		{Action: "lambda:ListFunctions", ARNs: []string{"*"}},
		{Action: "ec2:DescribeVpcs"}, // 対象の ARN が分からない操作
	}
	tests := map[string]struct {
		stmt Statement
		want []Surplus
	}{
		"使う操作だけなら過剰なし": {allow("A", []string{"lambda:GetFunction"}, []string{fnARN}), nil},
		"使わない操作": {
			allow("A", []string{"lambda:GetFunction", "lambda:InvokeFunction"}, []string{fnARN}),
			[]Surplus{{Kind: SurplusAction, Sid: "A", Value: "lambda:InvokeFunction"}},
		},
		"ワイルドカードは要る操作を添えて過剰にする": {
			allow("A", []string{"lambda:*"}, []string{fnARN}),
			[]Surplus{{Kind: SurplusWildcard, Sid: "A", Value: "lambda:*", Needed: []string{"lambda:CreateFunction", "lambda:GetFunction"}}},
		},
		"どの操作も使わない文は文ごと過剰": {
			allow("A", []string{"lambda:GetFunction"}, []string{fnARN + "-old"}),
			[]Surplus{{Kind: SurplusStatement, Sid: "A", Value: "lambda:GetFunction"}},
		},
		"どのリソースにも当てはまらない ARN": {
			allow("A", []string{"lambda:GetFunction"}, []string{fnARN, fnARN + "-old"}),
			[]Surplus{{Kind: SurplusResource, Sid: "A", Value: fnARN + "-old"}},
		},
		"絞れるのに全体へ許可している": {
			allow("A", []string{"lambda:GetFunction"}, []string{"*"}),
			[]Surplus{{Kind: SurplusResource, Sid: "A", Value: "*"}},
		},
		"絞れる操作と全体への操作を同じ文で全体へ許可している": {
			allow("A", []string{"lambda:GetFunction", "lambda:ListFunctions"}, []string{"*"}),
			[]Surplus{{Kind: SurplusResource, Sid: "A", Value: "*", Needed: []string{"lambda:GetFunction"}}},
		},
		"全体への許可が要る操作は過剰でない":  {allow("A", []string{"lambda:ListFunctions"}, []string{"*"}), nil},
		"ARN が分からない操作は過剰でない": {allow("A", []string{"ec2:DescribeVpcs"}, []string{"*"}), nil},
		"Deny は過剰の対象にしない":    {Statement{Sid: "A", Effect: effectDeny, Actions: []string{"lambda:*"}, Resources: []string{"*"}}, nil},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := FindSurpluses(reqs, []Statement{tt.stmt})

			for i := range got {
				got[i].stmt = nil
				if got[i].Kind == SurplusResource && len(tt.want) > i && tt.want[i].Needed == nil {
					got[i].Needed = nil
				}
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("過剰 = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestMatchGlob(t *testing.T) {
	t.Parallel()

	tests := []struct {
		pattern, text string
		want          bool
	}{
		{"*", "", true},
		{"a*c", "abbbc", true},
		{"a*c", "abbbd", false},
		{"a?c", "abc", true},
		{"a?c", "ac", false},
		{"role/app-Fn-*", "role/app-Fn-*", true}, // 決まらない部分は * で表し、ポリシー側の * に当てはまる
		{"role/app-Fn-1", "role/app-Fn-*", false},
		{"a[b]", "ab", false}, // 角かっこは特別扱いしない
		{"*a*b", "xxaxxbxb", true},
	}
	for _, tt := range tests {
		if got := matchGlob(tt.pattern, tt.text); got != tt.want {
			t.Errorf("matchGlob(%q, %q) = %v, want %v", tt.pattern, tt.text, got, tt.want)
		}
	}
}

// 同じ操作を、対象を絞れる使い方と絞れない使い方の両方で使うなら、全体への許可は過剰ではない。
func TestFindSurpluses_KeepsAnyResourceWhenAlsoNeededUnscoped(t *testing.T) {
	t.Parallel()
	reqs := []Requirement{
		{Action: "cloudformation:GetTemplateSummary", ARNs: []string{"arn:aws:cloudformation:r:1:stack/app/*"}, Source: "deploy"},
		{Action: "cloudformation:GetTemplateSummary", ARNs: []string{"*"}, Source: "手作業"},
	}
	stmts := []Statement{{Sid: "Read", Effect: "Allow", Actions: []string{"cloudformation:GetTemplateSummary"}, Resources: []string{"*"}}}

	if got := FindSurpluses(reqs, stmts); len(got) != 0 {
		t.Fatalf("過剰と判定された: %+v", got)
	}
}

// 対象が分からない操作は、どの Resource を使うか決められない。必要な許可を消させないよう、過剰と言わない。
func TestFindSurpluses_KeepsResourceWhenTargetIsUnknown(t *testing.T) {
	t.Parallel()
	reqs := []Requirement{{Action: "s3:ListBucket", Source: "対象不明"}}
	stmts := []Statement{{Sid: "S3", Effect: "Allow", Actions: []string{"s3:ListBucket"}, Resources: []string{"arn:aws:s3:::a"}}}

	if got := FindSurpluses(reqs, stmts); len(got) != 0 {
		t.Fatalf("過剰と判定された: %+v", got)
	}
}

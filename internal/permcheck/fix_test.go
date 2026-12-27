package permcheck

import (
	"strings"
	"testing"
)

func fix(t *testing.T, cur, base Files) FixResult {
	t.Helper()
	got, err := Fix(cur, base)
	if err != nil {
		t.Fatalf("Fix: %v", err)
	}
	return got
}

func TestFix_NothingToDo(t *testing.T) {
	t.Parallel()
	got := fix(t, fixture(), fixture())
	if len(got.Changed) != 0 || len(got.Fixed) != 0 || len(got.Remaining) != 0 {
		t.Fatalf("直すものが無いのに結果がある: %+v", got)
	}
}

// 直したあとの中身が、期待する書き換え（old → new）だけになっていること。コメントとほかの行は変わらない。
func TestFix_RewritesOnlyWhatIsNeeded(t *testing.T) {
	t.Parallel()

	const lambdaList = "                Action:\n                  - lambda:CreateFunction\n                  - lambda:DeleteFunction\n"
	tests := map[string]struct {
		brokenOld, brokenNew string // 正しいロールを壊す書き換え
		wantOld, wantNew     string // 正しいロールと、直した結果の違い（空なら元に戻る）
	}{
		"使わない操作を消す": {
			brokenOld: "                  - sns:DeleteTopic\n",
			brokenNew: "                  - sns:DeleteTopic\n                  - sns:Publish\n",
		},
		"足りない操作を一覧の最後に足す": {
			brokenOld: "                  - sns:DeleteTopic\n", brokenNew: "",
		},
		"足りない操作が複数ある": {
			brokenOld: "                  - sns:CreateTopic\n                  # 読み取り。\n                  - sns:GetTopicAttributes\n                  - sns:DeleteTopic\n",
			brokenNew: "                  - sns:GetTopicAttributes\n",
			wantOld:   "                  - sns:CreateTopic\n                  # 読み取り。\n                  - sns:GetTopicAttributes\n                  - sns:DeleteTopic\n",
			wantNew:   "                  - sns:GetTopicAttributes\n                  - sns:CreateTopic\n                  - sns:DeleteTopic\n",
		},
		"1 つだけの書き方のワイルドカードを列挙にする": {
			brokenOld: lambdaList, brokenNew: "                Action: lambda:*\n",
		},
		"一覧の中のワイルドカードを、既にあるものを除いて列挙にする": {
			brokenOld: lambdaList, brokenNew: "                Action:\n                  - lambda:CreateFunction\n                  - lambda:D*\n",
		},
		"1 つだけの書き方の文に操作を足す": {
			brokenOld: lambdaList, brokenNew: "                Action: lambda:CreateFunction\n",
		},
		"使わない文を説明のコメントごと消し、見出しは残す": {
			brokenOld: "              # ---- 通知 ----\n",
			brokenNew: "              # ---- 通知 ----\n              # 使わない文。\n              - Sid: Old\n                Effect: Allow\n                Action:\n                  - sns:Publish\n                Resource: \"*\"\n",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			broken := edit(t, fixture(), rolePath, tt.brokenOld, tt.brokenNew)
			want := roleFixture
			if tt.wantOld != "" {
				want = strings.Replace(roleFixture, tt.wantOld, tt.wantNew, 1)
			}

			got := fix(t, broken, broken)

			if len(got.Remaining) != 0 {
				t.Fatalf("残った指摘:\n%s", joinFindings(got.Remaining))
			}
			if text := string(got.Changed[rolePath]); text != want {
				t.Fatalf("直した結果:\n%s\nwant:\n%s", text, want)
			}
			if len(got.Changed) != 1 {
				t.Fatalf("ほかのファイルも変わっている: %d 件", len(got.Changed))
			}
		})
	}
}

// 強い権限や、足す先・直し方が決まらないものは、書き換えずに指摘だけを出す。
func TestFix_LeavesRiskyChangesToHumans(t *testing.T) {
	t.Parallel()

	const passRole = "                Action: iam:PassRole\n"
	tests := map[string]struct {
		path, old, replacement, want string
	}{
		"iam の操作は足さない": {rolePath, passRole, "                Action: iam:GetRole\n", "[不足] iam:PassRole"},
		"条件付きの文は直さない":  {rolePath, passRole, "                Action:\n                  - iam:PassRole\n                  - iam:GetRole\n", "[過剰] iam:GetRole"},
		"ARN は変えない":    {rolePath, "function:app-wake", "function:old", "[不足] lambda:CreateFunction"},
		"Deny は変えない": {rolePath, "              - Sid: Function\n", "              - Sid: No\n                Effect: Deny\n                Action: lambda:CreateFunction\n                Resource: \"*\"\n              - Sid: Function\n",
			"[不足] lambda:CreateFunction"},
		"対象の ARN が分からない操作は足さない": {appPath, "      TopicName: alerts\n", "      TopicName: alerts\n      KmsMasterKeyId: x\n", "[不足] kms:Decrypt"},
		"足す先の文が 2 つある": {rolePath, "                  - sns:DeleteTopic\n                Resource: !Sub arn:${AWS::Partition}:sns:${AWS::Region}:${AWS::AccountId}:${Topic}\n",
			"                Resource: !Sub arn:${AWS::Partition}:sns:${AWS::Region}:${AWS::AccountId}:${Topic}\n              - Sid: Topic2\n                Effect: Allow\n                Action: sns:CreateTopic\n                Resource: !Sub arn:${AWS::Partition}:sns:${AWS::Region}:${AWS::AccountId}:${Topic}\n",
			"[不足] sns:DeleteTopic"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cur := edit(t, fixture(), tt.path, tt.old, tt.replacement)

			got := fix(t, cur, cur)

			text := joinFindings(got.Remaining)
			if !strings.Contains(text, tt.want) || !strings.Contains(text, "手で直す") {
				t.Fatalf("残った指摘:\n%s\nwant %q と「手で直す」を含む", text, tt.want)
			}
		})
	}
}

func TestFix_IamIsNeverGranted(t *testing.T) {
	t.Parallel()
	cur := edit(t, fixture(), rolePath, "              - Sid: PassRole\n                Effect: Allow\n                Action: iam:PassRole\n                Resource: !Sub arn:${AWS::Partition}:iam::${AWS::AccountId}:role/app-WakeRole-*\n                Condition:\n                  StringEquals:\n                    iam:PassedToService: lambda.amazonaws.com\n", "")

	got := fix(t, cur, cur)

	wantFindings(t, got.Remaining, "[不足] iam:PassRole")
	if len(got.Changed) != 0 {
		t.Fatal("iam の操作を自動で足している")
	}
}

// 2 段の PR の流れ: 消す PR では削除の権限が残り、master に入ったあとの実行で、文・設定・スキーマが消える。
func TestFix_TwoStageRemoval(t *testing.T) {
	t.Parallel()
	removed := edit(t, fixture(), appPath, "  AlertTopic:\n    Type: AWS::SNS::Topic\n    Properties:\n      TopicName: alerts\n", "")

	first := fix(t, removed, fixture())
	role := string(first.Changed[rolePath])
	if len(first.Remaining) != 0 || !strings.Contains(role, "sns:DeleteTopic") || strings.Contains(role, "sns:CreateTopic") {
		t.Fatalf("1 段目: 残り %s\n%s", joinFindings(first.Remaining), role)
	}

	merged := first.Apply(removed)
	second := fix(t, merged, merged)
	after := second.Apply(merged)
	if len(second.Remaining) != 0 || strings.Contains(string(after[rolePath]), "sns:") || strings.Contains(string(after[ConfigPath]), "SNS") {
		t.Fatalf("2 段目: 残り %s\n%s\n%s", joinFindings(second.Remaining), after[rolePath], after[ConfigPath])
	}
	if _, ok := after[topicSch]; ok {
		t.Fatal("使わないスキーマが残っている")
	}
	if !strings.Contains(string(after[ConfigPath]), "AWS::Lambda::Function:\n    service: lambda") {
		t.Fatalf("ほかの種類の設定が壊れている:\n%s", after[ConfigPath])
	}
	wantFindings(t, evaluate(t, after, after))
}

func TestFix_ReturnsErrorFromEvaluate(t *testing.T) {
	t.Parallel()
	if _, err := Fix(Files{}, Files{}); err == nil {
		t.Fatal("設定が無いのにエラーにならない")
	}
}

// 名前の変更などで対象がずれただけの文は、消さずに残す（ARN を書き換えるのは人）。
func TestFix_KeepsStatementWhoseTargetIsOutdated(t *testing.T) {
	t.Parallel()
	cur := edit(t, fixture(), rolePath, "function:app-wake", "function:old")

	got := fix(t, cur, cur)

	if len(got.Changed) != 0 {
		t.Fatalf("対象がずれた文を書き換えている:\n%s", got.Changed[rolePath])
	}
	wantFindings(t, got.Remaining, "[不足] lambda:CreateFunction", "[不足] lambda:DeleteFunction", "[過剰] lambda:CreateFunction, lambda:DeleteFunction")
}

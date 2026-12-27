package permcheck

import (
	"strings"
	"testing"
)

func TestEvaluate_NoFindingsWhenRoleMatches(t *testing.T) {
	t.Parallel()
	wantFindings(t, evaluate(t, fixture(), fixture()))
}

func TestEvaluate_Findings(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		path, old, replacement string
		want                   []string
	}{
		"操作が足りない": {rolePath, "                  - sns:DeleteTopic\n", "",
			[]string{"[不足] sns:DeleteTopic"}},
		"使わない操作がある": {rolePath, "                  - sns:DeleteTopic\n", "                  - sns:DeleteTopic\n                  - sns:Publish\n",
			[]string{"[過剰] sns:Publish"}},
		"与えない決まりの操作がある": {rolePath, "                  - lambda:DeleteFunction\n", "                  - lambda:DeleteFunction\n                  - lambda:InvokeFunction\n",
			[]string{"関数を直接動かさせない"}},
		"除外したプロパティを使うと不足に戻る": {appPath, "      TopicName: alerts\n", "      TopicName: alerts\n      KmsMasterKeyId: alias/x\n",
			[]string{"[不足] kms:Decrypt"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cur := edit(t, fixture(), tt.path, tt.old, tt.replacement)
			wantFindings(t, evaluate(t, cur, cur), tt.want...)
		})
	}
}

// 指摘には、操作、対象の ARN、もとになったリソース、直すべき文が出る。
func TestEvaluate_FindingNamesActionResourceAndStatement(t *testing.T) {
	t.Parallel()
	cur := edit(t, fixture(), rolePath, "function:app-wake", "function:old-wake")

	got := evaluate(t, cur, cur)

	text := joinFindings(got)
	for _, want := range []string{"lambda:CreateFunction", "function:app-wake", "Wake", "AWS::Lambda::Function", "create", "Function", "infra/role.yaml", "DeployRole"} {
		if !strings.Contains(text, want) {
			t.Errorf("指摘に %q が無い:\n%s", want, text)
		}
	}
}

func TestEvaluate_UnlessChanged(t *testing.T) {
	t.Parallel()
	changed := edit(t, fixture(), appPath, "      Code: build/wake\n", "      Code: build/wake\n      Timeout: 10\n")

	wantFindings(t, evaluate(t, changed, fixture()), "[不足] lambda:UpdateFunctionConfiguration")
	wantFindings(t, evaluate(t, changed, changed)) // master に入ったあとは要らない
}

// リソースを消す変更では、消すための権限が要る。master に入ったあとは過剰になる（2 段目の PR で消す）。
func TestEvaluate_RemovedResource(t *testing.T) {
	t.Parallel()
	removed := edit(t, fixture(), appPath, "  AlertTopic:\n    Type: AWS::SNS::Topic\n    Properties:\n      TopicName: alerts\n", "")

	inPR := evaluate(t, removed, fixture())
	wantFindings(t, inPR, "[過剰] sns:CreateTopic") // 作る権限はもう要らない。読み取りと削除は残す

	merged := evaluate(t, removed, removed)
	wantFindings(t, merged, "文 Topic", "AWS::SNS::Topic")
}

// 名前を変えると作り直しになり、古い名前のリソースを消す権限が要る。
func TestEvaluate_RenamedResourceNeedsDeleteOnOldName(t *testing.T) {
	t.Parallel()
	renamed := edit(t, fixture(), appPath, "TopicName: alerts", "TopicName: alerts-v2")
	renamed = edit(t, renamed, rolePath, "${AWS::AccountId}:${Topic}", "${AWS::AccountId}:alerts-v2")

	text := joinFindings(evaluate(t, renamed, fixture()))

	if !strings.Contains(text, "[不足] sns:DeleteTopic") || !strings.Contains(text, ":alerts）") {
		t.Fatalf("古い名前を消す権限の不足が出ていない:\n%s", text)
	}
	wantFindings(t, evaluate(t, renamed, renamed))
}

func TestEvaluate_PropertyInBaseStillCountsAsUsed(t *testing.T) {
	t.Parallel()
	withKey := edit(t, fixture(), appPath, "      TopicName: alerts\n", "      TopicName: alerts\n      KmsMasterKeyId: alias/x\n")

	wantFindings(t, evaluate(t, fixture(), withKey), "[不足] kms:Decrypt") // 設定を外す変更にも権限が要る
}

// 見落としにつながる書き方は、指摘ではなくエラーで止める。
func TestEvaluate_Errors(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		path, old, replacement, want string
	}{
		"除外に理由がない":          {ConfigPath, "reason: トピックを KMS で暗号化しない", "reason: \"\"", "reason"},
		"操作の一覧に理由がない":       {ConfigPath, "reason: deploy.yml がスタックの状態を読む", "reason: \"\"", "reason"},
		"設定に知らない項目がある":      {ConfigPath, "region: ap", "regoin: x\nregion: ap", "regoin"},
		"スキーマに無い操作を除外している":  {ConfigPath, "actions: [kms:Decrypt]", "actions: [kms:Decrypt, kms:Encrypt]", "kms:Encrypt"},
		"除外の条件のプロパティ名が違う":   {ConfigPath, "unless_property: [KmsMasterKeyId]", "unless_property: [KmsKeyId.X]", "KmsKeyId"},
		"除外の条件が 2 つある":      {ConfigPath, "unless_changed: [Timeout]", "unless_changed: [Timeout]\n        never: true", "1 つ"},
		"対応の書かれていないテンプレート":  {ConfigPath, "  - template: infra/role.yaml\n    reason: ルートがデプロイする\n", "  []\n", "infra/role.yaml"},
		"設定に無い種類":           {appPath, "Type: AWS::SNS::Topic", "Type: AWS::SQS::Queue", "AWS::SQS::Queue"},
		"NotAction は判定できない": {rolePath, "Action: iam:PassRole", "NotAction: iam:PassRole", "NotAction"},
		"解決できない関数":          {rolePath, "Resource: !Sub arn:${AWS::Partition}:iam", "Resource: !ImportValue arn:${AWS::Partition}:iam", "ImportValue"},
		"既定値のないパラメータ":       {rolePath, "    Default: alerts\n", "", "Topic"},
		"マネージドポリシーの付いたロール":  {rolePath, "      Policies:\n", "      ManagedPolicyArns: [x]\n      Policies:\n", "ManagedPolicyArns"},
		"ロールがない":            {ConfigPath, "resource: DeployRole", "resource: NoRole", "NoRole"},
		"YAML として読めない":      {appPath, "Resources:\n", "Resources: [\n", appPath},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cur := edit(t, fixture(), tt.path, tt.old, tt.replacement)

			_, err := Evaluate(cur, cur)

			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q を含む", err, tt.want)
			}
		})
	}
}

func TestEvaluate_MissingSchema(t *testing.T) {
	t.Parallel()
	cur := fixture()
	delete(cur, topicSch)

	_, err := Evaluate(cur, cur)

	if err == nil || !strings.Contains(err.Error(), "make permcheck-schemas") {
		t.Fatalf("err = %v, want スキーマの取り方の案内", err)
	}
}

// 新しく足したテンプレートは master 側に無い。空のテンプレートと比べる。
func TestEvaluate_TemplateNotInBase(t *testing.T) {
	t.Parallel()
	base := fixture()
	delete(base, appPath)
	wantFindings(t, evaluate(t, fixture(), base))
}

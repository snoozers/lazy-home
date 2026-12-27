package permcheck

import (
	"maps"
	"strings"
	"testing"
)

const (
	guidePath      = "docs/guide.md"
	commandFixture = `runbooks: [docs/guide.md]
roles:
  deploy: {template: infra/role.yaml, resource: DeployRole, stack: bootstrap, profile: app-deploy}
  viewer: {unverified: AWS 管理ポリシーの中身を読まない}
  root: {unchecked: すべての操作ができる}
global_options: [--region, --profile, --query, --output]
local_commands: [echo, read, printf, "make test"]
commands:
  - command: sts get-caller-identity
    source: API リファレンス
    no_permission: 権限が要らない
  - command: cloudformation describe-stacks
    source: 認可リファレンス
    options: [--stack-name]
    grants:
      - actions: [cloudformation:DescribeStacks]
        resources: ["arn:{partition}:cloudformation:{region}:{account}:stack/{--stack-name}/*"]
  - command: cloudformation deploy
    source: CLI のソース
    options: [--stack-name, --template-file]
    template_option: --template-file
    grants:
      - actions: [cloudformation:DescribeStacks]
        resources: ["arn:{partition}:cloudformation:{region}:{account}:stack/{--stack-name}/*"]
    option_grants:
      --tags:
        - actions: [cloudformation:TagResource]
          resources: ["arn:{partition}:cloudformation:{region}:{account}:stack/{--stack-name}/*"]
  - command: sns get-topic-attributes
    source: 認可リファレンス
    options: [--topic-arn]
    grants:
      - {actions: [sns:GetTopicAttributes], resources: ["{--topic-arn}"]}
  - command: sns publish
    source: 認可リファレンス
    options: [--topic-arn]
    grants:
      - {actions: [sns:Publish], resources: ["{--topic-arn}"]}
  - command: iam pass-role
    source: テスト用
    options: [--name]
    grants:
      - {actions: [iam:PassRole], resources: ["arn:{partition}:iam::{account}:role/{--name}"]}
`
)

func runbookFixture(guide string) Files {
	f := fixture()
	f[CommandsPath] = []byte(commandFixture)
	f[guidePath] = []byte(guide)
	return f
}

// block は、ロールの目印の付いた bash のコードブロックを作る。
func block(marker, code string) string {
	return "本文。\n\n<!-- permcheck: " + marker + " -->\n```bash\n" + code + "\n```\n"
}

func checkGuide(t *testing.T, guide string) RunbookResult {
	t.Helper()
	f := runbookFixture(guide)
	res, err := CheckRunbooks(f, f)
	if err != nil {
		t.Fatalf("CheckRunbooks: %v", err)
	}
	return res
}

func TestCheckRunbooks_Findings(t *testing.T) {
	t.Parallel()
	const topic = "arn:aws:sns:ap-northeast-1:123456789012:alerts"

	tests := map[string]struct {
		guide string
		want  []string
	}{
		"権限が足りている":        {block("role=deploy", "aws cloudformation describe-stacks --stack-name app"), nil},
		"複数行と引用符":         {block("role=deploy", "aws cloudformation describe-stacks \\\n  --stack-name 'app' \\\n  --query \"Stacks[0]\""), nil},
		"サービス名の前の共通オプション": {block("role=deploy", "aws --region ap-northeast-1 cloudformation describe-stacks --stack-name=app"), nil},
		"対象が違う": {block("role=deploy", "aws cloudformation describe-stacks --stack-name other"),
			[]string{"[不足] docs/guide.md:5 aws cloudformation describe-stacks: cloudformation:DescribeStacks（arn:aws:cloudformation:ap-northeast-1:123456789012:stack/other/*）"}},
		"リージョンが違う": {block("role=deploy", "aws cloudformation describe-stacks --region us-east-1 --stack-name app"),
			[]string{"[不足] docs/guide.md:5 aws cloudformation describe-stacks"}},
		"操作が許可されていない": {block("role=deploy", "aws sns publish --topic-arn "+topic),
			[]string{"[不足] docs/guide.md:5 aws sns publish: sns:Publish"}},
		"コマンド置換の中": {block("role=deploy", "echo start\nX=\"$(aws sns publish --topic-arn "+topic+")\""),
			[]string{"[不足] docs/guide.md:6 aws sns publish"}},
		"パイプとループの中": {block("role=deploy", "for i in 1 2; do\n  aws sns publish --topic-arn "+topic+" | read -r x\ndone"),
			[]string{"[不足] docs/guide.md:6 aws sns publish"}},
		"ブロックの中で決まる変数": {block("role=deploy", "STACK=other\naws cloudformation describe-stacks --stack-name \"$STACK\""),
			[]string{"[不足] docs/guide.md:6"}},
		"目印で補った変数":        {block("role=deploy TOPIC=arn:{partition}:sns:{region}:{account}:alerts", "TOPIC=$(echo x)\naws sns get-topic-attributes --topic-arn \"$TOPIC\""), nil},
		"アカウント ID の仮の書き方": {block("role=deploy", "aws sns get-topic-attributes --topic-arn 'arn:aws:sns:ap-northeast-1:<ACCOUNT_ID>:alerts'"), nil},
		"リストの中のブロック":      {"1. 手順\n\n   <!-- permcheck: role=deploy -->\n   ```bash\n   aws sns publish --topic-arn " + topic + "\n   ```\n", []string{"[不足] docs/guide.md:5"}},
		"引用の中のブロック":       {"> <!-- permcheck: role=deploy -->\n> ```sh\n> aws sns publish \\\n>   --topic-arn \"" + topic + "\"\n> ```\n", []string{"[不足] docs/guide.md:3"}},
		"コンソール操作": {"<!-- permcheck: role=deploy actions=sns:Publish,sns:GetTopicAttributes resources=arn:{partition}:sns:{region}:{account}:alerts -->\nコンソールで送る。\n",
			[]string{"[不足] docs/guide.md:1 コンソール操作: sns:Publish"}},
		"権限の要らない操作":     {block("role=deploy", "aws sts get-caller-identity"), nil},
		"AWS を使わないブロック": {"```bash\necho hi; make test\n```\n```ini\naws = 1\n```\n", nil},
		"ルートは比べない":      {block("role=root", "aws unknown thing"), nil},
		"プロファイルの指定":     {block("role=deploy", "export AWS_PROFILE=app-deploy\naws sts get-caller-identity --profile app-deploy"), nil},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			res := checkGuide(t, tt.guide)
			wantFindings(t, res.Findings, tt.want...)
			wantFindings(t, res.Notes)
		})
	}
}

// 分からないものは、足りているとも足りないとも言わず、未検証として出す。
func TestCheckRunbooks_Unverified(t *testing.T) {
	t.Parallel()

	const describe = "aws cloudformation describe-stacks --stack-name app"
	tests := map[string]struct{ guide, want string }{
		"対応表に無いコマンド":         {block("role=deploy", "aws s3 sync a b"), "aws s3 sync a b"},
		"調べていないオプション":        {block("role=deploy", describe+" --role-arn x"), "--role-arn"},
		"必要なオプションが無い":        {block("role=deploy", "aws cloudformation describe-stacks"), "--stack-name"},
		"値の決まらない変数":          {block("role=deploy", "aws sns get-topic-attributes --topic-arn \"$TOPIC\""), "$TOPIC"},
		"2 回代入した変数":          {block("role=deploy", "S=app\nS=other\naws cloudformation describe-stacks --stack-name \"$S\""), "$S"},
		"read で読む変数":         {block("role=deploy", "S=app\nread -r S\naws cloudformation describe-stacks --stack-name \"$S\""), "$S"},
		"コンソール操作の対象が決まらない":   {"<!-- permcheck: role=deploy actions=sns:Publish resources={TOPIC} -->\n", "TOPIC"},
		"読み手が置き換える値":         {block("role=deploy", "aws cloudformation describe-stacks --stack-name \"<STACK>\""), "<STACK>"},
		"加工した変数":             {block("role=deploy", "S=app\naws cloudformation describe-stacks --stack-name \"${S%x}\""), "${S%x}"},
		"対応表に無いコマンドを包む":      {block("role=deploy", "xargs aws sts get-caller-identity"), "xargs aws"},
		"引用符の無い変数":           {block("role=deploy", describe+" $ARGS"), "$ARGS"},
		"配列":                 {block("role=deploy", describe+" \"${ARGS[@]}\""), "ARGS"},
		"変数のコマンド":            {block("role=deploy", "$CMD x"), "$CMD"},
		"中身の分からないコマンド":       {"```bash\n./deploy.sh\n```\n", "./deploy.sh"},
		"AWS を使うかもしれない make": {"```bash\nmake audit\n```\n", "make audit"},
		"目印が無い":              {"```bash\n" + describe + "\n```\n", "目印"},
		"中身を読めないロール":         {block("role=viewer", describe), "AWS 管理ポリシー"},
		"条件付きの許可":            {block("role=deploy", "aws iam pass-role --name app-WakeRole-x"), "条件"},
		"別のプロファイル":           {block("role=deploy", describe+" --profile other"), "other"},
		"別の認証情報":             {block("role=deploy", "AWS_ACCESS_KEY_ID=x "+describe), "AWS_ACCESS_KEY_ID"},
		"別のプロファイルを export":   {block("role=deploy", "export AWS_PROFILE=other\n"+describe), "AWS_PROFILE"},
		"シェルとして読めない":         {block("role=deploy", "aws 'x"), "読めません"},
		"言語の無いコードブロック":       {"```\n$ " + describe + "\n```\n", "bash"},
		"checks に無いテンプレート":   {block("role=deploy", "aws cloudformation deploy --stack-name app --template-file x.yaml"), "x.yaml"},
		"サービス名の前の知らないオプション":  {block("role=deploy", "aws --debug sts get-caller-identity"), "--debug"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			res := checkGuide(t, tt.guide)
			wantFindings(t, res.Findings, "[未検証] docs/guide.md:")
			if got := joinFindings(res.Findings); !strings.Contains(got, tt.want) {
				t.Errorf("指摘 = %s\nwant %q を含む", got, tt.want)
			}
		})
	}
}

// 条件のない Deny は、対象の決まらない操作にも当たるかもしれない。
func TestCheckRunbooks_DenyWithUnknownTarget(t *testing.T) {
	t.Parallel()
	f := runbookFixture(block("role=deploy", "aws sns get-topic-attributes --topic-arn \"arn:aws:sns:ap-northeast-1:123456789012:$T\""))
	f = edit(t, f, rolePath, "              - Sid: PassRole\n", `              - Sid: All
                Effect: Allow
                Action: sns:GetTopicAttributes
                Resource: "*"
              - Sid: DenySecret
                Effect: Deny
                Action: sns:GetTopicAttributes
                Resource: arn:aws:sns:ap-northeast-1:123456789012:secret
              - Sid: PassRole
`)

	res, err := CheckRunbooks(f, f)

	if err != nil {
		t.Fatal(err)
	}
	wantFindings(t, res.Findings, "DenySecret")
}

// 未検証は、手順書に見える形で理由を書けば通る。不足は、書いても通らない。
func TestCheckRunbooks_AcknowledgedUnverified(t *testing.T) {
	t.Parallel()
	const topic = "arn:aws:sns:ap-northeast-1:123456789012:alerts"
	both := "```bash\naws s3 sync a b\naws sns publish --topic-arn " + topic + "\n```\n"

	res := checkGuide(t, "【権限は未検証】s3 sync の対応は調べていない。\n\n<!-- permcheck: role=deploy -->\n"+both)
	wantFindings(t, res.Findings, "[不足]")
	wantFindings(t, res.Notes, "[未検証]")

	for name, before := range map[string]string{
		"理由が無い":    "【権限は未検証】\n\n",
		"別の段落をはさむ": "【権限は未検証】理由。\n\n別の話。\n\n",
	} {
		res := checkGuide(t, before+"<!-- permcheck: role=deploy -->\n```bash\naws s3 sync a b\n```\n")
		if len(res.Findings) != 1 || len(res.Notes) != 0 {
			t.Errorf("%s: 指摘 = %v, 注記 = %v", name, res.Findings, res.Notes)
		}
	}
}

// デプロイには、テンプレートのリソースに要る権限も要る。
func TestCheckRunbooks_DeployNeedsTemplatePermissions(t *testing.T) {
	t.Parallel()
	f := runbookFixture(block("role=deploy", "aws cloudformation deploy --stack-name app --template-file app.yaml"))
	short := edit(t, f, rolePath, "                  - sns:DeleteTopic\n", "")

	for name, tt := range map[string]struct {
		files Files
		want  []string
	}{
		"足りている": {f, []string{"iam:PassRole"}}, // 条件付きの許可なので未検証
		"足りない":  {short, []string{"[不足] docs/guide.md:5 aws cloudformation deploy: sns:DeleteTopic", "iam:PassRole"}},
	} {
		res, err := CheckRunbooks(tt.files, tt.files)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		wantFindings(t, res.Findings, tt.want...)
	}
}

func TestCheckRunbooks_OptionGrants(t *testing.T) {
	t.Parallel()
	guide := block("role=deploy", "aws cloudformation deploy --stack-name app --template-file app.yaml --tags a=b")
	if got := joinFindings(checkGuide(t, guide).Findings); !strings.Contains(got, "[不足] docs/guide.md:5 aws cloudformation deploy: cloudformation:TagResource") {
		t.Errorf("--tags の権限の不足が出ていない:\n%s", got)
	}
}

// ロールの変更が master に無ければ、先に反映する前提として出す。
func TestCheckRunbooks_PrerequisiteWhenRoleChanged(t *testing.T) {
	t.Parallel()
	base := runbookFixture(block("role=deploy", "aws sns publish --topic-arn arn:aws:sns:ap-northeast-1:123456789012:alerts"))
	cur := edit(t, base, rolePath, "                  - sns:DeleteTopic\n", "                  - sns:DeleteTopic\n                  - sns:Publish\n")

	res, err := CheckRunbooks(cur, base)
	if err != nil {
		t.Fatal(err)
	}
	wantFindings(t, res.Findings)
	wantFindings(t, res.Notes, "[前提] docs/guide.md:5 aws sns publish: sns:Publish")

	noRole := maps.Clone(base)
	delete(noRole, rolePath)
	res, err = CheckRunbooks(cur, noRole)
	if err != nil {
		t.Fatal(err)
	}
	wantFindings(t, res.Notes, "[前提]")
}

func TestCheckRunbooks_MarkerMistakes(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ guide, want string }{
		"知らないロール":     {block("role=nobody", "aws sts get-caller-identity"), "nobody"},
		"知らない項目":      {block("role=deploy rloe=x", "echo x"), "rloe"},
		"ロールが無い":      {block("TOPIC=x", "echo x"), "role"},
		"ブロックが続かない":   {"<!-- permcheck: role=deploy -->\n本文\n", "コードブロック"},
		"文書の終わりの目印":   {"<!-- permcheck: role=deploy -->\n", "コードブロック"},
		"書き方が違う":      {"<!-- permcheck role=deploy -->\n", "書き方"},
		"対象の無い操作":     {"<!-- permcheck: role=deploy actions=sns:Publish -->\n", "resources"},
		"ブロックの外のコマンド": {"手順:\n\n    $ aws sts get-caller-identity\n", "コードブロックの外"},
		"閉じていないブロック":  {"```bash\necho x\n", "閉じ"},
		"目印の値が空の変数":   {block("role=deploy X=", "echo x"), "X="},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			res := checkGuide(t, tt.guide)
			wantFindings(t, res.Findings, "[設定] docs/guide.md:")
			if got := joinFindings(res.Findings); !strings.Contains(got, tt.want) {
				t.Errorf("指摘 = %s\nwant %q を含む", got, tt.want)
			}
		})
	}
}

// 手順書の一覧に無い文書に aws コマンドがあれば、検証から漏れるので指摘する。
func TestCheckRunbooks_UnlistedDocument(t *testing.T) {
	t.Parallel()
	f := runbookFixture("本文\n")
	f["docs/other.md"] = []byte("```bash\naws sts get-caller-identity\n```\n")
	f["docs/plain.md"] = []byte("```bash\nmake audit\n```\n")

	res, err := CheckRunbooks(f, f)

	if err != nil {
		t.Fatal(err)
	}
	wantFindings(t, res.Findings, "[設定] docs/other.md")
}

func TestCheckRunbooks_Counts(t *testing.T) {
	t.Parallel()
	res := checkGuide(t, block("role=deploy", "aws sts get-caller-identity\naws s3 ls")+block("role=root", "aws s3 ls"))
	if res.Commands != 2 || res.Skipped != 1 {
		t.Errorf("Commands = %d, Skipped = %d, want 2, 1", res.Commands, res.Skipped)
	}
}

func TestCheckDraft(t *testing.T) {
	t.Parallel()
	f := runbookFixture(block("role=deploy", "aws s3 ls")) // 手順書の指摘は、下書きの結果に混ざらない
	draft := []byte(block("role=deploy", "aws cloudformation describe-stacks --stack-name other"))

	res, err := CheckDraft(f, f, "draft.md", draft)

	if err != nil {
		t.Fatal(err)
	}
	wantFindings(t, res.Findings, "[不足] draft.md:5")
}

func TestCheckRunbooks_ConfigErrors(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ old, replacement, want string }{
		"根拠が無い":            {"source: CLI のソース", "source: \"\"", "source"},
		"権限の書き忘れ":          {"    no_permission: 権限が要らない\n", "", "grants"},
		"同じコマンドが 2 つある":    {"command: sns publish", "command: sns get-topic-attributes", "2 つ"},
		"知らない項目":           {"runbooks:", "runbook: x\nrunbooks:", "runbook"},
		"ロールの書き方が違う":       {"{unverified: AWS 管理ポリシーの中身を読まない}", "{profile: x}", "viewer"},
		"手順書が無い":           {"[docs/guide.md]", "[docs/none.md]", "docs/none.md"},
		"知らない置き換え":         {"role/{--name}", "role/{name}", "{name}"},
		"調べていないオプションの置き換え": {"role/{--name}", "role/{--other}", "--other"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := edit(t, runbookFixture("本文\n"), CommandsPath, tt.old, tt.replacement)
			_, err := CheckRunbooks(f, f)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q を含む", err, tt.want)
			}
		})
	}
	f := runbookFixture("本文\n")
	delete(f, CommandsPath)
	if _, err := CheckRunbooks(f, f); err == nil {
		t.Error("対応表が無いのにエラーにならない")
	}
}

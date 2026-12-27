package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	appYAML  = "Resources:\n  Topic:\n    Type: AWS::SNS::Topic\n    Properties:\n      TopicName: alerts\n"
	roleYAML = `Resources:
  DeployRole:
    Type: AWS::IAM::Role
    Properties:
      Policies:
        - PolicyName: deploy
          PolicyDocument:
            Statement:
              - Sid: Topic
                Effect: Allow
                Action:
                  - sns:CreateTopic
                Resource: arn:aws:sns:ap-northeast-1:123456789012:alerts
`
	configYAML = `region: ap-northeast-1
checks:
  - {name: 自動デプロイ, template: template.yaml, stack: app, role: {template: infra/role.yaml, resource: DeployRole, stack: role}}
unchecked_templates:
  - {template: infra/role.yaml, reason: ルートがデプロイする}
types:
  AWS::SNS::Topic:
    service: sns
    ref: "{TopicName}"
    arns: ["arn:{partition}:sns:{region}:{account}:{TopicName}"]
`
	commandsYAML = `runbooks: [docs/guide.md]
roles:
  deploy: {template: infra/role.yaml, resource: DeployRole, stack: role}
commands:
  - command: sns create-topic
    source: テスト用
    options: [--name]
    grants:
      - {actions: [sns:CreateTopic], resources: ["arn:{partition}:sns:{region}:{account}:{--name}"]}
`
	guideMD   = "<!-- permcheck: role=deploy -->\n```bash\naws sns create-topic --name alerts\n```\n"
	topicJSON = `{"typeName":"AWS::SNS::Topic","handlers":{"create":["sns:CreateTopic"]}}`
)

// repo は、テスト用の小さなリポジトリを一時ディレクトリに作る。overrides で中身を差し替える。
func repo(t *testing.T, overrides map[string]string) string {
	t.Helper()
	files := map[string]string{
		"template.yaml": appYAML, "infra/role.yaml": roleYAML, "README.md": "x",
		"docs/guide.md": guideMD, "tools/permcheck/commands.yaml": commandsYAML,
		"tools/permcheck/config.yaml": configYAML, "tools/permcheck/schemas/aws-sns-topic.json": topicJSON,
	}
	for k, v := range overrides {
		files[k] = v
	}
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func tarOf(t *testing.T, files map[string]string) io.Reader {
	t.Helper()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for name, body := range files {
		if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf
}

func baseTar(t *testing.T) io.Reader {
	return tarOf(t, map[string]string{"template.yaml": appYAML, "infra/role.yaml": roleYAML})
}

func TestCheck(t *testing.T) {
	t.Parallel()

	surplus := strings.Replace(roleYAML, "sns:CreateTopic\n", "sns:CreateTopic\n                  - sns:Publish\n", 1)
	outdated := strings.Replace(roleYAML, ":alerts", ":old", 1)
	tests := map[string]struct {
		role     string
		wantCode int
		wantOut  string
		wantRole string
	}{
		"過不足なし":     {roleYAML, exitOK, "過不足はありません", roleYAML},
		"自動で直す":     {surplus, exitOK, "直しました", roleYAML},
		"人が直すものがある": {outdated, exitFindings, "手で直す", outdated},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := repo(t, map[string]string{"infra/role.yaml": tt.role})
			var out bytes.Buffer

			code, err := check(dir, baseTar(t), &out)

			if err != nil {
				t.Fatal(err)
			}
			if code != tt.wantCode || !strings.Contains(out.String(), tt.wantOut) {
				t.Errorf("code = %d, 出力 = %s", code, out.String())
			}
			got, err := os.ReadFile(filepath.Join(dir, "infra/role.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.wantRole {
				t.Errorf("ロール:\n%s\nwant:\n%s", got, tt.wantRole)
			}
		})
	}
}

// 使わなくなった種類のスキーマは、ファイルごと消える。
func TestCheck_RemovesUnusedSchema(t *testing.T) {
	t.Parallel()
	config := configYAML + "  AWS::SQS::Queue:\n    service: sqs\n    ref: x\n    arns: [x]\n"
	dir := repo(t, map[string]string{"tools/permcheck/config.yaml": config, "tools/permcheck/schemas/aws-sqs-queue.json": "{}"})

	code, err := check(dir, baseTar(t), io.Discard)

	if err != nil || code != exitOK {
		t.Fatalf("code = %d, err = %v", code, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "tools/permcheck/schemas/aws-sqs-queue.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("スキーマが残っている: %v", err)
	}
}

func TestCheck_Errors(t *testing.T) {
	t.Parallel()
	dir := repo(t, nil)

	// master 側が空なら、消したリソースを見落とすので止める。
	if _, err := check(dir, tarOf(t, nil), io.Discard); err == nil || !strings.Contains(err.Error(), "master") {
		t.Errorf("master 側が空のとき err = %v", err)
	}
	if _, err := check(dir, strings.NewReader("tar ではない文字列"), io.Discard); err == nil {
		t.Error("tar でないのにエラーにならない")
	}
	if _, err := check(filepath.Join(dir, "none"), baseTar(t), io.Discard); err == nil {
		t.Error("ディレクトリがないのにエラーにならない")
	}
	broken := repo(t, map[string]string{"tools/permcheck/config.yaml": "x: 1\n"})
	if _, err := check(broken, baseTar(t), io.Discard); err == nil {
		t.Error("設定が壊れているのにエラーにならない")
	}
}

// 手順書の不足は、ロールの過不足が無くても失敗にする。
func TestCheck_Runbooks(t *testing.T) {
	t.Parallel()
	bad := strings.Replace(guideMD, "--name alerts", "--name other", 1)
	acknowledged := "【権限は未検証】対応を調べていない。\n\n" + strings.Replace(guideMD, "create-topic", "tag-resource", 1)
	tests := map[string]struct {
		guide    string
		wantCode int
		wantOut  string
	}{
		"足りている":    {guideMD, exitOK, "手順書の aws コマンド 1 個"},
		"足りない":     {bad, exitFindings, "[不足] docs/guide.md:3"},
		"書いてある未検証": {acknowledged, exitOK, "[未検証] docs/guide.md:5"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := repo(t, map[string]string{"docs/guide.md": tt.guide})
			for mode, run := range map[string]func(string, io.Reader, io.Writer) (int, error){"check": check, "checkRunbooks": checkRunbooks} {
				var out bytes.Buffer
				code, err := run(dir, baseTar(t), &out)
				if err != nil {
					t.Fatalf("%s: %v", mode, err)
				}
				if code != tt.wantCode || !strings.Contains(out.String(), tt.wantOut) {
					t.Errorf("%s: code = %d, 出力 = %s", mode, code, out.String())
				}
			}
		})
	}
}

// 手順書だけの検証は、ロールの過剰を直しも指摘もしない。
func TestCheckRunbooks_LeavesRoleAlone(t *testing.T) {
	t.Parallel()
	surplus := strings.Replace(roleYAML, "sns:CreateTopic\n", "sns:CreateTopic\n                  - sns:Publish\n", 1)
	dir := repo(t, map[string]string{"infra/role.yaml": surplus})

	code, err := checkRunbooks(dir, baseTar(t), io.Discard)

	if err != nil || code != exitOK {
		t.Fatalf("code = %d, err = %v", code, err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "infra/role.yaml"))
	if err != nil || string(got) != surplus {
		t.Errorf("ロールが変わった: %v\n%s", err, got)
	}
}

func TestCheckDraft(t *testing.T) {
	t.Parallel()
	dir := repo(t, nil)
	withDraft := func(files map[string]string) io.Reader {
		all := map[string]string{"template.yaml": appYAML, "infra/role.yaml": roleYAML}
		for k, v := range files {
			all[k] = v
		}
		return tarOf(t, all)
	}
	tests := map[string]struct {
		draft    string
		wantCode int
		wantOut  string
	}{
		"足りている":   {guideMD, exitOK, "aws コマンド 1 個"},
		"足りない":    {strings.Replace(guideMD, "--name alerts", "--name other", 1), exitFindings, "[不足] draft/a.md:3"},
		"コマンドが無い": {"文章だけ\n", exitOK, "見つかりません"},
	}
	for name, tt := range tests {
		var out bytes.Buffer
		code, err := checkDraft(dir, withDraft(map[string]string{"draft/a.md": tt.draft}), &out)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if code != tt.wantCode || !strings.Contains(out.String(), tt.wantOut) {
			t.Errorf("%s: code = %d, 出力 = %s", name, code, out.String())
		}
	}
	if _, err := checkDraft(dir, withDraft(nil), io.Discard); err == nil {
		t.Error("下書きが無いのにエラーにならない")
	}
}

func TestRun_RejectsUnknownArguments(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"unknown"}, {"draft", "extra"}} {
		if code := run(args); code != exitError {
			t.Errorf("run(%v) = %d, want %d", args, code, exitError)
		}
	}
}

// 対応表が壊れているときは、手順書を見ずに成功させない。
func TestCheck_BrokenCommandTable(t *testing.T) {
	t.Parallel()
	dir := repo(t, map[string]string{"tools/permcheck/commands.yaml": "x: 1\n"})
	draft := tarOf(t, map[string]string{"template.yaml": appYAML, "draft/a.md": guideMD})
	for name, run := range map[string]func() (int, error){
		"check":         func() (int, error) { return check(dir, baseTar(t), io.Discard) },
		"checkRunbooks": func() (int, error) { return checkRunbooks(dir, baseTar(t), io.Discard) },
		"checkDraft":    func() (int, error) { return checkDraft(dir, draft, io.Discard) },
	} {
		if code, err := run(); err == nil || code != exitError {
			t.Errorf("%s: code = %d, err = %v", name, code, err)
		}
	}
}

func TestUpdateSchemas(t *testing.T) {
	t.Parallel()
	var body bytes.Buffer
	w := zip.NewWriter(&body)
	f, err := w.Create("aws-sns-topic.json")
	if err != nil {
		t.Fatal(err)
	}
	raw := `{"typeName":"AWS::SNS::Topic","properties":{"TopicName":{}},"handlers":{"read":{"permissions":["sns:GetTopicAttributes"]}}}`
	if _, err := io.WriteString(f, raw); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body.Bytes()) }))
	t.Cleanup(srv.Close)
	dir := repo(t, nil)
	var out bytes.Buffer

	if err := updateSchemas(context.Background(), dir, srv.URL, &out); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(filepath.Join(dir, "tools/permcheck/schemas/aws-sns-topic.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "sns:GetTopicAttributes") || !strings.Contains(out.String(), "1 種類") {
		t.Fatalf("スキーマ = %s, 出力 = %s", got, out.String())
	}
	if err := updateSchemas(context.Background(), filepath.Join(dir, "none"), srv.URL, &out); err == nil {
		t.Error("ディレクトリがないのにエラーにならない")
	}
}

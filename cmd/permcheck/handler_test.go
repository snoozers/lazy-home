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
	topicJSON = `{"typeName":"AWS::SNS::Topic","handlers":{"create":["sns:CreateTopic"]}}`
)

// repo は、テスト用の小さなリポジトリを一時ディレクトリに作る。overrides で中身を差し替える。
func repo(t *testing.T, overrides map[string]string) string {
	t.Helper()
	files := map[string]string{
		"template.yaml": appYAML, "infra/role.yaml": roleYAML, "README.md": "x",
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

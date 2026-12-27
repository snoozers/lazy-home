package permcheck

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func schemaZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, body := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func serve(t *testing.T, status int, body []byte) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

const (
	rawTopic = `{"typeName":"AWS::SNS::Topic","properties":{"TopicName":{},"DisplayName":{}},"handlers":{"create":{"permissions":["sns:TagResource","sns:CreateTopic","sns:CreateTopic"],"timeoutInMinutes":5},"list":{"permissions":["sns:ListTopics"]}}}`
	rawFn    = `{"typeName":"AWS::Lambda::Function","handlers":{"create":{"permissions":["lambda:CreateFunction"]}}}`
	rawRole  = `{"typeName":"AWS::IAM::Role","handlers":{"read":{"permissions":["iam:GetRole"]}}}`
)

// 使う種類だけを、handlers の権限だけに絞って返す。
func TestFetchSchemas(t *testing.T) {
	t.Parallel()
	url := serve(t, http.StatusOK, schemaZip(t, map[string]string{
		"aws-sns-topic.json": rawTopic, "aws-lambda-function.json": rawFn, "aws-iam-role.json": rawRole, "aws-sqs-queue.json": "{}",
	}))

	got, err := FetchSchemas(context.Background(), http.DefaultClient, url, fixture())

	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("%d 件, want 3 件", len(got))
	}
	want := "{\n  \"typeName\": \"AWS::SNS::Topic\",\n  \"properties\": [\n    \"DisplayName\",\n    \"TopicName\"\n  ],\n  \"handlers\": {\n    \"create\": [\n      \"sns:CreateTopic\",\n      \"sns:TagResource\"\n    ]\n  }\n}\n"
	if string(got[topicSch]) != want {
		t.Fatalf("%s\nwant\n%s", got[topicSch], want)
	}
}

func TestFetchSchemas_Errors(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		status int
		body   []byte
		want   string
	}{
		"HTTP エラー":     {http.StatusForbidden, nil, "403"},
		"zip でない":      {http.StatusOK, []byte("<html>"), "zip"},
		"使う種類がない":      {http.StatusOK, schemaZip(t, map[string]string{"aws-sns-topic.json": rawTopic}), "AWS::"},
		"中身が別の種類":      {http.StatusOK, schemaZip(t, map[string]string{"aws-sns-topic.json": rawFn, "aws-lambda-function.json": rawFn, "aws-iam-role.json": rawRole}), "AWS::SNS::Topic"},
		"handlers がない": {http.StatusOK, schemaZip(t, map[string]string{"aws-sns-topic.json": `{"typeName":"AWS::SNS::Topic"}`, "aws-lambda-function.json": rawFn, "aws-iam-role.json": rawRole}), "handlers"},
		"JSON として読めない": {http.StatusOK, schemaZip(t, map[string]string{"aws-sns-topic.json": `{`, "aws-lambda-function.json": rawFn, "aws-iam-role.json": rawRole}), "aws-sns-topic.json"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			_, err := FetchSchemas(context.Background(), http.DefaultClient, serve(t, tt.status, tt.body), fixture())

			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q を含む", err, tt.want)
			}
		})
	}
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	"github.com/aws/aws-sdk-go-v2/service/lambda"

	"github.com/snoozers/lazy-home/internal/config"
)

const (
	testStopAlarm    = "lazy-home-api-requests-stop"
	testWarnAlarm    = "lazy-home-api-requests-warning"
	testFunctionName = "lazy-home-wake"
	testAPIID        = "abc123"
	testLineToken    = "dummy-line-token"
	testLineUserID   = "dummy-line-user-id"
)

type fakeConcurrencyAPI struct {
	err   error
	input *lambda.PutFunctionConcurrencyInput
}

func (f *fakeConcurrencyAPI) PutFunctionConcurrency(_ context.Context, in *lambda.PutFunctionConcurrencyInput, _ ...func(*lambda.Options)) (*lambda.PutFunctionConcurrencyOutput, error) {
	f.input = in
	return &lambda.PutFunctionConcurrencyOutput{}, f.err
}

type fakeAPIUpdater struct {
	err   error
	input *apigatewayv2.UpdateApiInput
}

func (f *fakeAPIUpdater) UpdateApi(_ context.Context, in *apigatewayv2.UpdateApiInput, _ ...func(*apigatewayv2.Options)) (*apigatewayv2.UpdateApiOutput, error) {
	f.input = in
	return &apigatewayv2.UpdateApiOutput{}, f.err
}

type fakeLineLoader struct {
	cfg config.Config
	err error
}

func (f *fakeLineLoader) LoadLine(_ context.Context) (config.Config, error) {
	return f.cfg, f.err
}

type sentMessage struct {
	to   string
	text string
}

type fakeNotifier struct {
	err  error
	sent []sentMessage
}

func (f *fakeNotifier) PushText(_ context.Context, to, text string) error {
	f.sent = append(f.sent, sentMessage{to: to, text: text})
	return f.err
}

type fixture struct {
	concurrency *fakeConcurrencyAPI
	api         *fakeAPIUpdater
	loader      *fakeLineLoader
	notifier    *fakeNotifier
	handler     *Handler
}

func newFixture() *fixture {
	f := &fixture{
		concurrency: &fakeConcurrencyAPI{},
		api:         &fakeAPIUpdater{},
		loader: &fakeLineLoader{cfg: config.Config{
			LineChannelAccessToken: testLineToken,
			LineUserID:             testLineUserID,
		}},
		notifier: &fakeNotifier{},
	}
	f.handler = NewHandler(
		Settings{WakeFunctionName: testFunctionName, WakeAPIID: testAPIID, StopAlarmName: testStopAlarm},
		f.concurrency,
		f.api,
		f.loader,
		func(config.Config) Notifier { return f.notifier },
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)
	return f
}

func alarmEvent(t *testing.T, name, state string) events.SNSEvent {
	t.Helper()
	msg, err := json.Marshal(map[string]string{
		"AlarmName":      name,
		"NewStateValue":  state,
		"NewStateReason": "Threshold Crossed: 1 datapoint [200.0] was greater than or equal to the threshold (150.0).",
	})
	if err != nil {
		t.Fatal(err)
	}
	return snsEvent("ALARM: \""+name+"\"", string(msg))
}

func snsEvent(subject, message string) events.SNSEvent {
	return events.SNSEvent{Records: []events.SNSEventRecord{
		{SNS: events.SNSEntity{Subject: subject, Message: message}},
	}}
}

func TestHandle_StopAlarm_StopsFunctionAndEndpointThenNotifies(t *testing.T) {
	t.Parallel()

	// Arrange
	f := newFixture()

	// Act
	err := f.handler.Handle(context.Background(), alarmEvent(t, testStopAlarm, "ALARM"))

	// Assert
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if f.concurrency.input == nil {
		t.Fatal("PutFunctionConcurrency が呼ばれていません")
	}
	if got := *f.concurrency.input.FunctionName; got != testFunctionName {
		t.Errorf("FunctionName = %q", got)
	}
	if got := *f.concurrency.input.ReservedConcurrentExecutions; got != 0 {
		t.Errorf("ReservedConcurrentExecutions = %d, want 0", got)
	}
	if f.api.input == nil {
		t.Fatal("UpdateApi が呼ばれていません")
	}
	if got := *f.api.input.ApiId; got != testAPIID {
		t.Errorf("ApiId = %q", got)
	}
	if f.api.input.DisableExecuteApiEndpoint == nil || !*f.api.input.DisableExecuteApiEndpoint {
		t.Error("DisableExecuteApiEndpoint が true ではありません")
	}
	if len(f.notifier.sent) != 1 {
		t.Fatalf("送信数 = %d, want 1", len(f.notifier.sent))
	}
	msg := f.notifier.sent[0]
	if msg.to != testLineUserID {
		t.Errorf("to = %q", msg.to)
	}
	for _, want := range []string{"止めました", testStopAlarm, "成功"} {
		if !strings.Contains(msg.text, want) {
			t.Errorf("本文に %q がありません: %s", want, msg.text)
		}
	}
}

func TestHandle_StopAlarm_PartialFailure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		concurrencyErr error
		apiErr         error
	}{
		{name: "同時実行数の変更に失敗", concurrencyErr: errors.New("lambda boom")},
		{name: "エンドポイントの無効化に失敗", apiErr: errors.New("api boom")},
		{name: "両方失敗", concurrencyErr: errors.New("lambda boom"), apiErr: errors.New("api boom")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// Arrange
			f := newFixture()
			f.concurrency.err = tt.concurrencyErr
			f.api.err = tt.apiErr

			// Act
			err := f.handler.Handle(context.Background(), alarmEvent(t, testStopAlarm, "ALARM"))

			// Assert
			if err == nil {
				t.Fatal("エラーが返りません")
			}
			if f.concurrency.input == nil || f.api.input == nil {
				t.Error("片方の失敗で、もう片方が試されていません")
			}
			if len(f.notifier.sent) != 1 {
				t.Fatalf("送信数 = %d, want 1", len(f.notifier.sent))
			}
			if !strings.Contains(f.notifier.sent[0].text, "失敗") {
				t.Errorf("本文に失敗が書かれていません: %s", f.notifier.sent[0].text)
			}
		})
	}
}

func TestHandle_StopAlarm_StopsEvenWhenLineConfigUnavailable(t *testing.T) {
	t.Parallel()

	// Arrange
	f := newFixture()
	f.loader.cfg = config.Config{}
	f.loader.err = errors.New("ssm boom")

	// Act
	err := f.handler.Handle(context.Background(), alarmEvent(t, testStopAlarm, "ALARM"))

	// Assert
	if err != nil {
		t.Fatalf("停止は成功しているのにエラーが返りました: %v", err)
	}
	if f.concurrency.input == nil || f.api.input == nil {
		t.Error("LINE の設定が読めないと止める操作が行われていません")
	}
	if len(f.notifier.sent) != 0 {
		t.Errorf("認証情報がないのに送信しました: %d 件", len(f.notifier.sent))
	}
}

func TestHandle_StopAlarm_NotifyFailureDoesNotFail(t *testing.T) {
	t.Parallel()

	// Arrange
	f := newFixture()
	f.notifier.err = errors.New("line boom")

	// Act
	err := f.handler.Handle(context.Background(), alarmEvent(t, testStopAlarm, "ALARM"))

	// Assert
	if err != nil {
		t.Fatalf("通知の失敗でエラーになりました（SNS の再実行で通知が重複する）: %v", err)
	}
}

func TestHandle_WarningAlarm_NotifiesWithoutStopping(t *testing.T) {
	t.Parallel()

	// Arrange
	f := newFixture()

	// Act
	err := f.handler.Handle(context.Background(), alarmEvent(t, testWarnAlarm, "ALARM"))

	// Assert
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if f.concurrency.input != nil || f.api.input != nil {
		t.Error("注意のアラームで止める操作をしました")
	}
	if len(f.notifier.sent) != 1 {
		t.Fatalf("送信数 = %d, want 1", len(f.notifier.sent))
	}
	if !strings.Contains(f.notifier.sent[0].text, testWarnAlarm) {
		t.Errorf("本文にアラーム名がありません: %s", f.notifier.sent[0].text)
	}
}

func TestHandle_NonAlarmState_IsIgnored(t *testing.T) {
	t.Parallel()

	for _, state := range []string{"OK", "INSUFFICIENT_DATA"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()

			// Arrange
			f := newFixture()

			// Act
			err := f.handler.Handle(context.Background(), alarmEvent(t, testStopAlarm, state))

			// Assert
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if f.concurrency.input != nil || f.api.input != nil {
				t.Errorf("%s で止める操作をしました", state)
			}
			if len(f.notifier.sent) != 0 {
				t.Errorf("%s で通知しました", state)
			}
		})
	}
}

func TestHandle_NonAlarmMessage_IsForwarded(t *testing.T) {
	t.Parallel()

	// Arrange
	f := newFixture()
	longBody := strings.Repeat("あ", maxForwardRunes+100)

	// Act
	err := f.handler.Handle(context.Background(), snsEvent("AWS Budgets: lazy-home has exceeded your alert threshold", longBody))

	// Assert
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if f.concurrency.input != nil || f.api.input != nil {
		t.Error("アラーム以外の通知で止める操作をしました")
	}
	if len(f.notifier.sent) != 1 {
		t.Fatalf("送信数 = %d, want 1", len(f.notifier.sent))
	}
	text := f.notifier.sent[0].text
	if !strings.Contains(text, "AWS Budgets") {
		t.Errorf("件名がありません: %s", text)
	}
	if n := len([]rune(text)); n > maxForwardRunes+200 {
		t.Errorf("本文が切り詰められていません（%d 文字）", n)
	}
}

func TestHandle_MultipleRecords_ProcessesAll(t *testing.T) {
	t.Parallel()

	// Arrange
	f := newFixture()
	ev := alarmEvent(t, testWarnAlarm, "ALARM")
	ev.Records = append(ev.Records, alarmEvent(t, testStopAlarm, "ALARM").Records...)

	// Act
	err := f.handler.Handle(context.Background(), ev)

	// Assert
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if len(f.notifier.sent) != 2 {
		t.Errorf("送信数 = %d, want 2", len(f.notifier.sent))
	}
	if f.concurrency.input == nil {
		t.Error("2 件目の停止アラームが処理されていません")
	}
}

func TestSettingsFromEnv(t *testing.T) {
	t.Parallel()

	full := map[string]string{
		envWakeFunctionName: testFunctionName,
		envWakeAPIID:        testAPIID,
		envStopAlarmName:    testStopAlarm,
	}

	tests := []struct {
		name    string
		drop    string
		wantErr bool
	}{
		{name: "すべてある"},
		{name: "関数名がない", drop: envWakeFunctionName, wantErr: true},
		{name: "API ID がない", drop: envWakeAPIID, wantErr: true},
		{name: "停止アラーム名がない", drop: envStopAlarmName, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// Arrange
			getenv := func(k string) string {
				if k == tt.drop {
					return ""
				}
				return full[k]
			}

			// Act
			s, err := SettingsFromEnv(getenv)

			// Assert
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				if !strings.Contains(err.Error(), tt.drop) {
					t.Errorf("エラーに不足している変数名がありません: %v", err)
				}
				return
			}
			want := Settings{WakeFunctionName: testFunctionName, WakeAPIID: testAPIID, StopAlarmName: testStopAlarm}
			if s != want {
				t.Errorf("settings = %+v, want %+v", s, want)
			}
		})
	}
}

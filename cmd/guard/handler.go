package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	"github.com/aws/aws-sdk-go-v2/service/lambda"

	"github.com/snoozers/lazy-home/internal/config"
)

const (
	// alarmStateAlarm は CloudWatch アラームが「超えた」状態に変わったことを表す。
	alarmStateAlarm = "ALARM"
	// maxForwardRunes はアラーム以外の通知（手で送った確認用のメッセージなど）を LINE に転送するときの本文の上限。
	// LINE の上限（5000 文字）より十分短くし、件名などを足しても収まるようにする。
	maxForwardRunes = 1000
	// stoppedConcurrency は起床 Lambda に設定する予約同時実行数。0 にすると一切実行されない。
	stoppedConcurrency int32 = 0
)

// ConcurrencyAPI は *lambda.Client が満たす最小限のインターフェース。
type ConcurrencyAPI interface {
	PutFunctionConcurrency(ctx context.Context, params *lambda.PutFunctionConcurrencyInput, optFns ...func(*lambda.Options)) (*lambda.PutFunctionConcurrencyOutput, error)
}

// APIUpdater は *apigatewayv2.Client が満たす最小限のインターフェース。
type APIUpdater interface {
	UpdateApi(ctx context.Context, params *apigatewayv2.UpdateApiInput, optFns ...func(*apigatewayv2.Options)) (*apigatewayv2.UpdateApiOutput, error)
}

// LineConfigLoader は LINE 通知の設定だけを読み込む。
type LineConfigLoader interface {
	LoadLine(ctx context.Context) (config.Config, error)
}

// Notifier はテキストメッセージを送る（LINE への通知用）。
type Notifier interface {
	PushText(ctx context.Context, to, text string) error
}

// NotifierFactory は設定から Notifier を作る。
type NotifierFactory func(cfg config.Config) Notifier

// alarmMessage は SNS で届く CloudWatch アラームの通知の一部。
type alarmMessage struct {
	AlarmName      string `json:"AlarmName"`
	NewStateValue  string `json:"NewStateValue"`
	NewStateReason string `json:"NewStateReason"`
}

// Handler は SNS トピック lazy-home-alerts に届いた通知を処理する。
// 仕様は docs/requirements.md「8.3 通知と自動停止」。
type Handler struct {
	settings    Settings
	concurrency ConcurrencyAPI
	api         APIUpdater
	lineLoader  LineConfigLoader
	newNotifier NotifierFactory
	logger      *slog.Logger
}

// NewHandler は Handler を生成する。
func NewHandler(settings Settings, concurrency ConcurrencyAPI, api APIUpdater, lineLoader LineConfigLoader, newNotifier NotifierFactory, logger *slog.Logger) *Handler {
	return &Handler{
		settings:    settings,
		concurrency: concurrency,
		api:         api,
		lineLoader:  lineLoader,
		newNotifier: newNotifier,
		logger:      logger,
	}
}

// Handle は SNS のイベントを 1 件ずつ処理する。止める操作に失敗したときだけエラーを返し、
// SNS（Lambda の非同期呼び出し）の再実行に任せる。止める操作は何度行っても同じ結果になる。
func (h *Handler) Handle(ctx context.Context, ev events.SNSEvent) error {
	var errs []error
	for _, record := range ev.Records {
		if err := h.handleRecord(ctx, record.SNS); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (h *Handler) handleRecord(ctx context.Context, msg events.SNSEntity) error {
	alarm, ok := parseAlarm(msg.Message)
	if !ok {
		h.logger.InfoContext(ctx, "guard: アラーム以外の通知を転送します", "subject", msg.Subject)
		h.notifyBestEffort(ctx, forwardText(msg.Subject, msg.Message))
		return nil
	}

	if alarm.NewStateValue != alarmStateAlarm {
		h.logger.InfoContext(ctx, "guard: ALARM 以外への変化なので何もしません", "alarm", alarm.AlarmName, "state", alarm.NewStateValue)
		return nil
	}

	if alarm.AlarmName != h.settings.StopAlarmName {
		h.logger.WarnContext(ctx, "guard: 注意のアラームです", "alarm", alarm.AlarmName)
		h.notifyBestEffort(ctx, warningText(alarm))
		return nil
	}

	h.logger.WarnContext(ctx, "guard: 停止のアラームです。起床 API を止めます", "alarm", alarm.AlarmName)
	result := h.stop(ctx)
	h.notifyBestEffort(ctx, stopText(alarm, result))
	return result.err()
}

// stopResult は止める 2 つの操作の結果。
type stopResult struct {
	functionErr error
	endpointErr error
}

func (r stopResult) err() error {
	return errors.Join(r.functionErr, r.endpointErr)
}

// stop は起床 Lambda の予約同時実行数を 0 にし、HTTP API の既定のエンドポイントを無効にする。
// 片方に失敗しても、もう片方は試みる。
func (h *Handler) stop(ctx context.Context) stopResult {
	var r stopResult

	if _, err := h.concurrency.PutFunctionConcurrency(ctx, &lambda.PutFunctionConcurrencyInput{
		FunctionName:                 aws.String(h.settings.WakeFunctionName),
		ReservedConcurrentExecutions: aws.Int32(stoppedConcurrency),
	}); err != nil {
		r.functionErr = fmt.Errorf("guard: 起床 Lambda の同時実行数を 0 にできませんでした: %w", err)
		h.logger.ErrorContext(ctx, "guard: 起床 Lambda の同時実行数を 0 にできませんでした", "error", err.Error())
	}

	if _, err := h.api.UpdateApi(ctx, &apigatewayv2.UpdateApiInput{
		ApiId:                     aws.String(h.settings.WakeAPIID),
		DisableExecuteApiEndpoint: aws.Bool(true),
	}); err != nil {
		r.endpointErr = fmt.Errorf("guard: API のエンドポイントを無効にできませんでした: %w", err)
		h.logger.ErrorContext(ctx, "guard: API のエンドポイントを無効にできませんでした", "error", err.Error())
	}

	if r.err() == nil {
		h.logger.WarnContext(ctx, "guard: 起床 API を止めました")
	}
	return r
}

// notifyBestEffort は LINE に送る。設定が読めない・送れないときはログに残すだけにする
// （通知の失敗で Lambda をエラーにすると、再実行で止める操作と通知が重複するため）。
func (h *Handler) notifyBestEffort(ctx context.Context, text string) {
	cfg, err := h.lineLoader.LoadLine(ctx)
	if err != nil {
		h.logger.ErrorContext(ctx, "guard: LINE の設定を読み込めませんでした", "error", err.Error())
		return
	}

	if err := h.newNotifier(cfg).PushText(ctx, cfg.LineUserID, text); err != nil {
		h.logger.ErrorContext(ctx, "guard: LINE への通知に失敗しました", "error", err.Error())
	}
}

// parseAlarm は SNS の本文が CloudWatch アラームの通知なら取り出す。
func parseAlarm(message string) (alarmMessage, bool) {
	var a alarmMessage
	if err := json.Unmarshal([]byte(message), &a); err != nil {
		return alarmMessage{}, false
	}
	if a.AlarmName == "" || a.NewStateValue == "" {
		return alarmMessage{}, false
	}
	return a, true
}

func warningText(a alarmMessage) string {
	return fmt.Sprintf("lazy-home: 攻撃の疑いがあります（注意）\nアラーム: %s\n%s", a.AlarmName, a.NewStateReason)
}

func stopText(a alarmMessage, r stopResult) string {
	return fmt.Sprintf(
		"lazy-home: リクエストが急増したため起床 API を止めました\nアラーム: %s\n- 起床 Lambda の同時実行数を 0: %s\n- API のエンドポイントの無効化: %s\n戻し方は docs/deploy-setup.md を参照\n%s",
		a.AlarmName, outcome(r.functionErr), outcome(r.endpointErr), a.NewStateReason,
	)
}

func forwardText(subject, message string) string {
	return fmt.Sprintf("lazy-home: 通知\n件名: %s\n%s", truncateRunes(subject, maxForwardRunes), truncateRunes(message, maxForwardRunes))
}

func outcome(err error) string {
	if err != nil {
		return "失敗"
	}
	return "成功"
}

// truncateRunes は文字数（ルーン数）で切り詰める。
func truncateRunes(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return strings.TrimSpace(string(runes[:limit])) + "…"
}

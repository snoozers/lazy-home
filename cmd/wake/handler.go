package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/aws/aws-lambda-go/events"

	"github.com/snoozers/lazy-home/internal/config"
)

// wakeTokenHeader は合言葉を受け取るリクエストヘッダ名（仕様 7.1）。大文字小文字は区別しない。
const wakeTokenHeader = "x-lazy-home-token" //nolint:gosec // ヘッダ名であり秘密の値そのものではない

const (
	switchBotFailureMessage      = "起床 API: カーテンを開けられませんでした（SwitchBot API の失敗）"
	airConditionerFailureMessage = "起床 API: エアコンをつけられませんでした（室温の取得か SwitchBot API の失敗）"
	configFailureMessage         = "起床 API: 設定の読み込みに失敗しました"
)

// ConfigLoader は起床 API の設定を読み込む。
type ConfigLoader interface {
	Load(ctx context.Context) (config.Config, error)
}

// SceneExecutor は SwitchBot のシーンを実行する。
type SceneExecutor interface {
	ExecuteScene(ctx context.Context, sceneID string) error
}

// Notifier はテキストメッセージを送る（LINE への通知用）。
type Notifier interface {
	PushText(ctx context.Context, to, text string) error
}

// SwitchBot はカーテンのシーンとエアコンを操作する。
type SwitchBot interface {
	SceneExecutor
	AirConditioner
}

// SwitchBotFactory は設定から SwitchBot を作る。
type SwitchBotFactory func(cfg config.Config) SwitchBot

// NotifierFactory は設定から Notifier を作る。
type NotifierFactory func(cfg config.Config) Notifier

// Handler は起床 API（POST /wake）のロジック本体。
type Handler struct {
	loader       ConfigLoader
	newSwitchBot SwitchBotFactory
	newNotifier  NotifierFactory
	logger       *slog.Logger

	mu       sync.Mutex
	cached   config.Config
	cachedOK bool
}

// NewHandler は Handler を生成する。
func NewHandler(loader ConfigLoader, newSwitchBot SwitchBotFactory, newNotifier NotifierFactory, logger *slog.Logger) *Handler {
	return &Handler{
		loader:       loader,
		newSwitchBot: newSwitchBot,
		newNotifier:  newNotifier,
		logger:       logger,
	}
}

// Handle は POST /wake を処理する。仕様は docs/requirements.md「7.2 応答」。
func (h *Handler) Handle(ctx context.Context, req events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
	token := headerValue(req.Headers, wakeTokenHeader)
	if token == "" {
		h.logger.InfoContext(ctx, "wake: 合言葉ヘッダがありません", "status", http.StatusUnauthorized)
		return unauthorizedResponse(), nil
	}

	cfg, err := h.loadConfig(ctx)
	if err != nil {
		h.logger.ErrorContext(ctx, "wake: 設定の読み込みに失敗しました", "status", http.StatusInternalServerError, "error", err.Error())
		h.notifyBestEffort(ctx, cfg, configFailureMessage)
		return internalErrorResponse(), nil
	}

	if !secretsMatch(token, cfg.WakeToken) {
		h.logger.InfoContext(ctx, "wake: 合言葉が一致しません", "status", http.StatusUnauthorized)
		return unauthorizedResponse(), nil
	}

	sb := h.newSwitchBot(cfg)

	// エアコンを先につけ、そのあとでカーテンを開ける（仕様 7.1）。エアコンの失敗ではカーテンを止めない。
	aircon := h.startAirConditioner(ctx, sb, cfg)
	var failures []string
	if aircon == airConditionerFailed {
		failures = append(failures, airConditionerFailureMessage)
	}

	if err := sb.ExecuteScene(ctx, cfg.SwitchBotCurtainSceneID); err != nil {
		h.logger.ErrorContext(ctx, "wake: SwitchBot のシーン実行に失敗しました", "status", http.StatusBadGateway, "error", err.Error())
		h.notifyBestEffort(ctx, cfg, strings.Join(append([]string{switchBotFailureMessage}, failures...), "\n"))
		return switchBotFailedResponse(), nil
	}

	if len(failures) > 0 {
		h.notifyBestEffort(ctx, cfg, strings.Join(failures, "\n"))
	}

	h.logger.InfoContext(ctx, "wake: カーテンを開けました", "status", http.StatusOK, "result", "opened", "aircon", aircon)
	return openedResponse(aircon), nil
}

// startAirConditioner は室温に応じてエアコンをつけ、応答の aircon に入れる値を返す。
func (h *Handler) startAirConditioner(ctx context.Context, ac AirConditioner, cfg config.Config) string {
	result, room, err := runAirConditioner(ctx, ac, cfg)
	if err != nil {
		h.logger.ErrorContext(ctx, "wake: エアコンの操作に失敗しました", "aircon", result, "error", err.Error())
		return result
	}
	if result == airConditionerNotConfigured {
		h.logger.InfoContext(ctx, "wake: エアコンのデバイス ID が未登録のため操作しません", "aircon", result)
		return result
	}
	h.logger.InfoContext(ctx, "wake: 室温を確かめました", "aircon", result, "room_celsius", room)
	return result
}

// loadConfig は設定をキャッシュしつつ読み込む。成功した設定だけをキャッシュし、
// 失敗は次回呼び出しで再試行する。同時呼び出しでも安全なように mutex で保護する。
func (h *Handler) loadConfig(ctx context.Context) (config.Config, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.cachedOK {
		return h.cached, nil
	}

	cfg, err := h.loader.Load(ctx)
	if err != nil {
		return cfg, err
	}

	h.cached = cfg
	h.cachedOK = true
	return cfg, nil
}

// notifyBestEffort は LINE の認証情報が揃っている場合だけ通知を試みる。
// 通知自体の失敗は応答に影響させず、ログに残すだけにする。
func (h *Handler) notifyBestEffort(ctx context.Context, cfg config.Config, message string) {
	if !cfg.HasLineCredentials() {
		return
	}

	notifier := h.newNotifier(cfg)
	if err := notifier.PushText(ctx, cfg.LineUserID, message); err != nil {
		h.logger.ErrorContext(ctx, "wake: LINE への通知に失敗しました", "error", err.Error())
	}
}

// headerValue はヘッダ名の大文字小文字を区別せずに値を取り出す。
func headerValue(headers map[string]string, name string) string {
	for k, v := range headers {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

// secretsMatch は合言葉を定数時間で比較する。長さの違いも漏らさないよう、
// 比較前に固定長（SHA-256）へ変換する。
func secretsMatch(provided, expected string) bool {
	providedHash := sha256.Sum256([]byte(provided))
	expectedHash := sha256.Sum256([]byte(expected))
	return subtle.ConstantTimeCompare(providedHash[:], expectedHash[:]) == 1
}

func unauthorizedResponse() events.APIGatewayV2HTTPResponse {
	return jsonResponse(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
}

func internalErrorResponse() events.APIGatewayV2HTTPResponse {
	return jsonResponse(http.StatusInternalServerError, map[string]string{"error": "internal"})
}

func switchBotFailedResponse() events.APIGatewayV2HTTPResponse {
	return jsonResponse(http.StatusBadGateway, map[string]string{"error": "switchbot_failed"})
}

func openedResponse(aircon string) events.APIGatewayV2HTTPResponse {
	return jsonResponse(http.StatusOK, map[string]string{"result": "opened", "aircon": aircon})
}

// jsonResponse は本文を JSON にして応答を組み立てる。呼び出し元は文字列だけの
// map を渡すため実運用でマーシャルが失敗することはないが、万一失敗した
// 場合でも空の JSON オブジェクトを返す（panic させない）。
func jsonResponse(statusCode int, body map[string]string) events.APIGatewayV2HTTPResponse {
	encoded, err := json.Marshal(body)
	if err != nil {
		encoded = []byte("{}")
	}
	return events.APIGatewayV2HTTPResponse{
		StatusCode: statusCode,
		Headers:    map[string]string{"Content-Type": "application/json"},
		Body:       string(encoded),
	}
}

package main

import (
	"context"
	"log/slog"
	"net/http"
	"sync"

	"github.com/aws/aws-lambda-go/events"

	"github.com/snoozers/lazy-home/internal/config"
	"github.com/snoozers/lazy-home/internal/httpapi"
)

const (
	switchBotFailureMessage = "起床 API: カーテンを開けられませんでした（SwitchBot API の失敗）"
	configFailureMessage    = "起床 API: 設定の読み込みに失敗しました"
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

// SceneExecutorFactory は設定から SceneExecutor を作る。
type SceneExecutorFactory func(cfg config.Config) SceneExecutor

// NotifierFactory は設定から Notifier を作る。
type NotifierFactory func(cfg config.Config) Notifier

// Handler は起床 API（POST /wake）のロジック本体。
type Handler struct {
	loader           ConfigLoader
	newSceneExecutor SceneExecutorFactory
	newNotifier      NotifierFactory
	logger           *slog.Logger

	mu       sync.Mutex
	cached   config.Config
	cachedOK bool
}

// NewHandler は Handler を生成する。
func NewHandler(loader ConfigLoader, newSceneExecutor SceneExecutorFactory, newNotifier NotifierFactory, logger *slog.Logger) *Handler {
	return &Handler{
		loader:           loader,
		newSceneExecutor: newSceneExecutor,
		newNotifier:      newNotifier,
		logger:           logger,
	}
}

// Handle は POST /wake を処理する。仕様は docs/requirements.md「7.2 応答」。
func (h *Handler) Handle(ctx context.Context, req events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
	token := httpapi.HeaderValue(req.Headers, httpapi.TokenHeader)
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

	if !httpapi.SecretsMatch(token, cfg.WakeToken) {
		h.logger.InfoContext(ctx, "wake: 合言葉が一致しません", "status", http.StatusUnauthorized)
		return unauthorizedResponse(), nil
	}

	executor := h.newSceneExecutor(cfg)
	if err := executor.ExecuteScene(ctx, cfg.SwitchBotCurtainSceneID); err != nil {
		h.logger.ErrorContext(ctx, "wake: SwitchBot のシーン実行に失敗しました", "status", http.StatusBadGateway, "error", err.Error())
		h.notifyBestEffort(ctx, cfg, switchBotFailureMessage)
		return switchBotFailedResponse(), nil
	}

	h.logger.InfoContext(ctx, "wake: カーテンを開けました", "status", http.StatusOK, "result", "opened")
	return openedResponse(), nil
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

func unauthorizedResponse() events.APIGatewayV2HTTPResponse {
	return httpapi.JSONResponse(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
}

func internalErrorResponse() events.APIGatewayV2HTTPResponse {
	return httpapi.JSONResponse(http.StatusInternalServerError, map[string]string{"error": "internal"})
}

func switchBotFailedResponse() events.APIGatewayV2HTTPResponse {
	return httpapi.JSONResponse(http.StatusBadGateway, map[string]string{"error": "switchbot_failed"})
}

func openedResponse() events.APIGatewayV2HTTPResponse {
	return httpapi.JSONResponse(http.StatusOK, map[string]string{"result": "opened"})
}

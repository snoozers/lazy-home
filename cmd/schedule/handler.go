package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/aws/aws-lambda-go/events"

	"github.com/snoozers/lazy-home/internal/config"
	"github.com/snoozers/lazy-home/internal/httpapi"
	"github.com/snoozers/lazy-home/internal/jst"
	"github.com/snoozers/lazy-home/internal/reservation"
)

// minimumLead は、エアコンの時刻がもう過ぎていたときに、今から何分後に動かすか。
// Scheduler に過去の時刻を渡さないための余裕。
const minimumLead = time.Minute

const (
	schedulerFailureMessage = "起床時刻の受付: エアコンの予約を置けませんでした（EventBridge Scheduler の失敗）"
	configFailureMessage    = "起床時刻の受付: 設定の読み込みに失敗しました"
)

// 応答の result（仕様 7.5）。
const (
	resultScheduled  = "scheduled"
	resultCanceled   = "canceled"
	resultKeptManual = "kept_manual"
)

// ConfigLoader は合言葉と LINE の設定を読み込む。
type ConfigLoader interface {
	LoadSchedule(ctx context.Context) (config.Config, error)
}

// Store は予約を読み書きする。
type Store interface {
	Get(ctx context.Context) (reservation.Reservation, bool, error)
	Put(ctx context.Context, r reservation.Reservation) error
}

// Notifier はテキストメッセージを送る（LINE への通知用）。
type Notifier interface {
	PushText(ctx context.Context, to, text string) error
}

// NotifierFactory は設定から Notifier を作る。
type NotifierFactory func(cfg config.Config) Notifier

// Timing は、起床時刻からエアコンの時刻を決めるための値（仕様 7.5）。
type Timing struct {
	WakeWindow time.Duration // AwakeSync の起こす幅（アラームの時刻より前に起こされうる長さ）
	Lead       time.Duration // 起こされうる最初の時刻より、どれだけ前にエアコンを動かすか
}

// Handler は起床時刻の受付（POST /schedule）のロジック本体。
type Handler struct {
	loader      ConfigLoader
	store       Store
	newNotifier NotifierFactory
	timing      Timing
	now         func() time.Time
	logger      *slog.Logger

	mu       sync.Mutex
	cached   config.Config
	cachedOK bool
}

// NewHandler は Handler を生成する。
func NewHandler(loader ConfigLoader, store Store, newNotifier NotifierFactory, timing Timing, now func() time.Time, logger *slog.Logger) *Handler {
	return &Handler{loader: loader, store: store, newNotifier: newNotifier, timing: timing, now: now, logger: logger}
}

// request は POST /schedule の本文（仕様 7.5）。
type request struct {
	WakeTime string             `json:"wake_time"`
	Source   reservation.Source `json:"source"`
	Cancel   bool               `json:"cancel"`
}

// response は成功時の本文。予約が無い取り消しでは時刻を空にする。
type response struct {
	Result   string             `json:"result"`
	WakeAt   string             `json:"wake_at,omitempty"`
	AirconAt string             `json:"aircon_at,omitempty"`
	Source   reservation.Source `json:"source,omitempty"`
}

// Handle は POST /schedule を処理する。
func (h *Handler) Handle(ctx context.Context, req events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
	token := httpapi.HeaderValue(req.Headers, httpapi.TokenHeader)
	if token == "" {
		h.logger.InfoContext(ctx, "schedule: 合言葉ヘッダがありません", "status", http.StatusUnauthorized)
		return httpapi.ErrorResponse(http.StatusUnauthorized, "unauthorized"), nil
	}

	cfg, err := h.loadConfig(ctx)
	if err != nil {
		h.logger.ErrorContext(ctx, "schedule: 設定の読み込みに失敗しました", "status", http.StatusInternalServerError, "error", err.Error())
		h.notifyBestEffort(ctx, cfg, configFailureMessage)
		return httpapi.ErrorResponse(http.StatusInternalServerError, "internal"), nil
	}

	if !httpapi.SecretsMatch(token, cfg.ScheduleToken) {
		h.logger.InfoContext(ctx, "schedule: 合言葉が一致しません", "status", http.StatusUnauthorized)
		return httpapi.ErrorResponse(http.StatusUnauthorized, "unauthorized"), nil
	}

	body, err := parseRequest(req)
	if err != nil {
		h.logger.InfoContext(ctx, "schedule: 本文が不正です", "status", http.StatusBadRequest, "error", err.Error())
		return httpapi.ErrorResponse(http.StatusBadRequest, "bad_request"), nil
	}

	resp, err := h.apply(ctx, body)
	if err != nil {
		h.logger.ErrorContext(ctx, "schedule: 予約の読み書きに失敗しました", "status", http.StatusBadGateway, "error", err.Error())
		h.notifyBestEffort(ctx, cfg, schedulerFailureMessage)
		return httpapi.ErrorResponse(http.StatusBadGateway, "scheduler_failed"), nil
	}

	h.logger.InfoContext(ctx, "schedule: 受け付けました", "status", http.StatusOK,
		"result", resp.Result, "request_source", body.Source, "wake_at", resp.WakeAt, "aircon_at", resp.AirconAt, "reservation_source", resp.Source)
	return httpapi.JSONResponse(http.StatusOK, resp), nil
}

// apply は優先順位（仕様 7.6）に従って予約を書き込み、応答を返す。
//   - 手動（manual）は、いつでも今の予約を上書き・取り消しする。
//   - 自動（auto）は、まだ来ていない朝の手動の予約（取り消しを含む）があれば何もしない。
func (h *Handler) apply(ctx context.Context, body request) (response, error) {
	now := h.now()

	current, found, err := h.store.Get(ctx)
	if err != nil {
		return response{}, err
	}
	currentActive := found && current.ActiveAt(now)

	if body.Source == reservation.SourceAuto && currentActive && current.Source == reservation.SourceManual {
		return describe(resultKeptManual, current), nil
	}

	if body.Cancel {
		if !currentActive {
			return response{Result: resultCanceled}, nil
		}
		canceled := current
		canceled.Source = body.Source
		canceled.Enabled = false
		if err := h.store.Put(ctx, canceled); err != nil {
			return response{}, err
		}
		return describe(resultCanceled, canceled), nil
	}

	next, err := plan(now, body.WakeTime, body.Source, h.timing)
	if err != nil {
		return response{}, err
	}
	if err := h.store.Put(ctx, next); err != nil {
		return response{}, err
	}
	return describe(resultScheduled, next), nil
}

// plan は、受け取った時刻（時:分）から、次に来るその時刻を起床時刻とし、エアコンの時刻を決める。
func plan(now time.Time, wakeTime string, source reservation.Source, timing Timing) (reservation.Reservation, error) {
	clock, err := time.Parse("15:04", wakeTime)
	if err != nil {
		return reservation.Reservation{}, fmt.Errorf("wake_time を解釈できません: %w", err)
	}

	local := now.In(jst.Location)
	wakeAt := time.Date(local.Year(), local.Month(), local.Day(), clock.Hour(), clock.Minute(), 0, 0, jst.Location)
	if !wakeAt.After(local) {
		wakeAt = wakeAt.AddDate(0, 0, 1)
	}

	airconAt := wakeAt.Add(-timing.WakeWindow - timing.Lead)
	if earliest := local.Add(minimumLead).Truncate(time.Minute).Add(time.Minute); airconAt.Before(earliest) {
		airconAt = earliest
	}
	if !airconAt.Before(wakeAt) {
		airconAt = wakeAt
	}

	return reservation.Reservation{WakeAt: wakeAt, AirconAt: airconAt, Source: source, Enabled: true}, nil
}

func describe(result string, r reservation.Reservation) response {
	p := r.Payload()
	return response{Result: result, WakeAt: p.WakeAt, AirconAt: p.AirconAt, Source: p.Source}
}

// maxBodyBytes は受け付ける本文の上限。
const maxBodyBytes = 1024

var errBadRequest = errors.New("bad request")

func parseRequest(req events.APIGatewayV2HTTPRequest) (request, error) {
	if req.IsBase64Encoded || len(req.Body) > maxBodyBytes {
		return request{}, fmt.Errorf("%w: 本文の形式か大きさが不正です", errBadRequest)
	}
	var body request
	if err := json.Unmarshal([]byte(req.Body), &body); err != nil {
		return request{}, fmt.Errorf("%w: JSON ではありません", errBadRequest)
	}
	if !body.Source.Valid() {
		return request{}, fmt.Errorf("%w: source は auto か manual", errBadRequest)
	}
	if body.Cancel {
		return body, nil
	}
	if _, err := time.Parse("15:04", body.WakeTime); err != nil {
		return request{}, fmt.Errorf("%w: wake_time は HH:MM", errBadRequest)
	}
	return body, nil
}

// loadConfig は設定をキャッシュしつつ読み込む。成功した設定だけをキャッシュする。
func (h *Handler) loadConfig(ctx context.Context) (config.Config, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.cachedOK {
		return h.cached, nil
	}
	cfg, err := h.loader.LoadSchedule(ctx)
	if err != nil {
		return cfg, err
	}
	h.cached, h.cachedOK = cfg, true
	return cfg, nil
}

// notifyBestEffort は LINE の認証情報が揃っている場合だけ通知を試みる。通知の失敗はログに残すだけ。
func (h *Handler) notifyBestEffort(ctx context.Context, cfg config.Config, message string) {
	if !cfg.HasLineCredentials() {
		return
	}
	if err := h.newNotifier(cfg).PushText(ctx, cfg.LineUserID, message); err != nil {
		h.logger.ErrorContext(ctx, "schedule: LINE への通知に失敗しました", "error", err.Error())
	}
}

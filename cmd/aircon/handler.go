package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/snoozers/lazy-home/internal/config"
	"github.com/snoozers/lazy-home/internal/jst"
	"github.com/snoozers/lazy-home/internal/reservation"
	"github.com/snoozers/lazy-home/internal/switchbot"
)

const (
	climateFailureMessage = "起床前のエアコン: 室温を取得できませんでした（SwitchBot API の失敗）"
	airconFailureMessage  = "起床前のエアコン: エアコンをつけられませんでした（SwitchBot API の失敗）"
	configFailureMessage  = "起床前のエアコン: 設定の読み込みに失敗しました"
)

// ConfigLoader は SwitchBot と LINE の設定を読み込む。
type ConfigLoader interface {
	LoadAircon(ctx context.Context) (config.Config, error)
}

// AirConditioner は室温を測り、エアコンをつける。
type AirConditioner interface {
	Climate(ctx context.Context, deviceID string) (switchbot.Climate, error)
	TurnOnAirConditioner(ctx context.Context, deviceID string, mode switchbot.AirConditionerMode, temperature int) error
}

// AirConditionerFactory は設定から AirConditioner を作る。
type AirConditionerFactory func(cfg config.Config) AirConditioner

// Notifier はテキストメッセージを送る（LINE への通知用）。
type Notifier interface {
	PushText(ctx context.Context, to, text string) error
}

// NotifierFactory は設定から Notifier を作る。
type NotifierFactory func(cfg config.Config) Notifier

// Handler は、Scheduler から予約の時刻に呼ばれ、条件に合えばエアコンをつける（仕様 7.7）。
type Handler struct {
	loader      ConfigLoader
	newAircon   AirConditionerFactory
	newNotifier NotifierFactory
	now         func() time.Time
	logger      *slog.Logger

	mu       sync.Mutex
	cached   config.Config
	cachedOK bool
}

// NewHandler は Handler を生成する。
func NewHandler(loader ConfigLoader, newAircon AirConditionerFactory, newNotifier NotifierFactory, now func() time.Time, logger *slog.Logger) *Handler {
	return &Handler{loader: loader, newAircon: newAircon, newNotifier: newNotifier, now: now, logger: logger}
}

// Handle は Scheduler の入力（予約）を受け取って処理する。
//
// 失敗は LINE で知らせ、エラーは返さない。Lambda の非同期呼び出しの再試行で同じ通知が重なるのを避けるため
// （Lambda の呼び出し自体の失敗は Scheduler が再試行する）。
func (h *Handler) Handle(ctx context.Context, raw json.RawMessage) error {
	r, err := reservation.ParsePayload(raw)
	if err != nil {
		h.logger.ErrorContext(ctx, "aircon: 予約の入力を解釈できません", "error", err.Error())
		return nil
	}

	now := h.now()
	if !r.ActiveAt(now) {
		// 起床時刻を過ぎてから届いた（再試行の遅れなど）。もう意味がないので何もしない。
		h.logger.InfoContext(ctx, "aircon: 起床時刻を過ぎているので何もしません", "wake_at", r.Payload().WakeAt)
		return nil
	}

	cfg, err := h.loadConfig(ctx)
	if err != nil {
		h.logger.ErrorContext(ctx, "aircon: 設定の読み込みに失敗しました", "error", err.Error())
		h.notifyBestEffort(ctx, cfg, configFailureMessage)
		return nil
	}

	ac := h.newAircon(cfg)
	climate, err := ac.Climate(ctx, cfg.SwitchBotThermometerID)
	if err != nil {
		h.logger.ErrorContext(ctx, "aircon: 室温を取得できませんでした", "error", err.Error())
		h.notifyBestEffort(ctx, cfg, climateFailureMessage)
		return nil
	}

	month := now.In(jst.Location).Month()
	d := decide(month, climate)
	attrs := []any{
		"decision", d.name, "month", int(month), "room_celsius", climate.Celsius,
		"humidity_known", climate.HumidityKnown, "humidity_percent", climate.HumidityPercent,
		"wake_at", r.Payload().WakeAt, "source", r.Source,
	}
	if !d.needed() {
		h.logger.InfoContext(ctx, "aircon: 条件に合わないのでエアコンはつけません", attrs...)
		return nil
	}

	if err := ac.TurnOnAirConditioner(ctx, cfg.SwitchBotAirConditionerID, d.mode, d.temperature); err != nil {
		h.logger.ErrorContext(ctx, "aircon: エアコンをつけられませんでした", append(attrs, "error", err.Error())...)
		h.notifyBestEffort(ctx, cfg, airconFailureMessage)
		return nil
	}

	h.logger.InfoContext(ctx, "aircon: エアコンをつけました", append(attrs, "setpoint_celsius", d.temperature)...)
	return nil
}

// loadConfig は設定をキャッシュしつつ読み込む。成功した設定だけをキャッシュする。
func (h *Handler) loadConfig(ctx context.Context) (config.Config, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.cachedOK {
		return h.cached, nil
	}
	cfg, err := h.loader.LoadAircon(ctx)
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
		h.logger.ErrorContext(ctx, "aircon: LINE への通知に失敗しました", "error", err.Error())
	}
}

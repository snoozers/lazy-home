package main

import (
	"context"
	"fmt"
	"time"

	"github.com/snoozers/lazy-home/internal/config"
	"github.com/snoozers/lazy-home/internal/switchbot"
)

// 暑い・寒いの定義と、そのときの設定温度（仕様 7.4）。室温はハブ（または温湿度計）の値を使う。
const (
	// hotThresholdCelsius 以上なら「暑い」として冷房をつける。
	hotThresholdCelsius = 26.0
	// coldThresholdCelsius 以下なら「寒い」として暖房をつける。
	coldThresholdCelsius = 18.0
	// coolingSetpointCelsius は冷房の設定温度。
	coolingSetpointCelsius = 25
	// heatingSetpointCelsius は暖房の設定温度。
	heatingSetpointCelsius = 22
)

// airConditionerTimeout はエアコンの操作（室温の取得と赤外線の送信）全体にかける時間の上限。
// カーテンを開ける処理と LINE の通知の時間を残し、HTTP API の上限（30 秒）に収めるため短く切る。
const airConditionerTimeout = 5 * time.Second

// 応答の aircon に入れる値（仕様 7.2）。
const (
	airConditionerCooling       = "cooling"
	airConditionerHeating       = "heating"
	airConditionerNone          = "none"
	airConditionerNotConfigured = "not_configured"
	airConditionerFailed        = "failed"
)

// AirConditioner は室温を測り、エアコンをつける。
type AirConditioner interface {
	Temperature(ctx context.Context, deviceID string) (float64, error)
	TurnOnAirConditioner(ctx context.Context, deviceID string, mode switchbot.AirConditionerMode, temperature int) error
}

// airConditionerPlan は室温から決めた、エアコンへの操作。
type airConditionerPlan struct {
	result      string
	mode        switchbot.AirConditionerMode
	temperature int
}

// planAirConditioner は室温から、冷房・暖房・何もしないのどれにするかを決める。
func planAirConditioner(roomCelsius float64) (airConditionerPlan, bool) {
	switch {
	case roomCelsius >= hotThresholdCelsius:
		return airConditionerPlan{result: airConditionerCooling, mode: switchbot.AirConditionerModeCool, temperature: coolingSetpointCelsius}, true
	case roomCelsius <= coldThresholdCelsius:
		return airConditionerPlan{result: airConditionerHeating, mode: switchbot.AirConditionerModeHeat, temperature: heatingSetpointCelsius}, true
	default:
		return airConditionerPlan{result: airConditionerNone}, false
	}
}

// runAirConditioner は室温を測り、暑ければ冷房、寒ければ暖房をつける。
// 応答の aircon に入れる値と、失敗したときのエラーを返す。
func runAirConditioner(ctx context.Context, ac AirConditioner, cfg config.Config) (string, float64, error) {
	if !cfg.HasAirConditioner() {
		return airConditionerNotConfigured, 0, nil
	}

	ctx, cancel := context.WithTimeout(ctx, airConditionerTimeout)
	defer cancel()

	room, err := ac.Temperature(ctx, cfg.SwitchBotThermometerID)
	if err != nil {
		return airConditionerFailed, 0, fmt.Errorf("室温を取得できませんでした: %w", err)
	}

	plan, needed := planAirConditioner(room)
	if !needed {
		return plan.result, room, nil
	}

	if err := ac.TurnOnAirConditioner(ctx, cfg.SwitchBotAirConditionerID, plan.mode, plan.temperature); err != nil {
		return airConditionerFailed, room, fmt.Errorf("エアコンをつけられませんでした: %w", err)
	}
	return plan.result, room, nil
}

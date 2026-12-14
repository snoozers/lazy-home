package main

import (
	"time"

	"github.com/snoozers/lazy-home/internal/switchbot"
)

// 暑い・寒いの定義と設定温度（仕様 7.7）。値を変えるときは docs/requirements.md も直す。
const (
	// coolingSetpointCelsius は冷房の設定温度。
	coolingSetpointCelsius = 27
	// heatingSetpointCelsius は暖房の設定温度。
	heatingSetpointCelsius = 21

	// discomfortIndexForCooling 以上の不快指数なら「暑い」（冷房の季節だけ）。
	discomfortIndexForCooling = 77.0
	// hotCelsiusForCooling 以上の室温なら、湿度に関係なく「暑い」（冷房の季節だけ）。
	hotCelsiusForCooling = 29.0
	// coldCelsiusForHeating 以下の室温なら「寒い」（暖房の季節だけ）。
	coldCelsiusForHeating = 16.0

	// 冷房の季節の始まりと終わり（この間の月を含む）。それ以外の月は暖房の季節。
	coolingSeasonFirstMonth = time.May
	coolingSeasonLastMonth  = time.October
)

// 判定の結果（ログに出す値）。
const (
	decisionCool = "cooling"
	decisionHeat = "heating"
	decisionNone = "none"
)

// decision は室温・湿度・季節から決めた、エアコンへの操作。
type decision struct {
	name        string
	mode        switchbot.AirConditionerMode
	temperature int
}

func (d decision) needed() bool { return d.name != decisionNone }

// decide は、日本時間の月と室内の温度・湿度から、冷房・暖房・何もしないのどれにするかを決める。
func decide(month time.Month, climate switchbot.Climate) decision {
	if inCoolingSeason(month) {
		if climate.Celsius >= hotCelsiusForCooling ||
			(climate.HumidityKnown && discomfortIndex(climate.Celsius, climate.HumidityPercent) >= discomfortIndexForCooling) {
			return decision{name: decisionCool, mode: switchbot.AirConditionerModeCool, temperature: coolingSetpointCelsius}
		}
		return decision{name: decisionNone}
	}

	if climate.Celsius <= coldCelsiusForHeating {
		return decision{name: decisionHeat, mode: switchbot.AirConditionerModeHeat, temperature: heatingSetpointCelsius}
	}
	return decision{name: decisionNone}
}

func inCoolingSeason(month time.Month) bool {
	return month >= coolingSeasonFirstMonth && month <= coolingSeasonLastMonth
}

// discomfortIndex は不快指数（0.81T + 0.01H(0.99T − 14.3) + 46.3）。T は摂氏、H は相対湿度（%）。
func discomfortIndex(celsius float64, humidityPercent int) float64 {
	h := float64(humidityPercent)
	return 0.81*celsius + 0.01*h*(0.99*celsius-14.3) + 46.3
}

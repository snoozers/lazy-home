package main

import (
	"math"
	"testing"
	"time"

	"github.com/snoozers/lazy-home/internal/switchbot"
)

func climate(celsius float64, humidity int) switchbot.Climate {
	return switchbot.Climate{Celsius: celsius, HumidityPercent: humidity, HumidityKnown: true}
}

func TestDiscomfortIndex(t *testing.T) {
	t.Parallel()

	tests := []struct {
		celsius  float64
		humidity int
		want     float64
	}{
		{28, 60, 77.0},
		{27, 60, 75.6},
		{27, 71, 77.0},
		{26, 80, 76.5},
	}
	for _, tc := range tests {
		if got := discomfortIndex(tc.celsius, tc.humidity); math.Abs(got-tc.want) > 0.05 {
			t.Errorf("discomfortIndex(%v, %d) = %.2f, want %.1f", tc.celsius, tc.humidity, got, tc.want)
		}
	}
}

func TestDecide(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		month   time.Month
		climate switchbot.Climate
		want    string
	}{
		// 冷房の季節（5〜10月）
		"summer humid 28C cools":             {time.August, climate(28, 60), decisionCool},
		"summer 28C dry stays off":           {time.August, climate(28, 50), decisionNone},
		"summer 27C humid 72% cools":         {time.July, climate(27, 72), decisionCool},
		"summer 27C 60% bearable stays off":  {time.July, climate(27, 60), decisionNone},
		"summer 29C dry cools":               {time.September, climate(29, 30), decisionCool},
		"summer 28.9C without humidity off":  {time.June, switchbot.Climate{Celsius: 28.9}, decisionNone},
		"summer 29C without humidity cools":  {time.June, switchbot.Climate{Celsius: 29}, decisionCool},
		"may is cooling season":              {time.May, climate(30, 50), decisionCool},
		"october is cooling season":          {time.October, climate(30, 50), decisionCool},
		"cold morning in summer season: off": {time.May, climate(12, 50), decisionNone},
		// 暖房の季節（11〜4月）
		"winter 16C heats":              {time.January, climate(16, 40), decisionHeat},
		"winter 16.1C stays off":        {time.January, climate(16.1, 40), decisionNone},
		"winter 5C heats":               {time.December, climate(5, 30), decisionHeat},
		"november is heating season":    {time.November, climate(15, 40), decisionHeat},
		"april is heating season":       {time.April, climate(15, 40), decisionHeat},
		"hot day in winter season: off": {time.April, climate(30, 80), decisionNone},
		"winter without humidity heats": {time.February, switchbot.Climate{Celsius: 10}, decisionHeat},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := decide(tc.month, tc.climate)

			if got.name != tc.want {
				t.Errorf("decide(%s, %+v) = %s, want %s", tc.month, tc.climate, got.name, tc.want)
			}
		})
	}
}

func TestDecide_Setpoints(t *testing.T) {
	t.Parallel()

	cool := decide(time.August, climate(30, 70))
	if cool.mode != switchbot.AirConditionerModeCool || cool.temperature != 27 {
		t.Errorf("cooling = %+v, want mode cool 27", cool)
	}
	heat := decide(time.January, climate(10, 40))
	if heat.mode != switchbot.AirConditionerModeHeat || heat.temperature != 21 {
		t.Errorf("heating = %+v, want mode heat 21", heat)
	}
}

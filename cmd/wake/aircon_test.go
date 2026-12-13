package main

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/snoozers/lazy-home/internal/switchbot"
)

func TestPlanAirConditioner_Thresholds(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		room       float64
		wantResult string
		wantNeeded bool
		wantMode   switchbot.AirConditionerMode
		wantTemp   int
	}{
		"hot at threshold":      {26.0, airConditionerCooling, true, switchbot.AirConditionerModeCool, 25},
		"very hot":              {31.5, airConditionerCooling, true, switchbot.AirConditionerModeCool, 25},
		"just below hot":        {25.9, airConditionerNone, false, 0, 0},
		"comfortable":           {22.0, airConditionerNone, false, 0, 0},
		"just above cold":       {18.1, airConditionerNone, false, 0, 0},
		"cold at threshold":     {18.0, airConditionerHeating, true, switchbot.AirConditionerModeHeat, 22},
		"very cold":             {9.0, airConditionerHeating, true, switchbot.AirConditionerModeHeat, 22},
		"below zero is heating": {-1.0, airConditionerHeating, true, switchbot.AirConditionerModeHeat, 22},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			plan, needed := planAirConditioner(tc.room)

			if needed != tc.wantNeeded || plan.result != tc.wantResult || plan.mode != tc.wantMode || plan.temperature != tc.wantTemp {
				t.Errorf("planAirConditioner(%v) = %+v, %v; want result=%s mode=%d temp=%d needed=%v",
					tc.room, plan, needed, tc.wantResult, tc.wantMode, tc.wantTemp, tc.wantNeeded)
			}
		})
	}
}

func TestHandle_TurnsOnAirConditionerBeforeOpeningCurtain(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		room        float64
		wantAircon  string
		wantOps     []string
		wantCommand *airconCall
	}{
		"hot room turns on cooling": {
			room: 28.3, wantAircon: "cooling",
			wantOps:     []string{"temperature", "aircon", "curtain"},
			wantCommand: &airconCall{deviceID: testAirconID, mode: switchbot.AirConditionerModeCool, temperature: 25},
		},
		"cold room turns on heating": {
			room: 12.0, wantAircon: "heating",
			wantOps:     []string{"temperature", "aircon", "curtain"},
			wantCommand: &airconCall{deviceID: testAirconID, mode: switchbot.AirConditionerModeHeat, temperature: 22},
		},
		"comfortable room leaves air conditioner alone": {
			room: 22.0, wantAircon: "none",
			wantOps: []string{"temperature", "curtain"},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Arrange
			sb := &fakeSceneExecutor{roomCelsius: tc.room}
			notifier := &fakeNotifier{}
			var logBuf bytes.Buffer
			h := newTestHandler(&fakeLoader{cfg: testAirconConfig()}, sb, notifier, &logBuf)

			// Act
			resp, err := h.Handle(context.Background(), requestWithHeader("x-lazy-home-token", testWakeToken))

			// Assert
			if err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			if resp.StatusCode != 200 {
				t.Fatalf("StatusCode = %d, want 200", resp.StatusCode)
			}
			body := decodeBody(t, resp.Body)
			if body["result"] != "opened" || body["aircon"] != tc.wantAircon {
				t.Errorf("body = %v, want result=opened aircon=%s", body, tc.wantAircon)
			}
			if !slices.Equal(sb.ops, tc.wantOps) {
				t.Errorf("operations = %v, want %v", sb.ops, tc.wantOps)
			}
			if tc.wantCommand != nil && (len(sb.airconCalls) != 1 || sb.airconCalls[0] != *tc.wantCommand) {
				t.Errorf("aircon calls = %+v, want [%+v]", sb.airconCalls, *tc.wantCommand)
			}
			if notifier.callCount() != 0 {
				t.Errorf("Notifier called %d times, want 0", notifier.callCount())
			}
		})
	}
}

func TestHandle_AirConditionerNotConfiguredStillOpensCurtain(t *testing.T) {
	t.Parallel()

	// Arrange: エアコンのデバイス ID を登録していない（今の本番と同じ）
	sb := &fakeSceneExecutor{roomCelsius: 30}
	notifier := &fakeNotifier{}
	var logBuf bytes.Buffer
	h := newTestHandler(&fakeLoader{cfg: testConfig()}, sb, notifier, &logBuf)

	// Act
	resp, _ := h.Handle(context.Background(), requestWithHeader("x-lazy-home-token", testWakeToken))

	// Assert
	if resp.StatusCode != 200 {
		t.Fatalf("StatusCode = %d, want 200", resp.StatusCode)
	}
	if got := decodeBody(t, resp.Body)["aircon"]; got != "not_configured" {
		t.Errorf("aircon = %q, want not_configured", got)
	}
	if !slices.Equal(sb.ops, []string{"curtain"}) {
		t.Errorf("operations = %v, want [curtain]", sb.ops)
	}
	if notifier.callCount() != 0 {
		t.Errorf("Notifier called %d times, want 0", notifier.callCount())
	}
}

func TestHandle_AirConditionerFailureStillOpensCurtainAndNotifies(t *testing.T) {
	t.Parallel()

	tests := map[string]*fakeSceneExecutor{
		"temperature fails": {temperatureErr: errors.New("switchbot: boom")},
		"command fails":     {roomCelsius: 30, airconErr: errors.New("switchbot: boom")},
	}

	for name, sb := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Arrange
			notifier := &fakeNotifier{}
			var logBuf bytes.Buffer
			h := newTestHandler(&fakeLoader{cfg: testAirconConfig()}, sb, notifier, &logBuf)

			// Act
			resp, _ := h.Handle(context.Background(), requestWithHeader("x-lazy-home-token", testWakeToken))

			// Assert
			if resp.StatusCode != 200 {
				t.Fatalf("StatusCode = %d, want 200", resp.StatusCode)
			}
			if got := decodeBody(t, resp.Body)["aircon"]; got != "failed" {
				t.Errorf("aircon = %q, want failed", got)
			}
			if sb.calls != 1 {
				t.Errorf("curtain scene executed %d times, want 1", sb.calls)
			}
			if notifier.callCount() != 1 || notifier.texts[0] != airConditionerFailureMessage {
				t.Errorf("notifications = %v, want [%q]", notifier.texts, airConditionerFailureMessage)
			}
		})
	}
}

func TestHandle_CurtainAndAirConditionerFailuresAreNotifiedOnce(t *testing.T) {
	t.Parallel()

	// Arrange
	sb := &fakeSceneExecutor{roomCelsius: 30, airconErr: errors.New("boom"), err: errors.New("boom")}
	notifier := &fakeNotifier{}
	var logBuf bytes.Buffer
	h := newTestHandler(&fakeLoader{cfg: testAirconConfig()}, sb, notifier, &logBuf)

	// Act
	resp, _ := h.Handle(context.Background(), requestWithHeader("x-lazy-home-token", testWakeToken))

	// Assert
	if resp.StatusCode != 502 {
		t.Fatalf("StatusCode = %d, want 502", resp.StatusCode)
	}
	if notifier.callCount() != 1 {
		t.Fatalf("Notifier called %d times, want 1", notifier.callCount())
	}
	for _, want := range []string{switchBotFailureMessage, airConditionerFailureMessage} {
		if !strings.Contains(notifier.texts[0], want) {
			t.Errorf("notification %q does not contain %q", notifier.texts[0], want)
		}
	}
}

func TestRunAirConditioner_HasDeadline(t *testing.T) {
	t.Parallel()

	// Arrange: 親の ctx には期限がない
	ctx := context.Background()

	// Act
	result, _, err := runAirConditioner(ctx, deadlineCheckingAC{t: t}, testAirconConfig())

	// Assert
	if err != nil || result != airConditionerNone {
		t.Fatalf("runAirConditioner() = %q, %v; want none, nil", result, err)
	}
}

// deadlineCheckingAC は渡された ctx に期限が付いているかを確かめる。
type deadlineCheckingAC struct{ t *testing.T }

func (a deadlineCheckingAC) Temperature(ctx context.Context, _ string) (float64, error) {
	if _, ok := ctx.Deadline(); !ok {
		a.t.Error("Temperature() ctx has no deadline")
	}
	return 22, nil
}

func (deadlineCheckingAC) TurnOnAirConditioner(context.Context, string, switchbot.AirConditionerMode, int) error {
	return nil
}

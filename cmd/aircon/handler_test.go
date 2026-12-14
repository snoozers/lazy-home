package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/snoozers/lazy-home/internal/config"
	"github.com/snoozers/lazy-home/internal/jst"
	"github.com/snoozers/lazy-home/internal/switchbot"
)

// テスト専用のダミー値。
const (
	testAirconID      = "aircon-device-001"
	testThermometerID = "thermometer-device-001"
	testSBToken       = "dummy-switchbot-token"  //nolint:gosec // テスト専用のダミー値
	testSBSecret      = "dummy-switchbot-secret" //nolint:gosec // テスト専用のダミー値
	testLineToken     = "dummy-line-token"
	testLineUserID    = "dummy-line-user"
)

func testConfig() config.Config {
	return config.Config{
		SwitchBotToken: testSBToken, SwitchBotSecret: testSBSecret,
		SwitchBotAirConditionerID: testAirconID, SwitchBotThermometerID: testThermometerID,
		LineChannelAccessToken: testLineToken, LineUserID: testLineUserID,
	}
}

type fakeLoader struct {
	cfg   config.Config
	err   error
	calls int
}

func (f *fakeLoader) LoadAircon(context.Context) (config.Config, error) {
	f.calls++
	return f.cfg, f.err
}

type fakeAircon struct {
	climate      switchbot.Climate
	climateErr   error
	turnOnErr    error
	thermometers []string
	commands     []string
}

func (f *fakeAircon) Climate(_ context.Context, deviceID string) (switchbot.Climate, error) {
	f.thermometers = append(f.thermometers, deviceID)
	return f.climate, f.climateErr
}

func (f *fakeAircon) TurnOnAirConditioner(_ context.Context, deviceID string, mode switchbot.AirConditionerMode, temperature int) error {
	f.commands = append(f.commands, deviceID+"/"+modeName(mode)+"/"+itoa(temperature))
	return f.turnOnErr
}

func modeName(m switchbot.AirConditionerMode) string {
	if m == switchbot.AirConditionerModeCool {
		return "cool"
	}
	return "heat"
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

type fakeNotifier struct{ texts []string }

func (f *fakeNotifier) PushText(_ context.Context, _, text string) error {
	f.texts = append(f.texts, text)
	return nil
}

func payload(wakeAt string) json.RawMessage {
	return json.RawMessage(`{"wake_at":"` + wakeAt + `","aircon_at":"2026-12-15T05:45:00+09:00","source":"auto"}`)
}

type fixture struct {
	handler  *Handler
	loader   *fakeLoader
	aircon   *fakeAircon
	notifier *fakeNotifier
	logs     *bytes.Buffer
}

func newFixture(now string, climate switchbot.Climate) *fixture {
	t, err := time.ParseInLocation("2006-01-02 15:04", now, jst.Location)
	if err != nil {
		panic(err)
	}
	f := &fixture{loader: &fakeLoader{cfg: testConfig()}, aircon: &fakeAircon{climate: climate}, notifier: &fakeNotifier{}, logs: &bytes.Buffer{}}
	f.handler = NewHandler(f.loader,
		func(config.Config) AirConditioner { return f.aircon },
		func(config.Config) Notifier { return f.notifier },
		func() time.Time { return t },
		slog.New(slog.NewJSONHandler(f.logs, nil)))
	return f
}

func TestHandle_TurnsOnHeatingOnAColdWinterMorning(t *testing.T) {
	t.Parallel()

	// Arrange
	f := newFixture("2026-12-15 05:45", switchbot.Climate{Celsius: 12.3, HumidityPercent: 40, HumidityKnown: true})

	// Act
	err := f.handler.Handle(context.Background(), payload("2026-12-15T06:30:00+09:00"))

	// Assert
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(f.aircon.thermometers) != 1 || f.aircon.thermometers[0] != testThermometerID {
		t.Errorf("thermometer calls = %v", f.aircon.thermometers)
	}
	if len(f.aircon.commands) != 1 || f.aircon.commands[0] != testAirconID+"/heat/21" {
		t.Errorf("commands = %v, want [%s/heat/21]", f.aircon.commands, testAirconID)
	}
	if len(f.notifier.texts) != 0 {
		t.Errorf("notifications = %v, want none", f.notifier.texts)
	}
}

func TestHandle_TurnsOnCoolingOnAHumidSummerMorning(t *testing.T) {
	t.Parallel()

	f := newFixture("2027-08-01 05:45", switchbot.Climate{Celsius: 28.5, HumidityPercent: 65, HumidityKnown: true})

	_ = f.handler.Handle(context.Background(), payload("2027-08-01T06:30:00+09:00"))

	if len(f.aircon.commands) != 1 || f.aircon.commands[0] != testAirconID+"/cool/27" {
		t.Errorf("commands = %v, want [%s/cool/27]", f.aircon.commands, testAirconID)
	}
}

func TestHandle_ComfortableMorningLeavesAirconOff(t *testing.T) {
	t.Parallel()

	f := newFixture("2026-12-15 05:45", switchbot.Climate{Celsius: 19, HumidityPercent: 45, HumidityKnown: true})

	_ = f.handler.Handle(context.Background(), payload("2026-12-15T06:30:00+09:00"))

	if len(f.aircon.commands) != 0 || len(f.notifier.texts) != 0 {
		t.Errorf("commands=%v notifications=%v, want none", f.aircon.commands, f.notifier.texts)
	}
}

func TestHandle_LateDeliveryAfterWakeDoesNothing(t *testing.T) {
	t.Parallel()

	f := newFixture("2026-12-15 06:31", switchbot.Climate{Celsius: 5})

	_ = f.handler.Handle(context.Background(), payload("2026-12-15T06:30:00+09:00"))

	if f.loader.calls != 0 || len(f.aircon.thermometers) != 0 || len(f.aircon.commands) != 0 {
		t.Errorf("loader=%d thermometers=%v commands=%v, want nothing", f.loader.calls, f.aircon.thermometers, f.aircon.commands)
	}
}

func TestHandle_BrokenPayloadDoesNothing(t *testing.T) {
	t.Parallel()

	f := newFixture("2026-12-15 05:45", switchbot.Climate{Celsius: 5})

	err := f.handler.Handle(context.Background(), json.RawMessage(`{"wake_at":"x"}`))

	if err != nil || f.loader.calls != 0 || len(f.aircon.commands) != 0 {
		t.Errorf("err=%v loader=%d commands=%v", err, f.loader.calls, f.aircon.commands)
	}
}

func TestHandle_FailuresAreNotifiedAndNotReturned(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		setup func(*fixture)
		want  string
	}{
		"config": {func(f *fixture) {
			f.loader.err = errors.New("boom")
			f.loader.cfg = config.Config{LineChannelAccessToken: testLineToken, LineUserID: testLineUserID}
		}, configFailureMessage},
		"climate": {func(f *fixture) { f.aircon.climateErr = errors.New("boom") }, climateFailureMessage},
		"turn on": {func(f *fixture) { f.aircon.turnOnErr = errors.New("boom") }, airconFailureMessage},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Arrange
			f := newFixture("2026-12-15 05:45", switchbot.Climate{Celsius: 10})
			tc.setup(f)

			// Act
			err := f.handler.Handle(context.Background(), payload("2026-12-15T06:30:00+09:00"))

			// Assert
			if err != nil {
				t.Errorf("Handle() error = %v, want nil（再試行で通知が重ならないように）", err)
			}
			if len(f.notifier.texts) != 1 || f.notifier.texts[0] != tc.want {
				t.Errorf("notifications = %v, want [%q]", f.notifier.texts, tc.want)
			}
		})
	}
}

func TestHandle_ConfigIsCachedAfterSuccess(t *testing.T) {
	t.Parallel()

	f := newFixture("2026-12-15 05:45", switchbot.Climate{Celsius: 19})

	_ = f.handler.Handle(context.Background(), payload("2026-12-15T06:30:00+09:00"))
	_ = f.handler.Handle(context.Background(), payload("2026-12-15T06:30:00+09:00"))

	if f.loader.calls != 1 {
		t.Errorf("loader calls = %d, want 1", f.loader.calls)
	}
}

func TestHandle_NoSecretsInLogs(t *testing.T) {
	t.Parallel()

	f := newFixture("2026-12-15 05:45", switchbot.Climate{Celsius: 10})
	f.aircon.turnOnErr = errors.New("switchbot: boom")

	_ = f.handler.Handle(context.Background(), payload("2026-12-15T06:30:00+09:00"))

	for _, secret := range []string{testSBToken, testSBSecret, testAirconID, testThermometerID, testLineToken} {
		if strings.Contains(f.logs.String(), secret) {
			t.Errorf("logs contain %q", secret)
		}
	}
}

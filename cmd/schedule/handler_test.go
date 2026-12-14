package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"

	"github.com/snoozers/lazy-home/internal/config"
	"github.com/snoozers/lazy-home/internal/jst"
	"github.com/snoozers/lazy-home/internal/reservation"
)

// テスト専用のダミー値。本物の合言葉ではない。
const (
	testToken      = "dummy-schedule-token"
	testLineToken  = "dummy-line-token"
	testLineUserID = "dummy-line-user"
)

var testTiming = Timing{WakeWindow: 30 * time.Minute, Lead: 15 * time.Minute}

type fakeLoader struct {
	cfg   config.Config
	err   error
	calls int
}

func (f *fakeLoader) LoadSchedule(context.Context) (config.Config, error) {
	f.calls++
	return f.cfg, f.err
}

// memoryStore は予約を 1 つだけ持つ Store の fake。
type memoryStore struct {
	mu      sync.Mutex
	current *reservation.Reservation
	puts    int
	getErr  error
	putErr  error
}

func (m *memoryStore) Get(context.Context) (reservation.Reservation, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.getErr != nil {
		return reservation.Reservation{}, false, m.getErr
	}
	if m.current == nil {
		return reservation.Reservation{}, false, nil
	}
	return *m.current, true, nil
}

func (m *memoryStore) Put(_ context.Context, r reservation.Reservation) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.putErr != nil {
		return m.putErr
	}
	m.puts++
	m.current = &r
	return nil
}

type fakeNotifier struct{ texts []string }

func (f *fakeNotifier) PushText(_ context.Context, _, text string) error {
	f.texts = append(f.texts, text)
	return nil
}

func at(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04:05", s, jst.Location)
	if err != nil {
		panic(err)
	}
	return t
}

type fixture struct {
	handler  *Handler
	store    *memoryStore
	notifier *fakeNotifier
	loader   *fakeLoader
	now      *time.Time
	logs     *bytes.Buffer
}

func newFixture(now string) *fixture {
	f := &fixture{
		store:    &memoryStore{},
		notifier: &fakeNotifier{},
		loader:   &fakeLoader{cfg: config.Config{ScheduleToken: testToken, LineChannelAccessToken: testLineToken, LineUserID: testLineUserID}},
		logs:     &bytes.Buffer{},
	}
	t := at(now)
	f.now = &t
	f.handler = NewHandler(f.loader, f.store,
		func(config.Config) Notifier { return f.notifier },
		testTiming, func() time.Time { return *f.now }, slog.New(slog.NewJSONHandler(f.logs, nil)))
	return f
}

func (f *fixture) post(t *testing.T, body string) (int, response) {
	t.Helper()
	resp, err := f.handler.Handle(context.Background(), events.APIGatewayV2HTTPRequest{
		Headers: map[string]string{"X-Lazy-Home-Token": testToken},
		Body:    body,
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	var got response
	_ = json.Unmarshal([]byte(resp.Body), &got)
	return resp.StatusCode, got
}

func TestHandle_SchedulesAirconBeforeTheWakeWindow(t *testing.T) {
	t.Parallel()

	// Arrange: 23:10 に、翌朝 6:30 の起床時刻を自動で送る
	f := newFixture("2026-12-14 23:10:00")

	// Act
	status, got := f.post(t, `{"wake_time":"06:30","source":"auto"}`)

	// Assert: 6:30 − 起こす幅 30 分 − 15 分 = 5:45
	if status != 200 {
		t.Fatalf("status = %d, want 200", status)
	}
	want := response{Result: "scheduled", WakeAt: "2026-12-15T06:30:00+09:00", AirconAt: "2026-12-15T05:45:00+09:00", Source: "auto"}
	if got != want {
		t.Errorf("response = %+v, want %+v", got, want)
	}
	if f.store.current == nil || !f.store.current.Enabled {
		t.Fatal("予約が有効になっていません")
	}
}

func TestHandle_WakeTimeLaterTodayIsToday(t *testing.T) {
	t.Parallel()

	// Arrange: 夜中の 1:00 に 6:30 を送る（同じ日の 6:30）
	f := newFixture("2026-12-15 01:00:00")

	// Act
	_, got := f.post(t, `{"wake_time":"6:30","source":"manual"}`)

	// Assert
	if got.WakeAt != "2026-12-15T06:30:00+09:00" {
		t.Errorf("wake_at = %s, want 2026-12-15T06:30:00+09:00", got.WakeAt)
	}
}

func TestHandle_AirconTimeAlreadyPassedRunsSoon(t *testing.T) {
	t.Parallel()

	// Arrange: 6:10:30 に 6:30 を送る。5:45 はもう過ぎている
	f := newFixture("2026-12-15 06:10:30")

	// Act
	_, got := f.post(t, `{"wake_time":"06:30","source":"manual"}`)

	// Assert: 少なくとも 1 分あとの、分の切りのよい時刻にする
	if got.AirconAt != "2026-12-15T06:12:00+09:00" {
		t.Errorf("aircon_at = %s, want 2026-12-15T06:12:00+09:00", got.AirconAt)
	}
}

func TestHandle_AirconNeverAfterWake(t *testing.T) {
	t.Parallel()

	// Arrange: 6:29:30 に 6:30 を送る
	f := newFixture("2026-12-15 06:29:30")

	// Act
	_, got := f.post(t, `{"wake_time":"06:30","source":"manual"}`)

	// Assert
	if got.AirconAt != got.WakeAt {
		t.Errorf("aircon_at = %s, want same as wake_at %s", got.AirconAt, got.WakeAt)
	}
}

func TestHandle_SameRequestTwiceIsIdempotent(t *testing.T) {
	t.Parallel()

	// Arrange
	f := newFixture("2026-12-14 23:10:00")
	body := `{"wake_time":"06:30","source":"auto"}`

	// Act
	_, first := f.post(t, body)
	saved := *f.store.current
	_, second := f.post(t, body)

	// Assert
	if first != second {
		t.Errorf("responses differ: %+v vs %+v", first, second)
	}
	if *f.store.current != saved {
		t.Errorf("reservation changed: %+v vs %+v", *f.store.current, saved)
	}
}

func TestHandle_PriorityBetweenAutoAndManual(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		steps      []string // 順に送る本文
		wantResult string   // 最後の応答の result
		wantWake   string
		wantSource reservation.Source
		wantOn     bool
	}{
		"auto overwrites auto": {
			steps:      []string{`{"wake_time":"06:30","source":"auto"}`, `{"wake_time":"07:00","source":"auto"}`},
			wantResult: "scheduled", wantWake: "2026-12-15T07:00:00+09:00", wantSource: "auto", wantOn: true,
		},
		"manual overwrites auto": {
			steps:      []string{`{"wake_time":"06:30","source":"auto"}`, `{"wake_time":"07:15","source":"manual"}`},
			wantResult: "scheduled", wantWake: "2026-12-15T07:15:00+09:00", wantSource: "manual", wantOn: true,
		},
		"auto after manual is ignored": {
			steps:      []string{`{"wake_time":"07:15","source":"manual"}`, `{"wake_time":"06:30","source":"auto"}`},
			wantResult: "kept_manual", wantWake: "2026-12-15T07:15:00+09:00", wantSource: "manual", wantOn: true,
		},
		"manual overwrites manual": {
			steps:      []string{`{"wake_time":"07:15","source":"manual"}`, `{"wake_time":"08:00","source":"manual"}`},
			wantResult: "scheduled", wantWake: "2026-12-15T08:00:00+09:00", wantSource: "manual", wantOn: true,
		},
		"manual cancel discards auto": {
			steps:      []string{`{"wake_time":"06:30","source":"auto"}`, `{"cancel":true,"source":"manual"}`},
			wantResult: "canceled", wantWake: "2026-12-15T06:30:00+09:00", wantSource: "manual", wantOn: false,
		},
		"auto after manual cancel is ignored": {
			steps:      []string{`{"wake_time":"06:30","source":"auto"}`, `{"cancel":true,"source":"manual"}`, `{"wake_time":"06:30","source":"auto"}`},
			wantResult: "kept_manual", wantWake: "2026-12-15T06:30:00+09:00", wantSource: "manual", wantOn: false,
		},
		"manual after manual cancel schedules again": {
			steps:      []string{`{"cancel":true,"source":"manual"}`, `{"wake_time":"06:30","source":"auto"}`, `{"cancel":true,"source":"manual"}`, `{"wake_time":"06:45","source":"manual"}`},
			wantResult: "scheduled", wantWake: "2026-12-15T06:45:00+09:00", wantSource: "manual", wantOn: true,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Arrange
			f := newFixture("2026-12-14 23:10:00")

			// Act
			var got response
			for _, body := range tc.steps {
				var status int
				status, got = f.post(t, body)
				if status != 200 {
					t.Fatalf("status = %d for %s", status, body)
				}
			}

			// Assert
			if got.Result != tc.wantResult || got.WakeAt != tc.wantWake || got.Source != tc.wantSource {
				t.Errorf("response = %+v, want result=%s wake_at=%s source=%s", got, tc.wantResult, tc.wantWake, tc.wantSource)
			}
			if f.store.current.Enabled != tc.wantOn {
				t.Errorf("Enabled = %v, want %v", f.store.current.Enabled, tc.wantOn)
			}
		})
	}
}

func TestHandle_ManualReservationExpiresAfterItsMorning(t *testing.T) {
	t.Parallel()

	// Arrange: 前の晩に手動で 7:15 を入れた
	f := newFixture("2026-12-14 21:00:00")
	f.post(t, `{"wake_time":"07:15","source":"manual"}`)

	// Act: その朝が過ぎた次の晩の自動
	*f.now = at("2026-12-15 23:00:00")
	_, got := f.post(t, `{"wake_time":"06:30","source":"auto"}`)

	// Assert
	if got.Result != "scheduled" || got.WakeAt != "2026-12-16T06:30:00+09:00" || got.Source != "auto" {
		t.Errorf("response = %+v, want scheduled for 2026-12-16 06:30 auto", got)
	}
}

func TestHandle_CancelWithoutReservation(t *testing.T) {
	t.Parallel()

	f := newFixture("2026-12-14 23:10:00")

	status, got := f.post(t, `{"cancel":true,"source":"manual"}`)

	if status != 200 || got != (response{Result: "canceled"}) {
		t.Errorf("status=%d response=%+v, want 200 canceled", status, got)
	}
	if f.store.puts != 0 {
		t.Errorf("puts = %d, want 0", f.store.puts)
	}
}

func TestHandle_BadRequests(t *testing.T) {
	t.Parallel()

	for name, body := range map[string]string{
		"not json":       `x`,
		"no source":      `{"wake_time":"06:30"}`,
		"unknown source": `{"wake_time":"06:30","source":"cron"}`,
		"no wake_time":   `{"source":"auto"}`,
		"bad wake_time":  `{"wake_time":"25:00","source":"auto"}`,
		"with seconds":   `{"wake_time":"06:30:00","source":"auto"}`,
		"too large":      `{"wake_time":"06:30","source":"auto","pad":"` + strings.Repeat("x", maxBodyBytes) + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newFixture("2026-12-14 23:10:00")

			status, _ := f.post(t, body)

			if status != 400 {
				t.Errorf("status = %d, want 400", status)
			}
			if f.store.puts != 0 {
				t.Errorf("puts = %d, want 0", f.store.puts)
			}
		})
	}
}

func TestHandle_Unauthorized(t *testing.T) {
	t.Parallel()

	for name, headers := range map[string]map[string]string{
		"no header":   {},
		"wrong token": {"x-lazy-home-token": "wrong"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newFixture("2026-12-14 23:10:00")
			resp, _ := f.handler.Handle(context.Background(), events.APIGatewayV2HTTPRequest{Headers: headers, Body: `{"wake_time":"06:30","source":"auto"}`})

			if resp.StatusCode != 401 || f.store.puts != 0 {
				t.Errorf("status=%d puts=%d, want 401 and no write", resp.StatusCode, f.store.puts)
			}
		})
	}
}

func TestHandle_SchedulerFailureNotifies(t *testing.T) {
	t.Parallel()

	for name, store := range map[string]*memoryStore{
		"get fails": {getErr: errors.New("boom")},
		"put fails": {putErr: errors.New("boom")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newFixture("2026-12-14 23:10:00")
			f.handler.store = store

			status, _ := f.post(t, `{"wake_time":"06:30","source":"auto"}`)

			if status != 502 {
				t.Errorf("status = %d, want 502", status)
			}
			if len(f.notifier.texts) != 1 || f.notifier.texts[0] != schedulerFailureMessage {
				t.Errorf("notifications = %v", f.notifier.texts)
			}
		})
	}
}

func TestHandle_ConfigFailure(t *testing.T) {
	t.Parallel()

	// Arrange: 合言葉が読めないが LINE は読めた
	f := newFixture("2026-12-14 23:10:00")
	f.loader.cfg = config.Config{LineChannelAccessToken: testLineToken, LineUserID: testLineUserID}
	f.loader.err = errors.New("boom")

	// Act
	status, _ := f.post(t, `{"wake_time":"06:30","source":"auto"}`)
	f.loader.err = nil
	f.loader.cfg.ScheduleToken = testToken
	retry, _ := f.post(t, `{"wake_time":"06:30","source":"auto"}`)

	// Assert
	if status != 500 || len(f.notifier.texts) != 1 || f.notifier.texts[0] != configFailureMessage {
		t.Errorf("status=%d notifications=%v", status, f.notifier.texts)
	}
	if retry != 200 || f.loader.calls != 2 {
		t.Errorf("retry status=%d loader calls=%d, want 200 and 2（失敗はキャッシュしない）", retry, f.loader.calls)
	}
}

func TestHandle_NoSecretsInLogs(t *testing.T) {
	t.Parallel()

	f := newFixture("2026-12-14 23:10:00")
	f.post(t, `{"wake_time":"06:30","source":"auto"}`)
	_, _ = f.handler.Handle(context.Background(), events.APIGatewayV2HTTPRequest{Headers: map[string]string{"x-lazy-home-token": "wrong-secret-value"}})

	for _, secret := range []string{testToken, testLineToken, "wrong-secret-value"} {
		if strings.Contains(f.logs.String(), secret) {
			t.Errorf("logs contain %q", secret)
		}
	}
}

func TestSettingsFromEnv(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		"SCHEDULE_GROUP_NAME": "lazy-home", "SCHEDULE_NAME": "lazy-home-aircon",
		"AIRCON_FUNCTION_ARN": "arn:fn", "SCHEDULER_ROLE_ARN": "arn:role",
		"WAKE_WINDOW_MINUTES": "30", "AIRCON_LEAD_MINUTES": "15",
	}
	settings, timing, err := settingsFromEnv(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("settingsFromEnv() error = %v", err)
	}
	if settings.GroupName != "lazy-home" || settings.ScheduleName != "lazy-home-aircon" || settings.TargetArn != "arn:fn" || settings.RoleArn != "arn:role" {
		t.Errorf("settings = %+v", settings)
	}
	if timing != (Timing{WakeWindow: 30 * time.Minute, Lead: 15 * time.Minute}) {
		t.Errorf("timing = %+v", timing)
	}

	for _, broken := range []struct{ key, value string }{
		{"SCHEDULE_NAME", ""}, {"WAKE_WINDOW_MINUTES", "x"}, {"AIRCON_LEAD_MINUTES", "-1"}, {"AIRCON_LEAD_MINUTES", "2000"},
	} {
		copied := map[string]string{}
		for k, v := range env {
			copied[k] = v
		}
		copied[broken.key] = broken.value
		if _, _, err := settingsFromEnv(func(k string) string { return copied[k] }); err == nil {
			t.Errorf("%s=%q: error = nil, want error", broken.key, broken.value)
		}
	}
}

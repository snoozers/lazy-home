package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-lambda-go/events"

	"github.com/snoozers/lazy-home/internal/config"
	"github.com/snoozers/lazy-home/internal/switchbot"
)

// テスト専用のダミー値。本物の token / secret ではない。
const (
	testWakeToken  = "dummy-wake-token-xyz"
	testSBToken    = "dummy-switchbot-token-xyz"  //nolint:gosec // テスト専用のダミー値
	testSBSecret   = "dummy-switchbot-secret-xyz" //nolint:gosec // テスト専用のダミー値
	testSceneID    = "scene-001"
	testLineToken  = "dummy-line-token-xyz"
	testLineUserID = "dummy-line-user-id-xyz"
	testWrongToken = "wrong-token-abc"

	testAirconID      = "aircon-device-001"
	testThermometerID = "thermometer-device-001"
)

// testAirconConfig はエアコンのデバイス ID まで登録した設定。
func testAirconConfig() config.Config {
	cfg := testConfig()
	cfg.SwitchBotAirConditionerID = testAirconID
	cfg.SwitchBotThermometerID = testThermometerID
	return cfg
}

func testConfig() config.Config {
	return config.Config{
		WakeToken:               testWakeToken,
		SwitchBotToken:          testSBToken,
		SwitchBotSecret:         testSBSecret,
		SwitchBotCurtainSceneID: testSceneID,
		LineChannelAccessToken:  testLineToken,
		LineUserID:              testLineUserID,
	}
}

// fakeLoader は config.ConfigLoader の fake 実装。
type fakeLoader struct {
	mu    sync.Mutex
	cfg   config.Config
	err   error
	calls int
}

func (f *fakeLoader) Load(_ context.Context) (config.Config, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.cfg, f.err
}

func (f *fakeLoader) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// fakeSceneExecutor は SwitchBot の fake 実装。操作の順番を ops に記録する。
type fakeSceneExecutor struct {
	mu       sync.Mutex
	err      error
	calls    int
	sceneIDs []string

	roomCelsius    float64
	temperatureErr error
	airconErr      error
	airconCalls    []airconCall
	ops            []string
}

type airconCall struct {
	deviceID    string
	mode        switchbot.AirConditionerMode
	temperature int
}

func (f *fakeSceneExecutor) ExecuteScene(_ context.Context, sceneID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.sceneIDs = append(f.sceneIDs, sceneID)
	f.ops = append(f.ops, "curtain")
	return f.err
}

func (f *fakeSceneExecutor) Temperature(_ context.Context, _ string) (float64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ops = append(f.ops, "temperature")
	return f.roomCelsius, f.temperatureErr
}

func (f *fakeSceneExecutor) TurnOnAirConditioner(_ context.Context, deviceID string, mode switchbot.AirConditionerMode, temperature int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.airconCalls = append(f.airconCalls, airconCall{deviceID: deviceID, mode: mode, temperature: temperature})
	f.ops = append(f.ops, "aircon")
	return f.airconErr
}

// fakeNotifier は Notifier の fake 実装。
type fakeNotifier struct {
	mu    sync.Mutex
	err   error
	calls int
	tos   []string
	texts []string
}

func (f *fakeNotifier) PushText(_ context.Context, to, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.tos = append(f.tos, to)
	f.texts = append(f.texts, text)
	return f.err
}

func (f *fakeNotifier) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func newTestHandler(loader ConfigLoader, executor *fakeSceneExecutor, notifier *fakeNotifier, logBuf *bytes.Buffer) *Handler {
	logger := slog.New(slog.NewJSONHandler(logBuf, nil))
	return NewHandler(
		loader,
		func(config.Config) SwitchBot { return executor },
		func(config.Config) Notifier { return notifier },
		logger,
	)
}

func requestWithHeader(name, value string) events.APIGatewayV2HTTPRequest {
	headers := map[string]string{}
	if name != "" {
		headers[name] = value
	}
	return events.APIGatewayV2HTTPRequest{Headers: headers}
}

func decodeBody(t *testing.T, body string) map[string]string {
	t.Helper()
	var m map[string]string
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("failed to decode body %q: %v", body, err)
	}
	return m
}

func TestHandle_Success(t *testing.T) {
	t.Parallel()

	// Arrange
	loader := &fakeLoader{cfg: testConfig()}
	executor := &fakeSceneExecutor{}
	notifier := &fakeNotifier{}
	var logBuf bytes.Buffer
	h := newTestHandler(loader, executor, notifier, &logBuf)

	// Act
	resp, err := h.Handle(context.Background(), requestWithHeader("x-lazy-home-token", testWakeToken))

	// Assert
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if resp.StatusCode != 200 {
		t.Errorf("StatusCode = %d, want 200", resp.StatusCode)
	}
	if got := decodeBody(t, resp.Body); got["result"] != "opened" {
		t.Errorf("body = %v, want result=opened", got)
	}
	if ct := resp.Headers["Content-Type"]; ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	if executor.calls != 1 {
		t.Errorf("SceneExecutor called %d times, want 1", executor.calls)
	}
	if executor.sceneIDs[0] != testSceneID {
		t.Errorf("sceneID = %q, want %q", executor.sceneIDs[0], testSceneID)
	}
	if notifier.callCount() != 0 {
		t.Errorf("Notifier called %d times, want 0", notifier.callCount())
	}
}

func TestHandle_Unauthorized(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		headerName string
		headerVal  string
	}{
		{name: "ヘッダなし", headerName: "", headerVal: ""},
		{name: "ヘッダが空", headerName: "x-lazy-home-token", headerVal: ""},
		{name: "合言葉が不一致", headerName: "x-lazy-home-token", headerVal: testWrongToken},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// Arrange
			loader := &fakeLoader{cfg: testConfig()}
			executor := &fakeSceneExecutor{}
			notifier := &fakeNotifier{}
			var logBuf bytes.Buffer
			h := newTestHandler(loader, executor, notifier, &logBuf)

			// Act
			resp, err := h.Handle(context.Background(), requestWithHeader(tt.headerName, tt.headerVal))

			// Assert
			if err != nil {
				t.Fatalf("Handle() error = %v, want nil", err)
			}
			if resp.StatusCode != 401 {
				t.Errorf("StatusCode = %d, want 401", resp.StatusCode)
			}
			if got := decodeBody(t, resp.Body); got["error"] != "unauthorized" {
				t.Errorf("body = %v, want error=unauthorized", got)
			}
			if executor.calls != 0 {
				t.Errorf("SceneExecutor called %d times, want 0", executor.calls)
			}
			if notifier.callCount() != 0 {
				t.Errorf("Notifier called %d times, want 0", notifier.callCount())
			}
		})
	}
}

func TestHandle_SwitchBotFailure(t *testing.T) {
	t.Parallel()

	// Arrange
	loader := &fakeLoader{cfg: testConfig()}
	executor := &fakeSceneExecutor{err: errors.New("switchbot: boom")}
	notifier := &fakeNotifier{}
	var logBuf bytes.Buffer
	h := newTestHandler(loader, executor, notifier, &logBuf)

	// Act
	resp, err := h.Handle(context.Background(), requestWithHeader("x-lazy-home-token", testWakeToken))

	// Assert
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if resp.StatusCode != 502 {
		t.Errorf("StatusCode = %d, want 502", resp.StatusCode)
	}
	if got := decodeBody(t, resp.Body); got["error"] != "switchbot_failed" {
		t.Errorf("body = %v, want error=switchbot_failed", got)
	}
	if notifier.callCount() != 1 {
		t.Fatalf("Notifier called %d times, want 1", notifier.callCount())
	}
	if notifier.tos[0] != testLineUserID {
		t.Errorf("Notifier to = %q, want %q", notifier.tos[0], testLineUserID)
	}
}

func TestHandle_SwitchBotFailure_NotifyFailureDoesNotChangeResponse(t *testing.T) {
	t.Parallel()

	// Arrange
	loader := &fakeLoader{cfg: testConfig()}
	executor := &fakeSceneExecutor{err: errors.New("switchbot: boom")}
	notifier := &fakeNotifier{err: errors.New("line: boom")}
	var logBuf bytes.Buffer
	h := newTestHandler(loader, executor, notifier, &logBuf)

	// Act
	resp, err := h.Handle(context.Background(), requestWithHeader("x-lazy-home-token", testWakeToken))

	// Assert
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if resp.StatusCode != 502 {
		t.Errorf("StatusCode = %d, want 502", resp.StatusCode)
	}
}

func TestHandle_ConfigLoadFailure_WithLineCredentials(t *testing.T) {
	t.Parallel()

	// Arrange: SSM から LINE の認証情報だけは取れたが、他は失敗したケース。
	partial := config.Config{
		LineChannelAccessToken: testLineToken,
		LineUserID:             testLineUserID,
	}
	loader := &fakeLoader{cfg: partial, err: errors.New("config: boom")}
	executor := &fakeSceneExecutor{}
	notifier := &fakeNotifier{}
	var logBuf bytes.Buffer
	h := newTestHandler(loader, executor, notifier, &logBuf)

	// Act
	resp, err := h.Handle(context.Background(), requestWithHeader("x-lazy-home-token", testWakeToken))

	// Assert
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if resp.StatusCode != 500 {
		t.Errorf("StatusCode = %d, want 500", resp.StatusCode)
	}
	if got := decodeBody(t, resp.Body); got["error"] != "internal" {
		t.Errorf("body = %v, want error=internal", got)
	}
	if executor.calls != 0 {
		t.Errorf("SceneExecutor called %d times, want 0", executor.calls)
	}
	if notifier.callCount() != 1 {
		t.Fatalf("Notifier called %d times, want 1（LINE の設定は取れているので通知を試みる）", notifier.callCount())
	}
}

func TestHandle_ConfigLoadFailure_WithoutLineCredentials(t *testing.T) {
	t.Parallel()

	// Arrange: 何も取れなかったケース。
	loader := &fakeLoader{cfg: config.Config{}, err: errors.New("config: boom")}
	executor := &fakeSceneExecutor{}
	notifier := &fakeNotifier{}
	var logBuf bytes.Buffer
	h := newTestHandler(loader, executor, notifier, &logBuf)

	// Act
	resp, err := h.Handle(context.Background(), requestWithHeader("x-lazy-home-token", testWakeToken))

	// Assert
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if resp.StatusCode != 500 {
		t.Errorf("StatusCode = %d, want 500", resp.StatusCode)
	}
	if notifier.callCount() != 0 {
		t.Errorf("Notifier called %d times, want 0（LINE の設定が無いので通知は試みない）", notifier.callCount())
	}
}

func TestHandle_ConfigCache(t *testing.T) {
	t.Parallel()

	// Arrange
	loader := &fakeLoader{cfg: testConfig()}
	executor := &fakeSceneExecutor{}
	notifier := &fakeNotifier{}
	var logBuf bytes.Buffer
	h := newTestHandler(loader, executor, notifier, &logBuf)

	// Act
	_, _ = h.Handle(context.Background(), requestWithHeader("x-lazy-home-token", testWakeToken))
	_, _ = h.Handle(context.Background(), requestWithHeader("x-lazy-home-token", testWakeToken))

	// Assert
	if loader.callCount() != 1 {
		t.Errorf("Loader called %d times, want 1（成功した設定はキャッシュする）", loader.callCount())
	}
}

func TestHandle_ConfigCache_RetriesAfterFailure(t *testing.T) {
	t.Parallel()

	// Arrange
	loader := &fakeLoader{cfg: config.Config{}, err: errors.New("config: boom")}
	executor := &fakeSceneExecutor{}
	notifier := &fakeNotifier{}
	var logBuf bytes.Buffer
	h := newTestHandler(loader, executor, notifier, &logBuf)

	// Act
	_, _ = h.Handle(context.Background(), requestWithHeader("x-lazy-home-token", testWakeToken))
	_, _ = h.Handle(context.Background(), requestWithHeader("x-lazy-home-token", testWakeToken))

	// Assert
	if loader.callCount() != 2 {
		t.Errorf("Loader called %d times, want 2（失敗はキャッシュせず再試行する）", loader.callCount())
	}
}

func TestHandle_HeaderNameIsCaseInsensitive(t *testing.T) {
	t.Parallel()

	// Arrange
	loader := &fakeLoader{cfg: testConfig()}
	executor := &fakeSceneExecutor{}
	notifier := &fakeNotifier{}
	var logBuf bytes.Buffer
	h := newTestHandler(loader, executor, notifier, &logBuf)

	// Act
	resp, err := h.Handle(context.Background(), requestWithHeader("X-Lazy-Home-Token", testWakeToken))

	// Assert
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if resp.StatusCode != 200 {
		t.Errorf("StatusCode = %d, want 200", resp.StatusCode)
	}
}

// TestHandle_NoSecretsInLogs は、全パターンを通しても合言葉・token・secret がログに出ないことを確認する。
func TestHandle_NoSecretsInLogs(t *testing.T) {
	t.Parallel()

	secrets := []string{
		testWakeToken, testSBToken, testSBSecret, testLineToken, testWrongToken, testSceneID,
	}

	scenarios := []struct {
		name      string
		cfg       config.Config
		cfgErr    error
		execErr   error
		notifyErr error
		header    string
	}{
		{name: "success", cfg: testConfig(), header: testWakeToken},
		{name: "unauthorized-missing", cfg: testConfig(), header: ""},
		{name: "unauthorized-wrong", cfg: testConfig(), header: testWrongToken},
		{name: "switchbot-failure", cfg: testConfig(), execErr: errors.New("switchbot: boom"), header: testWakeToken},
		{name: "switchbot-failure-notify-failure", cfg: testConfig(), execErr: errors.New("switchbot: boom"), notifyErr: errors.New("line: boom"), header: testWakeToken},
		{name: "config-failure", cfg: config.Config{}, cfgErr: errors.New("config: boom"), header: testWakeToken},
		{name: "config-failure-with-line", cfg: config.Config{LineChannelAccessToken: testLineToken, LineUserID: testLineUserID}, cfgErr: errors.New("config: boom"), header: testWakeToken},
	}

	for _, sc := range scenarios {
		loader := &fakeLoader{cfg: sc.cfg, err: sc.cfgErr}
		executor := &fakeSceneExecutor{err: sc.execErr}
		notifier := &fakeNotifier{err: sc.notifyErr}
		var logBuf bytes.Buffer
		h := newTestHandler(loader, executor, notifier, &logBuf)

		_, _ = h.Handle(context.Background(), requestWithHeader("x-lazy-home-token", sc.header))

		logOutput := logBuf.String()
		for _, secret := range secrets {
			if secret == "" {
				continue
			}
			if strings.Contains(logOutput, secret) {
				t.Errorf("scenario %q: log output contains a secret value: %q", sc.name, logOutput)
			}
		}
	}
}

// TestHandle_NoSecretsInLogs_RealSwitchBotTransportError は、fake ではなく本物の
// switchbot.Client を使って通信エラー（502 経路）を発生させ、ログにシーン ID・
// token・secret が出ないことを確認する。fake の errors.New では
// *url.Error 由来の実際のエラー形状（URL にシーン ID を含む）を再現できないため、
// internal/switchbot のエラー整形（unwrapURLError）がハンドラ経由でも機能している
// ことをこのテストで確かめる。
func TestHandle_NoSecretsInLogs_RealSwitchBotTransportError(t *testing.T) {
	t.Parallel()

	// Arrange: サーバを閉じた直後の URL に接続させて通信エラーを発生させる。
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	closedURL := server.URL
	server.Close()

	cfg := testAirconConfig()
	loader := &fakeLoader{cfg: cfg}
	notifier := &fakeNotifier{}
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	h := NewHandler(
		loader,
		func(cfg config.Config) SwitchBot {
			return switchbot.NewClient(cfg.SwitchBotToken, cfg.SwitchBotSecret, switchbot.WithBaseURL(closedURL))
		},
		func(config.Config) Notifier { return notifier },
		logger,
	)

	// Act
	resp, err := h.Handle(context.Background(), requestWithHeader("x-lazy-home-token", testWakeToken))

	// Assert
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if resp.StatusCode != 502 {
		t.Fatalf("StatusCode = %d, want 502", resp.StatusCode)
	}

	logOutput := logBuf.String()
	for _, secret := range []string{testSceneID, testAirconID, testThermometerID, testSBToken, testSBSecret, closedURL} {
		if strings.Contains(logOutput, secret) {
			t.Errorf("log output contains a secret/URL value: %q (looked for %q)", logOutput, secret)
		}
	}
}

// TestHandle_ConcurrentCallsLoadConfigOnce は、複数 goroutine から同時に Handle を
// 呼んでもローダーが 1 回だけ呼ばれることを -race で確認する。
func TestHandle_ConcurrentCallsLoadConfigOnce(t *testing.T) {
	t.Parallel()

	// Arrange
	loader := &fakeLoader{cfg: testConfig()}
	executor := &fakeSceneExecutor{}
	notifier := &fakeNotifier{}
	var logBuf bytes.Buffer
	h := newTestHandler(loader, executor, notifier, &logBuf)

	const goroutines = 20
	var wg sync.WaitGroup
	wg.Add(goroutines)

	// Act
	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			_, _ = h.Handle(context.Background(), requestWithHeader("x-lazy-home-token", testWakeToken))
		}()
	}
	wg.Wait()

	// Assert
	if loader.callCount() != 1 {
		t.Errorf("Loader called %d times, want 1（同時呼び出しでも成功した設定は 1 回だけ読み込む）", loader.callCount())
	}
}

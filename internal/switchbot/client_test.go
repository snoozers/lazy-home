package switchbot

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const (
	// テスト専用のダミー値。本物の token / secret ではない。
	testToken  = "dummy-token-123"
	testSecret = "dummy-secret-xyz"
	testScene  = "scene-001"
)

func fixedClock(t time.Time) func() time.Time {
	return func() time.Time { return t }
}

func fixedNonce(nonce string) func() (string, error) {
	return func() (string, error) { return nonce, nil }
}

// TestExecuteScene_Headers はリクエストヘッダ4種（Authorization / t / sign / nonce）が
// 期待通りに付与されることを確認する。
func TestExecuteScene_Headers(t *testing.T) {
	t.Parallel()

	// Arrange
	fixedTime := time.UnixMilli(1700000000000)
	const nonce = "dummy-nonce-abc"
	wantSign := sign(testToken, testSecret, "1700000000000", nonce)

	var gotMethod, gotPath string
	var gotHeaders http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotHeaders = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"statusCode":100,"body":{},"message":"success"}`))
	}))
	defer server.Close()

	client := NewClient(testToken, testSecret,
		WithBaseURL(server.URL),
		WithClock(fixedClock(fixedTime)),
		WithNonce(fixedNonce(nonce)),
	)

	// Act
	err := client.ExecuteScene(context.Background(), testScene)

	// Assert
	if err != nil {
		t.Fatalf("ExecuteScene() error = %v, want nil", err)
	}
	if gotMethod != http.MethodPost {
		t.Errorf("method = %q, want %q", gotMethod, http.MethodPost)
	}
	if want := "/v1.1/scenes/" + testScene + "/execute"; gotPath != want {
		t.Errorf("path = %q, want %q", gotPath, want)
	}
	if got := gotHeaders.Get("Authorization"); got != testToken {
		t.Errorf("Authorization header = %q, want %q", got, testToken)
	}
	if got := gotHeaders.Get("t"); got != "1700000000000" {
		t.Errorf("t header = %q, want %q", got, "1700000000000")
	}
	if got := gotHeaders.Get("nonce"); got != nonce {
		t.Errorf("nonce header = %q, want %q", got, nonce)
	}
	if got := gotHeaders.Get("sign"); got != wantSign {
		t.Errorf("sign header = %q, want %q", got, wantSign)
	}
}

// TestExecuteScene_ResultHandling は成功・HTTP エラー・statusCode エラーの3系統を検証する。
func TestExecuteScene_ResultHandling(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		statusCode int
		body       string
		wantErr    bool
	}{
		"success": {
			statusCode: http.StatusOK,
			body:       `{"statusCode":100,"body":{},"message":"success"}`,
			wantErr:    false,
		},
		"http error": {
			statusCode: http.StatusInternalServerError,
			body:       `{"statusCode":100,"body":{},"message":"success"}`,
			wantErr:    true,
		},
		"statusCode error": {
			statusCode: http.StatusOK,
			body:       `{"statusCode":190,"body":{},"message":"scene not found"}`,
			wantErr:    true,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Arrange
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.statusCode)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			client := NewClient(testToken, testSecret,
				WithBaseURL(server.URL),
				WithClock(fixedClock(time.Now())),
				WithNonce(fixedNonce("nonce-value")),
			)

			// Act
			err := client.ExecuteScene(context.Background(), testScene)

			// Assert
			if (err != nil) != tc.wantErr {
				t.Fatalf("ExecuteScene() error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestExecuteScene_EmptySceneID(t *testing.T) {
	t.Parallel()

	// Arrange
	client := NewClient(testToken, testSecret)

	// Act
	err := client.ExecuteScene(context.Background(), "")

	// Assert
	if err == nil {
		t.Fatal("ExecuteScene() error = nil, want error for empty sceneID")
	}
}

func TestExecuteScene_TransportError(t *testing.T) {
	t.Parallel()

	// Arrange: サーバを閉じた直後の URL に接続させて通信エラーを発生させる
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	url := server.URL
	server.Close()

	client := NewClient(testToken, testSecret, WithBaseURL(url))

	// Act
	err := client.ExecuteScene(context.Background(), testScene)

	// Assert
	if err == nil {
		t.Fatal("ExecuteScene() error = nil, want transport error")
	}
	// *url.Error.Error() にはリクエスト URL（シーン ID を含む）が含まれるため、
	// エラー文にそのまま出ていないことを確認する（シーン ID は SecureString）。
	if strings.Contains(err.Error(), testScene) {
		t.Errorf("ExecuteScene() error = %q, must not contain sceneID %q", err.Error(), testScene)
	}
	if strings.Contains(err.Error(), url) {
		t.Errorf("ExecuteScene() error = %q, must not contain request URL %q", err.Error(), url)
	}
}

func TestExecuteScene_ContextCanceled(t *testing.T) {
	t.Parallel()

	// Arrange
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"statusCode":100,"body":{},"message":"success"}`))
	}))
	defer server.Close()

	client := NewClient(testToken, testSecret, WithBaseURL(server.URL))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// Act
	err := client.ExecuteScene(ctx, testScene)

	// Assert
	if err == nil {
		t.Fatal("ExecuteScene() error = nil, want context canceled error")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("ExecuteScene() error = %v, want wrapping context.Canceled", err)
	}
	if strings.Contains(err.Error(), testScene) {
		t.Errorf("ExecuteScene() error = %q, must not contain sceneID %q", err.Error(), testScene)
	}
	if strings.Contains(err.Error(), server.URL) {
		t.Errorf("ExecuteScene() error = %q, must not contain request URL %q", err.Error(), server.URL)
	}
}

func TestExecuteScene_InvalidJSONBody(t *testing.T) {
	t.Parallel()

	// Arrange
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("not json"))
	}))
	defer server.Close()

	client := NewClient(testToken, testSecret, WithBaseURL(server.URL))

	// Act
	err := client.ExecuteScene(context.Background(), testScene)

	// Assert
	if err == nil {
		t.Fatal("ExecuteScene() error = nil, want JSON decode error")
	}
}

func TestExecuteScene_NonceError(t *testing.T) {
	t.Parallel()

	// Arrange
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"statusCode":100,"body":{},"message":"success"}`))
	}))
	defer server.Close()

	wantErr := errors.New("nonce boom")
	client := NewClient(testToken, testSecret,
		WithBaseURL(server.URL),
		WithNonce(func() (string, error) { return "", wantErr }),
	)

	// Act
	err := client.ExecuteScene(context.Background(), testScene)

	// Assert
	if !errors.Is(err, wantErr) {
		t.Errorf("ExecuteScene() error = %v, want wrapping %v", err, wantErr)
	}
}

func TestNewClient_WithHTTPClient(t *testing.T) {
	t.Parallel()

	// Arrange
	var called bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"statusCode":100,"body":{},"message":"success"}`))
	}))
	defer server.Close()

	client := NewClient(testToken, testSecret,
		WithBaseURL(server.URL),
		WithHTTPClient(&http.Client{Timeout: 2 * time.Second}),
	)

	// Act
	err := client.ExecuteScene(context.Background(), testScene)

	// Assert
	if err != nil {
		t.Fatalf("ExecuteScene() error = %v, want nil", err)
	}
	if !called {
		t.Fatal("server was not called")
	}
}

// 応答 JSON の形を変に壊していないかの補助確認（他テストとの重複回避のため最小限）。
func TestSceneExecuteResponse_Decode(t *testing.T) {
	t.Parallel()

	// Arrange
	raw := []byte(`{"statusCode":100,"body":{},"message":"success"}`)
	var got sceneExecuteResponse

	// Act
	err := json.Unmarshal(raw, &got)

	// Assert
	if err != nil {
		t.Fatalf("Unmarshal() error = %v, want nil", err)
	}
	if got.StatusCode != 100 {
		t.Errorf("StatusCode = %d, want 100", got.StatusCode)
	}
}

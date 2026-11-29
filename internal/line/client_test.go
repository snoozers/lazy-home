package line

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	testChannelAccessToken = "test-channel-access-token-should-not-leak"
	testUserID             = "U1234567890"
)

// pushRequestBody は LINE Messaging API への push リクエストの本文の形。
type pushRequestBody struct {
	To       string `json:"to"`
	Messages []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"messages"`
}

func TestClient_PushText_SendsExpectedRequest(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		to   string
		text string
	}{
		{name: "ASCIIの本文", to: testUserID, text: "SwitchBot連携に失敗しました"},
		{name: "日本語と記号を含む本文", to: testUserID, text: "起床APIでエラー: タイムアウト (502)"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// Arrange
			var gotAuth, gotContentType string
			var gotBody pushRequestBody
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotAuth = r.Header.Get("Authorization")
				gotContentType = r.Header.Get("Content-Type")
				if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
					t.Fatalf("リクエスト本文のデコードに失敗しました: %v", err)
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{}`))
			}))
			defer server.Close()

			client := NewClient(testChannelAccessToken, WithBaseURL(server.URL))

			// Act
			err := client.PushText(context.Background(), tt.to, tt.text)

			// Assert
			if err != nil {
				t.Fatalf("PushText() がエラーを返しました: %v", err)
			}
			if want := "Bearer " + testChannelAccessToken; gotAuth != want {
				t.Errorf("Authorization ヘッダ = %q, want %q", gotAuth, want)
			}
			if gotContentType != "application/json" {
				t.Errorf("Content-Type ヘッダ = %q, want application/json", gotContentType)
			}
			if gotBody.To != tt.to {
				t.Errorf("to = %q, want %q", gotBody.To, tt.to)
			}
			if len(gotBody.Messages) != 1 {
				t.Fatalf("messages の件数 = %d, want 1", len(gotBody.Messages))
			}
			if gotBody.Messages[0].Type != "text" {
				t.Errorf("messages[0].type = %q, want text", gotBody.Messages[0].Type)
			}
			if gotBody.Messages[0].Text != tt.text {
				t.Errorf("messages[0].text = %q, want %q", gotBody.Messages[0].Text, tt.text)
			}
		})
	}
}

func TestClient_PushText_HTTPErrorStatus(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		statusCode int
		respBody   string
	}{
		{name: "400 Bad Request", statusCode: http.StatusBadRequest, respBody: `{"message":"invalid user id"}`},
		{name: "401 Unauthorized", statusCode: http.StatusUnauthorized, respBody: `{"message":"Authentication failed"}`},
		{name: "500 Internal Server Error", statusCode: http.StatusInternalServerError, respBody: `{"message":"internal error"}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// Arrange
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.statusCode)
				_, _ = w.Write([]byte(tt.respBody))
			}))
			defer server.Close()

			client := NewClient(testChannelAccessToken, WithBaseURL(server.URL))

			// Act
			err := client.PushText(context.Background(), testUserID, "通知本文")

			// Assert
			if err == nil {
				t.Fatal("PushText() はエラーを返すべきですが nil でした")
			}
			if strings.Contains(err.Error(), testChannelAccessToken) {
				t.Errorf("エラー文にチャネルアクセストークンが含まれています: %v", err)
			}
		})
	}
}

func TestClient_PushText_TransportError(t *testing.T) {
	t.Parallel()

	// Arrange: 存在しないアドレスに向けて通信エラーを起こす。
	client := NewClient(testChannelAccessToken, WithBaseURL("http://127.0.0.1:0"))

	// Act
	err := client.PushText(context.Background(), testUserID, "通知本文")

	// Assert
	if err == nil {
		t.Fatal("PushText() はエラーを返すべきですが nil でした")
	}
	if strings.Contains(err.Error(), testChannelAccessToken) {
		t.Errorf("エラー文にチャネルアクセストークンが含まれています: %v", err)
	}
}

func TestClient_PushText_ContextCanceled(t *testing.T) {
	t.Parallel()

	// Arrange
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()

	client := NewClient(testChannelAccessToken, WithBaseURL(server.URL))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// Act
	err := client.PushText(ctx, testUserID, "通知本文")

	// Assert
	if err == nil {
		t.Fatal("PushText() はエラーを返すべきですが nil でした")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled を含む", err)
	}
}

func TestClient_PushText_ValidatesInput(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		to   string
		text string
	}{
		{name: "toが空", to: "", text: "本文"},
		{name: "textが空", to: testUserID, text: ""},
		{name: "textが上限を超える", to: testUserID, text: strings.Repeat("あ", maxTextRunes+1)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// Arrange
			var called bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				w.WriteHeader(http.StatusOK)
			}))
			defer server.Close()

			client := NewClient(testChannelAccessToken, WithBaseURL(server.URL))

			// Act
			err := client.PushText(context.Background(), tt.to, tt.text)

			// Assert
			if err == nil {
				t.Fatal("PushText() はエラーを返すべきですが nil でした")
			}
			if called {
				t.Error("入力検証エラー時は HTTP リクエストを送信すべきではありません")
			}
		})
	}
}

func TestClient_PushText_TextAtExactLimit(t *testing.T) {
	t.Parallel()

	// Arrange: ちょうど上限文字数は許可される。
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()

	client := NewClient(testChannelAccessToken, WithBaseURL(server.URL))
	text := strings.Repeat("a", maxTextRunes)

	// Act
	err := client.PushText(context.Background(), testUserID, text)

	// Assert
	if err != nil {
		t.Fatalf("PushText() がエラーを返しました: %v", err)
	}
}

func TestNewClient_WithHTTPClient(t *testing.T) {
	t.Parallel()

	// Arrange
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()

	client := NewClient(testChannelAccessToken, WithBaseURL(server.URL), WithHTTPClient(server.Client()))

	// Act
	err := client.PushText(context.Background(), testUserID, "本文")

	// Assert
	if err != nil {
		t.Fatalf("PushText() がエラーを返しました: %v", err)
	}
}

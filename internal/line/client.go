// Package line は LINE Messaging API の push メッセージを送るクライアントを提供する。
package line

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
	"unicode/utf8"
)

const (
	// defaultBaseURL は LINE Messaging API のエンドポイントのベース URL。
	defaultBaseURL = "https://api.line.me"
	// pushMessagePath は push メッセージ送信の API パス。
	pushMessagePath = "/v2/bot/message/push"
	// defaultTimeout は既定の HTTP クライアントのタイムアウト。
	defaultTimeout = 10 * time.Second
	// maxTextRunes は LINE のテキストメッセージの最大文字数（ルーン数）。
	maxTextRunes = 5000
	// maxErrorBodyBytes は HTTP エラー時に読み取る応答本文の最大バイト数。
	maxErrorBodyBytes = 1024
)

// httpDoer は *http.Client が満たす最小限のインターフェース。テストでの差し替えに使う。
type httpDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Client は LINE Messaging API の push メッセージクライアント。
type Client struct {
	channelAccessToken string
	baseURL            string
	httpClient         httpDoer
}

// Option は Client の構築時の任意設定。
type Option func(*Client)

// WithBaseURL は API のベース URL を上書きする（テスト用）。
func WithBaseURL(baseURL string) Option {
	return func(c *Client) {
		c.baseURL = baseURL
	}
}

// WithHTTPClient は内部で使う HTTP クライアントを上書きする（テスト用）。
func WithHTTPClient(httpClient httpDoer) Option {
	return func(c *Client) {
		c.httpClient = httpClient
	}
}

// NewClient は LINE Messaging API の push メッセージクライアントを作る。
func NewClient(channelAccessToken string, opts ...Option) *Client {
	c := &Client{
		channelAccessToken: channelAccessToken,
		baseURL:            defaultBaseURL,
		httpClient: &http.Client{
			Timeout: defaultTimeout,
		},
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// pushMessage は LINE のテキストメッセージ 1 件。
type pushMessage struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// pushRequest は push メッセージ API のリクエスト本文。
type pushRequest struct {
	To       string        `json:"to"`
	Messages []pushMessage `json:"messages"`
}

// errorResponse は LINE API のエラー応答の一部（message フィールドだけ使う）。
type errorResponse struct {
	Message string `json:"message"`
}

// PushText は宛先ユーザーにテキストメッセージを push 送信する。
func (c *Client) PushText(ctx context.Context, to, text string) error {
	if err := validatePushText(to, text); err != nil {
		return err
	}

	body, err := json.Marshal(pushRequest{
		To: to,
		Messages: []pushMessage{
			{Type: "text", Text: text},
		},
	})
	if err != nil {
		return fmt.Errorf("line: リクエスト本文の組み立てに失敗しました: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+pushMessagePath, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("line: リクエストの作成に失敗しました: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.channelAccessToken)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("line: リクエストの送信に失敗しました: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("line: push メッセージの送信に失敗しました（status=%d）: %s", resp.StatusCode, readErrorMessage(resp.Body))
	}

	return nil
}

// validatePushText は PushText への入力を検証する。
func validatePushText(to, text string) error {
	if to == "" {
		return errors.New("line: to を指定してください")
	}
	if text == "" {
		return errors.New("line: text を指定してください")
	}
	if n := utf8.RuneCountInString(text); n > maxTextRunes {
		return fmt.Errorf("line: text は %d 文字以内にしてください（現在 %d 文字）", maxTextRunes, n)
	}
	return nil
}

// readErrorMessage は HTTP エラー応答の本文から message を短く取り出す。
// 取り出せない場合は空文字を返す（トークンなど機微な情報を含めないため、本文はそのまま出さない）。
func readErrorMessage(body io.Reader) string {
	limited := io.LimitReader(body, maxErrorBodyBytes)
	data, err := io.ReadAll(limited)
	if err != nil {
		return ""
	}
	var parsed errorResponse
	if err := json.Unmarshal(data, &parsed); err != nil {
		return ""
	}
	return parsed.Message
}

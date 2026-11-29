package switchbot

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const (
	// defaultBaseURL は SwitchBot API v1.1 のベース URL。
	defaultBaseURL = "https://api.switch-bot.com"

	// defaultTimeout は既定の HTTP クライアントのタイムアウト。
	defaultTimeout = 10 * time.Second

	// maxResponseBodyBytes は応答本文の読み込み上限（想定外の巨大応答からの保護）。
	maxResponseBodyBytes = 1 << 20 // 1 MiB

	// successStatusCode は SwitchBot API が成功を表す本文中の statusCode。
	successStatusCode = 100

	// nonceByteLength は nonce 生成に使う乱数バイト長。
	nonceByteLength = 16
)

// httpDoer は *http.Client が満たす最小限のインターフェース。テストでの差し替えに使う。
type httpDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Client は SwitchBot API v1.1 を呼び出すクライアント。
type Client struct {
	token      string
	secret     string
	baseURL    string
	httpClient httpDoer
	now        func() time.Time
	newNonce   func() (string, error)
}

// Option は Client の生成時に既定値を上書きする関数。
type Option func(*Client)

// WithBaseURL は API のベース URL を差し替える（テスト用）。
func WithBaseURL(baseURL string) Option {
	return func(c *Client) { c.baseURL = baseURL }
}

// WithHTTPClient は内部で使う HTTP クライアントを差し替える（テスト用）。
func WithHTTPClient(httpClient httpDoer) Option {
	return func(c *Client) { c.httpClient = httpClient }
}

// WithClock は現在時刻の取得方法を差し替える（テスト用）。
func WithClock(now func() time.Time) Option {
	return func(c *Client) { c.now = now }
}

// WithNonce は nonce の生成方法を差し替える（テスト用）。
func WithNonce(newNonce func() (string, error)) Option {
	return func(c *Client) { c.newNonce = newNonce }
}

// NewClient は SwitchBot API v1.1 用のクライアントを生成する。
func NewClient(token, secret string, opts ...Option) *Client {
	c := &Client{
		token:   token,
		secret:  secret,
		baseURL: defaultBaseURL,
		httpClient: &http.Client{
			Timeout: defaultTimeout,
		},
		now:      time.Now,
		newNonce: defaultNonce,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// sceneExecuteResponse は POST /v1.1/scenes/{sceneId}/execute の応答本文。
type sceneExecuteResponse struct {
	StatusCode int             `json:"statusCode"`
	Body       json.RawMessage `json:"body"`
	Message    string          `json:"message"`
}

// ExecuteScene は指定したシーン ID を実行する。
// HTTP エラー（2xx 以外）と、応答本文の statusCode が 100 以外の場合にエラーを返す。
func (c *Client) ExecuteScene(ctx context.Context, sceneID string) error {
	if sceneID == "" {
		return fmt.Errorf("switchbot: sceneID must not be empty")
	}

	req, err := c.newExecuteSceneRequest(ctx, sceneID)
	if err != nil {
		return fmt.Errorf("switchbot: failed to build request: %w", err)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("switchbot: request failed: %w", unwrapURLError(err))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("switchbot: unexpected HTTP status %d", resp.StatusCode)
	}

	var decoded sceneExecuteResponse
	limited := io.LimitReader(resp.Body, maxResponseBodyBytes)
	if err := json.NewDecoder(limited).Decode(&decoded); err != nil {
		return fmt.Errorf("switchbot: failed to decode response body: %w", err)
	}

	if decoded.StatusCode != successStatusCode {
		return fmt.Errorf("switchbot: scene execution failed with statusCode %d (%s)", decoded.StatusCode, decoded.Message)
	}

	return nil
}

func (c *Client) newExecuteSceneRequest(ctx context.Context, sceneID string) (*http.Request, error) {
	nonce, err := c.newNonce()
	if err != nil {
		return nil, fmt.Errorf("failed to generate nonce: %w", err)
	}

	t := strconv.FormatInt(c.now().UnixMilli(), 10)
	reqURL := c.baseURL + "/v1.1/scenes/" + url.PathEscape(sceneID) + "/execute"

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", c.token)
	req.Header.Set("t", t)
	req.Header.Set("nonce", nonce)
	req.Header.Set("sign", sign(c.token, c.secret, t, nonce))

	return req, nil
}

// unwrapURLError は *url.Error をそのまま使わず、内側のエラーだけを取り出す。
// *url.Error.Error() はリクエスト URL（シーン ID を含む）を含むため、
// ログ等にそのまま出すとシーン ID（SecureString で保管する値）が漏れてしまう。
// errors.Is / errors.As の挙動は内側のエラーを引き継ぐため壊れない。
func unwrapURLError(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}

// defaultNonce は crypto/rand を使って毎回新しい nonce を生成する。
func defaultNonce() (string, error) {
	buf := make([]byte, nonceByteLength)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("failed to read random bytes: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

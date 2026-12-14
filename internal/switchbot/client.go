package switchbot

import (
	"bytes"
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

// apiResponse は SwitchBot API v1.1 の応答本文の共通の形。
type apiResponse struct {
	StatusCode int             `json:"statusCode"`
	Body       json.RawMessage `json:"body"`
	Message    string          `json:"message"`
}

// ExecuteScene は指定したシーン ID を実行する（POST /v1.1/scenes/{sceneId}/execute）。
// HTTP エラー（2xx 以外）と、応答本文の statusCode が 100 以外の場合にエラーを返す。
func (c *Client) ExecuteScene(ctx context.Context, sceneID string) error {
	if sceneID == "" {
		return fmt.Errorf("switchbot: sceneID must not be empty")
	}

	if _, err := c.call(ctx, http.MethodPost, "/v1.1/scenes/"+url.PathEscape(sceneID)+"/execute", nil); err != nil {
		return fmt.Errorf("switchbot: scene execution failed: %w", err)
	}
	return nil
}

// deviceStatusBody は GET /v1.1/devices/{deviceId}/status の応答の body のうち、使う項目だけ。
// ハブ2・ハブ3・温湿度計は temperature（摂氏）と humidity（%）を返す。
type deviceStatusBody struct {
	Temperature *float64 `json:"temperature"`
	Humidity    *int     `json:"humidity"`
}

// Climate は室温と湿度。湿度を返さない機器では HumidityKnown が false になる。
type Climate struct {
	Celsius         float64
	HumidityPercent int
	HumidityKnown   bool
}

// Climate は温度を測れる機器（ハブ2・ハブ3・温湿度計など）の現在の温度と湿度を返す。
// 応答に temperature が無い機器ではエラーを返す。
func (c *Client) Climate(ctx context.Context, deviceID string) (Climate, error) {
	if deviceID == "" {
		return Climate{}, fmt.Errorf("switchbot: deviceID must not be empty")
	}

	body, err := c.call(ctx, http.MethodGet, "/v1.1/devices/"+url.PathEscape(deviceID)+"/status", nil)
	if err != nil {
		return Climate{}, fmt.Errorf("switchbot: failed to get device status: %w", err)
	}

	var status deviceStatusBody
	if err := json.Unmarshal(body, &status); err != nil {
		return Climate{}, fmt.Errorf("switchbot: failed to decode device status: %w", err)
	}
	if status.Temperature == nil {
		return Climate{}, fmt.Errorf("switchbot: device status has no temperature")
	}

	climate := Climate{Celsius: *status.Temperature}
	if status.Humidity != nil {
		climate.HumidityPercent = *status.Humidity
		climate.HumidityKnown = true
	}
	return climate, nil
}

// AirConditionerMode はエアコン（赤外線リモコン）の setAll に渡す運転モード。
type AirConditionerMode int

// 運転モードの値は SwitchBot API v1.1 の仕様（Virtual infrared remote devices の setAll）による。
const (
	AirConditionerModeCool AirConditionerMode = 2
	AirConditionerModeHeat AirConditionerMode = 5
)

// AirConditionerFanAuto は setAll の風量「自動」。
const AirConditionerFanAuto = 1

// commandRequest は POST /v1.1/devices/{deviceId}/commands の本文。
type commandRequest struct {
	CommandType string `json:"commandType"`
	Command     string `json:"command"`
	Parameter   string `json:"parameter"`
}

// TurnOnAirConditioner はエアコン（赤外線リモコン）を、指定した運転モード・設定温度・風量自動でつける。
// 赤外線は送りっぱなしなので、成功してもエアコンが実際についたかまでは分からない。
func (c *Client) TurnOnAirConditioner(ctx context.Context, deviceID string, mode AirConditionerMode, temperature int) error {
	if deviceID == "" {
		return fmt.Errorf("switchbot: deviceID must not be empty")
	}

	req := commandRequest{
		CommandType: "command",
		Command:     "setAll",
		Parameter:   fmt.Sprintf("%d,%d,%d,on", temperature, mode, AirConditionerFanAuto),
	}
	if _, err := c.call(ctx, http.MethodPost, "/v1.1/devices/"+url.PathEscape(deviceID)+"/commands", req); err != nil {
		return fmt.Errorf("switchbot: air conditioner command failed: %w", err)
	}
	return nil
}

// call は署名付きのリクエストを送り、応答本文の body を返す。
// HTTP エラー（2xx 以外）と、応答本文の statusCode が 100 以外の場合にエラーを返す。
func (c *Client) call(ctx context.Context, method, path string, payload any) (json.RawMessage, error) {
	req, err := c.newRequest(ctx, method, path, payload)
	if err != nil {
		return nil, fmt.Errorf("failed to build request: %w", err)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", unwrapURLError(err))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}

	var decoded apiResponse
	limited := io.LimitReader(resp.Body, maxResponseBodyBytes)
	if err := json.NewDecoder(limited).Decode(&decoded); err != nil {
		return nil, fmt.Errorf("failed to decode response body: %w", err)
	}

	if decoded.StatusCode != successStatusCode {
		return nil, fmt.Errorf("statusCode %d (%s)", decoded.StatusCode, decoded.Message)
	}

	return decoded.Body, nil
}

func (c *Client) newRequest(ctx context.Context, method, path string, payload any) (*http.Request, error) {
	nonce, err := c.newNonce()
	if err != nil {
		return nil, fmt.Errorf("failed to generate nonce: %w", err)
	}

	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("failed to encode request body: %w", err)
		}
		body = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return nil, err
	}

	t := strconv.FormatInt(c.now().UnixMilli(), 10)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", c.token)
	req.Header.Set("t", t)
	req.Header.Set("nonce", nonce)
	req.Header.Set("sign", sign(c.token, c.secret, t, nonce))

	return req, nil
}

// unwrapURLError は *url.Error をそのまま使わず、内側のエラーだけを取り出す。
// *url.Error.Error() はリクエスト URL（シーン ID・デバイス ID を含む）を含むため、
// ログ等にそのまま出すと ID（SecureString で保管する値）が漏れてしまう。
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

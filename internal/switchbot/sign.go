// Package switchbot は SwitchBot API v1.1 を呼び出すクライアントを提供する。
package switchbot

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
)

// sign は SwitchBot API v1.1 が要求する署名を計算する。
// 署名方式: base64(HMAC-SHA256(key=secret, msg=token + t + nonce))
func sign(token, secret, t, nonce string) string {
	message := token + t + nonce
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(message))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

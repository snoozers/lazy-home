// Package httpapi は HTTP API（API Gateway）から呼ばれる Lambda に共通の、ヘッダ・合言葉・応答の扱いをまとめる。
package httpapi

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"strings"

	"github.com/aws/aws-lambda-go/events"
)

// TokenHeader は合言葉を受け取るリクエストヘッダ名。大文字小文字は区別しない。
const TokenHeader = "x-lazy-home-token" //nolint:gosec // ヘッダ名であり秘密の値そのものではない

// HeaderValue はヘッダ名の大文字小文字を区別せずに値を取り出す。
func HeaderValue(headers map[string]string, name string) string {
	for k, v := range headers {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

// SecretsMatch は合言葉を定数時間で比較する。長さの違いも漏らさないよう、
// 比較前に固定長（SHA-256）へ変換する。
func SecretsMatch(provided, expected string) bool {
	providedHash := sha256.Sum256([]byte(provided))
	expectedHash := sha256.Sum256([]byte(expected))
	return subtle.ConstantTimeCompare(providedHash[:], expectedHash[:]) == 1
}

// JSONResponse は本文を JSON にして応答を組み立てる。呼び出し元は文字列や単純な構造体だけを渡すため
// 実運用でマーシャルが失敗することはないが、万一失敗した場合でも空の JSON オブジェクトを返す（panic させない）。
func JSONResponse(statusCode int, body any) events.APIGatewayV2HTTPResponse {
	encoded, err := json.Marshal(body)
	if err != nil {
		encoded = []byte("{}")
	}
	return events.APIGatewayV2HTTPResponse{
		StatusCode: statusCode,
		Headers:    map[string]string{"Content-Type": "application/json"},
		Body:       string(encoded),
	}
}

// ErrorResponse は {"error": code} の応答を組み立てる。
func ErrorResponse(statusCode int, code string) events.APIGatewayV2HTTPResponse {
	return JSONResponse(statusCode, map[string]string{"error": code})
}

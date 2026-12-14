package httpapi

import (
	"math"
	"net/http"
	"testing"
)

func TestHeaderValue_IsCaseInsensitive(t *testing.T) {
	t.Parallel()

	headers := map[string]string{"X-Lazy-Home-Token": "v"}
	if got := HeaderValue(headers, TokenHeader); got != "v" {
		t.Errorf("HeaderValue() = %q, want v", got)
	}
	if got := HeaderValue(headers, "missing"); got != "" {
		t.Errorf("HeaderValue(missing) = %q, want empty", got)
	}
}

func TestSecretsMatch(t *testing.T) {
	t.Parallel()

	if !SecretsMatch("abc", "abc") {
		t.Error("same values should match")
	}
	for _, other := range []string{"abd", "ab", "abcd", ""} {
		if SecretsMatch(other, "abc") {
			t.Errorf("SecretsMatch(%q, abc) = true, want false", other)
		}
	}
}

func TestJSONResponse(t *testing.T) {
	t.Parallel()

	resp := ErrorResponse(http.StatusBadRequest, "bad_request")
	if resp.StatusCode != http.StatusBadRequest || resp.Body != `{"error":"bad_request"}` || resp.Headers["Content-Type"] != "application/json" {
		t.Errorf("ErrorResponse() = %+v", resp)
	}

	// マーシャルできない値でも panic せず空のオブジェクトを返す。
	if got := JSONResponse(http.StatusOK, math.Inf(1)).Body; got != "{}" {
		t.Errorf("JSONResponse(Inf).Body = %q, want {}", got)
	}
}

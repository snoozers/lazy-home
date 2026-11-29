package switchbot

import "testing"

func TestSign(t *testing.T) {
	t.Parallel()

	// Arrange
	// 既知値はシェルで独立に計算した: printf '%s' "${token}${t}${nonce}" | openssl dgst -sha256 -hmac "$secret" -binary | base64
	// token=dummy-token-123 t=1700000000000 nonce=dummy-nonce-abc secret=dummy-secret-xyz
	const (
		token   = "dummy-token-123"
		secret  = "dummy-secret-xyz"
		ts      = "1700000000000"
		nonce   = "dummy-nonce-abc"
		wantSig = "8XjV1KDWE+AWArtR3bBbEE8SjnEfBVifVVkLRWR0cdg="
	)

	// Act
	got := sign(token, secret, ts, nonce)

	// Assert
	if got != wantSig {
		t.Fatalf("sign() = %q, want %q", got, wantSig)
	}
}

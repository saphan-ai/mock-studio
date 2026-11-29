package oauth2mock

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// signingKey is the ES256 (ECDSA P-256) key a mock makes when it starts. It lives in memory only: nothing writes it
// to a file, a log or an event, and a new start makes a new key.
type signingKey struct {
	priv *ecdsa.PrivateKey
	kid  string
}

func newSigningKey() (*signingKey, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("the signing key could not be generated: %w", err)
	}
	sum := sha256.Sum256(append(priv.PublicKey.X.Bytes(), priv.PublicKey.Y.Bytes()...))
	return &signingKey{priv: priv, kid: hex.EncodeToString(sum[:8])}, nil
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// fixed32 left-pads a big-endian integer to the 32 bytes a P-256 coordinate or signature half occupies.
func fixed32(b []byte) []byte {
	out := make([]byte, 32)
	copy(out[32-len(b):], b)
	return out
}

// jwks is the RFC 7517 key set holding the public half.
func (k *signingKey) jwks() map[string]any {
	pub := k.priv.PublicKey
	return map[string]any{"keys": []any{map[string]any{
		"kty": "EC", "crv": "P-256", "alg": "ES256", "use": "sig", "kid": k.kid,
		"x": b64(fixed32(pub.X.Bytes())), "y": b64(fixed32(pub.Y.Bytes())),
	}}}
}

// sign returns the compact JWT (RFC 7515, RFC 7519) of the claims.
func (k *signingKey) sign(claims map[string]any) (string, error) {
	hdr, err := json.Marshal(map[string]string{"alg": "ES256", "typ": "at+jwt", "kid": k.kid})
	if err != nil {
		return "", err
	}
	pl, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	input := b64(hdr) + "." + b64(pl)
	digest := sha256.Sum256([]byte(input))
	r, s, err := ecdsa.Sign(rand.Reader, k.priv, digest[:])
	if err != nil {
		return "", err
	}
	return input + "." + b64(append(fixed32(r.Bytes()), fixed32(s.Bytes())...)), nil
}

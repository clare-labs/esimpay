package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type Claims struct {
	Issuer   string `json:"iss"`
	Subject  string `json:"sub"`
	IssuedAt int64  `json:"iat"`
	Expires  int64  `json:"exp"`
}

var b64 = base64.RawURLEncoding

const header = `{"alg":"HS256","typ":"JWT"}`

// Sign returns a compact HS256 JWT.
func Sign(secret []byte, c Claims) string {
	payload, _ := json.Marshal(c)
	unsigned := b64.EncodeToString([]byte(header)) + "." + b64.EncodeToString(payload)
	return unsigned + "." + b64.EncodeToString(mac(secret, unsigned))
}

// Verify checks an HS256 JWT's signature and expiry and returns its claims. Any other alg is rejected.
func Verify(secret []byte, token string, now time.Time) (Claims, error) {
	var c Claims
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return c, errors.New("token is not a JWT")
	}
	h, err := b64.DecodeString(parts[0])
	if err != nil {
		return c, errors.New("token header is not base64url")
	}
	var hdr struct {
		Alg string `json:"alg"`
	}
	if err := json.Unmarshal(h, &hdr); err != nil || hdr.Alg != "HS256" {
		return c, errors.New("token alg must be HS256")
	}
	sig, err := b64.DecodeString(parts[2])
	if err != nil || !hmac.Equal(sig, mac(secret, parts[0]+"."+parts[1])) {
		return c, errors.New("token signature is invalid")
	}
	payload, err := b64.DecodeString(parts[1])
	if err != nil || json.Unmarshal(payload, &c) != nil {
		return c, errors.New("token payload is not valid JSON")
	}
	if now.Unix() >= c.Expires {
		return c, errors.New("token has expired; sign in again")
	}
	return c, nil
}

func mac(secret []byte, s string) []byte {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(s))
	return m.Sum(nil)
}

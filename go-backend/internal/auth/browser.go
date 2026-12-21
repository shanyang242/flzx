package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"time"
)

const (
	BrowserCookie   = "__Host-flzx"
	BrowserHeader   = "X-FLZX-Browser"
	BrowserLifetime = 24 * time.Hour
	AdminIdle       = 30 * time.Minute
)

func OpaqueID() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Only the keyed digest is persisted. Device IDs are independent public handles.
func SessionDigest(value, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("flzx/session/v1\x00" + value))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func CookieDigest(r *http.Request, secret string) string {
	cookies := r.CookiesNamed(BrowserCookie)
	if len(cookies) != 1 || len(cookies[0].Value) != 43 {
		return ""
	}
	return SessionDigest(cookies[0].Value, secret)
}

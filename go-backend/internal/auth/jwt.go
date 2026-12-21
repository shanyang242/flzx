package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

const (
	algorithm      = "HmacSHA256"
	expireTime     = 7 * 24 * time.Hour
	maxTokenLength = 4096
)

type Claims struct {
	// SessionHash is populated only by server-side browser authentication.
	SessionHash       string `json:"-"`
	Audience          string `json:"aud"`
	Sub               string `json:"sub"`
	Iat               int64  `json:"iat"`
	IatMs             int64  `json:"iat_ms"`
	Exp               int64  `json:"exp"`
	User              string `json:"user"`
	Name              string `json:"name"`
	RoleID            int    `json:"role_id"`
	CredentialVersion *int64 `json:"pwd_v,omitempty"`
}

// Sessions issued before version binding expire under the original timestamp rule.
func (c Claims) MatchesCredentialVersion(version int64) bool {
	if c.CredentialVersion == nil {
		return c.IatMs > version
	}
	return *c.CredentialVersion == version
}

type tokenHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
}

func GenerateToken(userID int64, username string, roleID int, secret string) (string, error) {
	return GenerateTokenAt(userID, username, roleID, secret, time.Now())
}

func GenerateTokenAt(userID int64, username string, roleID int, secret string, now time.Time) (string, error) {
	return generateTokenAt(userID, username, roleID, secret, now, nil)
}

func GenerateSessionToken(userID int64, username string, roleID int, secret string, version int64) (string, error) {
	return generateTokenAt(userID, username, roleID, secret, time.Now(), &version)
}

func generateTokenAt(userID int64, username string, roleID int, secret string, now time.Time, version *int64) (string, error) {
	header := tokenHeader{Alg: algorithm, Typ: "JWT"}
	claims := Claims{
		Audience:          "flzx-api-v2",
		Sub:               strconv.FormatInt(userID, 10),
		Iat:               now.Unix(),
		IatMs:             now.UnixMilli(),
		Exp:               now.Add(expireTime).Unix(),
		User:              username,
		Name:              username,
		RoleID:            roleID,
		CredentialVersion: version,
	}

	headerPart, err := encodeJSON(header)
	if err != nil {
		return "", err
	}
	payloadPart, err := encodeJSON(claims)
	if err != nil {
		return "", err
	}
	sig := sign(headerPart+"."+payloadPart, secret)

	token := headerPart + "." + payloadPart + "." + sig
	if len(token) > maxTokenLength {
		return "", errors.New("token exceeds length limit")
	}
	return token, nil
}

func ValidateToken(token, secret string) (Claims, bool) {
	claims, err := ParseClaims(token, secret)
	if err != nil {
		return Claims{}, false
	}
	return claims, true
}

func ParseClaims(token, secret string) (Claims, error) {
	if len(token) == 0 || len(token) > maxTokenLength {
		return Claims{}, errors.New("invalid token")
	}
	parts := splitToken(token)
	if len(parts) != 3 {
		return Claims{}, errors.New("invalid token")
	}

	signedContent := parts[0] + "." + parts[1]
	expected := sign(signedContent, secret)
	if !hmac.Equal([]byte(expected), []byte(parts[2])) {
		return Claims{}, errors.New("invalid signature")
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return Claims{}, err
	}

	var claims Claims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return Claims{}, err
	}

	if claims.Audience != "flzx-api-v2" || claims.Exp <= time.Now().Unix() {
		return Claims{}, errors.New("token expired")
	}

	return claims, nil
}

func splitToken(token string) []string {
	if strings.Count(token, ".") != 2 {
		return nil
	}
	return strings.Split(token, ".")
}

func encodeJSON(v interface{}) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func sign(content, secret string) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(content))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

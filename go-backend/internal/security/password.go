package security

import (
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

const MaxUsernameRunes = 100

func ValidUsername(name string) bool {
	return strings.TrimSpace(name) != "" && utf8.ValidString(name) && utf8.RuneCountInString(name) <= MaxUsernameRunes
}

func HashPassword(plain string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(plain), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

func VerifyPassword(storedHash, plain string) bool {
	if !strings.HasPrefix(storedHash, "$2") {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(storedHash), []byte(plain)) == nil
}

// dummyBcryptHash is a valid cost-10 bcrypt hash used to equalize login
// verification latency when the requested username does not exist.
var dummyBcryptHash = []byte("$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy")

func DummyVerifyPassword(plain string) {
	_ = bcrypt.CompareHashAndPassword(dummyBcryptHash, []byte(plain))
}

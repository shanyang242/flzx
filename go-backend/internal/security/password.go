package security

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

const (
	MaxUsernameRunes = 100
	MinPasswordRunes = 6
	MaxPasswordBytes = 72
)

var (
	ErrPasswordInvalidUTF8 = errors.New("密码包含无效字符")
	ErrPasswordBlank       = errors.New("密码不能为空")
	ErrPasswordTooShort    = errors.New("密码长度不能少于 6 个字符")
	ErrPasswordTooLong     = errors.New("密码长度不能超过 72 个字节")
)

func ValidUsername(name string) bool {
	return strings.TrimSpace(name) != "" && utf8.ValidString(name) && utf8.RuneCountInString(name) <= MaxUsernameRunes
}

func ValidateNewPassword(plain string) error {
	if !utf8.ValidString(plain) {
		return ErrPasswordInvalidUTF8
	}
	// Also reject U+FEFF, which browsers trim as whitespace at login.
	if strings.TrimFunc(plain, func(r rune) bool { return unicode.IsSpace(r) || r == '\uFEFF' }) == "" {
		return ErrPasswordBlank
	}
	if utf8.RuneCountInString(plain) < MinPasswordRunes {
		return ErrPasswordTooShort
	}
	if len(plain) > MaxPasswordBytes {
		return ErrPasswordTooLong
	}
	return nil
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

package security

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"strconv"
	"strings"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

// Use a context-specific key and authenticate the account ID. Ciphertexts
// cannot be moved between accounts. Back up the master secret with the DB.
func factorCipher(master string) (cipher.AEAD, error) {
	return purposeCipher(master, "FLZX/TOTP/v1")
}
func purposeCipher(master, purpose string) (cipher.AEAD, error) {
	key, err := hkdf.Key(sha256.New, []byte(master), nil, purpose, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func SealFactor(master string, uid int64, secret string) ([]byte, error) {
	aead, err := factorCipher(master)
	if err != nil {
		return nil, err
	}
	return aead.Seal(nil, nil, []byte(secret), []byte(strconv.FormatInt(uid, 10))), nil
}

func OpenFactor(master string, uid int64, data []byte) (string, error) {
	aead, err := factorCipher(master)
	if err != nil {
		return "", err
	}
	b, err := aead.Open(nil, nil, data, []byte(strconv.FormatInt(uid, 10)))
	return string(b), err
}

// Return the actual matching step so that skew tolerance cannot enable replay.
func TOTPStep(secret, code string, now time.Time) (int64, bool) {
	if len(code) != 6 {
		return 0, false
	}
	for _, delta := range []int{0, -1, 1} {
		at := now.Add(time.Duration(delta) * 30 * time.Second)
		ok, err := totp.ValidateCustom(code, secret, at, totp.ValidateOpts{Period: 30, Skew: 0, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
		if err == nil && ok {
			return at.Unix() / 30, true
		}
	}
	return 0, false
}

func RecoveryDigest(code string) string {
	sum := sha256.Sum256([]byte(strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(code), "-", ""))))
	return hex.EncodeToString(sum[:])
}

func NewRecoveryCodes() (codes, digests []string) {
	for range 10 {
		buf := make([]byte, 15)
		rand.Read(buf)
		v := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buf)
		code := strings.Join([]string{v[:6], v[6:12], v[12:18], v[18:]}, "-")
		codes = append(codes, code)
		digests = append(digests, RecoveryDigest(code))
	}
	return codes, digests
}

package security

import (
	"github.com/pquerna/otp/totp"
	"testing"
	"time"
)

func TestTOTPKeyBindingAndClock(t *testing.T) {
	key, err := totp.Generate(totp.GenerateOpts{Issuer: "FLZX", AccountName: "unit"})
	if err != nil {
		t.Fatal(err)
	}
	wrapped, err := SealFactor("test-master", 42, key.Secret())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = OpenFactor("test-master", 43, wrapped); err == nil {
		t.Fatal("wrong account decrypted")
	}
	if _, err = OpenFactor("rotated", 42, wrapped); err == nil {
		t.Fatal("wrong key decrypted")
	}
	plain, err := OpenFactor("test-master", 42, wrapped)
	if err != nil || plain != key.Secret() {
		t.Fatal("factor did not round trip")
	}
	now := time.Unix(1730000040, 0)
	for _, delta := range []int64{-1, 0, 1} {
		at := now.Add(time.Duration(delta) * 30 * time.Second)
		code, err := totp.GenerateCode(plain, at)
		if err != nil {
			t.Fatal(err)
		}
		step, ok := TOTPStep(plain, code, now)
		if !ok || step != at.Unix()/30 {
			t.Fatalf("step at %d not matched", delta)
		}
	}
}

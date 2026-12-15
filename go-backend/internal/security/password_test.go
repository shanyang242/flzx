package security

import (
	"strings"
	"testing"
)

func TestHashPasswordProducesBcrypt(t *testing.T) {
	hash, err := HashPassword("admin_user")
	if err != nil {
		t.Fatalf("HashPassword() error = %v", err)
	}
	if len(hash) < 50 || !strings.HasPrefix(hash, "$2") {
		t.Fatalf("expected bcrypt hash, got %q", hash)
	}
	if !VerifyPassword(hash, "admin_user") {
		t.Fatalf("VerifyPassword() = false, want true")
	}
	if VerifyPassword(hash, "wrong_password") {
		t.Fatalf("VerifyPassword() = true for wrong password, want false")
	}
}

func TestVerifyPasswordRejectsNonBcryptHash(t *testing.T) {
	if VerifyPassword("3c85cdebade1c51cf64ca9f3c09d182d", "admin_user") {
		t.Fatal("VerifyPassword() accepted legacy MD5 hash, want false")
	}
}

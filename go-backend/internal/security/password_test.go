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

func TestValidateNewPassword(t *testing.T) {
	cases := []struct {
		name    string
		pwd     string
		wantErr error
	}{
		{"blank", "      ", ErrPasswordBlank},
		{"unicode_blank", "\t\u3000\u00a0\u0085\ufeff ", ErrPasswordBlank},
		{"surrounding_spaces", " pass ", nil},
		{"five_ascii", "12345", ErrPasswordTooShort},
		{"two_hanzi_six_bytes", "你好", ErrPasswordTooShort},
		{"five_hanzi", "你好世界啊", ErrPasswordTooShort},
		{"five_emoji", "😀😁😂🤣😃", ErrPasswordTooShort},
		{"six_ascii", "123456", nil},
		{"six_hanzi", "你好世界测试", nil},
		{"six_emoji", "😀😁😂🤣😃😄", nil},
		{"seventy_two_ascii", strings.Repeat("a", 72), nil},
		{"twenty_four_hanzi_72_bytes", strings.Repeat("中", 24), nil},
		{"eighteen_emoji_72_bytes", strings.Repeat("😀", 18), nil},
		{"seventy_three_ascii", strings.Repeat("a", 73), ErrPasswordTooLong},
		{"twenty_five_hanzi_75_bytes", strings.Repeat("中", 25), ErrPasswordTooLong},
		{"nineteen_emoji_76_bytes", strings.Repeat("😀", 19), ErrPasswordTooLong},
		{"invalid_utf8", string([]byte{0xff, 0xfe, 'a', 'b', 'c', 'd', 'e', 'f'}), ErrPasswordInvalidUTF8},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateNewPassword(tc.pwd); err != tc.wantErr {
				t.Fatalf("ValidateNewPassword(%q) = %v, want %v", tc.pwd, err, tc.wantErr)
			}
		})
	}
}

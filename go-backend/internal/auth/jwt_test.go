package auth

import (
	"strings"
	"testing"
	"time"
)

func TestParseClaimsRejectsOversizedTokenFast(t *testing.T) {
	huge := strings.Repeat("a", 64*1024) + "." + strings.Repeat("b", 64*1024) + "." + strings.Repeat("c", 64*1024)
	start := time.Now()
	if _, err := ParseClaims(huge, "secret"); err == nil {
		t.Fatal("expected oversized token to be rejected")
	}
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("oversized token took too long to reject: %v", elapsed)
	}
}

func TestParseClaimsRoundTripAndMalformedDots(t *testing.T) {
	tok, err := GenerateToken(7, "alice", 1, "jwt-secret")
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}
	claims, err := ParseClaims(tok, "jwt-secret")
	if err != nil {
		t.Fatalf("ParseClaims: %v", err)
	}
	if claims.Sub != "7" || claims.User != "alice" || claims.RoleID != 1 {
		t.Fatalf("unexpected claims: %+v", claims)
	}
	for _, bad := range []string{"", "a.b", "a.b.c.d", tok + ".extra"} {
		if _, err := ParseClaims(bad, "jwt-secret"); err == nil {
			t.Fatalf("expected malformed token %q to fail", bad)
		}
	}
}

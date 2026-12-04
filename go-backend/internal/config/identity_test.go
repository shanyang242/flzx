package config

import "testing"

func TestIdentityEnvPrefersNewNameIncludingEmptyValue(t *testing.T) {
	t.Setenv("FLYX_TEST_SETTING", "https://old.example")
	if got := IdentityEnv("FLZX_TEST_SETTING", "FLYX_TEST_SETTING"); got != "https://old.example" {
		t.Fatalf("legacy fallback = %q", got)
	}
	t.Setenv("FLZX_TEST_SETTING", "https://new.example")
	if got := IdentityEnv("FLZX_TEST_SETTING", "FLYX_TEST_SETTING"); got != "https://new.example" {
		t.Fatalf("new value = %q", got)
	}
	t.Setenv("FLZX_TEST_SETTING", "")
	if got := IdentityEnv("FLZX_TEST_SETTING", "FLYX_TEST_SETTING"); got != "" {
		t.Fatalf("explicit empty value must override legacy configuration, got %q", got)
	}
}

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadConfigAcceptsTLSAndBareAddresses(t *testing.T) {
	validAddrs := []string{
		"https://panel.example.com",
		"https://panel.example.com:8443",
		"https://panel.example.com:443/prefix?from=test",
		"HTTPS://panel.example.com:443",
		"wss://panel.example.com",
		"wss://panel.example.com:443",
		"WSS://panel.example.com:8443/system-info",
		"https://[2001:db8::1]:443",
		"wss://[::1]:8443",
		"https://[::1]",
		"panel.example.com:443",
		"panel.example.com",
		"localhost:8443",
		"http.example.com:443",
		"ws.example.com:443",
		"192.0.2.1:443",
		"192.0.2.1",
		"[2001:db8::1]:443",
		"[2001:db8::1]",
		"[::1]:6365",
		"[::1]",
		"2001:db8::1",
		"::1",
		"fe80::1",
		"  https://panel.example.com:443  ",
	}

	for _, addr := range validAddrs {
		t.Run(addr, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			content := `{"addr":"` + addr + `","secret":"node-secret-value"}`
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}

			cfg, err := LoadConfig(path)
			if err != nil {
				t.Fatalf("LoadConfig(%q) unexpected error: %v", addr, err)
			}
			want := strings.TrimSpace(addr)
			if cfg.Addr != want {
				t.Fatalf("LoadConfig(%q).Addr = %q, want %q", addr, cfg.Addr, want)
			}
			if cfg.Secret != "node-secret-value" {
				t.Fatalf("LoadConfig(%q).Secret = %q, want node-secret-value", addr, cfg.Secret)
			}
		})
	}
}

func TestLoadConfigRejectsCleartextAndInvalidSchemes(t *testing.T) {
	invalidAddrs := []string{
		"",
		"   ",
		"http://panel.example.com:6365",
		"HTTP://panel.example.com:6365",
		"ws://panel.example.com:6365",
		"WS://panel.example.com:6365",
		"http://[2001:db8::1]:6365",
		"ws://[::1]:6365",
		"ftp://panel.example.com:21",
		"tcp://panel.example.com:443",
		"file:///etc/passwd",
		"://panel.example.com:443",
		"http:panel.example.com:6365",
		"ws:panel.example.com:6365",
		"http:/panel.example.com",
		"ws:/panel.example.com",
		"ftp:panel.example.com",
		"https:panel.example.com",
		"mailto:admin@example.com",
		"javascript:alert(1)",
		"https://",
		"wss://",
		"https://:443",
		"https://panel.example.com:",
		"https://panel.example.com:70000",
		"https://[192.0.2.1]:443",
		"//panel.example.com:443",
		"panel.example.com:0",
		"panel.example.com:65536",
		"panel.example.com:abc",
		"[192.0.2.1]:443",
		"[not-an-ip]:443",
		"https://panel.example.com extra",
	}

	for _, addr := range invalidAddrs {
		t.Run(addr, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			content := `{"addr":"` + addr + `","secret":"top-secret-token"}`
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}

			cfg, err := LoadConfig(path)
			if err == nil {
				t.Fatalf("LoadConfig(%q) succeeded with %+v, want error", addr, cfg)
			}
			if strings.Contains(err.Error(), "top-secret-token") {
				t.Fatalf("LoadConfig(%q) leaked secret in error: %v", addr, err)
			}
		})
	}
}

func TestLoadConfigHandlesMissingAndMalformedFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.json")
	if _, err := LoadConfig(missing); err == nil {
		t.Fatal("LoadConfig() succeeded for missing file, want error")
	}

	malformed := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(malformed, []byte(`{"addr":`), 0o600); err != nil {
		t.Fatalf("write malformed config: %v", err)
	}
	if _, err := LoadConfig(malformed); err == nil {
		t.Fatal("LoadConfig() succeeded for malformed JSON, want error")
	}
}

func TestApplyEnvConfigRejectsCleartextWithoutOverwritingExisting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	original := "{\n  \"addr\": \"https://panel.example.com:443\",\n  \"secret\": \"keep-me\"\n}"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatalf("write existing config: %v", err)
	}

	t.Setenv("FLZX_AGENT_ADDR", "http://panel.example.com:6365")
	t.Setenv("FLZX_AGENT_SECRET", "new-secret")

	if err := ApplyEnvConfig(path); err == nil {
		t.Fatal("ApplyEnvConfig() accepted http:// address, want error")
	}

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config after rejected ApplyEnvConfig: %v", err)
	}
	if string(after) != original {
		t.Fatalf("existing config was modified on rejected env addr: got %q, want %q", string(after), original)
	}
}

func TestApplyEnvConfigWritesValidAddrAndSecret(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("FLZX_AGENT_ADDR", "[2001:db8::1]:8443")
	t.Setenv("FLZX_AGENT_SECRET", "env-secret")

	if err := ApplyEnvConfig(path); err != nil {
		t.Fatalf("ApplyEnvConfig() unexpected error: %v", err)
	}

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig() unexpected error: %v", err)
	}
	if cfg.Addr != "[2001:db8::1]:8443" || cfg.Secret != "env-secret" {
		t.Fatalf("LoadConfig() = %+v, want addr=[2001:db8::1]:8443 secret=env-secret", cfg)
	}
	if envSecret := os.Getenv("FLZX_AGENT_SECRET"); envSecret != "" {
		t.Fatalf("expected FLZX_AGENT_SECRET to be unset after ApplyEnvConfig, got %q", envSecret)
	}
}

func TestLoadConfigRejectsEmptySecret(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"addr":"https://panel.example.com:443","secret":"   "}`), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("expected LoadConfig to reject empty secret")
	}
}

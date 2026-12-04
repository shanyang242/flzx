package repo

import (
	"path/filepath"
	"testing"
)

func TestConfigPolicy(t *testing.T) {
	tests := []struct {
		name string
		key  string
		want ConfigAccessPolicy
	}{
		{name: "app_name is public", key: "app_name", want: ConfigAccessPublic},
		{name: "app_logo is public", key: "app_logo", want: ConfigAccessPublic},
		{name: "app_favicon is public", key: "app_favicon", want: ConfigAccessPublic},
		{name: "app_bg_image is public", key: "app_bg_image", want: ConfigAccessPublic},
		{name: "app_bg_image_light is public", key: "app_bg_image_light", want: ConfigAccessPublic},
		{name: "app_bg_image_dark is public", key: "app_bg_image_dark", want: ConfigAccessPublic},
		{name: "cloudflare_site_key is public", key: "cloudflare_site_key", want: ConfigAccessPublic},
		{name: "is_commercial is public", key: "is_commercial", want: ConfigAccessPublic},
		{name: "hide_footer_brand is public", key: "hide_footer_brand", want: ConfigAccessPublic},
		{name: "jwt_secret is sensitive", key: "jwt_secret", want: ConfigAccessSensitive},
		{name: "license_key is sensitive", key: "license_key", want: ConfigAccessSensitive},
		{name: "cloudflare_secret_key is sensitive", key: "cloudflare_secret_key", want: ConfigAccessSensitive},
		{name: "trimmed public key is public", key: "  APP_NAME  ", want: ConfigAccessPublic},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := PolicyForConfig(tt.key); got != tt.want {
				t.Fatalf("PolicyForConfig(%q) = %v, want %v", tt.key, got, tt.want)
			}
		})
	}
}

func TestConfigPolicyHelpers(t *testing.T) {
	publicKeys := []string{"app_name", "app_logo", "app_favicon", "app_bg_image", "app_bg_image_light", "app_bg_image_dark", "cloudflare_site_key", "is_commercial", "hide_footer_brand"}
	for _, key := range publicKeys {
		if !IsPublicConfigKey(key) {
			t.Fatalf("expected %q to be public", key)
		}
	}

	sensitiveKeys := []string{"jwt_secret", "license_key", "license_expiry", "license_machine_id", "machine_fingerprint", "cloudflare_secret_key"}
	for _, key := range sensitiveKeys {
		if !IsSensitiveConfigKey(key) {
			t.Fatalf("expected %q to be sensitive", key)
		}
	}

	input := map[string]string{
		"app_name":              "FLZX",
		"license_key":           "secret-license",
		"cloudflare_secret_key": "secret-cloudflare",
		"jwt_secret":            "secret-jwt",
		"cloudflare_site_key":   "site-key",
	}
	filtered := FilterSensitiveConfigs(input)
	if len(filtered) != 2 {
		t.Fatalf("expected 2 public configs, got %d", len(filtered))
	}
	if filtered["app_name"] != "FLZX" || filtered["cloudflare_site_key"] != "site-key" {
		t.Fatalf("unexpected filtered configs: %+v", filtered)
	}
	if _, ok := filtered["jwt_secret"]; ok {
		t.Fatal("expected jwt_secret to be filtered out")
	}
	if _, ok := filtered["license_key"]; ok {
		t.Fatal("expected license_key to be filtered out")
	}
	if _, ok := filtered["cloudflare_secret_key"]; ok {
		t.Fatal("expected cloudflare_secret_key to be filtered out")
	}
}

func TestSystemManagedConfigKeys(t *testing.T) {
	for _, key := range []string{"license_key", "license_expiry", "license_machine_id", "is_commercial", "machine_fingerprint"} {
		if !IsSystemManagedConfigKey(key) {
			t.Fatalf("expected %s to be system managed", key)
		}
	}
	for _, key := range []string{"jwt_secret", "cloudflare_secret_key", "app_name"} {
		if IsSystemManagedConfigKey(key) {
			t.Fatalf("did not expect %s to be system managed", key)
		}
	}
}

func TestIsLegacyPanelGithubMirrorURL(t *testing.T) {
	legacy := []string{
		"https://panel.example.com/api/v1/open_api/gh",
		"http://198.51.100.10:6365/api/v1/open_api/gh/",
		"panel.example.com:6365/api/v1/open_api/gh",
		"https://panel.example.com/subpath/api/v1/open_api/gh",
		"https://panel.example.com/API/V1/OPEN_API/GH?x=1",
	}
	for _, raw := range legacy {
		if !IsLegacyPanelGithubMirrorURL(raw) {
			t.Errorf("expected %q to be detected as legacy panel mirror", raw)
		}
	}

	valid := []string{
		"",
		"https://gcode.hostcentral.cc",
		"https://ghproxy.net/",
		"https://mirror.example.com/gh",
	}
	for _, raw := range valid {
		if IsLegacyPanelGithubMirrorURL(raw) {
			t.Errorf("did not expect %q to be treated as legacy panel mirror", raw)
		}
	}
}

func TestOpenMigratesLegacyPanelGithubMirrorConfig(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy-gh-mirror.db")
	r, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.UpsertConfig("github_proxy_url", "https://panel.example.com:6365/api/v1/open_api/gh", 1); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	cfg, err := reopened.GetConfigByName("github_proxy_url")
	if err != nil {
		t.Fatal(err)
	}
	if cfg == nil || cfg.Value != "" {
		t.Fatalf("expected legacy panel mirror github_proxy_url to be cleared, got %+v", cfg)
	}

	// Non-legacy custom proxies must remain untouched on subsequent restarts.
	custom := "https://custom-proxy.example.com"
	if err := reopened.UpsertConfig("github_proxy_url", custom, 2); err != nil {
		t.Fatal(err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}

	reopened2, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened2.Close()

	cfg2, err := reopened2.GetConfigByName("github_proxy_url")
	if err != nil {
		t.Fatal(err)
	}
	if cfg2 == nil || cfg2.Value != custom {
		t.Fatalf("expected custom github_proxy_url %q to be preserved, got %+v", custom, cfg2)
	}
}

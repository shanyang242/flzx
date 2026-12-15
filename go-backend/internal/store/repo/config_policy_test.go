package repo

import "testing"

func TestConfigPolicyHelpers(t *testing.T) {
	publicKeys := []string{
		"app_name",
		"  APP_NAME  ",
		"app_logo",
		"app_favicon",
		"app_bg_image",
		"app_bg_image_light",
		"app_bg_image_dark",
		"cloudflare_site_key",
		"hide_footer_brand",
	}
	for _, key := range publicKeys {
		if !IsPublicConfigKey(key) {
			t.Fatalf("expected %q to be public", key)
		}
		if !IsUserReadableConfigKey(key) {
			t.Fatalf("expected public key %q to be user readable", key)
		}
	}

	if !IsUserReadableConfigKey("forward_compact_mode") {
		t.Fatal("expected forward_compact_mode to be user readable")
	}
	for _, key := range []string{"ip", "captcha_enabled", "jwt_secret", "cloudflare_secret_key"} {
		if IsUserReadableConfigKey(key) {
			t.Fatalf("did not expect %q to be user readable", key)
		}
	}

	sensitiveKeys := []string{"jwt_secret", "cloudflare_secret_key"}
	for _, key := range sensitiveKeys {
		if !IsSensitiveConfigKey(key) {
			t.Fatalf("expected %q to be sensitive", key)
		}
	}

	input := map[string]string{
		"app_name":              "FLZX",
		"cloudflare_secret_key": "secret-cloudflare",
		"jwt_secret":            "secret-jwt",
		"cloudflare_site_key":   "site-key",
	}
	filtered := FilterSensitiveConfigs(input)
	if len(filtered) != 2 {
		t.Fatalf("expected 2 non-sensitive configs, got %d", len(filtered))
	}
	if filtered["app_name"] != "FLZX" || filtered["cloudflare_site_key"] != "site-key" {
		t.Fatalf("unexpected filtered configs: %+v", filtered)
	}
	if _, ok := filtered["jwt_secret"]; ok {
		t.Fatal("expected jwt_secret to be filtered out")
	}
	if _, ok := filtered["cloudflare_secret_key"]; ok {
		t.Fatal("expected cloudflare_secret_key to be filtered out")
	}
}

package repo

import (
	"net/url"
	"strings"
)

type ConfigAccessPolicy string

const (
	ConfigAccessPublic    ConfigAccessPolicy = "public"
	ConfigAccessSensitive ConfigAccessPolicy = "sensitive"
)

var publicConfigKeys = map[string]struct{}{
	"app_name":            {},
	"app_logo":            {},
	"app_favicon":         {},
	"app_bg_image":        {},
	"app_bg_image_light":  {},
	"app_bg_image_dark":   {},
	"cloudflare_site_key": {},
	"is_commercial":       {},
	"hide_footer_brand":   {},
}

// userReadableConfigKeys enumerates the non-public keys a logged-in non-admin
// user may read via /api/v1/config/get. Everything else is admin-only.
var userReadableConfigKeys = map[string]struct{}{
	"forward_compact_mode": {},
}

var sensitiveConfigKeys = map[string]struct{}{
	"jwt_secret":            {},
	"license_key":           {},
	"license_expiry":        {},
	"license_machine_id":    {},
	"machine_fingerprint":   {},
	"cloudflare_secret_key": {},
	"node_sub_token":        {},
	"github_oauth_secret":   {},
	// Legacy notification credentials remain sensitive if present in an older database.
	"notify_telegram_bot_token": {},
	"notify_webhook_url":        {},
	// Legacy Gist credentials remain protected.
	"gist_token":    {},
	"gist_password": {},
	// A stored upstream release token must stay hidden.
	"github_token": {},
}

var systemManagedConfigKeys = map[string]struct{}{
	"license_key":         {},
	"license_expiry":      {},
	"license_machine_id":  {},
	"is_commercial":       {},
	"machine_fingerprint": {},
	"node_sub_token":      {},
	// Block legacy Gist settings from generic config writes.
	"gist_token":          {},
	"gist_password":       {},
	"gist_id":             {},
	"gist_interval_hours": {},
	"gist_last_at":        {},
	"gist_last_upload":    {},
	"gist_last_error":     {},
	"gist_last_hash":      {},
	// Legacy release token: never exposed or writable through generic config.
	"github_token": {},
}

func PolicyForConfig(name string) ConfigAccessPolicy {
	if IsPublicConfigKey(name) {
		return ConfigAccessPublic
	}
	if IsSensitiveConfigKey(name) {
		return ConfigAccessSensitive
	}
	return ConfigAccessSensitive
}

func IsPublicConfigKey(name string) bool {
	_, ok := publicConfigKeys[normalizeConfigKey(name)]
	return ok
}

func IsUserReadableConfigKey(name string) bool {
	key := normalizeConfigKey(name)
	if _, ok := publicConfigKeys[key]; ok {
		return true
	}
	_, ok := userReadableConfigKeys[key]
	return ok
}

func IsSensitiveConfigKey(name string) bool {
	_, ok := sensitiveConfigKeys[normalizeConfigKey(name)]
	return ok
}

func IsSystemManagedConfigKey(name string) bool {
	_, ok := systemManagedConfigKeys[normalizeConfigKey(name)]
	return ok
}

func FilterSensitiveConfigs(in map[string]string) map[string]string {
	if len(in) == 0 {
		return map[string]string{}
	}
	out := make(map[string]string, len(in))
	for name, value := range in {
		if IsSensitiveConfigKey(name) {
			continue
		}
		out[name] = value
	}
	return out
}

func normalizeConfigKey(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// IsLegacyPanelGithubMirrorURL reports whether raw points to the removed
// built-in panel GitHub mirror endpoint (/api/v1/open_api/gh).
func IsLegacyPanelGithubMirrorURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false
	}
	candidate := trimmed
	if !strings.Contains(candidate, "://") {
		candidate = "https://" + candidate
	}
	u, err := url.Parse(candidate)
	if err != nil {
		return false
	}
	p := strings.ToLower(strings.TrimRight(u.Path, "/"))
	return p == "/api/v1/open_api/gh" ||
		strings.HasSuffix(p, "/api/v1/open_api/gh") ||
		strings.Contains(p, "/api/v1/open_api/gh/")
}

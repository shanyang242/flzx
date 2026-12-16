package repo

import "strings"

var publicConfigKeys = map[string]struct{}{
	"app_name":            {},
	"app_logo":            {},
	"app_favicon":         {},
	"app_bg_image":        {},
	"app_bg_image_light":  {},
	"app_bg_image_dark":   {},
	"cloudflare_site_key": {},
	"hide_footer_brand":   {},
}

// userReadableConfigKeys enumerates the non-public keys a logged-in non-admin
// user may read via /api/v1/config/get. Everything else is admin-only.
var userReadableConfigKeys = map[string]struct{}{
	"forward_compact_mode": {},
}

var sensitiveConfigKeys = map[string]struct{}{
	"jwt_secret":            {},
	"cloudflare_secret_key": {},
}

// Configuration is an allowlist. Removed keys must remain inaccessible even
// if an upgraded database still contains their old values.
func IsPanelConfigKey(name string) bool {
	switch normalizeConfigKey(name) {
	case "ip", "captcha_enabled", "forward_group_order_map", "forward_group_collapsed_map":
		return true
	}
	return IsUserReadableConfigKey(name) || IsSensitiveConfigKey(name)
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

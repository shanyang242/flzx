package config

import (
	"fmt"
	"net/netip"
	"os"
	"strings"
)

type Config struct {
	Addr           string
	DBType         string
	DBPath         string
	DatabaseURL    string
	JWTSecret      string
	LogDir         string
	TrustedProxies string
	AllowedOrigins string
}

func FromEnv() Config {
	return Config{
		Addr:           getEnv("SERVER_ADDR", ":6365"),
		DBType:         getEnv("DB_TYPE", "sqlite"),
		DBPath:         getEnv("DB_PATH", "/app/data/flzx.db"),
		DatabaseURL:    getEnv("DATABASE_URL", ""),
		JWTSecret:      getEnv("JWT_SECRET", ""),
		LogDir:         getEnv("LOG_DIR", "/app/logs"),
		TrustedProxies: os.Getenv("FLZX_TRUSTED_PROXIES"),
		AllowedOrigins: os.Getenv("FLZX_ALLOWED_ORIGINS"),
	}
}

// No proxy is trusted unless configured by the operator.
func (cfg Config) TrustedProxyPrefixes() ([]netip.Prefix, error) {
	var prefixes []netip.Prefix
	if strings.TrimSpace(cfg.TrustedProxies) == "" {
		return nil, nil
	}
	for _, item := range strings.Split(cfg.TrustedProxies, ",") {
		raw := strings.TrimSpace(item)
		if ip, err := netip.ParseAddr(raw); err == nil && ip.Zone() == "" {
			ip = ip.Unmap()
			prefixes = append(prefixes, netip.PrefixFrom(ip, ip.BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(raw)
		if err != nil || p.Bits() == 0 || p.Addr().Is4In6() {
			return nil, fmt.Errorf("FLZX_TRUSTED_PROXIES 中的代理地址或网段无效: %q", raw)
		}
		prefixes = append(prefixes, p.Masked())
	}
	return prefixes, nil
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

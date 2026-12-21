package middleware

import (
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"go-backend/internal/http/response"
)

// OriginPolicy allows same-origin browsers and explicitly configured frontends.
// Clients without an Origin (including the Agent) still authenticate normally.
type OriginPolicy struct {
	allowed []string
	trusted []netip.Prefix
}

func NewOriginPolicy(raw string, trusted []netip.Prefix) (OriginPolicy, error) {
	p := OriginPolicy{trusted: trusted}
	if strings.TrimSpace(raw) == "" {
		return p, nil
	}
	for item := range strings.SplitSeq(raw, ",") {
		origin := strings.TrimSuffix(strings.TrimSpace(item), "/")
		u, err := url.Parse(origin)
		// A serialized origin contains only the scheme and authority.
		if err != nil || origin != "https://"+u.Host || u.Hostname() == "" ||
			strings.Contains(u.Host, "*") || strings.HasSuffix(u.Host, ":") {
			return OriginPolicy{}, errors.New("FLZX_ALLOWED_ORIGINS 必须是逗号分隔的 HTTPS 来源")
		}
		if port := u.Port(); port != "" {
			if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
				return OriginPolicy{}, fmt.Errorf("FLZX_ALLOWED_ORIGINS 端口无效: %q", port)
			}
		}
		p.allowed = append(p.allowed, strings.TrimSuffix(strings.ToLower(origin), ":443"))
	}
	return p, nil
}

func (p OriginPolicy) Allows(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		return true
	}
	if len(origins) != 1 {
		return false
	}
	origin := strings.ToLower(origins[0])
	if slices.Contains(p.allowed, origin) {
		return true
	}
	host := strings.ToLower(r.Host)
	if r.TLS != nil || p.forwardedHTTPS(r) {
		return origin == "https://"+strings.TrimSuffix(host, ":443")
	}
	return origin == "http://"+strings.TrimSuffix(host, ":80")
}

func (p OriginPolicy) forwardedHTTPS(r *http.Request) bool {
	if r.Header.Get("X-Forwarded-Proto") != "https" {
		return false
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	return err == nil && slices.ContainsFunc(p.trusted, func(prefix netip.Prefix) bool {
		return prefix.Contains(peer.Addr().Unmap())
	})
}

func (p OriginPolicy) CORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Origin")
		if !p.Allows(r) {
			response.WriteJSONStatus(w, http.StatusForbidden, response.Err(403, "不允许此请求来源"))
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key, X-FLZX-Browser")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Expose-Headers", "Authorization")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

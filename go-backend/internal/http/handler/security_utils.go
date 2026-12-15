package handler

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"go-backend/internal/store/model"
)

// DisableSafeRemoteAddrCheckForTesting allows bypassing the safety check during integration tests.
var DisableSafeRemoteAddrCheckForTesting = false

// splitRemoteParts splits a multi-address string by commas and newlines.
func splitRemoteParts(addr string) []string {
	addr = strings.ReplaceAll(addr, "\n", ",")
	addr = strings.ReplaceAll(addr, "\r", ",")
	parts := strings.Split(addr, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func lookupForwardIPs(host string) ([]net.IP, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return net.DefaultResolver.LookupIP(ctx, "ip", host)
}

func resolveSafeRemoteAddr(addr string, lookup func(string) ([]net.IP, error)) (string, error) {
	if DisableSafeRemoteAddrCheckForTesting {
		return addr, nil
	}
	parts := splitRemoteParts(addr)
	if len(parts) == 0 {
		return "", fmt.Errorf("目标地址不能为空")
	}
	var targets []string
	seen := make(map[string]bool)
	for _, part := range parts {
		host, port, err := net.SplitHostPort(part)
		if err != nil || host == "" {
			return "", fmt.Errorf("目标地址格式错误，应为主机:端口")
		}
		portNumber, err := strconv.Atoi(port)
		if err != nil || portNumber < 1 || portNumber > 65535 {
			return "", fmt.Errorf("目标端口必须在 1-65535 范围内")
		}
		var ips []net.IP
		if ip := net.ParseIP(host); ip != nil {
			ips = []net.IP{ip}
		} else {
			ips, err = lookup(host)
			if err != nil || len(ips) == 0 {
				return "", fmt.Errorf("无法解析目标地址 %q", host)
			}
		}
		start := len(targets)
		for _, ip := range ips {
			if !isPublicForwardIP(ip) {
				return "", fmt.Errorf("普通用户的目标地址 %q 不允许指向本机、内网或特殊用途地址", part)
			}
			target := net.JoinHostPort(ip.String(), strconv.Itoa(portNumber))
			if !seen[target] {
				targets = append(targets, target)
				seen[target] = true
			}
		}
		// DNS answer order is unstable. Keep the caller's target order and
		// sort only the addresses contributed by this particular target.
		slices.Sort(targets[start:])
	}
	return strings.Join(targets, ","), nil
}

func isPublicForwardIP(ip net.IP) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		return v4[0] != 0 && v4[0] < 224 && !(v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127)
	}
	return true
}

// Preserve the user's domain in the database, but send only checked IPs to the
// forwarding engine. This also checks old rules during redeploy and diagnosis.
func (h *Handler) prepareForwardForRuntime(forward *forwardRecord) (*forwardRecord, error) {
	user, err := h.repo.GetUserByID(forward.UserID)
	if err != nil {
		return nil, err
	}
	return prepareForwardForRuntimeWithOwner(forward, user, lookupForwardIPs)
}

func prepareForwardForRuntimeWithOwner(forward *forwardRecord, owner *model.User, lookup func(string) ([]net.IP, error)) (*forwardRecord, error) {
	if owner == nil {
		return nil, fmt.Errorf("转发所属用户不存在")
	}
	if owner.RoleID == 0 {
		return forward, nil
	}
	if lookup == nil {
		lookup = lookupForwardIPs
	}
	remote, err := resolveSafeRemoteAddr(forward.RemoteAddr, lookup)
	if err != nil {
		return nil, err
	}
	copy := *forward
	copy.RemoteAddr = remote
	return &copy, nil
}

func validateListenIP(addr string) error {
	if addr == "" {
		return nil
	}
	if _, err := netip.ParseAddr(strings.Trim(addr, "[]")); err != nil {
		return fmt.Errorf("监听 IP %q 必须是 IP 地址，不能包含端口", addr)
	}
	return nil
}

// Old database rows may still contain host:port. Never let that embedded port
// override the allocated, range-checked forward_port.port.
func forwardListenAddr(addr string, port int) string {
	addr = strings.TrimSpace(addr)
	if host, _, err := net.SplitHostPort(addr); err == nil {
		addr = host
	}
	return net.JoinHostPort(strings.Trim(addr, "[]"), strconv.Itoa(port))
}

// IsValidNodeAddress ensures the address is strictly a host or host:port.
// It explicitly denies schemes (http://, https://), paths (/...), and query params (?).
func IsValidNodeAddress(addr string) error {
	addr = strings.TrimSpace(addr)
	if strings.Contains(addr, "://") {
		return fmt.Errorf("address must not contain scheme (e.g. http://)")
	}
	if strings.ContainsAny(addr, "/?") {
		return fmt.Errorf("address must not contain path or query parameters")
	}
	// A bare IPv6 literal contains multiple colons, so net.SplitHostPort treats
	// it as a malformed host:port pair. Accept IP literals before attempting
	// host:port parsing; netip also handles scoped IPv6 addresses.
	if _, err := netip.ParseAddr(addr); err == nil {
		return nil
	}

	_, _, err := net.SplitHostPort(addr)
	if err != nil {
		if !strings.Contains(err.Error(), "missing port in address") {
			return fmt.Errorf("invalid address format")
		}
	}
	return nil
}

package handler

import (
	"context"
	"errors"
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

const (
	maxForwardRemoteAddrLen = 2048
	maxForwardRemoteTargets = 20
	maxForwardResolvedIPs   = 64
)

var blockedForwardPrefixes = []netip.Prefix{
	// IPv4 special-purpose ranges (documentation ranges 192.0.2.0/24,
	// 198.51.100.0/24, 203.0.113.0/24 remain allowed for test compatibility).
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
	// IPv6 special-purpose, loopback, NAT64, IPv4-compatible/translated,
	// Teredo, 6to4, ULA, link-local, deprecated site-local, and multicast.
	netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("::ffff:0:0/96"),
	netip.MustParsePrefix("::ffff:0:0:0/96"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("2001:2::/48"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("fec0::/10"),
	netip.MustParsePrefix("ff00::/8"),
}

func validateForwardRemoteAddrBounds(addr string) error {
	if len(addr) > maxForwardRemoteAddrLen {
		return fmt.Errorf("目标地址长度不能超过 %d 字节", maxForwardRemoteAddrLen)
	}
	parts := splitRemoteParts(addr)
	if len(parts) == 0 {
		return fmt.Errorf("目标地址不能为空")
	}
	if len(parts) > maxForwardRemoteTargets {
		return fmt.Errorf("目标地址数量不能超过 %d 个", maxForwardRemoteTargets)
	}
	return nil
}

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
	if err := validateForwardRemoteAddrBounds(addr); err != nil {
		return "", err
	}
	parts := splitRemoteParts(addr)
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
				if len(targets) >= maxForwardResolvedIPs {
					return "", fmt.Errorf("目标地址解析结果数量超过上限 (%d)", maxForwardResolvedIPs)
				}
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
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || addr.IsLoopback() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return false
	}
	for _, prefix := range blockedForwardPrefixes {
		if prefix.Contains(addr) {
			return false
		}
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

var errForwardRuntimeInvalid = errors.New("invalid forward runtime target")

type forwardRuntimeInvalidError struct {
	msg string
}

func (e forwardRuntimeInvalidError) Error() string { return e.msg }
func (e forwardRuntimeInvalidError) Unwrap() error { return errForwardRuntimeInvalid }

func prepareForwardForRuntimeWithOwner(forward *forwardRecord, owner *model.User, lookup func(string) ([]net.IP, error)) (*forwardRecord, error) {
	if owner == nil {
		return nil, forwardRuntimeInvalidError{msg: "转发所属用户不存在"}
	}
	if owner.RoleID == 0 {
		return forward, nil
	}
	if lookup == nil {
		lookup = lookupForwardIPs
	}
	remote, err := resolveSafeRemoteAddr(forward.RemoteAddr, lookup)
	if err != nil {
		return nil, forwardRuntimeInvalidError{msg: err.Error()}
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
// It explicitly denies schemes (http://, https://), paths (/...), query/fragment
// components, whitespace, malformed hostnames, and non-numeric or out-of-range ports.
func IsValidNodeAddress(addr string) error {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return fmt.Errorf("服务器地址不能为空")
	}
	if strings.Contains(addr, "://") {
		return fmt.Errorf("address must not contain scheme (e.g. http://)")
	}
	if strings.ContainsAny(addr, "/?# \t\n\r@") {
		return fmt.Errorf("address must not contain path, query, fragment, or whitespace")
	}
	// A bare IPv6 literal contains multiple colons, so net.SplitHostPort treats
	// it as a malformed host:port pair. Accept IP literals before attempting
	// host:port parsing; netip also handles scoped IPv6 addresses.
	if _, err := netip.ParseAddr(addr); err == nil {
		return nil
	}
	if strings.HasPrefix(addr, "[") && strings.HasSuffix(addr, "]") {
		inner := addr[1 : len(addr)-1]
		if ip, err := netip.ParseAddr(inner); err == nil && ip.Is6() {
			return nil
		}
		return fmt.Errorf("invalid address format")
	}

	if strings.Contains(addr, ":") || strings.ContainsAny(addr, "[]") {
		host, portStr, err := net.SplitHostPort(addr)
		if err != nil || host == "" || portStr == "" {
			return fmt.Errorf("invalid address format")
		}
		port, err := strconv.ParseUint(portStr, 10, 16)
		if err != nil || port < 1 || port > 65535 {
			return fmt.Errorf("invalid port in address")
		}
		if strings.HasPrefix(addr, "[") {
			if ip, ipErr := netip.ParseAddr(host); ipErr != nil || !ip.Is6() {
				return fmt.Errorf("invalid IPv6 host in address")
			}
			return nil
		}
		if ip, ipErr := netip.ParseAddr(host); ipErr == nil && ip.Is4() {
			return nil
		}
		if !isValidNodeHostname(host) {
			return fmt.Errorf("invalid host in address")
		}
		return nil
	}

	if !isValidNodeHostname(addr) {
		return fmt.Errorf("invalid address format")
	}
	return nil
}

func isValidNodeHostname(host string) bool {
	trimmed := strings.TrimSuffix(host, ".")
	if trimmed == "" || len(trimmed) > 253 {
		return false
	}
	labels := strings.Split(trimmed, ".")
	for _, label := range labels {
		if !panelHostLabel.MatchString(label) {
			return false
		}
	}
	last := labels[len(labels)-1]
	allDigits := true
	for i := 0; i < len(last); i++ {
		if last[i] < '0' || last[i] > '9' {
			allDigits = false
			break
		}
	}
	return !allDigits
}

package handler

import (
	"errors"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"

	"go-backend/internal/store/model"
)

func TestResolveSafeForwardTargets(t *testing.T) {
	lookup := func(host string) ([]net.IP, error) {
		switch host {
		case "public.example":
			return []net.IP{net.ParseIP("192.0.2.20"), net.ParseIP("2001:db8::20")}, nil
		case "mixed.example":
			return []net.IP{net.ParseIP("192.0.2.20"), net.ParseIP("127.0.0.1")}, nil
		}
		return nil, errors.New("no DNS answer")
	}
	for _, target := range []string{
		"", ",\n", "public.example", "192.0.2.20:0", "192.0.2.20:65536",
		"127.0.0.1:80", "10.0.0.1:80", "172.16.0.1:80", "192.168.1.1:80",
		"169.254.169.254:80", "0.0.0.0:80", "0.1.2.3:80", "100.64.0.1:80",
		"224.0.0.1:80", "255.255.255.255:80", "[::1]:80", "[::]:80",
		"[fc00::1]:80", "[fe80::1]:80", "[ff02::1]:80", "[::ffff:127.0.0.1]:80",
		"mixed.example:80", "missing.example:80", "192.0.2.20:80,127.0.0.1:80",
	} {
		t.Run(target, func(t *testing.T) {
			if _, err := resolveSafeRemoteAddr(target, lookup); err == nil {
				t.Fatalf("unsafe target accepted: %q", target)
			}
		})
	}
	got, err := resolveSafeRemoteAddr("public.example:443\n192.0.2.30:80", lookup)
	if err != nil || got != "192.0.2.20:443,[2001:db8::20]:443,192.0.2.30:80" {
		t.Fatalf("expected only pinned IPs, got %q, %v", got, err)
	}
	// Once DNS changes to an internal IP, refreshing the runtime must fail.
	if _, err := resolveSafeRemoteAddr("public.example:443", func(string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("10.0.0.1")}, nil
	}); err == nil {
		t.Fatal("DNS change to a private target was accepted")
	}
}

func TestRealmDNSOrderAndGrace(t *testing.T) {
	var cache realmDNSCache
	const targets = "192.0.2.90:80,edge.example:443,192.0.2.10:443,192.0.2.1:80"
	const want = "192.0.2.90:80,192.0.2.10:443,192.0.2.20:443,192.0.2.1:80"
	one, two := net.ParseIP("192.0.2.10"), net.ParseIP("192.0.2.20")
	for _, ips := range [][]net.IP{{two, one, one}, {one, two}} {
		dns := cache.forRender(func(string) ([]net.IP, error) { return ips, nil })
		if got, err := resolveSafeRemoteAddr(targets, dns.lookup); err != nil || got != want {
			t.Fatalf("changed explicit order or failed to normalize DNS answers: %q, %v", got, err)
		}
	}

	calls := 0
	dns := cache.forRender(func(string) ([]net.IP, error) {
		calls++
		return nil, &net.DNSError{IsTemporary: true}
	})
	if got, err := resolveSafeRemoteAddr(targets, dns.lookup); err != nil || got != want {
		t.Fatalf("temporary failure dropped previously validated targets: %q, %v", got, err)
	}
	if _, err := resolveSafeRemoteAddr(targets, dns.fresh); err == nil || calls != 1 {
		t.Fatalf("fresh validation used fallback or repeated lookup, calls=%d err=%v", calls, err)
	}
	if _, err := resolveSafeRemoteAddr("other.example:443", dns.lookup); err == nil {
		t.Fatal("reused a different domain's answer")
	}
}

func TestRealmDNSFallbackExpiryAndInvalidation(t *testing.T) {
	const host = "edge.example"
	now := time.Now()
	valid := []net.IP{net.ParseIP("192.0.2.30")}
	timeout := &net.DNSError{IsTimeout: true}
	var cache realmDNSCache
	cache.update(host, valid, nil, now)
	if len(cache.update(host, nil, timeout, now.Add(realmDNSGrace-time.Second))) != 1 {
		t.Fatal("timeout did not use recent answer")
	}
	if cache.update(host, nil, timeout, now.Add(realmDNSGrace)) != nil {
		t.Fatal("a timeout extended the grace period")
	}
	for _, tc := range []struct {
		name string
		ips  []net.IP
		err  error
	}{
		{"private", []net.IP{valid[0], net.ParseIP("10.0.0.1")}, nil},
		{"removed", nil, &net.DNSError{IsNotFound: true}},
		{"empty", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cache realmDNSCache
			cache.update(host, valid, nil, now)
			dns := cache.forRender(func(string) ([]net.IP, error) { return tc.ips, tc.err })
			if _, err := resolveSafeRemoteAddr(host+":443", dns.lookup); err == nil {
				t.Fatal("invalid answer accepted")
			}
			if cache.update(host, nil, timeout, now.Add(time.Second)) != nil {
				t.Fatal("temporary failure resurrected a rejected DNS answer")
			}
		})
	}
}

func TestForwardRuntimeUsesAllocatedPort(t *testing.T) {
	node := &nodeRecord{TCPListenAddr: "[::]", UDPListenAddr: "[::]"}
	for _, bind := range []string{"0.0.0.0:31000", "[::]:31000"} {
		if validateListenIP(bind) == nil {
			t.Fatalf("API should reject embedded port: %s", bind)
		}
		tcp, udp := realmListenAddrs(node, 30000, bind)
		for _, addr := range []string{tcp, udp} {
			if _, port, _ := net.SplitHostPort(addr); port != "30000" {
				t.Fatal("realm port overridden")
			}
		}
	}
	for _, ip := range []string{"", "192.0.2.1", "::1", "[2001:db8::1]"} {
		if err := validateListenIP(ip); err != nil {
			t.Fatalf("valid listen IP rejected: %q: %v", ip, err)
		}
	}
}

func TestForwardRuntimeDoesNotMutateStoredRule(t *testing.T) {
	_, h, r, _ := setupUsersTestRouter(t)
	seedSecurityUser(t, r)
	forward := &forwardRecord{UserID: 2, RemoteAddr: "192.0.2.20:443", Name: "user"}
	prepared, err := h.prepareForwardForRuntime(forward)
	if err != nil || prepared == forward || !reflect.DeepEqual(prepared, forward) {
		t.Fatalf("expected an independent runtime copy: %v", err)
	}
	prepared.RemoteAddr = "192.0.2.21:443"
	if strings.Contains(forward.RemoteAddr, ".21:") {
		t.Fatal("runtime altered the stored rule")
	}
	forward.RemoteAddr = "127.0.0.1:80"
	if _, err := h.prepareForwardForRuntime(forward); err == nil {
		t.Fatal("old unsafe user rule should be rejected during redeploy")
	}
	if _, _, err := h.prepareForwardDiagnosis(forward); err == nil {
		t.Fatal("diagnosis must reject unsafe user targets")
	}
	if err := r.DB().Create(&model.Tunnel{ID: 1, Name: "sec-tunnel", Type: 1, Flow: 1, TrafficRatio: 1, Status: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Create(&model.Forward{ID: 1, UserID: 2, UserName: "user", Name: "unsafe", TunnelID: 1, RemoteAddr: "127.0.0.1:80", Strategy: "round", Status: 0}).Error; err != nil {
		t.Fatal(err)
	}
	forward.ID = 1
	forward.TunnelID = 1
	if err := h.applyManualForwardStatusChange(forward, 1, time.Now().UnixMilli()); err == nil {
		t.Fatal("resume must reject unsafe user targets")
	}
	forward.UserID = 1
	if _, err := h.prepareForwardForRuntime(forward); err != nil {
		t.Fatalf("admin private forwarding must remain available: %v", err)
	}
}

package handler

import (
	"errors"
	"net"
	"reflect"
	"strings"
	"testing"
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

func TestForwardRuntimeUsesAllocatedPortForBothEngines(t *testing.T) {
	node := &nodeRecord{TCPListenAddr: "[::]", UDPListenAddr: "[::]"}
	forward := &forwardRecord{RemoteAddr: "192.0.2.20:443"}
	for _, bind := range []string{"0.0.0.0:31000", "[::]:31000"} {
		if validateListenIP(bind) == nil {
			t.Fatalf("API should reject embedded port: %s", bind)
		}
		for _, svc := range buildForwardServiceConfigs("test", forward, nil, node, 30000, bind) {
			_, port, err := net.SplitHostPort(svc["addr"].(string))
			if err != nil || port != "30000" {
				t.Fatalf("GOST port overridden: %v", svc)
			}
		}
		if _, port, _ := net.SplitHostPort(realmListenAddr(node, 30000, bind)); port != "30000" {
			t.Fatal("realm port overridden")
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
	if err := h.controlForwardServices(forward, "ResumeService", false); err == nil {
		t.Fatal("resume must reject unsafe user targets")
	}
	forward.UserID = 1
	if _, err := h.prepareForwardForRuntime(forward); err != nil {
		t.Fatalf("admin private forwarding must remain available: %v", err)
	}
}

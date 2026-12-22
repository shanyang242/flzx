package handler

import "testing"

func TestIssue515IsValidNodeAddressAcceptsBareIPv6(t *testing.T) {
	for _, addr := range []string{
		"2001:db8::1",
		"::1",
		"fe80::1%eth0",
		"[2001:db8::1]",
		"[fe80::1%eth0]",
	} {
		t.Run(addr, func(t *testing.T) {
			if err := IsValidNodeAddress(addr); err != nil {
				t.Fatalf("expected IPv6 address %q to be accepted: %v", addr, err)
			}
		})
	}
}

func TestIsValidNodeAddressKeepsExistingAddressForms(t *testing.T) {
	for _, addr := range []string{
		"203.0.113.10",
		"203.0.113.10:6365",
		"node.example.com",
		"node.example.com.",
		"localhost",
		"node.example.com:6365",
		"[2001:db8::1]:6365",
		"[fe80::1%eth0]:6365",
	} {
		t.Run(addr, func(t *testing.T) {
			if err := IsValidNodeAddress(addr); err != nil {
				t.Fatalf("expected node address %q to be accepted: %v", addr, err)
			}
		})
	}
}

func TestIsValidNodeAddressRejectsURLComponentsAndInvalidHostPorts(t *testing.T) {
	for _, addr := range []string{
		"",
		"   ",
		"https://node.example.com",
		"node.example.com/path",
		"node.example.com?transport=tcp",
		"node.example.com#frag",
		"user@node.example.com",
		"not a valid host",
		"host name:80",
		"demo.invalid:abc",
		"demo.invalid:0",
		"demo.invalid:65536",
		"demo.invalid:-1",
		"demo.invalid:+80",
		"demo.invalid:",
		":6365",
		"999.999.999.999",
		"12345",
		"-bad.example.com",
		"bad-.example.com",
		"bad..example.com",
		"[2001:db8::1",
		"[2001:db8::1]:abc",
		"[2001:db8::1]:0",
		"[2001:db8::1]:70000",
		"[127.0.0.1]:6365",
		"[demo.invalid]:6365",
	} {
		t.Run(addr, func(t *testing.T) {
			if err := IsValidNodeAddress(addr); err == nil {
				t.Fatalf("expected node address %q to be rejected", addr)
			}
		})
	}
}

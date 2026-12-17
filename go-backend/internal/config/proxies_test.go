package config

import "testing"

func TestTrustedProxyConfiguration(t *testing.T) {
	t.Setenv("FLZX_TRUSTED_PROXIES", "172.28.0.3, 2001:db8:1::/64")
	p, err := FromEnv().TrustedProxyPrefixes()
	if err != nil || len(p) != 2 || p[0].Bits() != 32 || p[1].Bits() != 64 {
		t.Fatalf("%v %v", p, err)
	}
	for _, bad := range []string{"invalid", "0.0.0.0/0", "::/0", "10.0.0.1,"} {
		if _, err := (Config{TrustedProxies: bad}).TrustedProxyPrefixes(); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

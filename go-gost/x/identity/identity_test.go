package identity

import "testing"

func TestEnvironmentCompatibility(t *testing.T) {
	t.Setenv("FLYX_AGENT_CONTAINER", "1")
	if got := Env("FLZX_AGENT_CONTAINER", "FLYX_AGENT_CONTAINER"); got != "1" {
		t.Fatalf("fallback value = %q", got)
	}
	t.Setenv("FLZX_AGENT_CONTAINER", "0")
	if got := Env("FLZX_AGENT_CONTAINER", "FLYX_AGENT_CONTAINER"); got != "0" {
		t.Fatalf("new value = %q", got)
	}
	t.Setenv("FLZX_AGENT_CONTAINER", "")
	if got := Env("FLZX_AGENT_CONTAINER", "FLYX_AGENT_CONTAINER"); got != "" {
		t.Fatalf("empty new value = %q", got)
	}
}

func TestInstallationFollowsRunningBinary(t *testing.T) {
	for _, tc := range []struct{ executable, dir, binary, service string }{
		{"/etc/flzx-agent/flzx-agent", "/etc/flzx-agent", "/etc/flzx-agent/flzx-agent", "flzx-agent"},
		{"/tmp/test-agent", "/etc/flzx-agent", "/etc/flzx-agent/flzx-agent", "flzx-agent"},
	} {
		t.Run(tc.executable, func(t *testing.T) {
			dir, binary, service := installation(tc.executable)
			if dir != tc.dir || binary != tc.binary || service != tc.service {
				t.Fatalf("installation = %q %q %q", dir, binary, service)
			}
		})
	}
}

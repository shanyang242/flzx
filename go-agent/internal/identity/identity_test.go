package identity

import (
	"path/filepath"
	"testing"
)

func TestInstallationFollowsRunningBinary(t *testing.T) {
	for _, tc := range []struct{ executable, dir, binary, service string }{
		{"/etc/flzx-agent/flzx-agent", "/etc/flzx-agent", "/etc/flzx-agent/flzx-agent", "flzx-agent"},
		{"/tmp/test-agent", "/etc/flzx-agent", "/etc/flzx-agent/flzx-agent", "flzx-agent"},
	} {
		t.Run(tc.executable, func(t *testing.T) {
			dir, binary, service := installation(tc.executable)
			if filepath.Clean(dir) != filepath.Clean(tc.dir) || binary != tc.binary || service != tc.service {
				t.Fatalf("installation = %q %q %q", dir, binary, service)
			}
		})
	}
}

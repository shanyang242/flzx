package handler

import (
	"testing"
	"time"

	"go-backend/internal/store/model"
)

func TestLegacyConfigKeysStayPrivate(t *testing.T) {
	a, router, token := setupForwardReconciliation(t, nil)
	mustWriteFixture(t, a.h.repo.UpsertConfigs(map[string]string{
		"github_token": "placeholder", "license_key": "placeholder", "app_name": "allowed", "ip": "https://panel.example.test",
	}, time.Now().UnixMilli()))
	res := postJSON(t, router, token, "/api/v1/config/list", map[string]any{})
	cfg, ok := res.Data.(map[string]any)
	if !ok || cfg["app_name"] != "allowed" || cfg["ip"] != "https://panel.example.test" {
		t.Fatal("missing active admin settings")
	}
	for _, name := range []string{"github_token", "license_key"} {
		if _, ok := cfg[name]; ok {
			t.Fatalf("legacy key %q returned in list", name)
		}
		if got := postJSON(t, router, token, "/api/v1/config/get", map[string]string{"name": name}); got.Code == 0 {
			t.Fatalf("legacy key %q readable", name)
		}
		if got := postJSON(t, router, token, "/api/v1/config/update", map[string]string{name: "replace"}); got.Code == 0 {
			t.Fatalf("legacy key %q writable", name)
		}
	}
}

func TestInstallAddressRequiresValidHostAndPort(t *testing.T) {
	for _, addr := range []string{"invalid host", "https://example.org:xyz", "example.org:99999", "wss://user@panel.example.org", "wss://[::1]:0", "http://example.org"} {
		if _, err := panelAgentAddress(addr); err == nil {
			t.Errorf("unexpectedly accepted %q", addr)
		}
	}
	for addr, want := range map[string]string{"2001:db8::1": "https://[2001:db8::1]", "wss://[::1]:8080": "https://[::1]:8080"} {
		if got, err := panelAgentAddress(addr); err != nil || got != want {
			t.Errorf("got %q %v for %q", got, err, addr)
		}
	}
}

func TestBatchOfflineDeploymentIsPending(t *testing.T) {
	a, router, token := setupForwardReconciliation(t, nil)
	db := a.h.repo.DB()
	mustWriteFixture(t, db.Create(&model.Node{ID: 2, Name: "offline", Secret: "test-offline", ServerIP: "192.0.2.2", Port: "30000-30010"}).Error)
	mustWriteFixture(t, db.Exec("UPDATE chain_tunnel SET node_id=2 WHERE tunnel_id=10").Error)
	mustWriteFixture(t, a.h.repo.ReplaceForwardPorts(31, []forwardPortReplaceEntry{{NodeID: 2, Port: 30001}}))
	for kind, id := range map[string]int{"forward": 31, "tunnel": 10} {
		res := postJSON(t, router, token, "/api/v1/"+kind+"/batch-redeploy", map[string]any{"ids": []int{id}})
		data, ok := res.Data.(map[string]any)
		warnings, _ := data["warnings"].([]any)
		if res.Code != 0 || !ok || data["successCount"] != float64(0) || data["pendingCount"] != float64(1) || data["failCount"] != float64(0) || len(warnings) != 1 {
			t.Errorf("%s response: %+v", kind, res)
		}
	}
}

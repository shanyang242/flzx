package handler

import (
	"strings"
	"testing"
	"time"

	"go-backend/internal/kernel"
	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
)

func TestBuildRealmPayloadAppliesProxyProtocolReceiveAndSendIndependently(t *testing.T) {
	r, err := repo.Open(t.TempDir() + "/realm-pp.db")
	if err != nil {
		t.Fatalf("open repo: %v", err)
	}
	defer r.Close()

	h := New(r, "unit-test-secret")
	nodeID := seedRelayTargetNode(t, r, "pp-entry", "198.51.100.20")
	if err := r.DB().Exec(`UPDATE node SET interface_name = 'eth0', tcp_listen_addr = '0.0.0.0' WHERE id = ?`, nodeID).Error; err != nil {
		t.Fatalf("update node: %v", err)
	}
	tunnelID := seedTunnelForNftables(t, h, "pp-tunnel", nodeID)
	now := time.Now().UnixMilli()
	if _, err := r.CreateForwardTx(1, "admin", "pp-fwd", tunnelID, "1.1.1.1:443", "round", now, 1, []int64{nodeID}, 4001, "", 0, 1, 2); err != nil {
		t.Fatalf("create forward: %v", err)
	}

	k, err := h.ensureRealmKernel(nodeID, true)
	if err != nil || k == nil {
		t.Fatalf("ensureRealmKernel: %+v %v", k, err)
	}
	payload, _, err := h.buildKernelApplyPayload(k)
	if err != nil {
		t.Fatalf("buildKernelApplyPayload: %v", err)
	}
	cfg := payload["files"].([]kernel.File)[0].Content
	for _, want := range []string{
		`listen = "0.0.0.0:4001"`,
		`interface = "eth0"`,
		`accept_proxy = true`,
		`send_proxy = true`,
		`send_proxy_version = 2`,
	} {
		if !strings.Contains(cfg, want) {
			t.Fatalf("realm config missing %q:\n%s", want, cfg)
		}
	}
}

func TestBuildRealmPayloadKeepsLegacyProxyProtocolAsSend(t *testing.T) {
	r, err := repo.Open(t.TempDir() + "/realm-pp-legacy.db")
	if err != nil {
		t.Fatalf("open repo: %v", err)
	}
	defer r.Close()

	h := New(r, "unit-test-secret")
	nodeID := seedRelayTargetNode(t, r, "pp-legacy-entry", "198.51.100.21")
	if err := r.DB().Exec(`UPDATE node SET tcp_listen_addr = '0.0.0.0' WHERE id = ?`, nodeID).Error; err != nil {
		t.Fatalf("update node: %v", err)
	}
	tunnelID := seedTunnelForNftables(t, h, "pp-legacy-tunnel", nodeID)
	now := time.Now().UnixMilli()
	if _, err := r.CreateForwardTx(1, "admin", "pp-legacy-fwd", tunnelID, "1.1.1.1:443", "round", now, 1, []int64{nodeID}, 4002, "", 2, 0, 0); err != nil {
		t.Fatalf("create forward: %v", err)
	}

	k, err := h.ensureRealmKernel(nodeID, true)
	if err != nil || k == nil {
		t.Fatalf("ensureRealmKernel: %+v %v", k, err)
	}
	payload, _, err := h.buildKernelApplyPayload(k)
	if err != nil {
		t.Fatalf("buildKernelApplyPayload: %v", err)
	}
	cfg := payload["files"].([]kernel.File)[0].Content
	if strings.Contains(cfg, "accept_proxy") {
		t.Fatalf("legacy proxyProtocol should not enable accept_proxy:\n%s", cfg)
	}
	for _, want := range []string{`send_proxy = true`, `send_proxy_version = 2`} {
		if !strings.Contains(cfg, want) {
			t.Fatalf("realm config missing %q:\n%s", want, cfg)
		}
	}
}

func TestRollbackForwardMutationRestoresProxyProtocol(t *testing.T) {
	r, err := repo.Open(":memory:")
	if err != nil {
		t.Fatalf("open repo: %v", err)
	}
	defer r.Close()

	now := time.Now().UnixMilli()
	if err := r.DB().Create(&model.Forward{
		UserID:               2,
		UserName:             "rollback-user",
		Name:                 "rollback-forward",
		TunnelID:             3,
		RemoteAddr:           "9.9.9.9:443",
		Strategy:             "round",
		CreatedTime:          now,
		UpdatedTime:          now,
		Status:               1,
		ProxyProtocol:        2,
		ProxyProtocolReceive: 1,
		ProxyProtocolSend:    2,
	}).Error; err != nil {
		t.Fatalf("create forward: %v", err)
	}

	forwardID := mustLastInsertID(t, r, "rollback-forward")
	if err := r.DB().Model(&model.Forward{}).Where("id = ?", forwardID).Updates(map[string]interface{}{
		"name":                   "changed-forward",
		"proxy_protocol":         0,
		"proxy_protocol_receive": 0,
		"proxy_protocol_send":    0,
		"updated_time":           now + 1,
	}).Error; err != nil {
		t.Fatalf("mutate forward: %v", err)
	}

	h := &Handler{repo: r}
	h.rollbackForwardMutation(&forwardRecord{
		ID:                   forwardID,
		UserID:               2,
		UserName:             "rollback-user",
		Name:                 "rollback-forward",
		TunnelID:             3,
		RemoteAddr:           "9.9.9.9:443",
		Strategy:             "round",
		Status:               1,
		ProxyProtocol:        2,
		ProxyProtocolReceive: 1,
		ProxyProtocolSend:    2,
	}, nil)

	var record model.Forward
	if err := r.DB().Where("id = ?", forwardID).First(&record).Error; err != nil {
		t.Fatalf("query forward: %v", err)
	}
	if record.ProxyProtocol != 2 || record.ProxyProtocolReceive != 1 || record.ProxyProtocolSend != 2 {
		t.Fatalf("expected proxyProtocol 2/1/2 restored, got %d/%d/%d", record.ProxyProtocol, record.ProxyProtocolReceive, record.ProxyProtocolSend)
	}
}

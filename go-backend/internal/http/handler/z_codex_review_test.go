package handler

import (
	"go-backend/internal/auth"
	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
	"testing"
)

// Regression tests replacing the original vulnerability-observation probes.
func seedSecurityUser(t *testing.T, r *repo.Repository) {
	t.Helper()
	if err := r.DB().Create(&model.User{ID: 2, User: "review-user", Pwd: "unused", RoleID: 1, Status: 1}).Error; err != nil {
		t.Fatal(err)
	}
}

func TestReviewForwardCreateAndUpdateValidation(t *testing.T) {
	router, h, r, secret := setupUsersTestRouter(t)
	seedSecurityUser(t, r)
	for _, value := range []interface{}{
		&model.Node{ID: 11, Name: "review-node", Secret: "review-node-secret", ServerIP: "192.0.2.10", Port: "30000-30010", Status: 0},
		&model.Tunnel{ID: 11, Name: "review-tunnel", Type: 1, Protocol: "tls", Flow: 1, Status: 1},
		&model.ChainTunnel{TunnelID: 11, ChainType: "1", NodeID: 11},
		&model.UserTunnel{UserID: 2, TunnelID: 11, Status: 1},
	} {
		if err := r.DB().Create(value).Error; err != nil {
			t.Fatal(err)
		}
	}
	token, err := auth.GenerateToken(2, "review-user", 1, secret)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []map[string]interface{}{
		{"inIp": "0.0.0.0:31000"}, {"inIp": "[::]:31000"}, {"inIp": "192.0.2.99"},
		{"inPort": 31000}, {"inPort": 65536}, {"remoteAddr": "127.0.0.1:8080"},
		{"remoteAddr": "169.254.169.254:80"}, {"remoteAddr": "192.0.2.20:443,10.0.0.1:80"},
	} {
		body := map[string]interface{}{"name": "rejected", "tunnelId": 11, "inPort": 30000, "remoteAddr": "192.0.2.20:443"}
		for k, v := range change {
			body[k] = v
		}
		if out := postJSON(t, router, token, "/api/v1/forward/create", body); out.Code == 0 {
			t.Fatalf("accepted %v", change)
		}
	}
	var count int64
	if err := r.DB().Model(&model.Forward{}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatal("rejected requests created forwards")
	}
	valid := map[string]interface{}{"name": "valid", "tunnelId": 11, "inPort": 30000, "inIp": "192.0.2.10", "remoteAddr": "192.0.2.20:443"}
	if out := postJSON(t, router, token, "/api/v1/forward/create", valid); out.Code != 0 {
		t.Fatalf("valid create: %+v", out)
	}
	var f model.Forward
	if err := r.DB().Where("name = ?", "valid").First(&f).Error; err != nil {
		t.Fatal(err)
	}
	for _, change := range []map[string]interface{}{{"inIp": "0.0.0.0:31000"}, {"inIp": "192.0.2.99"}, {"remoteAddr": "[::1]:8080"}} {
		change["id"] = f.ID
		if out := postJSON(t, router, token, "/api/v1/forward/update", change); out.Code == 0 {
			t.Fatalf("accepted update %v", change)
		}
	}
	saved, err := h.getForwardRecord(f.ID)
	if err != nil || saved.RemoteAddr != "192.0.2.20:443" {
		t.Fatalf("failed update changed target: %+v %v", saved, err)
	}
	ports, err := h.listForwardPorts(f.ID)
	if err != nil || len(ports) != 1 || ports[0].Port != 30000 || ports[0].InIP != "192.0.2.10" {
		t.Fatalf("failed update changed ports: %+v %v", ports, err)
	}
	if out := postJSON(t, router, token, "/api/v1/forward/update", map[string]interface{}{"id": f.ID, "name": "renamed", "inIp": ""}); out.Code != 0 {
		t.Fatalf("valid update: %+v", out)
	}
}

func TestReviewForwardOrderChecksEveryOwnerAtomically(t *testing.T) {
	router, _, r, secret := setupUsersTestRouter(t)
	seedSecurityUser(t, r)
	for _, f := range []model.Forward{{ID: 41, UserID: 1, Inx: 5}, {ID: 42, UserID: 2, Inx: 6}} {
		if err := r.DB().Create(&f).Error; err != nil {
			t.Fatal(err)
		}
	}
	token, err := auth.GenerateToken(2, "review-user", 1, secret)
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]interface{}{"forwards": []repo.ForwardOrderUpdate{{ID: 42, Inx: 998}, {ID: 41, Inx: 999}}}
	if out := postJSON(t, router, token, "/api/v1/forward/update-order", body); out.Code != 403 {
		t.Fatalf("expected forbidden: %+v", out)
	}
	for id, want := range map[int64]int{41: 5, 42: 6} {
		var f model.Forward
		if err := r.DB().First(&f, id).Error; err != nil {
			t.Fatal(err)
		}
		if f.Inx != want {
			t.Fatalf("batch partially wrote forward %d: %d", id, f.Inx)
		}
	}
	body["forwards"] = []repo.ForwardOrderUpdate{{ID: 42, Inx: 7}}
	if out := postJSON(t, router, token, "/api/v1/forward/update-order", body); out.Code != 0 {
		t.Fatalf("own order failed: %+v", out)
	}
	admin, err := auth.GenerateToken(1, "admin_user", 0, secret)
	if err != nil {
		t.Fatal(err)
	}
	body["forwards"] = []repo.ForwardOrderUpdate{{ID: 41, Inx: 8}, {ID: 42, Inx: 9}}
	if out := postJSON(t, router, admin, "/api/v1/forward/update-order", body); out.Code != 0 {
		t.Fatalf("admin order failed: %+v", out)
	}
}

func TestReviewConfigValidationDoesNotPartiallyWrite(t *testing.T) {
	router, _, r, secret := setupUsersTestRouter(t)
	token, err := auth.GenerateToken(1, "admin_user", 0, secret)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.UpsertConfig("review_config", "old", 0); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 25; i++ {
		out := postJSON(t, router, token, "/api/v1/config/update", map[string]string{"review_config": "new", "app_logo": "invalid-png"})
		if out.Code == 0 {
			t.Fatal("invalid config succeeded")
		}
		cfg, err := r.GetConfigByName("review_config")
		if err != nil || cfg.Value != "old" {
			t.Fatalf("failed request partially persisted: %+v %v", cfg, err)
		}
	}
	if out := postJSON(t, router, token, "/api/v1/config/update", map[string]string{"review_config": "new", "review_second": "saved"}); out.Code != 0 {
		t.Fatalf("valid batch failed: %+v", out)
	}
	for key, want := range map[string]string{"review_config": "new", "review_second": "saved"} {
		cfg, err := r.GetConfigByName(key)
		if err != nil || cfg == nil || cfg.Value != want {
			t.Fatalf("valid batch lost %s: %+v %v", key, cfg, err)
		}
	}
}

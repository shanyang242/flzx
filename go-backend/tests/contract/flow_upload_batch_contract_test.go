package contract_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go-backend/internal/auth"
	"go-backend/internal/store/model"
)

func TestFlowUploadAggregatesRepeatedItems(t *testing.T) {
	secret := "monitoring-jwt-secret"
	router, repo := setupContractRouter(t, secret)
	now := time.Now()
	nowMs := now.UnixMilli()

	node := &model.Node{Name: "node-1", Secret: "node-secret", ServerIP: "127.0.0.1", Port: "10000-10010", TCPListenAddr: "[::]", UDPListenAddr: "[::]", CreatedTime: nowMs, Status: 1}
	if err := repo.DB().Create(node).Error; err != nil {
		t.Fatalf("seed node: %v", err)
	}
	if err := repo.DB().Exec(`INSERT INTO user(id, user, pwd, role_id, exp_time, flow, in_flow, out_flow, flow_reset_time, num, created_time, updated_time, status) VALUES(2, 'flow_user', 'pwd', 1, 2727251700000, 99999, 0, 0, 1, 99999, ?, ?, 1)`, nowMs, nowMs).Error; err != nil {
		t.Fatalf("insert user: %v", err)
	}
	tunnel := &model.Tunnel{Name: "tunnel-1", TrafficRatio: 1.0, Type: 1, Protocol: "tls", Flow: 2, CreatedTime: nowMs, UpdatedTime: nowMs, Status: 1}
	if err := repo.DB().Create(tunnel).Error; err != nil {
		t.Fatalf("seed tunnel: %v", err)
	}
	if err := repo.DB().Exec(`INSERT INTO user_tunnel(id, user_id, tunnel_id, speed_id, num, flow, in_flow, out_flow, flow_reset_time, exp_time, status) VALUES(10, 2, ?, NULL, 99999, 99999, 0, 0, 1, 2727251700000, 1)`, tunnel.ID).Error; err != nil {
		t.Fatalf("insert user_tunnel: %v", err)
	}
	forward := &model.Forward{ID: 20, UserID: 2, UserName: "flow_user", Name: "forward-20", TunnelID: tunnel.ID, RemoteAddr: "1.1.1.1:80", Strategy: "fifo", CreatedTime: nowMs, UpdatedTime: nowMs, Status: 1}
	if err := repo.DB().Create(forward).Error; err != nil {
		t.Fatalf("seed forward: %v", err)
	}
	if err := repo.DB().Create(&model.ForwardPort{ForwardID: forward.ID, NodeID: node.ID, Port: 10000}).Error; err != nil {
		t.Fatalf("seed forward node ownership: %v", err)
	}

	body, err := json.Marshal([]map[string]interface{}{
		{"n": "20_2_10", "u": 70, "d": 50},
		{"n": "20_2_10_tcp", "u": 40, "d": 30},
	})
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/flow/upload?secret="+node.Secret, bytes.NewReader(body))
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", res.Code)
	}
	if got := mustQueryInt(t, repo, `SELECT status FROM forward WHERE id = 20`); got != 1 {
		t.Fatalf("forward paused unexpectedly, status=%d", got)
	}
	// Tunnel has Flow=2 (dual-direction) and TrafficRatio=1.0: raw in=80 -> 160, out=110 -> 220.
	if got := mustQueryInt(t, repo, `SELECT in_flow FROM forward WHERE id = 20`); got != 160 {
		t.Fatalf("expected forward in_flow=160, got %d", got)
	}
	if got := mustQueryInt(t, repo, `SELECT out_flow FROM forward WHERE id = 20`); got != 220 {
		t.Fatalf("expected forward out_flow=220, got %d", got)
	}
	if got := mustQueryInt(t, repo, `SELECT in_flow FROM user_tunnel WHERE id = 10`); got != 160 {
		t.Fatalf("expected user_tunnel in_flow=160, got %d", got)
	}
	if got := mustQueryInt(t, repo, `SELECT out_flow FROM user_tunnel WHERE id = 10`); got != 220 {
		t.Fatalf("expected user_tunnel out_flow=220, got %d", got)
	}

	body, err = json.Marshal([]map[string]interface{}{
		{"n": "20_2_10", "u": 10, "d": 20},
		{"n": "20_2_10", "u": 10, "d": 20},
		{"n": "20_2_10_tcp", "u": 10, "d": 20},
	})
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req = httptest.NewRequest(http.MethodPost, "/flow/upload?secret="+node.Secret, bytes.NewReader(body))
	res = httptest.NewRecorder()
	router.ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("expected second request status 200, got %d", res.Code)
	}
	if got := mustQueryInt(t, repo, `SELECT in_flow FROM forward WHERE id = 20`); got != 280 {
		t.Fatalf("expected forward in_flow=280 after second request, got %d", got)
	}
	if got := mustQueryInt(t, repo, `SELECT out_flow FROM forward WHERE id = 20`); got != 280 {
		t.Fatalf("expected forward out_flow=280 after second request, got %d", got)
	}
	if got := mustQueryInt(t, repo, `SELECT in_flow FROM user_tunnel WHERE id = 10`); got != 280 {
		t.Fatalf("expected user_tunnel in_flow=280 after second request, got %d", got)
	}
	if got := mustQueryInt(t, repo, `SELECT out_flow FROM user_tunnel WHERE id = 10`); got != 280 {
		t.Fatalf("expected user_tunnel out_flow=280 after second request, got %d", got)
	}
}

func TestPhase7SpeedLimitAndUserTunnelRBACContract(t *testing.T) {
	secret := "phase7-rbac-jwt-secret"
	router, r := setupContractRouter(t, secret)
	nowMs := time.Now().UnixMilli()

	if err := r.DB().Exec(`INSERT INTO user(id, user, pwd, role_id, exp_time, flow, in_flow, out_flow, flow_reset_time, num, created_time, updated_time, status) VALUES(2, 'normal_u', 'pwd', 1, 0, 100, 0, 0, 0, 10, ?, ?, 1)`, nowMs, nowMs).Error; err != nil {
		t.Fatalf("seed normal user: %v", err)
	}

	adminToken, err := auth.GenerateToken(1, "admin_user", 0, secret)
	if err != nil {
		t.Fatalf("admin token: %v", err)
	}
	userToken, err := auth.GenerateToken(2, "normal_u", 1, secret)
	if err != nil {
		t.Fatalf("user token: %v", err)
	}

	// Normal user must receive 403 on all speed-limit and user-tunnel admin routes.
	for _, path := range []string{
		"/api/v1/speed-limit/list",
		"/api/v1/speed-limit/create",
		"/api/v1/speed-limit/update",
		"/api/v1/speed-limit/delete",
		"/api/v1/speed-limit/tunnels",
		"/api/v1/tunnel/user/assign",
		"/api/v1/tunnel/user/list",
		"/api/v1/tunnel/user/update",
		"/api/v1/tunnel/user/remove",
	} {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{}`))
		req.Header.Set("Authorization", userToken)
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		assertCode(t, res, 403)
	}

	// Admin can create and list speed limits, and list user tunnels.
	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/speed-limit/create", bytes.NewBufferString(`{"name":"50M","speed":50}`))
	createReq.Header.Set("Authorization", adminToken)
	createReq.Header.Set("Content-Type", "application/json")
	createRes := httptest.NewRecorder()
	router.ServeHTTP(createRes, createReq)
	assertCode(t, createRes, 0)

	listReq := httptest.NewRequest(http.MethodPost, "/api/v1/speed-limit/list", bytes.NewBufferString(`{}`))
	listReq.Header.Set("Authorization", adminToken)
	listRes := httptest.NewRecorder()
	router.ServeHTTP(listRes, listReq)
	assertCode(t, listRes, 0)

	utListReq := httptest.NewRequest(http.MethodPost, "/api/v1/tunnel/user/list", bytes.NewBufferString(`{"userId":2}`))
	utListReq.Header.Set("Authorization", adminToken)
	utListReq.Header.Set("Content-Type", "application/json")
	utListRes := httptest.NewRecorder()
	router.ServeHTTP(utListRes, utListReq)
	assertCode(t, utListRes, 0)
}

package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"go-backend/internal/auth"
	"go-backend/internal/http/response"
	"go-backend/internal/kernel"
	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
)

func TestIsPublicForwardIPRejectsIPv6AndSpecialRanges(t *testing.T) {
	blocked := []string{
		"64:ff9b::127.0.0.1",
		"64:ff9b::169.254.169.254",
		"64:ff9b:1::1",
		"::127.0.0.1",
		"::ffff:0:127.0.0.1",
		"2002:7f00:1::1",
		"2001:0:4136:e378::1",
		"2001:2::1",
		"100::1",
		"fec0::1",
		"198.18.0.1",
		"192.0.0.1",
		"100.64.0.1",
		"0.0.0.1",
		"240.0.0.1",
	}
	for _, raw := range blocked {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("failed to parse IP %q", raw)
		}
		if isPublicForwardIP(ip) {
			t.Fatalf("expected special/SSRF IP %q to be rejected", raw)
		}
	}

	allowed := []string{
		"8.8.8.8",
		"1.1.1.1",
		"2606:4700:4700::1111",
		"192.0.2.20",
		"2001:db8::20",
	}
	for _, raw := range allowed {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("failed to parse IP %q", raw)
		}
		if !isPublicForwardIP(ip) {
			t.Fatalf("expected public IP %q to be allowed", raw)
		}
	}
}

func TestValidateForwardNameAndProxyProtocolAndRemoteBounds(t *testing.T) {
	for _, bad := range []string{"", "   ", "bad|name", "line1\nline2", "line1\rline2", "ctrl\x00name", strings.Repeat("a", maxForwardNameRunes+1)} {
		if err := validateForwardName(bad); err == nil {
			t.Fatalf("expected invalid forward name %q to be rejected", bad)
		}
	}
	if err := validateForwardName("normal-forward 01"); err != nil {
		t.Fatalf("unexpected error for valid name: %v", err)
	}

	for _, bad := range []any{-1, 3, 99, "invalid", "3"} {
		if _, err := parseProxyProtocolVersion(bad, 0); err == nil {
			t.Fatalf("expected invalid proxyProtocol %v to be rejected", bad)
		}
	}
	for _, okVal := range []any{0, 1, 2, "0", "1", "2", "", nil} {
		if _, err := parseProxyProtocolVersion(okVal, 0); err != nil {
			t.Fatalf("unexpected error for valid proxyProtocol %v: %v", okVal, err)
		}
	}
	if _, err := kernel.RenderRealm([]kernel.RealmEndpoint{{ForwardID: 1, Listen: "[::]:10000", Remotes: []string{"1.1.1.1:443"}, SendProxy: 3}}); err == nil {
		t.Fatal("expected RenderRealm to reject SendProxy=3")
	}

	tooMany := make([]string, maxForwardRemoteTargets+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("192.0.2.%d:443", (i%200)+1)
	}
	if err := validateForwardRemoteAddrBounds(strings.Join(tooMany, ",")); err == nil {
		t.Fatal("expected >maxForwardRemoteTargets to be rejected")
	}
	if err := validateForwardRemoteAddrBounds(strings.Repeat("a", maxForwardRemoteAddrLen+1)); err == nil {
		t.Fatal("expected oversized remoteAddr to be rejected")
	}
}

func TestDecodeJSONRejectsOversizedBody(t *testing.T) {
	oversized := `{"name":"` + strings.Repeat("x", defaultMaxJSONBodyBytes+10) + `"}`
	var out map[string]any
	if err := decodeJSON(io.NopCloser(strings.NewReader(oversized)), &out); err == nil {
		t.Fatal("expected decodeJSON to reject oversized body")
	}
}

func TestLoginRateLimiterAndClientIPExtraction(t *testing.T) {
	router, _, r, _ := setupUsersTestRouter(t)
	seedSecurityUser(t, r)

	// Direct public client cannot spoof X-Forwarded-For.
	pubReq := httptest.NewRequest(http.MethodPost, "/api/v1/user/login", nil)
	pubReq.RemoteAddr = "198.51.100.10:54321"
	pubReq.Header.Set("X-Forwarded-For", "203.0.113.99")
	if got := clientIPFromRequest(pubReq); got != "198.51.100.10" {
		t.Fatalf("public peer spoofed XFF: got %q", got)
	}

	// Explicitly trusted Nginx reports the first hop outside the trust list.
	proxyReq := httptest.NewRequest(http.MethodPost, "/api/v1/user/login", nil)
	proxyReq.RemoteAddr = "172.28.0.3:54321"
	proxyReq.Header.Set("X-Forwarded-For", "1.2.3.4, 198.51.100.77")
	if got := clientIPFromRequest(proxyReq, netip.MustParsePrefix("172.28.0.3/32")); got != "198.51.100.77" {
		t.Fatalf("proxy peer XFF mismatch: got %q", got)
	}

	// Trigger per-(IP, username) limit with repeated bad passwords.
	for i := 0; i < loginMaxFailPerIPUser; i++ {
		res := postJSON(t, router, "", "/api/v1/user/login", map[string]string{
			"username": "nonexistent_user",
			"password": "wrong-password",
		})
		if res.Code == 429 {
			t.Fatalf("unexpected early 429 on attempt %d", i+1)
		}
	}
	blocked := postJSON(t, router, "", "/api/v1/user/login", map[string]string{
		"username": "nonexistent_user",
		"password": "wrong-password",
	})
	if blocked.Code != 429 {
		t.Fatalf("expected 429 after %d failed logins, got code=%d msg=%q", loginMaxFailPerIPUser, blocked.Code, blocked.Msg)
	}
}

func TestCrossNodeTrafficCounterForgeryIgnored(t *testing.T) {
	r, err := repo.Open(t.TempDir() + "/cross-node.db")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	h := New(r, "test-secret")

	now := time.Now()
	node1 := seedRelayTargetNode(t, r, "node-1", "198.51.100.1")
	node2 := seedRelayTargetNode(t, r, "node-2", "198.51.100.2")
	tunnelID := seedTunnelForNftables(t, h, "tunnel-1", node1)
	fwd := seedForwardForNftables(t, h, tunnelID, node1, "192.0.2.50:443")

	// Node 2 does NOT host fwd, so its forged counters for fwd.ID must be ignored.
	h.applyRealmCounters(node2, "evil-epoch", []agentKernelCounter{
		{InboundID: kernel.RealmCounterID(fwd.ID), Proto: "tcp", Dir: "in", Bytes: 100},
	}, now)
	h.applyRealmCounters(node2, "evil-epoch", []agentKernelCounter{
		{InboundID: kernel.RealmCounterID(fwd.ID), Proto: "tcp", Dir: "in", Bytes: 1000000},
	}, now.Add(time.Minute))

	if got := mustQueryInt(t, r, "SELECT in_flow FROM forward WHERE id = ?", fwd.ID); got != 0 {
		t.Fatalf("forged counter from node 2 credited node 1's forward: in_flow=%d", got)
	}

	if rows, err := r.GetNftCounterStatesByNode(node2); err != nil || len(rows) != 0 {
		t.Fatalf("unexpected baseline on unrelated node: rows=%v err=%v", rows, err)
	}

	// Legitimate counters from node 1 still credit normally.
	h.applyRealmCounters(node1, "real-epoch", []agentKernelCounter{
		{InboundID: kernel.RealmCounterID(fwd.ID), Proto: "tcp", Dir: "in", Bytes: 100},
	}, now)
	h.applyRealmCounters(node1, "real-epoch", []agentKernelCounter{
		{InboundID: kernel.RealmCounterID(fwd.ID), Proto: "tcp", Dir: "in", Bytes: 600},
	}, now.Add(time.Minute))
	if got := mustQueryInt(t, r, "SELECT in_flow FROM forward WHERE id = ?", fwd.ID); got != 500 {
		t.Fatalf("legitimate counter from node 1 not credited: in_flow=%d, want 500", got)
	}
}

func TestExpiredOrOverQuotaUserBlockedFromUpdateAndDiagnose(t *testing.T) {
	router, h, r, secret := setupUsersTestRouter(t)
	now := time.Now().UnixMilli()

	// Seed an expired user with a forward.
	if err := r.DB().Exec(`
		INSERT INTO user(id, user, pwd, role_id, exp_time, flow, flow_mib, in_flow, out_flow, flow_reset_time, num, created_time, updated_time, status)
		VALUES(10, 'expired_bob', '$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy', 1, ?, 10, 10240, 0, 0, 0, 5, ?, ?, 1)
	`, now-60_000, now, now).Error; err != nil {
		t.Fatal(err)
	}
	nodeID := seedRelayTargetNode(t, r, "diag-node", "198.51.100.9")
	tunnelID := seedTunnelForNftables(t, h, "diag-tunnel", nodeID)
	if err := r.DB().Create(&model.UserTunnel{UserID: 10, TunnelID: tunnelID, Flow: 10, FlowMiB: 10240, Num: 5, Status: 1}).Error; err != nil {
		t.Fatal(err)
	}
	fwdID, err := r.CreateForwardTx(10, "expired_bob", "bob-fwd", tunnelID, "192.0.2.10:443", "round", now, 1, []int64{nodeID}, 30001, "", 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}

	userTok, err := auth.GenerateToken(10, "expired_bob", 1, secret)
	if err != nil {
		t.Fatal(err)
	}

	redeploy := postJSON(t, router, userTok, "/api/v1/forward/batch-redeploy", map[string]any{"ids": []int64{fwdID}})
	data, ok := redeploy.Data.(map[string]any)
	if redeploy.Code != 0 || !ok || data["failCount"] != float64(1) || !strings.Contains(fmt.Sprint(data["failures"]), "到期") {
		t.Fatalf("expired user redeploy: %+v", redeploy)
	}
	endpoints, ports, err := h.realmNodeEndpoints(nodeID, realmRenderOptions{})
	if err != nil || len(endpoints) != 0 || len(ports) != 0 {
		t.Fatalf("expired user remained in node config: %v %v %v", endpoints, ports, err)
	}
	updRes := postJSON(t, router, userTok, "/api/v1/forward/update", map[string]any{
		"id":         fwdID,
		"name":       "bob-fwd-2",
		"tunnelId":   tunnelID,
		"remoteAddr": "192.0.2.11:443",
	})
	if updRes.Code == 0 || !strings.Contains(updRes.Msg, "到期") {
		t.Fatalf("expected expired user forward/update to be blocked, got %+v", updRes)
	}

	diagRes := postJSON(t, router, userTok, "/api/v1/forward/diagnose", map[string]any{"forwardId": fwdID})
	if diagRes.Code == 0 || !strings.Contains(diagRes.Msg, "到期") {
		t.Fatalf("expected expired user forward/diagnose to be blocked, got %+v", diagRes)
	}

	streamRes := postJSON(t, router, userTok, "/api/v1/forward/diagnose/stream", map[string]any{"forwardId": fwdID})
	if streamRes.Code == 0 || !strings.Contains(streamRes.Msg, "到期") {
		t.Fatalf("expected expired user forward/diagnose/stream to be blocked, got %+v", streamRes)
	}
}

func TestRealmRenderChecksOwnerAndGrantBeforeReconciliation(t *testing.T) {
	a, _, _ := setupForwardReconciliation(t, nil)
	h := a.h
	db := h.repo.DB()
	check := func(allowed bool) {
		t.Helper()
		endpoints, ports, err := h.realmNodeEndpoints(1, realmRenderOptions{})
		if err != nil || (len(endpoints) > 0) != allowed || (len(ports) > 0) != allowed {
			t.Fatalf("eligible=%v: %v %v %v", allowed, endpoints, ports, err)
		}
		_, _, err = h.realmNodeEndpoints(1, realmRenderOptions{requiredForwardID: 31})
		if (err == nil) != allowed {
			t.Fatalf("required rule eligible=%v: %v", allowed, err)
		}
	}
	check(true)
	for _, entity := range []any{&model.User{ID: 2}, &model.UserTunnel{ID: 51}} {
		for _, bad := range []map[string]any{
			{"status": 0}, {"exp_time": 1}, {"flow_mib": 1, "in_flow": 1 << 20},
		} {
			if err := db.Model(entity).Updates(bad).Error; err != nil {
				t.Fatal(err)
			}
			check(false)
			if err := db.Model(entity).Updates(map[string]any{"status": 1, "exp_time": 0, "flow_mib": 0, "in_flow": 0}).Error; err != nil {
				t.Fatal(err)
			}
			check(true)
		}
	}
	if err := db.Delete(&model.UserTunnel{}, 51).Error; err != nil {
		t.Fatal(err)
	}
	check(false)
}

func TestIdsFromBodyDeduplicatesAndCapsBatchSize(t *testing.T) {
	tooMany := make([]int64, maxBatchIDs+1)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}
	body, _ := json.Marshal(map[string]any{"ids": tooMany})
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	if ids := idsFromBody(req, rec); ids != nil {
		t.Fatalf("expected nil ids when exceeding maxBatchIDs, got len=%d", len(ids))
	}
	var out response.R
	if err := json.NewDecoder(rec.Body).Decode(&out); err != nil || out.Code == 0 {
		t.Fatalf("expected error response for oversized batch, got %+v (%v)", out, err)
	}

	dupBody, _ := json.Marshal(map[string]any{"ids": []int64{3, 1, 3, 2, 1}})
	req2 := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(dupBody))
	rec2 := httptest.NewRecorder()
	ids := idsFromBody(req2, rec2)
	if len(ids) != 3 || ids[0] != 1 || ids[1] != 2 || ids[2] != 3 {
		t.Fatalf("expected deduplicated sorted [1 2 3], got %v", ids)
	}
}

func TestBatchMutationBoundaries(t *testing.T) {
	values := make([]any, maxBatchIDs)
	for i := range values {
		values[i] = float64(i + 1)
	}
	if ids, err := batchIDsFromValues(values); err != nil || len(ids) != maxBatchIDs {
		t.Fatalf("exact limit: %v, %v", ids, err)
	}
	values[0] = values[1]
	if ids, err := batchIDsFromValues(values); err != nil || len(ids) != maxBatchIDs-1 || ids[0] != 2 {
		t.Fatalf("deduplicate before deleting: %v, %v", ids, err)
	}
	if _, err := validateBatchIDs([]int64{0, -1}); err == nil {
		t.Fatal("expected invalid IDs to be rejected")
	}

	h := New(nil, "secret")
	// Repeated IDs count toward the request cap, even on preview.
	oversized := append(values, values[1])
	for name, fn := range map[string]http.HandlerFunc{
		"nodeDelete":     h.nodeBatchDelete,
		"tunnelPreview":  h.tunnelBatchDeletePreview,
		"tunnelDelete":   h.tunnelBatchDeleteWithForwards,
		"tunnelRedeploy": h.tunnelBatchRedeploy,
		"changeTunnel":   h.forwardBatchChangeTunnel,
		"forwardDelete":  h.forwardBatchDelete,
	} {
		t.Run(name, func(t *testing.T) {
			payload := map[string]any{"ids": oversized}
			switch name {
			case "changeTunnel":
				payload = map[string]any{"forwardIds": oversized, "targetTunnelId": 500}
			case "nodeDelete":
				payload["uninstall"] = true
			}
			body, err := json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			fn(rec, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body)))
			var out response.R
			if err := json.NewDecoder(rec.Body).Decode(&out); err != nil || out.Code == 0 || !strings.Contains(out.Msg, "100") {
				t.Fatalf("expected rejection before any work: %+v, %v", out, err)
			}
		})
	}
}

func TestDiagnosisConcurrencySlotLimitsNormalUsers(t *testing.T) {
	h := New(nil, "secret")
	for i := 0; i < maxConcurrentDiagnosisPerUser; i++ {
		if !h.acquireDiagnosisSlot(42, 1) {
			t.Fatalf("failed to acquire slot %d", i+1)
		}
	}
	if h.acquireDiagnosisSlot(42, 1) {
		t.Fatal("expected normal user exceeding maxConcurrentDiagnosisPerUser to be rejected")
	}
	h.releaseDiagnosisSlot(42)
	if !h.acquireDiagnosisSlot(42, 1) {
		t.Fatal("expected slot to be available after release")
	}
}

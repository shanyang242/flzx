package handler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"go-backend/internal/auth"
	"go-backend/internal/http/middleware"
	"go-backend/internal/security"
	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
	"go-backend/internal/ws"
)

func callHandlerJSON(t *testing.T, fn http.HandlerFunc, body interface{}, claims *auth.Claims) map[string]interface{} {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode request: %v", err)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/test", &buf)
	req.Header.Set("Content-Type", "application/json")
	if claims != nil {
		ctx := context.WithValue(req.Context(), middleware.ClaimsContextKey, *claims)
		req = req.WithContext(ctx)
	}
	rec := httptest.NewRecorder()
	fn(rec, req)
	var out map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response (%d): %v body=%s", rec.Code, err, rec.Body.String())
	}
	return out
}

func TestLegacyFlowUploadAcceptsSingleObjectAndArray(t *testing.T) {
	f := setupNftablesCollectionFixture(t)
	h := f.handler
	t.Cleanup(func() { _ = h.repo.Close() })

	// Set tunnel to dual-direction (2) with 1.5x ratio.
	if err := h.repo.DB().Model(&model.Tunnel{}).Where("id = (SELECT tunnel_id FROM forward WHERE id = ?)", f.forwardID).Updates(map[string]interface{}{
		"flow":          2,
		"traffic_ratio": 1.5,
	}).Error; err != nil {
		t.Fatalf("update tunnel billing: %v", err)
	}

	serviceName := fmt.Sprintf("%d_1_%d", f.forwardID, f.userTunnelID)

	// 1. Plain legacy flux-panel single-object payload.
	singleBody, _ := json.Marshal(flowItem{N: serviceName, U: 20, D: 10})
	w := httptest.NewRecorder()
	h.flowUpload(w, httptest.NewRequest(http.MethodPost, "/flow/upload?secret=secret", bytes.NewReader(singleBody)))
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "ok" {
		t.Fatalf("plain single-object upload failed: code=%d body=%q", w.Code, w.Body.String())
	}
	// floor(10*1.5)*2 = 30, floor(20*1.5)*2 = 60
	if got := mustHandlerCount(t, h, "SELECT in_flow FROM forward"); got != 30 {
		t.Fatalf("expected forward in_flow=30, got %d", got)
	}
	if got := mustHandlerCount(t, h, "SELECT out_flow FROM forward"); got != 60 {
		t.Fatalf("expected forward out_flow=60, got %d", got)
	}
	if got := mustHandlerCount(t, h, fmt.Sprintf("SELECT in_flow FROM user_tunnel WHERE id = %d", f.userTunnelID)); got != 30 {
		t.Fatalf("expected user_tunnel in_flow=30, got %d", got)
	}

	// 2. AES-encrypted legacy single-object payload.
	aesCrypto, err := security.NewAESCrypto("secret")
	if err != nil {
		t.Fatalf("create aes crypto: %v", err)
	}
	encData, err := aesCrypto.Encrypt(singleBody)
	if err != nil {
		t.Fatalf("encrypt single body: %v", err)
	}
	encEnvelope, _ := json.Marshal(map[string]interface{}{"encrypted": true, "data": encData})
	w = httptest.NewRecorder()
	h.flowUpload(w, httptest.NewRequest(http.MethodPost, "/flow/upload?secret=secret", bytes.NewReader(encEnvelope)))
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "ok" {
		t.Fatalf("encrypted single-object upload failed: code=%d body=%q", w.Code, w.Body.String())
	}
	if got := mustHandlerCount(t, h, "SELECT in_flow FROM forward"); got != 60 {
		t.Fatalf("expected forward in_flow=60 after encrypted single object, got %d", got)
	}

	// 3. New array payload.
	arrBody, _ := json.Marshal([]flowItem{{N: serviceName, U: 20, D: 10}})
	w = httptest.NewRecorder()
	h.flowUpload(w, httptest.NewRequest(http.MethodPost, "/flow/upload?secret=secret", bytes.NewReader(arrBody)))
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "ok" {
		t.Fatalf("array upload failed: code=%d body=%q", w.Code, w.Body.String())
	}
	if got := mustHandlerCount(t, h, "SELECT in_flow FROM forward"); got != 90 {
		t.Fatalf("expected forward in_flow=90 after array upload, got %d", got)
	}

	// 4. Malformed payload rejected with 400.
	w = httptest.NewRecorder()
	h.flowUpload(w, httptest.NewRequest(http.MethodPost, "/flow/upload?secret=secret", strings.NewReader("{bad")))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for malformed json, got %d", w.Code)
	}
}

func TestSpeedLimitCRUDLimiterSyncAndCleanupProtection(t *testing.T) {
	a := newCleanupAgent(t)
	h := a.h
	now := time.Now().UnixMilli()

	// Seed a non-admin user, tunnel, user_tunnel, forward + forward_port on node 1.
	if err := h.repo.DB().Create(&model.User{
		ID: 2, User: "alice", Pwd: "pwd", RoleID: 1, ExpTime: 0, Flow: 100, Num: 10, CreatedTime: now, Status: 1,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := h.repo.DB().Create(&model.Tunnel{
		ID: 10, Name: "t1", TrafficRatio: 1.0, Type: 1, Protocol: "tls", Flow: 1, CreatedTime: now, UpdatedTime: now, Status: 1,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := h.repo.DB().Create(&model.ChainTunnel{
		TunnelID: 10, ChainType: "1", NodeID: 1,
	}).Error; err != nil {
		t.Fatal(err)
	}

	// 1. Create speed limit 100 Mbps.
	res := callHandlerJSON(t, h.speedLimitCreate, map[string]interface{}{
		"name":  "100M Plan",
		"speed": 100,
	}, nil)
	if int(res["code"].(float64)) != 0 {
		t.Fatalf("create speed limit failed: %#v", res)
	}
	speedID := int64(res["data"].(map[string]interface{})["id"].(float64))

	// Duplicate name rejected.
	dupRes := callHandlerJSON(t, h.speedLimitCreate, map[string]interface{}{
		"name":  "100M Plan",
		"speed": 50,
	}, nil)
	if int(dupRes["code"].(float64)) == 0 {
		t.Fatalf("expected duplicate name rejection, got %#v", dupRes)
	}

	// 2. Assign user_tunnel with speedId and create a forward on node 1.
	assignRes := callHandlerJSON(t, h.userTunnelAssign, map[string]interface{}{
		"userId":   2,
		"tunnelId": 10,
		"flow":     50,
		"num":      5,
		"speedId":  speedID,
	}, nil)
	if int(assignRes["code"].(float64)) != 0 {
		t.Fatalf("assign user tunnel failed: %#v", assignRes)
	}
	utID := int64(assignRes["data"].(map[string]interface{})["id"].(float64))

	fwd := &model.Forward{
		ID: 70, UserID: 2, UserName: "alice", Name: "f70", TunnelID: 10,
		RemoteAddr: "1.1.1.1:80", Strategy: "fifo", CreatedTime: now, UpdatedTime: now, Status: 1,
	}
	if err := h.repo.DB().Create(fwd).Error; err != nil {
		t.Fatal(err)
	}
	if err := h.repo.DB().Create(&model.ForwardPort{ForwardID: 70, NodeID: 1, Port: 20001}).Error; err != nil {
		t.Fatal(err)
	}

	// 3. Sync forward -> must push limiter (UpdateLimiters/AddLimiters) and bind service.limiter = "<speedID>".
	rec, err := h.getForwardRecord(70)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.syncForwardServicesWithWarnings(rec, "UpdateService", true); err != nil {
		t.Fatalf("syncForwardServicesWithWarnings failed: %v", err)
	}
	a.probe(t)

	limiterCmds := a.commandsOfType("UpdateLimiters")
	if len(limiterCmds) == 0 {
		t.Fatalf("expected UpdateLimiters command on forward sync")
	}
	var updPayload struct {
		Limiter string `json:"limiter"`
		Data    struct {
			Name   string   `json:"name"`
			Limits []string `json:"limits"`
		} `json:"data"`
	}
	if err := json.Unmarshal(limiterCmds[0].Data, &updPayload); err != nil {
		t.Fatal(err)
	}
	if updPayload.Limiter != fmt.Sprintf("%d", speedID) || len(updPayload.Data.Limits) != 1 || updPayload.Data.Limits[0] != "$ 12.5MB 12.5MB" {
		t.Fatalf("unexpected limiter payload: %+v", updPayload)
	}

	svcCmds := a.commandsOfType("UpdateService")
	if len(svcCmds) == 0 {
		t.Fatalf("expected UpdateService command on forward sync")
	}
	var services []map[string]interface{}
	if err := json.Unmarshal(svcCmds[0].Data, &services); err != nil {
		t.Fatal(err)
	}
	if len(services) != 2 || services[0]["limiter"] != fmt.Sprintf("%d", speedID) || services[1]["limiter"] != fmt.Sprintf("%d", speedID) {
		t.Fatalf("expected limiter %d on both tcp and udp services, got %#v", speedID, services)
	}

	// 4. cleanOrphanedLimiters must NOT delete an existing speed_limit even when not referenced in services.
	h.cleanNodeConfigs(1, fmt.Sprintf(`{"services":[],"limiters":[{"name":"%d"},{"name":"99999"}]}`, speedID))
	a.probe(t)
	delLimiterCmds := a.commandsOfType("DeleteLimiters")
	if len(delLimiterCmds) != 1 {
		t.Fatalf("expected only missing limiter 99999 to be deleted, got %+v", delLimiterCmds)
	}
	var delData map[string]string
	_ = json.Unmarshal(delLimiterCmds[0].Data, &delData)
	if delData["limiter"] != "99999" {
		t.Fatalf("expected DeleteLimiters for 99999, got %+v", delData)
	}

	// 5. Update speed limit to 200 Mbps -> pushes updated rate "$ 25MB 25MB" to node 1.
	updRes := callHandlerJSON(t, h.speedLimitUpdate, map[string]interface{}{
		"id":    speedID,
		"name":  "200M Plan",
		"speed": 200,
	}, nil)
	if int(updRes["code"].(float64)) != 0 {
		t.Fatalf("update speed limit failed: %#v", updRes)
	}
	a.probe(t)
	limiterCmds = a.commandsOfType("UpdateLimiters")
	if len(limiterCmds) < 2 {
		t.Fatalf("expected second UpdateLimiters command after speedLimitUpdate, got %d", len(limiterCmds))
	}
	_ = json.Unmarshal(limiterCmds[len(limiterCmds)-1].Data, &updPayload)
	if len(updPayload.Data.Limits) != 1 || updPayload.Data.Limits[0] != "$ 25MB 25MB" {
		t.Fatalf("expected updated limiter rate $ 25MB 25MB, got %+v", updPayload)
	}

	// 6. Deleting an in-use speed limit must be rejected.
	delBusy := callHandlerJSON(t, h.speedLimitDelete, map[string]interface{}{"id": speedID}, nil)
	if int(delBusy["code"].(float64)) == 0 {
		t.Fatalf("expected in-use speed limit delete to fail, got %#v", delBusy)
	}

	// 7. Unbind speed limit from user_tunnel, then delete succeeds.
	unbindRes := callHandlerJSON(t, h.userTunnelUpdate, map[string]interface{}{
		"id":      utID,
		"flow":    50,
		"num":     5,
		"speedId": nil,
		"status":  1,
	}, nil)
	if int(unbindRes["code"].(float64)) != 0 {
		t.Fatalf("unbind speedId failed: %#v", unbindRes)
	}
	delOK := callHandlerJSON(t, h.speedLimitDelete, map[string]interface{}{"id": speedID}, nil)
	if int(delOK["code"].(float64)) != 0 {
		t.Fatalf("expected unbound speed limit delete to succeed, got %#v", delOK)
	}
}

func TestUserTunnelQuotasResetExpiryAndPackage(t *testing.T) {
	r, err := repo.Open(filepath.Join(t.TempDir(), "phase7-user-tunnel.db"))
	if err != nil {
		t.Fatalf("open repo: %v", err)
	}
	defer r.Close()

	h := New(r, "test-secret")
	now := time.Now()
	nowMs := now.UnixMilli()

	// Seed user (role_id=1, high overall quota so per-tunnel quota triggers first), 2 tunnels, 1 node.
	if err := r.DB().Create(&model.Node{
		ID: 1, Name: "n1", Secret: "s1", ServerIP: "127.0.0.1", Port: "10000-20000", TCPListenAddr: "[::]", UDPListenAddr: "[::]", CreatedTime: nowMs, Status: 1,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Create(&model.User{
		ID: 2, User: "bob", Pwd: "pwd", RoleID: 1, ExpTime: 0, Flow: 500, FlowMiB: 500 * 1024, Num: 20, CreatedTime: nowMs, Status: 1,
	}).Error; err != nil {
		t.Fatal(err)
	}
	for _, tid := range []int64{10, 20} {
		if err := r.DB().Create(&model.Tunnel{
			ID: tid, Name: fmt.Sprintf("tun-%d", tid), TrafficRatio: 1.0, Type: 1, Protocol: "tls", Flow: 1, CreatedTime: nowMs, UpdatedTime: nowMs, Status: 1,
		}).Error; err != nil {
			t.Fatal(err)
		}
		if err := r.DB().Create(&model.ChainTunnel{TunnelID: tid, ChainType: "1", NodeID: 1}).Error; err != nil {
			t.Fatal(err)
		}
	}

	// Assign tunnel 10 with 1 MiB quota & max 1 rule, and tunnel 20 with unlimited quota & max 5 rules.
	ut1Res := callHandlerJSON(t, h.userTunnelAssign, map[string]interface{}{
		"userId": 2, "tunnelId": 10, "flowMiB": 1, "num": 1, "flowResetTime": 1,
	}, nil)
	if int(ut1Res["code"].(float64)) != 0 {
		t.Fatalf("assign tunnel 10 failed: %#v", ut1Res)
	}
	ut1ID := int64(ut1Res["data"].(map[string]interface{})["id"].(float64))

	ut2Res := callHandlerJSON(t, h.userTunnelAssign, map[string]interface{}{
		"userId": 2, "tunnelId": 20, "flowMiB": 0, "num": 5, "expTime": nowMs - 1000,
	}, nil)
	if int(ut2Res["code"].(float64)) != 0 {
		t.Fatalf("assign tunnel 20 failed: %#v", ut2Res)
	}
	ut2ID := int64(ut2Res["data"].(map[string]interface{})["id"].(float64))

	// Duplicate assign rejected.
	if dup := callHandlerJSON(t, h.userTunnelAssign, map[string]interface{}{"userId": 2, "tunnelId": 10}, nil); int(dup["code"].(float64)) == 0 {
		t.Fatalf("expected duplicate user_tunnel assign to fail")
	}

	// Seed 1 active forward on tunnel 10 and 1 active forward on tunnel 20.
	if err := r.DB().Create(&model.Forward{ID: 101, UserID: 2, UserName: "bob", Name: "f101", TunnelID: 10, RemoteAddr: "1.1.1.1:80", Strategy: "fifo", CreatedTime: nowMs, UpdatedTime: nowMs, Status: 1}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Create(&model.Forward{ID: 102, UserID: 2, UserName: "bob", Name: "f102", TunnelID: 20, RemoteAddr: "1.1.1.1:81", Strategy: "fifo", CreatedTime: nowMs, UpdatedTime: nowMs, Status: 1}).Error; err != nil {
		t.Fatal(err)
	}

	// Per-tunnel rule cap blocks creating a 2nd forward on tunnel 10.
	if err := h.checkUserForwardQuotaForCreate(2, 1, 10); err == nil || !strings.Contains(err.Error(), "该隧道最大转发规则数上限") {
		t.Fatalf("expected per-tunnel rule cap error on tunnel 10, got %v", err)
	}
	// Expired user_tunnel blocks creating on tunnel 20.
	if err := h.checkUserForwardQuotaForCreate(2, 1, 20); err == nil || !strings.Contains(err.Error(), "该隧道权限已到期") {
		t.Fatalf("expected per-tunnel expired error on tunnel 20, got %v", err)
	}

	// pauseExpiredUsersForwards pauses forward 102 (expired tunnel 20) while leaving forward 101 (tunnel 10) running!
	h.pauseExpiredUsersForwards(nowMs)
	if got := mustHandlerCount(t, h, "SELECT status FROM forward WHERE id = 102"); got != 0 {
		t.Fatalf("expected expired user_tunnel forward 102 to be paused, got status=%d", got)
	}
	if got := mustHandlerCount(t, h, "SELECT status FROM forward WHERE id = 101"); got != 1 {
		t.Fatalf("expected healthy tunnel 10 forward 101 to remain active, got status=%d", got)
	}

	// Unexpire tunnel 20 and reactivate forward 102 to test isolated flow quota enforcement on tunnel 10.
	_ = r.DB().Model(&model.UserTunnel{}).Where("id = ?", ut2ID).Update("exp_time", 0).Error
	_ = r.DB().Model(&model.Forward{}).Where("id = 102").Update("status", 1).Error

	// Exceed tunnel 10's 1 MiB quota via flow upload batch -> pauses ONLY forward 101, not forward 102!
	metas, err := r.GetFlowUploadForwardMetas([]int64{101})
	if err != nil {
		t.Fatal(err)
	}
	batch := h.buildFlowUploadBatch([]flowItem{{N: fmt.Sprintf("101_2_%d", ut1ID), U: mibBytes, D: 100}}, metas)
	if err := h.applyFlowUploadBatch(1, batch, now); err != nil {
		t.Fatalf("applyFlowUploadBatch failed: %v", err)
	}
	if got := mustHandlerCount(t, h, "SELECT status FROM forward WHERE id = 101"); got != 0 {
		t.Fatalf("expected over-quota tunnel 10 forward 101 to be paused, got status=%d", got)
	}
	if got := mustHandlerCount(t, h, "SELECT status FROM forward WHERE id = 102"); got != 1 {
		t.Fatalf("expected unaffected tunnel 20 forward 102 to stay active, got status=%d", got)
	}
	// Resume on over-quota tunnel 10 must be rejected.
	if err := h.checkUserForwardQuotaForResume(2, 1, 10); err == nil || !strings.Contains(err.Error(), "该隧道流量已用完") {
		t.Fatalf("expected per-tunnel flow exceeded error on resume, got %v", err)
	}

	// Reset user_tunnel 10 flow (type=2) -> zeroes user_tunnel counters and resumes forward 101!
	resetRes := callHandlerJSON(t, h.userResetFlow, map[string]interface{}{"id": ut1ID, "type": 2}, nil)
	if int(resetRes["code"].(float64)) != 0 {
		t.Fatalf("reset user_tunnel flow failed: %#v", resetRes)
	}
	if got := mustHandlerCount(t, h, fmt.Sprintf("SELECT in_flow + out_flow FROM user_tunnel WHERE id = %d", ut1ID)); got != 0 {
		t.Fatalf("expected user_tunnel flow to be 0 after type=2 reset, got %d", got)
	}
	if got := mustHandlerCount(t, h, "SELECT status FROM forward WHERE id = 101"); got != 1 {
		t.Fatalf("expected forward 101 to auto-resume after type=2 reset, got status=%d", got)
	}

	// Verify /api/v1/user/package returns detailed tunnelPermissions.
	pkgRes := callHandlerJSON(t, h.userPackage, map[string]interface{}{}, &auth.Claims{Sub: "2", RoleID: 1})
	if int(pkgRes["code"].(float64)) != 0 {
		t.Fatalf("userPackage failed: %#v", pkgRes)
	}
	pkgData := pkgRes["data"].(map[string]interface{})
	perms, ok := pkgData["tunnelPermissions"].([]interface{})
	if !ok || len(perms) != 2 {
		t.Fatalf("expected 2 tunnelPermissions in userPackage, got %#v", pkgData["tunnelPermissions"])
	}

	// Verify monthly reset of user_tunnel also auto-resumes quota-paused forwards on that tunnel.
	pastReset := time.Date(2026, 2, 1, 0, 0, 0, 0, time.Local).UnixMilli()
	_ = r.DB().Model(&model.UserTunnel{}).Where("id = ?", ut1ID).Updates(map[string]interface{}{
		"in_flow":         mibBytes * 2,
		"flow_reset_time": 1,
		"flow_reset_at":   pastReset,
	}).Error
	h.enforceUserTunnelForwardLimits(ut1ID)
	if got := mustHandlerCount(t, h, "SELECT status FROM forward WHERE id = 101"); got != 0 {
		t.Fatalf("expected over-quota tunnel 10 forward 101 to be paused before monthly reset, got status=%d", got)
	}

	h.resetMonthlyFlow(time.Date(2026, 3, 2, 0, 0, 0, 0, time.Local))
	if got := mustHandlerCount(t, h, fmt.Sprintf("SELECT in_flow + out_flow FROM user_tunnel WHERE id = %d", ut1ID)); got != 0 {
		t.Fatalf("expected monthly reset to clear user_tunnel flow, got %d", got)
	}
	if got := mustHandlerCount(t, h, "SELECT status FROM forward WHERE id = 101"); got != 1 {
		t.Fatalf("expected monthly reset of user_tunnel to auto-resume quota-paused forward 101, got status=%d", got)
	}

	// Remove user_tunnel 20 -> deletes its forwards and the user_tunnel row.
	rmRes := callHandlerJSON(t, h.userTunnelRemove, map[string]interface{}{"id": ut2ID}, nil)
	if int(rmRes["code"].(float64)) != 0 {
		t.Fatalf("remove user_tunnel failed: %#v", rmRes)
	}
	if got := mustHandlerCount(t, h, "SELECT COUNT(*) FROM forward WHERE id = 102"); got != 0 {
		t.Fatalf("expected forward 102 to be deleted on user_tunnel remove, got %d", got)
	}
}

func TestConfigCleanupPreservesSpeedLimitOnLookupFailure(t *testing.T) {
	a := newCleanupAgent(t)
	callback := "test:speed-limit-lookup-failure"
	injected := 0
	if err := a.h.repo.DB().Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "speed_limit" {
			injected++
			tx.AddError(errors.New("injected speed_limit lookup failure"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.h.repo.DB().Callback().Query().Remove(callback) })

	a.h.cleanNodeConfigs(1, `{"limiters":[{"name":"42"}]}`)
	a.probe(t)
	if injected == 0 {
		t.Fatalf("expected speed_limit lookup to be invoked")
	}
	if cmds := a.commandsOfType("DeleteLimiters"); len(cmds) != 0 {
		t.Fatalf("lookup failure must not delete limiter: %+v", cmds)
	}
}

func TestParseTunnelFlowBillingValidation(t *testing.T) {
	if f, r, err := parseTunnelFlowBilling(map[string]interface{}{"flow": float64(2), "trafficRatio": 1.5}, 1, 1.0); err != nil || f != 2 || r != 1.5 {
		t.Fatalf("unexpected valid parse: flow=%d ratio=%v err=%v", f, r, err)
	}
	if f, r, err := parseTunnelFlowBilling(map[string]interface{}{"flow": float64(1), "trafficRatio": 0.0}, 2, 2.0); err != nil || f != 1 || r != 0.0 {
		t.Fatalf("expected zero ratio to be preserved: flow=%d ratio=%v err=%v", f, r, err)
	}
	if _, _, err := parseTunnelFlowBilling(map[string]interface{}{"flow": float64(3)}, 1, 1.0); err == nil {
		t.Fatalf("expected invalid flow=3 error")
	}
	if _, _, err := parseTunnelFlowBilling(map[string]interface{}{"trafficRatio": -0.5}, 1, 1.0); err == nil {
		t.Fatalf("expected negative ratio error")
	}
	if _, _, err := parseTunnelFlowBilling(map[string]interface{}{"trafficRatio": 100.5}, 1, 1.0); err == nil {
		t.Fatalf("expected >100 ratio error")
	}
	// Ensure sql import used in future-proof check
	var _ sql.NullInt64
}

func TestTunnelCreatePersistsZeroTrafficRatio(t *testing.T) {
	r, err := repo.Open(filepath.Join(t.TempDir(), "zero-ratio.db"))
	if err != nil {
		t.Fatalf("open repo: %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })
	h := &Handler{repo: r}
	nowMs := time.Now().UnixMilli()

	if err := r.DB().Create(&model.Node{
		ID: 1, Name: "n1", Secret: "node-sec", ServerIP: "127.0.0.1", Port: "10000-20000", TCPListenAddr: "[::]", UDPListenAddr: "[::]", CreatedTime: nowMs, Status: 1,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Create(&model.User{
		ID: 2, User: "bob", Pwd: "pwd", RoleID: 1, Flow: 10, FlowMiB: 10 * 1024, Num: 10, CreatedTime: nowMs, Status: 1,
	}).Error; err != nil {
		t.Fatal(err)
	}

	// Create tunnel with explicit trafficRatio: 0 (free tunnel).
	res := callHandlerJSON(t, h.tunnelCreate, map[string]interface{}{
		"name":         "free-tunnel",
		"type":         1,
		"flow":         1,
		"trafficRatio": 0,
		"inNodeId": []map[string]interface{}{
			{"nodeId": 1, "chainType": 1, "protocol": "tls"},
		},
	}, &auth.Claims{Sub: "1", RoleID: 0})
	if int(res["code"].(float64)) != 0 {
		t.Fatalf("tunnelCreate with trafficRatio=0 failed: %#v", res)
	}

	var freeTun model.Tunnel
	if err := r.DB().Where("name = ?", "free-tunnel").First(&freeTun).Error; err != nil {
		t.Fatalf("query free-tunnel: %v", err)
	}
	if freeTun.TrafficRatio != 0 {
		t.Fatalf("expected persisted traffic_ratio=0 for free-tunnel, got %v", freeTun.TrafficRatio)
	}
	rec, err := h.getTunnelRecord(freeTun.ID)
	if err != nil || rec == nil {
		t.Fatalf("getTunnelRecord failed: %v", err)
	}
	if rec.TrafficRatio != 0 {
		t.Fatalf("expected getTunnelRecord TrafficRatio=0, got %v", rec.TrafficRatio)
	}

	// Verify omitting trafficRatio still defaults to 1.0.
	defRes := callHandlerJSON(t, h.tunnelCreate, map[string]interface{}{
		"name": "default-ratio-tunnel",
		"type": 1,
		"flow": 1,
		"inNodeId": []map[string]interface{}{
			{"nodeId": 1, "chainType": 1, "protocol": "tls"},
		},
	}, &auth.Claims{Sub: "1", RoleID: 0})
	if int(defRes["code"].(float64)) != 0 {
		t.Fatalf("tunnelCreate default ratio failed: %#v", defRes)
	}
	var defTun model.Tunnel
	if err := r.DB().Where("name = ?", "default-ratio-tunnel").First(&defTun).Error; err != nil {
		t.Fatalf("query default-ratio-tunnel: %v", err)
	}
	if defTun.TrafficRatio != 1.0 {
		t.Fatalf("expected omitted traffic_ratio to default to 1.0, got %v", defTun.TrafficRatio)
	}

	// Verify 0x tunnel bills 0 bytes on /flow/upload.
	ut := model.UserTunnel{UserID: 2, TunnelID: freeTun.ID, Flow: 10, FlowMiB: 10 * 1024, Num: 5, Status: 1}
	if err := r.DB().Create(&ut).Error; err != nil {
		t.Fatal(err)
	}
	fwd := model.Forward{ID: 501, UserID: 2, UserName: "bob", Name: "f-free", TunnelID: freeTun.ID, RemoteAddr: "1.1.1.1:80", Strategy: "fifo", CreatedTime: nowMs, UpdatedTime: nowMs, Status: 1}
	if err := r.DB().Create(&fwd).Error; err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal([]flowItem{{N: fmt.Sprintf("501_2_%d", ut.ID), U: 4096, D: 8192}})
	w := httptest.NewRecorder()
	h.flowUpload(w, httptest.NewRequest(http.MethodPost, "/flow/upload?secret=node-sec", bytes.NewReader(body)))
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "ok" {
		t.Fatalf("flowUpload failed: code=%d body=%q", w.Code, w.Body.String())
	}
	if got := mustHandlerCount(t, h, "SELECT in_flow + out_flow FROM forward WHERE id = 501"); got != 0 {
		t.Fatalf("expected 0 billed bytes on 0x forward, got %d", got)
	}
	if got := mustHandlerCount(t, h, "SELECT in_flow + out_flow FROM user WHERE id = 2"); got != 0 {
		t.Fatalf("expected 0 billed bytes on user for 0x tunnel, got %d", got)
	}
	if got := mustHandlerCount(t, h, fmt.Sprintf("SELECT in_flow + out_flow FROM user_tunnel WHERE id = %d", ut.ID)); got != 0 {
		t.Fatalf("expected 0 billed bytes on user_tunnel for 0x tunnel, got %d", got)
	}
}

func TestConcurrentForwardCreateAndMigrateEnforceUserTunnelNumLimit(t *testing.T) {
	a := newCleanupAgent(t)
	h := a.h
	r := h.repo
	nowMs := time.Now().UnixMilli()

	// Allow a wide port range on node 1 so concurrent creates never collide on ports.
	if err := r.DB().Model(&model.Node{}).Where("id = 1").Updates(map[string]interface{}{
		"port":            "10000-20000",
		"tcp_listen_addr": "[::]",
		"udp_listen_addr": "[::]",
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Create(&model.User{
		ID: 2, User: "bob", Pwd: "pwd", RoleID: 1, Flow: 100, FlowMiB: 100 * 1024, Num: 20, CreatedTime: nowMs, Status: 1,
	}).Error; err != nil {
		t.Fatal(err)
	}
	for _, tid := range []int64{10, 20, 30, 40} {
		if err := r.DB().Create(&model.Tunnel{
			ID: tid, Name: fmt.Sprintf("tun-%d", tid), TrafficRatio: 1.0, Type: 1, Protocol: "tls", Flow: 1, CreatedTime: nowMs, UpdatedTime: nowMs, Status: 1,
		}).Error; err != nil {
			t.Fatal(err)
		}
		if err := r.DB().Create(&model.ChainTunnel{TunnelID: tid, ChainType: "1", NodeID: 1}).Error; err != nil {
			t.Fatal(err)
		}
	}
	// Tunnel 10: max 1 rule; Tunnel 20: max 1 rule (update migration target); Tunnel 30: max 5 rules (source); Tunnel 40: max 1 rule (batch migration target).
	for _, ut := range []model.UserTunnel{
		{UserID: 2, TunnelID: 10, Num: 1, Status: 1},
		{UserID: 2, TunnelID: 20, Num: 1, Status: 1},
		{UserID: 2, TunnelID: 30, Num: 5, Status: 1},
		{UserID: 2, TunnelID: 40, Num: 1, Status: 1},
	} {
		if err := r.DB().Create(&ut).Error; err != nil {
			t.Fatal(err)
		}
	}

	userClaims := &auth.Claims{Sub: "2", RoleID: 1}

	// Subtest 1: 6 concurrent forwardCreate requests targeting tunnel 10 (user_tunnel.num = 1).
	const workers = 6
	startCreate := make(chan struct{})
	createResults := make([]map[string]interface{}, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		i := i
		go func() {
			defer wg.Done()
			<-startCreate
			createResults[i] = callHandlerJSON(t, h.forwardCreate, map[string]interface{}{
				"name":       fmt.Sprintf("concurrent-%d", i),
				"tunnelId":   10,
				"remoteAddr": "1.1.1.1:80",
				"inPort":     11000 + i,
			}, userClaims)
		}()
	}
	close(startCreate)
	wg.Wait()

	successes := 0
	for _, res := range createResults {
		if int(res["code"].(float64)) == 0 {
			successes++
		} else if msg, _ := res["msg"].(string); !strings.Contains(msg, "已达到该隧道最大转发规则数上限") {
			t.Fatalf("unexpected create rejection msg: %#v", res)
		}
	}
	if successes != 1 {
		t.Fatalf("expected exactly 1 concurrent forwardCreate to succeed for num=1, got %d (results=%#v)", successes, createResults)
	}
	if got := mustHandlerCount(t, h, "SELECT COUNT(*) FROM forward WHERE user_id = 2 AND tunnel_id = 10"); got != 1 {
		t.Fatalf("expected exactly 1 forward row in tunnel 10, got %d", got)
	}

	// Subtest 2: 2 concurrent forwardUpdate migrations into tunnel 20 (user_tunnel.num = 1).
	for idx, fid := range []int64{301, 302} {
		if err := r.DB().Create(&model.Forward{
			ID: fid, UserID: 2, UserName: "bob", Name: fmt.Sprintf("mig-%d", idx), TunnelID: 30, RemoteAddr: "1.1.1.1:80", Strategy: "fifo", CreatedTime: nowMs, UpdatedTime: nowMs, Status: 1,
		}).Error; err != nil {
			t.Fatal(err)
		}
		if err := r.DB().Create(&model.ForwardPort{ForwardID: fid, NodeID: 1, Port: 12000 + idx}).Error; err != nil {
			t.Fatal(err)
		}
	}

	startMigrate := make(chan struct{})
	migrateResults := make([]map[string]interface{}, 2)
	wg.Add(2)
	for i, fid := range []int64{301, 302} {
		i, fid := i, fid
		go func() {
			defer wg.Done()
			<-startMigrate
			migrateResults[i] = callHandlerJSON(t, h.forwardUpdate, map[string]interface{}{
				"id":         fid,
				"name":       fmt.Sprintf("mig-%d", i),
				"tunnelId":   20,
				"remoteAddr": "1.1.1.1:80",
				"inPort":     13000 + i,
			}, userClaims)
		}()
	}
	close(startMigrate)
	wg.Wait()

	migSuccess := 0
	for _, res := range migrateResults {
		if int(res["code"].(float64)) == 0 {
			migSuccess++
		} else if msg, _ := res["msg"].(string); !strings.Contains(msg, "已达到该隧道最大转发规则数上限") {
			t.Fatalf("unexpected migrate rejection msg: %#v", res)
		}
	}
	if migSuccess != 1 {
		t.Fatalf("expected exactly 1 concurrent migration into num=1 tunnel to succeed, got %d (results=%#v)", migSuccess, migrateResults)
	}
	if got := mustHandlerCount(t, h, "SELECT COUNT(*) FROM forward WHERE user_id = 2 AND tunnel_id = 20"); got != 1 {
		t.Fatalf("expected exactly 1 forward row in tunnel 20 after concurrent migration, got %d", got)
	}

	// Subtest 3: 2 concurrent forwardBatchChangeTunnel migrations into tunnel 40 (user_tunnel.num = 1).
	for idx, fid := range []int64{303, 304} {
		if err := r.DB().Create(&model.Forward{
			ID: fid, UserID: 2, UserName: "bob", Name: fmt.Sprintf("batch-mig-%d", idx), TunnelID: 30, RemoteAddr: "1.1.1.1:80", Strategy: "fifo", CreatedTime: nowMs, UpdatedTime: nowMs, Status: 1,
		}).Error; err != nil {
			t.Fatal(err)
		}
		if err := r.DB().Create(&model.ForwardPort{ForwardID: fid, NodeID: 1, Port: 14000 + idx}).Error; err != nil {
			t.Fatal(err)
		}
	}
	startBatchMigrate := make(chan struct{})
	batchMigrateResults := make([]map[string]interface{}, 2)
	wg.Add(2)
	for i, fid := range []int64{303, 304} {
		i, fid := i, fid
		go func() {
			defer wg.Done()
			<-startBatchMigrate
			batchMigrateResults[i] = callHandlerJSON(t, h.forwardBatchChangeTunnel, map[string]interface{}{
				"forwardIds":     []int64{fid},
				"targetTunnelId": 40,
			}, userClaims)
		}()
	}
	close(startBatchMigrate)
	wg.Wait()

	batchSuccess := 0
	for _, res := range batchMigrateResults {
		if int(res["code"].(float64)) != 0 {
			t.Fatalf("unexpected batch change tunnel outer error: %#v", res)
		}
		data := res["data"].(map[string]interface{})
		batchSuccess += int(data["successCount"].(float64))
	}
	if batchSuccess != 1 {
		t.Fatalf("expected exactly 1 concurrent batch migration into num=1 tunnel to succeed, got %d (results=%#v)", batchSuccess, batchMigrateResults)
	}
	if got := mustHandlerCount(t, h, "SELECT COUNT(*) FROM forward WHERE user_id = 2 AND tunnel_id = 40"); got != 1 {
		t.Fatalf("expected exactly 1 forward row in tunnel 40 after concurrent batch migration, got %d", got)
	}
}

func TestAutoResumeSkipsManuallyPausedForwards(t *testing.T) {
	a := newCleanupAgent(t)
	h := a.h
	r := h.repo
	nowMs := time.Now().UnixMilli()
	const mibBytes = int64(1024 * 1024)

	if err := r.DB().Model(&model.Node{}).Where("id = 1").Updates(map[string]interface{}{
		"port":            "30000-30100",
		"tcp_listen_addr": "[::]",
		"udp_listen_addr": "[::]",
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Create(&model.User{
		ID: 2, User: "bob", Pwd: "pwd", RoleID: 1, Flow: 0, FlowMiB: 100, FlowResetTime: 1, Num: 10, CreatedTime: nowMs, Status: 1,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Create(&model.Tunnel{
		ID: 10, Name: "tun-10", TrafficRatio: 1.0, Type: 1, Protocol: "tls", Flow: 1, CreatedTime: nowMs, UpdatedTime: nowMs, Status: 1,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Create(&model.ChainTunnel{TunnelID: 10, ChainType: "1", NodeID: 1}).Error; err != nil {
		t.Fatal(err)
	}
	ut := model.UserTunnel{UserID: 2, TunnelID: 10, FlowMiB: 10, FlowResetTime: 1, Num: 10, Status: 1}
	if err := r.DB().Create(&ut).Error; err != nil {
		t.Fatal(err)
	}

	// Two active forwards on tunnel 10: 201 (will be manually paused) and 202 (will be quota-paused).
	for idx, fid := range []int64{201, 202} {
		if err := r.DB().Create(&model.Forward{
			ID: fid, UserID: 2, UserName: "bob", Name: fmt.Sprintf("fwd-%d", fid), TunnelID: 10, RemoteAddr: "1.1.1.1:80", Strategy: "fifo", CreatedTime: nowMs, UpdatedTime: nowMs, Status: 1,
		}).Error; err != nil {
			t.Fatal(err)
		}
		if err := r.DB().Create(&model.ForwardPort{ForwardID: fid, NodeID: 1, Port: 30001 + idx}).Error; err != nil {
			t.Fatal(err)
		}
	}

	userClaims := &auth.Claims{Sub: "2", RoleID: 1}
	manualServicePrefix := fmt.Sprintf("201_2_%d", ut.ID)
	quotaServicePrefix := fmt.Sprintf("202_2_%d", ut.ID)

	// 1. User manually pauses forward 201 via /api/v1/forward/pause.
	pauseRes := callHandlerJSON(t, h.forwardPause, map[string]interface{}{"id": 201}, userClaims)
	if int(pauseRes["code"].(float64)) != 0 {
		t.Fatalf("forwardPause 201 failed: %#v", pauseRes)
	}
	var f201 model.Forward
	if err := r.DB().Where("id = 201").First(&f201).Error; err != nil {
		t.Fatal(err)
	}
	if f201.Status != 0 || f201.PauseReason != model.ForwardPauseReasonManual {
		t.Fatalf("expected forward 201 status=0 pause_reason=manual, got status=%d pause_reason=%q", f201.Status, f201.PauseReason)
	}

	// 2. Monthly tunnel & user reset fires while traffic is NOT exceeded -> must NOT send ResumeService for manual pause.
	pastReset := time.Date(2026, 2, 1, 0, 0, 0, 0, time.Local).UnixMilli()
	_ = r.DB().Model(&model.UserTunnel{}).Where("id = ?", ut.ID).Update("flow_reset_at", pastReset).Error
	_ = r.DB().Model(&model.User{}).Where("id = 2").Update("flow_reset_at", pastReset).Error

	h.resetMonthlyFlow(time.Date(2026, 3, 2, 0, 0, 0, 0, time.Local))
	a.probe(t)
	if cmds := a.commandsOfType("ResumeService"); len(cmds) != 0 {
		t.Fatalf("expected 0 ResumeService commands on monthly reset for manually paused forward, got %+v", cmds)
	}
	if err := r.DB().Where("id = 201").First(&f201).Error; err != nil {
		t.Fatal(err)
	}
	if f201.Status != 0 || f201.PauseReason != model.ForwardPauseReasonManual {
		t.Fatalf("manually paused forward 201 should stay paused after monthly reset, got status=%d pause_reason=%q", f201.Status, f201.PauseReason)
	}

	// Manual flow reset (type=2 & type=1) must also leave manually paused forward 201 paused.
	if res := callHandlerJSON(t, h.userResetFlow, map[string]interface{}{"id": ut.ID, "type": 2}, nil); int(res["code"].(float64)) != 0 {
		t.Fatalf("userResetFlow type=2 failed: %#v", res)
	}
	if res := callHandlerJSON(t, h.userResetFlow, map[string]interface{}{"id": 2, "type": 1}, nil); int(res["code"].(float64)) != 0 {
		t.Fatalf("userResetFlow type=1 failed: %#v", res)
	}
	a.probe(t)
	if cmds := a.commandsOfType("ResumeService"); len(cmds) != 0 {
		t.Fatalf("expected 0 ResumeService commands on manual flow reset for manually paused forward, got %+v", cmds)
	}

	// 3. Exceed tunnel quota -> forward 202 pauses with reason=quota, while forward 201 keeps reason=manual.
	_ = r.DB().Model(&model.UserTunnel{}).Where("id = ?", ut.ID).Updates(map[string]interface{}{
		"in_flow":       mibBytes * 12,
		"flow_reset_at": pastReset,
	}).Error
	h.enforceUserTunnelForwardLimits(ut.ID)

	var f202 model.Forward
	if err := r.DB().Where("id = 202").First(&f202).Error; err != nil {
		t.Fatal(err)
	}
	if f202.Status != 0 || f202.PauseReason != model.ForwardPauseReasonQuota {
		t.Fatalf("expected forward 202 status=0 pause_reason=quota, got status=%d pause_reason=%q", f202.Status, f202.PauseReason)
	}
	if err := r.DB().Where("id = 201").First(&f201).Error; err != nil {
		t.Fatal(err)
	}
	if f201.Status != 0 || f201.PauseReason != model.ForwardPauseReasonManual {
		t.Fatalf("expected forward 201 to keep pause_reason=manual, got status=%d pause_reason=%q", f201.Status, f201.PauseReason)
	}

	// Monthly reset now auto-resumes ONLY quota-paused forward 202 and skips manually paused forward 201.
	h.resetMonthlyFlow(time.Date(2026, 3, 3, 0, 0, 0, 0, time.Local))
	a.probe(t)
	resumes := a.commandsOfType("ResumeService")
	if len(resumes) == 0 {
		t.Fatalf("expected ResumeService commands for quota-paused forward 202, got 0")
	}
	for _, cmd := range resumes {
		if !strings.Contains(string(cmd.Data), quotaServicePrefix) || strings.Contains(string(cmd.Data), manualServicePrefix) {
			t.Fatalf("expected ResumeService only for %s, got data=%s", quotaServicePrefix, string(cmd.Data))
		}
	}
	if err := r.DB().Where("id = 202").First(&f202).Error; err != nil {
		t.Fatal(err)
	}
	if f202.Status != 1 || f202.PauseReason != model.ForwardPauseReasonNone {
		t.Fatalf("expected forward 202 to auto-resume with empty pause_reason, got status=%d pause_reason=%q", f202.Status, f202.PauseReason)
	}
	if err := r.DB().Where("id = 201").First(&f201).Error; err != nil {
		t.Fatal(err)
	}
	if f201.Status != 0 || f201.PauseReason != model.ForwardPauseReasonManual {
		t.Fatalf("expected forward 201 to remain manually paused, got status=%d pause_reason=%q", f201.Status, f201.PauseReason)
	}

	// 4. User-level quota pause + user-level reset (type=1) also auto-resumes ONLY forward 202.
	_ = r.DB().Model(&model.User{}).Where("id = 2").Update("in_flow", mibBytes*120).Error
	h.enforceUserForwardFlowLimit(2)
	if err := r.DB().Where("id = 202").First(&f202).Error; err != nil {
		t.Fatal(err)
	}
	if f202.Status != 0 || f202.PauseReason != model.ForwardPauseReasonQuota {
		t.Fatalf("expected forward 202 user-quota paused, got status=%d pause_reason=%q", f202.Status, f202.PauseReason)
	}
	if res := callHandlerJSON(t, h.userResetFlow, map[string]interface{}{"id": 2, "type": 1}, nil); int(res["code"].(float64)) != 0 {
		t.Fatalf("userResetFlow type=1 after user quota failed: %#v", res)
	}
	a.probe(t)
	resumesAfterUserReset := a.commandsOfType("ResumeService")
	if len(resumesAfterUserReset) <= len(resumes) {
		t.Fatalf("expected additional ResumeService commands after user flow reset, got before=%d after=%d", len(resumes), len(resumesAfterUserReset))
	}
	for _, cmd := range resumesAfterUserReset[len(resumes):] {
		if !strings.Contains(string(cmd.Data), quotaServicePrefix) || strings.Contains(string(cmd.Data), manualServicePrefix) {
			t.Fatalf("expected user-reset ResumeService only for %s, got data=%s", quotaServicePrefix, string(cmd.Data))
		}
	}
	if err := r.DB().Where("id = 201").First(&f201).Error; err != nil {
		t.Fatal(err)
	}
	if f201.Status != 0 || f201.PauseReason != model.ForwardPauseReasonManual {
		t.Fatalf("expected forward 201 still manually paused after user reset, got status=%d pause_reason=%q", f201.Status, f201.PauseReason)
	}
}

func TestMigrationRollbackReservesSourceTunnelSlotDuringConcurrentCreate(t *testing.T) {
	var (
		gateMu           sync.Mutex
		interceptPrefix  string
		failIntercept    bool
		inFlightCh       chan struct{}
		releaseCh        chan struct{}
		inFlightSignaled bool
	)
	armIntercept := func(prefix string, shouldFail bool) (<-chan struct{}, chan struct{}) {
		gateMu.Lock()
		defer gateMu.Unlock()
		interceptPrefix = prefix
		failIntercept = shouldFail
		inFlightCh = make(chan struct{})
		releaseCh = make(chan struct{})
		inFlightSignaled = false
		return inFlightCh, releaseCh
	}
	clearIntercept := func() {
		gateMu.Lock()
		defer gateMu.Unlock()
		interceptPrefix = ""
		failIntercept = false
	}

	a := newCleanupAgentWithReply(t, func(cmd cleanupAgentCommand) ws.CommandResult {
		if cmd.Type != "UpdateService" && cmd.Type != "AddService" {
			return ws.CommandResult{Success: true}
		}
		gateMu.Lock()
		prefix := interceptPrefix
		shouldFail := failIntercept
		hit := prefix != "" && strings.Contains(string(cmd.Data), prefix)
		var sigCh, waitCh chan struct{}
		if hit && !inFlightSignaled {
			inFlightSignaled = true
			sigCh = inFlightCh
			waitCh = releaseCh
		}
		gateMu.Unlock()

		if !hit {
			return ws.CommandResult{Success: true}
		}
		if sigCh != nil {
			close(sigCh)
			<-waitCh
		}
		if shouldFail {
			return ws.CommandResult{Success: false, Message: "simulated node apply failure"}
		}
		return ws.CommandResult{Success: true}
	})
	h := a.h
	r := h.repo
	nowMs := time.Now().UnixMilli()

	if err := r.DB().Model(&model.Node{}).Where("id = 1").Updates(map[string]interface{}{
		"port":            "10000-20000",
		"tcp_listen_addr": "[::]",
		"udp_listen_addr": "[::]",
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Create(&model.User{
		ID: 2, User: "bob", Pwd: "pwd", RoleID: 1, Flow: 100, FlowMiB: 100 * 1024, Num: 10, CreatedTime: nowMs, Status: 1,
	}).Error; err != nil {
		t.Fatal(err)
	}
	for _, tid := range []int64{10, 20} {
		if err := r.DB().Create(&model.Tunnel{
			ID: tid, Name: fmt.Sprintf("tun-%d", tid), TrafficRatio: 1.0, Type: 1, Protocol: "tls", Flow: 1, CreatedTime: nowMs, UpdatedTime: nowMs, Status: 1,
		}).Error; err != nil {
			t.Fatal(err)
		}
		if err := r.DB().Create(&model.ChainTunnel{TunnelID: tid, ChainType: "1", NodeID: 1}).Error; err != nil {
			t.Fatal(err)
		}
	}
	utSrc := model.UserTunnel{UserID: 2, TunnelID: 10, Num: 1, Status: 1}
	utDst := model.UserTunnel{UserID: 2, TunnelID: 20, Num: 5, Status: 1}
	if err := r.DB().Create(&utSrc).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Create(&utDst).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Create(&model.Forward{
		ID: 401, UserID: 2, UserName: "bob", Name: "f-orig", TunnelID: 10, RemoteAddr: "1.1.1.1:80", Strategy: "fifo", CreatedTime: nowMs, UpdatedTime: nowMs, Status: 1,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Create(&model.ForwardPort{ForwardID: 401, NodeID: 1, Port: 10001}).Error; err != nil {
		t.Fatal(err)
	}

	userClaims := &auth.Claims{Sub: "2", RoleID: 1}
	dstServicePrefix := fmt.Sprintf("401_2_%d", utDst.ID)

	// 1. forwardUpdate migration fails on node sync -> concurrent forwardCreate on source tunnel (num=1) must be blocked, and rollback leaves exactly 1 rule.
	inFlight, release := armIntercept(dstServicePrefix, true)
	updateDone := make(chan map[string]interface{}, 1)
	go func() {
		updateDone <- callHandlerJSON(t, h.forwardUpdate, map[string]interface{}{
			"id":         401,
			"name":       "f-orig",
			"tunnelId":   20,
			"remoteAddr": "1.1.1.1:80",
			"inPort":     10002,
		}, userClaims)
	}()

	<-inFlight
	// Confirm DB already points forward 401 at target tunnel 20 while node sync is still in flight.
	if got := mustHandlerCount(t, h, "SELECT COUNT(*) FROM forward WHERE user_id = 2 AND tunnel_id = 10"); got != 0 {
		t.Fatalf("expected DB count on source tunnel to be 0 mid-migration, got %d", got)
	}
	createDuringUpdate := callHandlerJSON(t, h.forwardCreate, map[string]interface{}{
		"name":       "f-race-update",
		"tunnelId":   10,
		"remoteAddr": "2.2.2.2:80",
		"inPort":     10003,
	}, userClaims)
	if int(createDuringUpdate["code"].(float64)) == 0 {
		t.Fatalf("expected concurrent forwardCreate on source tunnel 10 to be rejected while migration is in flight, got %#v", createDuringUpdate)
	}
	if msg, _ := createDuringUpdate["msg"].(string); !strings.Contains(msg, "已达到该隧道最大转发规则数上限") {
		t.Fatalf("unexpected concurrent create error: %#v", createDuringUpdate)
	}

	close(release)
	updateRes := <-updateDone
	clearIntercept()
	if int(updateRes["code"].(float64)) == 0 {
		t.Fatalf("expected forwardUpdate migration to fail on simulated node apply error, got %#v", updateRes)
	}
	if got := mustHandlerCount(t, h, "SELECT COUNT(*) FROM forward WHERE user_id = 2 AND tunnel_id = 10"); got != 1 {
		t.Fatalf("expected exactly 1 forward on source tunnel 10 after rollback, got %d", got)
	}
	if got := mustHandlerCount(t, h, "SELECT tunnel_id FROM forward WHERE id = 401"); got != 10 {
		t.Fatalf("expected forward 401 to roll back to tunnel 10, got tunnel_id=%d", got)
	}
	if got := h.reservedTunnelSlotCount(2, 10); got != 0 {
		t.Fatalf("expected 0 leaked slot reservations after forwardUpdate rollback, got %d", got)
	}

	// 2. forwardBatchChangeTunnel fails on node sync -> concurrent forwardCreate on source tunnel (num=1) must also be blocked, and rollback leaves 1 rule.
	inFlight, release = armIntercept(dstServicePrefix, true)
	batchDone := make(chan map[string]interface{}, 1)
	go func() {
		batchDone <- callHandlerJSON(t, h.forwardBatchChangeTunnel, map[string]interface{}{
			"forwardIds":     []int64{401},
			"targetTunnelId": 20,
		}, userClaims)
	}()

	<-inFlight
	createDuringBatch := callHandlerJSON(t, h.forwardCreate, map[string]interface{}{
		"name":       "f-race-batch",
		"tunnelId":   10,
		"remoteAddr": "2.2.2.2:80",
		"inPort":     10004,
	}, userClaims)
	if int(createDuringBatch["code"].(float64)) == 0 {
		t.Fatalf("expected concurrent forwardCreate on source tunnel 10 to be rejected during batch migration, got %#v", createDuringBatch)
	}
	if msg, _ := createDuringBatch["msg"].(string); !strings.Contains(msg, "已达到该隧道最大转发规则数上限") {
		t.Fatalf("unexpected concurrent create error during batch migration: %#v", createDuringBatch)
	}

	close(release)
	batchRes := <-batchDone
	clearIntercept()
	if data, ok := batchRes["data"].(map[string]interface{}); !ok || int(data["failCount"].(float64)) != 1 {
		t.Fatalf("expected batch migration failCount=1 on simulated node apply error, got %#v", batchRes)
	}
	if got := mustHandlerCount(t, h, "SELECT COUNT(*) FROM forward WHERE user_id = 2 AND tunnel_id = 10"); got != 1 {
		t.Fatalf("expected exactly 1 forward on source tunnel 10 after batch rollback, got %d", got)
	}
	if got := h.reservedTunnelSlotCount(2, 10); got != 0 {
		t.Fatalf("expected 0 leaked slot reservations after batch rollback, got %d", got)
	}

	// 3. Successful migration still blocks mid-flight create, then releases source tunnel slot once migration commits.
	inFlight, release = armIntercept(dstServicePrefix, false)
	okUpdateDone := make(chan map[string]interface{}, 1)
	go func() {
		okUpdateDone <- callHandlerJSON(t, h.forwardUpdate, map[string]interface{}{
			"id":         401,
			"name":       "f-orig",
			"tunnelId":   20,
			"remoteAddr": "1.1.1.1:80",
			"inPort":     10005,
		}, userClaims)
	}()

	<-inFlight
	createMidSuccess := callHandlerJSON(t, h.forwardCreate, map[string]interface{}{
		"name":       "f-race-mid-ok",
		"tunnelId":   10,
		"remoteAddr": "2.2.2.2:80",
		"inPort":     10006,
	}, userClaims)
	if int(createMidSuccess["code"].(float64)) == 0 {
		t.Fatalf("expected create on source tunnel 10 to stay blocked until migration succeeds, got %#v", createMidSuccess)
	}

	close(release)
	okUpdateRes := <-okUpdateDone
	clearIntercept()
	if int(okUpdateRes["code"].(float64)) != 0 {
		t.Fatalf("expected forwardUpdate migration to succeed, got %#v", okUpdateRes)
	}
	if got := h.reservedTunnelSlotCount(2, 10); got != 0 {
		t.Fatalf("expected 0 slot reservations after successful migration, got %d", got)
	}
	createAfterSuccess := callHandlerJSON(t, h.forwardCreate, map[string]interface{}{
		"name":       "f-new-on-src",
		"tunnelId":   10,
		"remoteAddr": "3.3.3.3:80",
		"inPort":     10007,
	}, userClaims)
	if int(createAfterSuccess["code"].(float64)) != 0 {
		t.Fatalf("expected forwardCreate on source tunnel 10 to succeed after migration completed, got %#v", createAfterSuccess)
	}
	if got := mustHandlerCount(t, h, "SELECT COUNT(*) FROM forward WHERE user_id = 2 AND tunnel_id = 10"); got != 1 {
		t.Fatalf("expected 1 forward on tunnel 10 after post-migration create, got %d", got)
	}
	if got := mustHandlerCount(t, h, "SELECT COUNT(*) FROM forward WHERE user_id = 2 AND tunnel_id = 20"); got != 1 {
		t.Fatalf("expected 1 forward on tunnel 20 after migration, got %d", got)
	}
}

func TestQuotaPauseFailureRetriesUntilNodeConfirms(t *testing.T) {
	var (
		mu              sync.Mutex
		rejectPauseFor  = map[string]bool{}
		pauseCallCounts = map[string]int{}
	)
	a := newCleanupAgentWithReply(t, func(cmd cleanupAgentCommand) ws.CommandResult {
		if cmd.Type == "PauseService" {
			data := string(cmd.Data)
			mu.Lock()
			for prefix, reject := range rejectPauseFor {
				if strings.Contains(data, prefix) {
					pauseCallCounts[prefix]++
					if reject {
						mu.Unlock()
						return ws.CommandResult{Success: false, Message: "simulated pause rejection"}
					}
					break
				}
			}
			mu.Unlock()
		}
		return ws.CommandResult{Success: true}
	})
	h := a.h
	r := h.repo
	now := time.Now()
	nowMs := now.UnixMilli()
	const mibBytes = int64(1024 * 1024)

	if err := r.DB().Model(&model.Node{}).Where("id = 1").Updates(map[string]interface{}{
		"port":            "30000-30100",
		"tcp_listen_addr": "[::]",
		"udp_listen_addr": "[::]",
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Create(&model.Tunnel{
		ID: 10, Name: "tun-10", TrafficRatio: 1.0, Type: 1, Protocol: "tls", Flow: 1, CreatedTime: nowMs, UpdatedTime: nowMs, Status: 1,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Create(&model.ChainTunnel{TunnelID: 10, ChainType: "1", NodeID: 1}).Error; err != nil {
		t.Fatal(err)
	}

	// User 2: user-level quota 1 MiB, tunnel quota unlimited (0).
	if err := r.DB().Create(&model.User{
		ID: 2, User: "user-cap", Pwd: "pwd", RoleID: 1, Flow: 0, FlowMiB: 1, Num: 10, CreatedTime: nowMs, Status: 1,
	}).Error; err != nil {
		t.Fatal(err)
	}
	utUser := model.UserTunnel{UserID: 2, TunnelID: 10, Flow: 0, FlowMiB: 0, Num: 10, Status: 1}
	if err := r.DB().Create(&utUser).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Create(&model.Forward{
		ID: 601, UserID: 2, UserName: "user-cap", Name: "f-user-cap", TunnelID: 10, RemoteAddr: "1.1.1.1:80", Strategy: "fifo", CreatedTime: nowMs, UpdatedTime: nowMs, Status: 1,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Create(&model.ForwardPort{ForwardID: 601, NodeID: 1, Port: 30011}).Error; err != nil {
		t.Fatal(err)
	}

	// User 3: user-level quota high (100 MiB), tunnel quota 1 MiB.
	if err := r.DB().Create(&model.User{
		ID: 3, User: "tun-cap", Pwd: "pwd", RoleID: 1, Flow: 0, FlowMiB: 100, Num: 10, CreatedTime: nowMs, Status: 1,
	}).Error; err != nil {
		t.Fatal(err)
	}
	utTun := model.UserTunnel{UserID: 3, TunnelID: 10, Flow: 0, FlowMiB: 1, Num: 10, Status: 1}
	if err := r.DB().Create(&utTun).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Create(&model.Forward{
		ID: 602, UserID: 3, UserName: "tun-cap", Name: "f-tun-cap", TunnelID: 10, RemoteAddr: "1.1.1.1:81", Strategy: "fifo", CreatedTime: nowMs, UpdatedTime: nowMs, Status: 1,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Create(&model.ForwardPort{ForwardID: 602, NodeID: 1, Port: 30012}).Error; err != nil {
		t.Fatal(err)
	}

	prefix601 := fmt.Sprintf("601_2_%d", utUser.ID)
	prefix602 := fmt.Sprintf("602_3_%d", utTun.ID)

	// 1. User-level quota exceeded while node rejects PauseService:
	//    forward must stay status=1 with pause_pending=1, and retry on next flow upload until confirmed.
	mu.Lock()
	rejectPauseFor[prefix601] = true
	mu.Unlock()

	metas601, err := r.GetFlowUploadForwardMetas([]int64{601})
	if err != nil {
		t.Fatal(err)
	}
	batch1 := h.buildFlowUploadBatch([]flowItem{{N: prefix601, U: mibBytes, D: 100}}, metas601)
	if err := h.applyFlowUploadBatch(1, batch1, now); err != nil {
		t.Fatalf("applyFlowUploadBatch 601 #1 failed: %v", err)
	}
	var f601 model.Forward
	if err := r.DB().Where("id = 601").First(&f601).Error; err != nil {
		t.Fatal(err)
	}
	if f601.Status != 1 || f601.PausePending != 1 || f601.PauseReason != model.ForwardPauseReasonQuota {
		t.Fatalf("expected forward 601 to remain running with pause_pending=1 after rejected PauseService, got status=%d pending=%d reason=%q", f601.Status, f601.PausePending, f601.PauseReason)
	}

	// Node accepts PauseService on next flow upload -> retries and marks paused!
	mu.Lock()
	rejectPauseFor[prefix601] = false
	beforeRetry601 := pauseCallCounts[prefix601]
	mu.Unlock()

	batch2 := h.buildFlowUploadBatch([]flowItem{{N: prefix601, U: 1024, D: 1024}}, metas601)
	if err := h.applyFlowUploadBatch(1, batch2, now.Add(time.Second)); err != nil {
		t.Fatalf("applyFlowUploadBatch 601 #2 failed: %v", err)
	}
	mu.Lock()
	afterRetry601 := pauseCallCounts[prefix601]
	mu.Unlock()
	if afterRetry601 <= beforeRetry601 {
		t.Fatalf("expected PauseService retry on subsequent flow upload for forward 601, before=%d after=%d", beforeRetry601, afterRetry601)
	}
	if err := r.DB().Where("id = 601").First(&f601).Error; err != nil {
		t.Fatal(err)
	}
	if f601.Status != 0 || f601.PausePending != 0 || f601.PauseReason != model.ForwardPauseReasonQuota {
		t.Fatalf("expected forward 601 confirmed paused after retry, got status=%d pending=%d reason=%q", f601.Status, f601.PausePending, f601.PauseReason)
	}

	// 2. Tunnel-level quota exceeded while node rejects PauseService:
	//    forward stays status=1 with pause_pending=1, and background job retries until node confirms.
	mu.Lock()
	rejectPauseFor[prefix602] = true
	mu.Unlock()

	metas602, err := r.GetFlowUploadForwardMetas([]int64{602})
	if err != nil {
		t.Fatal(err)
	}
	batchTun := h.buildFlowUploadBatch([]flowItem{{N: prefix602, U: mibBytes, D: 100}}, metas602)
	if err := h.applyFlowUploadBatch(1, batchTun, now); err != nil {
		t.Fatalf("applyFlowUploadBatch 602 failed: %v", err)
	}
	var f602 model.Forward
	if err := r.DB().Where("id = 602").First(&f602).Error; err != nil {
		t.Fatal(err)
	}
	if f602.Status != 1 || f602.PausePending != 1 || f602.PauseReason != model.ForwardPauseReasonQuota {
		t.Fatalf("expected forward 602 to remain running with pause_pending=1 after rejected PauseService, got status=%d pending=%d reason=%q", f602.Status, f602.PausePending, f602.PauseReason)
	}

	// Background job runs while node accepts PauseService -> confirms pause even without new flow uploads.
	mu.Lock()
	rejectPauseFor[prefix602] = false
	beforeRetry602 := pauseCallCounts[prefix602]
	mu.Unlock()

	h.runResetAndExpiryJob(now.Add(time.Minute))
	mu.Lock()
	afterRetry602 := pauseCallCounts[prefix602]
	mu.Unlock()
	if afterRetry602 <= beforeRetry602 {
		t.Fatalf("expected background job to retry PauseService for forward 602, before=%d after=%d", beforeRetry602, afterRetry602)
	}
	if err := r.DB().Where("id = 602").First(&f602).Error; err != nil {
		t.Fatal(err)
	}
	if f602.Status != 0 || f602.PausePending != 0 || f602.PauseReason != model.ForwardPauseReasonQuota {
		t.Fatalf("expected forward 602 confirmed paused after background retry, got status=%d pending=%d reason=%q", f602.Status, f602.PausePending, f602.PauseReason)
	}

	// 3. Pending quota pause is cleared if flow is reset before node confirms PauseService.
	if res := callHandlerJSON(t, h.userResetFlow, map[string]interface{}{"id": utTun.ID, "type": 2}, nil); int(res["code"].(float64)) != 0 {
		t.Fatalf("reset utTun failed: %#v", res)
	}
	mu.Lock()
	rejectPauseFor[prefix602] = true
	mu.Unlock()
	batchTun2 := h.buildFlowUploadBatch([]flowItem{{N: prefix602, U: mibBytes, D: 200}}, metas602)
	if err := h.applyFlowUploadBatch(1, batchTun2, now.Add(2*time.Minute)); err != nil {
		t.Fatalf("applyFlowUploadBatch 602 #2 failed: %v", err)
	}
	if err := r.DB().Where("id = 602").First(&f602).Error; err != nil {
		t.Fatal(err)
	}
	if f602.Status != 1 || f602.PausePending != 1 {
		t.Fatalf("expected forward 602 pending pause again, got status=%d pending=%d", f602.Status, f602.PausePending)
	}
	// Now reset flow before background retry runs -> pending flag clears, background job must NOT pause it!
	mu.Lock()
	rejectPauseFor[prefix602] = false
	beforeAfterReset := pauseCallCounts[prefix602]
	mu.Unlock()
	if res := callHandlerJSON(t, h.userResetFlow, map[string]interface{}{"id": utTun.ID, "type": 2}, nil); int(res["code"].(float64)) != 0 {
		t.Fatalf("reset utTun #2 failed: %#v", res)
	}
	h.runResetAndExpiryJob(now.Add(3 * time.Minute))
	mu.Lock()
	afterResetRun := pauseCallCounts[prefix602]
	mu.Unlock()
	if afterResetRun != beforeAfterReset {
		t.Fatalf("expected no PauseService after quota reset cleared pending pause, before=%d after=%d", beforeAfterReset, afterResetRun)
	}
	if err := r.DB().Where("id = 602").First(&f602).Error; err != nil {
		t.Fatal(err)
	}
	if f602.Status != 1 || f602.PausePending != 0 || f602.PauseReason != model.ForwardPauseReasonNone {
		t.Fatalf("expected forward 602 running with cleared pending state after flow reset, got status=%d pending=%d reason=%q", f602.Status, f602.PausePending, f602.PauseReason)
	}
}

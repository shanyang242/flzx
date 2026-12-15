package handler

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go-backend/internal/auth"
	"go-backend/internal/http/middleware"
	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
	"go-backend/internal/ws"

	"gorm.io/gorm/logger"
)

func setupForwardReconciliation(t *testing.T, reply func(cleanupAgentCommand) ws.CommandResult) (*cleanupAgent, http.Handler, string) {
	t.Helper()
	a := newCleanupAgentWithReply(t, reply)
	h := a.h
	r := h.repo
	if err := r.DB().Model(&model.Node{}).Where("id=1").Update("port", "30000-30010,31000-31010").Error; err != nil {
		t.Fatal(err)
	}
	for _, row := range []any{
		&model.Tunnel{ID: 10, Name: "line", Type: 1, Protocol: "tls", TrafficRatio: 1, Flow: 1, Status: 1},
		&model.ChainTunnel{TunnelID: 10, ChainType: "1", NodeID: 1},
		&model.User{ID: 2, User: "review", Pwd: "unused", RoleID: 1, Status: 1},
		&model.UserTunnel{ID: 51, UserID: 2, TunnelID: 10, Status: 1},
		&model.Forward{ID: 31, UserID: 2, UserName: "review", Name: "rule", TunnelID: 10, RemoteAddr: "192.0.2.1:80", Strategy: "fifo", Status: 1},
		&model.ForwardPort{ForwardID: 31, NodeID: 1, Port: 30001},
	} {
		if err := r.DB().Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	h.Register(mux)
	const key = "local-review-key"
	token, err := auth.GenerateToken(1, "admin_user", 0, key)
	if err != nil {
		t.Fatal(err)
	}
	return a, middleware.JWT(middleware.AuthOptions{JWTSecret: key, GetUserAuthState: h.GetUserAuthState})(mux), token
}

func TestForwardRegressionFailedUpdate(t *testing.T) {
	a, router, token := setupForwardReconciliation(t, func(cmd cleanupAgentCommand) ws.CommandResult {
		if !strings.Contains(string(cmd.Data), ":30002") {
			return ws.CommandResult{Success: true}
		}
		switch cmd.Type {
		case "UpdateService":
			return ws.CommandResult{Message: "create service 31_2_51_tcp failed: listen tcp :30002: bind: address already in use"}
		case "AddService":
			return ws.CommandResult{Message: "service 31_2_51_tcp already exists"}
		}
		return ws.CommandResult{Success: true}
	})
	res := postJSON(t, router, token, "/api/v1/forward/update", map[string]any{"id": 31, "inPort": 30002})
	ports, err := a.h.listForwardPorts(31)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("updates=%d adds=%d API code=%d port before=30001 after=%d", len(a.commandsOfType("UpdateService")), len(a.commandsOfType("AddService")), res.Code, ports[0].Port)
	if res.Code == 0 || ports[0].Port != 30001 {
		t.Error("unsuccessful update was saved")
	}
	if len(a.commandsOfType("AddService")) != 0 || len(a.commandsOfType("DeleteService")) != 0 {
		t.Fatal("a conflict on a new port must not tear down the existing listener")
	}
}

func TestForwardRegressionMissingServiceFallback(t *testing.T) {
	for _, tc := range []struct {
		name        string
		updateError string
		addError    string
		wantAdds    int
		wantSuccess bool
	}{
		{"missing", "service 31_2_51_tcp not found", "", 1, true},
		{"already exists", "service 31_2_51_tcp not found", "service 31_2_51_tcp already exists", 1, false},
		{"missing dependency", "create service 31_2_51_tcp failed: chain not found", "", 0, false},
		{"agent timeout", "create service 31_2_51_tcp failed: dependency timeout", "", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _, _ := setupForwardReconciliation(t, func(cmd cleanupAgentCommand) ws.CommandResult {
				if cmd.Type == "UpdateService" {
					return ws.CommandResult{Message: tc.updateError}
				}
				if cmd.Type == "AddService" && tc.addError != "" {
					return ws.CommandResult{Message: tc.addError}
				}
				return ws.CommandResult{Success: true}
			})
			f, err := a.h.getForwardRecord(31)
			if err != nil {
				t.Fatal(err)
			}
			err = a.h.syncForwardServices(f, "UpdateService", true)
			if (err == nil) != tc.wantSuccess || len(a.commandsOfType("AddService")) != tc.wantAdds {
				t.Fatalf("err=%v adds=%d", err, len(a.commandsOfType("AddService")))
			}
		})
	}
}

func TestForwardRegressionPortGap(t *testing.T) {
	a, router, _ := setupForwardReconciliation(t, nil)
	token, err := auth.GenerateToken(2, "review", 1, "local-review-key")
	if err != nil {
		t.Fatal(err)
	}
	res := postJSON(t, router, token, "/api/v1/forward/create", map[string]any{"name": "gap", "tunnelId": 10, "inPort": 30500, "remoteAddr": "192.0.2.3:443"})
	t.Logf("API code=%d updates=%d", res.Code, len(a.commandsOfType("UpdateService")))
	if res.Code == 0 {
		t.Error("accepted port not in either range")
	}
}

func TestForwardRegressionReconnect(t *testing.T) {
	a, _, _ := setupForwardReconciliation(t, nil)
	if !a.h.redeployLocalNodeRuntime(1) {
		t.Fatal("unexpected deploy error")
	}
	cmds := a.commandsOfType("UpdateService")
	t.Logf("one tunnel, one forward, UpdateService calls=%d", len(cmds))
	if len(cmds) != 1 {
		t.Errorf("expected exactly one deployment, got %d", len(cmds))
	}
}

func TestForwardRegressionPending(t *testing.T) {
	a, _, _ := setupForwardReconciliation(t, nil)
	if err := a.h.repo.DB().Model(&model.User{}).Where("id=2").Updates(map[string]any{"flow_mib": 1, "in_flow": 1048576}).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.h.repo.MarkForwardPausePending(31, "quota", time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := a.h.redeployTunnelAndForwards(10); err != nil {
		t.Fatal(err)
	}
	cmds := a.commandsOfType("PauseService")
	t.Logf("updates=%d pauses=%d", len(a.commandsOfType("UpdateService")), len(cmds))
	if len(cmds) == 0 {
		t.Error("pending pause lost during tunnel deploy")
	}
}

func TestForwardRegressionCycle(t *testing.T) {
	for _, early := range []bool{false, true} {
		a, _, _ := setupForwardReconciliation(t, nil)
		now := time.Date(2026, 12, 1, 0, 0, 5, 0, time.Local)
		r := a.h.repo
		if err := r.DB().Model(&model.User{}).Where("id = 2").Updates(map[string]any{"flow_reset_at": now.AddDate(0, -1, 0).UnixMilli(), "flow_reset_time": 1, "flow_mib": 1, "in_flow": 1048576}).Error; err != nil {
			t.Fatal(err)
		}
		if err := r.UpdateForwardStatusWithReason(31, 0, "quota", now.Add(-time.Hour).UnixMilli()); err != nil {
			t.Fatal(err)
		}
		if early {
			batch := flowUploadBatch{flowDeltas: []repo.FlowUploadCounterDelta{{ForwardID: 31, UserID: 2, UserTunnelID: 51, InFlow: 25}}}
			if err := a.h.applyFlowUploadBatch(1, batch, now); err != nil {
				t.Fatal(err)
			}
		}
		a.h.runResetAndExpiryJob(now.Add(time.Minute))
		f, err := a.h.getForwardRecord(31)
		if err != nil {
			t.Fatal(err)
		}
		u, err := r.GetUserByID(2)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("upload first=%t used=%d status=%d reason=%q resume=%d", early, u.InFlow, f.Status, f.PauseReason, len(a.commandsOfType("ResumeService")))
		if f.Status != 1 || f.PauseReason != "" || (early && u.InFlow != 25) || (!early && u.InFlow != 0) {
			t.Error("wrong counter or state after cycle reset")
		}
	}
}

func TestForwardRegressionRevoke(t *testing.T) {
	a, router, token := setupForwardReconciliation(t, func(cmd cleanupAgentCommand) ws.CommandResult {
		if cmd.Type == "PauseService" && !strings.Contains(string(cmd.Data), "31_2_51_") {
			return ws.CommandResult{Message: "service not found"}
		}
		if (cmd.Type == "UpdateService" || cmd.Type == "AddService") && !strings.Contains(string(cmd.Data), "31_2_51_") {
			return ws.CommandResult{Message: "listen tcp :30001: bind: address already in use"}
		}
		return ws.CommandResult{Success: true}
	})
	initial, err := a.h.getForwardRecord(31)
	if err != nil {
		t.Fatal(err)
	}
	if err = a.h.syncForwardServices(initial, "UpdateService", true); err != nil {
		t.Fatal(err)
	}
	sent := a.commandsOfType("UpdateService")
	if len(sent) != 1 || !strings.Contains(string(sent[0].Data), "31_2_51_tcp") {
		t.Fatal("initial service was not deployed")
	}
	res := postJSON(t, router, token, "/api/v1/user/update", map[string]any{"id": 2, "user": "review", "tunnelIds": []int64{}})
	f, err := a.h.getForwardRecord(31)
	if err != nil {
		t.Fatal(err)
	}
	if res.Code != 0 || f.Status != 0 || f.PausePending != 0 || f.PauseReason != model.ForwardPauseReasonDisabled {
		t.Fatalf("revoke failed: %+v %+v", res, f)
	}
	commands := a.commandsOfType("DeleteService")
	if len(commands) != 1 || !strings.Contains(string(commands[0].Data), "31_2_51_tcp") {
		t.Fatalf("old deployment never targeted: %+v", commands)
	}
	if err := a.h.redeployTunnelAndForwards(10); err != nil {
		t.Fatal(err)
	}
	if len(a.commandsOfType("UpdateService")) != 1 || len(a.commandsOfType("AddService")) != 0 {
		t.Fatal("recreated listener after revocation")
	}
	if res := postJSON(t, router, token, "/api/v1/forward/resume", map[string]any{"id": 31}); res.Code == 0 {
		t.Fatal("resumed without restoring the grant")
	}
}

func TestForwardCleanupRecoversLegacyRevocationOnlyWhenGrantIsGone(t *testing.T) {
	a, _, _ := setupForwardReconciliation(t, nil)
	if err := a.h.repo.MarkForwardPausePending(31, model.ForwardPauseReasonDisabled, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	services := []namedConfigItem{{Name: "31_2_51_tcp"}, {Name: "31_2_51_udp"}}
	a.h.cleanOrphanedServices(1, services)
	if len(a.commandsOfType("DeleteService")) != 0 {
		t.Fatal("grant still exists")
	}
	// Reproduce the old state after a non-transactional grant removal.
	if err := a.h.repo.DB().Delete(&model.UserTunnel{}, 51).Error; err != nil {
		t.Fatal(err)
	}
	a.h.cleanOrphanedServices(1, []namedConfigItem{{Name: "31_3_51_tcp"}})
	a.h.cleanOrphanedServices(99, services)
	if rows, err := a.h.repo.PendingForwardCleanups(1); err != nil || len(rows) > 0 {
		t.Fatalf("invalid report queued: %+v %v", rows, err)
	}
	if len(a.commandsOfType("DeleteService")) != 0 {
		t.Fatal("accepted a report from a different user or node")
	}
	a.h.cleanOrphanedServices(1, services)
	f, err := a.h.getForwardRecord(31)
	if err != nil || f.Status != 0 || f.PausePending != 0 || f.PauseReason != model.ForwardPauseReasonDisabled {
		t.Fatalf("legacy pause still pending: %+v %v", f, err)
	}
	cmds := a.commandsOfType("DeleteService")
	if len(cmds) != 1 || !strings.Contains(string(cmds[0].Data), "31_2_51_tcp") {
		t.Fatalf("wrong deletion: %+v", cmds)
	}
}

func TestForwardRegressionTunnelDeletion(t *testing.T) {
	for _, op := range []string{"delete", "batch-delete", "delete-with-forwards", "batch-delete-with-forwards"} {
		t.Run(op, func(t *testing.T) {
			a, router, token := setupForwardReconciliation(t, nil)
			body := map[string]any{}
			if strings.HasPrefix(op, "batch-") {
				body["ids"] = []int64{10}
			} else {
				body["id"] = 10
			}
			if strings.HasSuffix(op, "with-forwards") {
				body["action"] = "delete_forwards"
			}
			res := postJSON(t, router, token, "/api/v1/tunnel/"+op, body)
			exists, err := a.h.repo.ForwardExists(31)
			if err != nil || res.Code != 0 || exists {
				t.Fatalf("delete failed: %+v exists=%t err=%v", res, exists, err)
			}
			cmds := a.commandsOfType("DeleteService")
			if len(cmds) != 1 || !strings.Contains(string(cmds[0].Data), "31_2_51_tcp") || !strings.Contains(string(cmds[0].Data), "31_2_51_udp") {
				t.Fatalf("missing cleanup: %+v", cmds)
			}
		})
	}
}

func TestForwardCleanupRetriesRejectedRevocation(t *testing.T) {
	var attempts atomic.Int32
	a, router, token := setupForwardReconciliation(t, func(cmd cleanupAgentCommand) ws.CommandResult {
		if cmd.Type == "DeleteService" && attempts.Add(1) == 1 {
			return ws.CommandResult{Message: "transient failure"}
		}
		return ws.CommandResult{Success: true}
	})
	db := a.h.repo.DB()
	for _, row := range []any{
		&model.Forward{ID: 32, UserID: 1, UserName: "admin", Name: "other", TunnelID: 10, RemoteAddr: "192.0.2.2:443", Status: 1},
		&model.ForwardPort{ForwardID: 32, NodeID: 1, Port: 30002},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	res := postJSON(t, router, token, "/api/v1/tunnel/user/remove", map[string]any{"id": 51})
	if res.Code != 0 {
		t.Fatal(res)
	}
	rows, err := a.h.repo.PendingForwardCleanups(1)
	if err != nil || len(rows) != 1 || rows[0].UserTunnelID != 51 || rows[0].ForwardID != 31 {
		t.Fatalf("lost identity after rejection: %+v %v", rows, err)
	}
	if exists, err := a.h.repo.ForwardExists(32); err != nil || !exists {
		t.Fatal("other user's forward was removed")
	}
	if exists, err := a.h.repo.ForwardExists(31); err != nil || exists {
		t.Fatal("revoked forward still exists")
	}
	a.h.cleanupNodeForwards(1)
	a.h.retryForwardCleanups()
	cmds := a.commandsOfType("DeleteService")
	if len(cmds) != 2 || string(cmds[0].Data) != string(cmds[1].Data) || strings.Contains(string(cmds[0].Data), "32_1_") {
		t.Fatalf("unexpected retry: %+v", cmds)
	}
	if rows, err := a.h.repo.PendingForwardCleanups(1); err != nil || len(rows) != 0 {
		t.Fatalf("cleanup not acknowledged: %+v %v", rows, err)
	}
}

func TestForwardCleanupSurvivesOfflineTunnelDeletion(t *testing.T) {
	a, _, _ := setupForwardReconciliation(t, nil)
	// Perform the deletion without a WebSocket server, then reconnect to
	// the same repository after both the grant and forward have gone.
	offline := &Handler{repo: a.h.repo}
	if err := offline.deleteTunnelByID(10); err != nil {
		t.Fatal(err)
	}
	if cmds := a.commandsOfType("DeleteService"); len(cmds) != 0 {
		t.Fatal("sent to offline node")
	}
	a.h.onNodeOnline(1)
	cmds := a.commandsOfType("DeleteService")
	if len(cmds) != 1 || !strings.Contains(string(cmds[0].Data), "31_2_51_tcp") {
		t.Fatalf("did not reconcile after reconnect: %+v", cmds)
	}
}

func TestForwardPendingRealmEndpointIsExcluded(t *testing.T) {
	a, _, _ := setupForwardReconciliation(t, nil)
	if err := a.h.repo.DB().Model(&model.Tunnel{}).Where("id = 10").Update("engine", "realm").Error; err != nil {
		t.Fatal(err)
	}
	if endpoints, _, err := a.h.realmNodeEndpoints(1, nil); err != nil || len(endpoints) != 1 {
		t.Fatalf("initial endpoints: %+v %v", endpoints, err)
	}
	if err := a.h.repo.MarkForwardPausePending(31, model.ForwardPauseReasonQuota, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if endpoints, _, err := a.h.realmNodeEndpoints(1, nil); err != nil || len(endpoints) != 0 {
		t.Fatalf("pending endpoint rendered: %+v %v", endpoints, err)
	}
}

func TestForwardUploadRollsGrantBeforeMaintenance(t *testing.T) {
	a, _, _ := setupForwardReconciliation(t, nil)
	now := time.Date(2026, 12, 1, 0, 0, 5, 0, time.Local)
	r := a.h.repo
	if err := r.DB().Model(&model.UserTunnel{}).Where("id = 51").Updates(map[string]any{"flow_reset_at": now.AddDate(0, -1, 0).UnixMilli(), "flow_reset_time": 1, "flow_mib": 1, "in_flow": 1048576}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.UpdateForwardStatusWithReason(31, 0, "quota", now.Add(-time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	batch := flowUploadBatch{flowDeltas: []repo.FlowUploadCounterDelta{{ForwardID: 31, UserID: 2, UserTunnelID: 51, InFlow: 25}}}
	if err := a.h.applyFlowUploadBatch(1, batch, now); err != nil {
		t.Fatal(err)
	}
	f, err := a.h.getForwardRecord(31)
	if err != nil || f.Status != 1 || f.PauseReason != "" {
		t.Fatalf("not resumed: %+v %v", f, err)
	}
	grant, err := r.GetUserTunnelByID(51)
	if err != nil || grant.InFlow != 25 {
		t.Fatalf("grant counters: %+v %v", grant, err)
	}
}

func TestForwardRegressionMultiEntryRename(t *testing.T) {
	a, router, token := setupForwardReconciliation(t, nil)
	db := a.h.repo.DB()
	for _, row := range []any{
		&model.Node{ID: 2, Name: "other", Secret: "other-test-node", ServerIP: "192.0.2.2", Port: "32000", Status: 0},
		&model.ChainTunnel{TunnelID: 10, ChainType: "1", NodeID: 2},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := a.h.syncTunnelForwardsEntryPorts(10, []int64{1, 2}); err != nil {
		t.Fatal(err)
	}
	summary := postJSON(t, router, token, "/api/v1/tunnel/user/tunnel", map[string]any{})
	if summary.Code != 0 {
		t.Fatal(summary)
	}
	item := summary.Data.([]any)[0].(map[string]any)
	if ranges, ok := item["portRanges"].([]any); !ok || len(ranges) != 0 {
		t.Fatalf("no common port expected: %+v", item)
	}
	if p := a.h.pickTunnelPort(10); p != 0 {
		t.Fatalf("picked unavailable port %d", p)
	}
	ports, err := a.h.listForwardPorts(31)
	if err != nil || len(ports) != 2 {
		t.Fatalf("setup ports: %+v %v", ports, err)
	}
	res := postJSON(t, router, token, "/api/v1/forward/update", map[string]any{"id": 31, "name": "renamed"})
	t.Logf("ports=%+v rename code=%d msg=%q", ports, res.Code, res.Msg)
	after, err := a.h.listForwardPorts(31)
	if err != nil || res.Code != 0 || len(after) != 2 || after[0].Port != ports[0].Port || after[1].Port != ports[1].Port {
		t.Fatalf("rename changed ports: %v %+v", err, after)
	}
}

type forwardQueryCounter struct {
	logger.Interface
	selects int
}

func (c *forwardQueryCounter) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	q, _ := fc()
	if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(q)), "SELECT") {
		c.selects++
	}
}

func TestForwardRegressionListQueries(t *testing.T) {
	a, router, _ := setupForwardReconciliation(t, nil)
	db := a.h.repo.DB()
	userToken, err := auth.GenerateToken(2, "review", 1, "local-review-key")
	if err != nil {
		t.Fatal(err)
	}
	baseline := 0
	for _, n := range []int{1, 51} {
		if n > 1 {
			for i := 1; i < n; i++ {
				if err := db.Create(&model.Forward{ID: 100 + int64(i), UserID: 1, UserName: "admin", Name: "other", TunnelID: 10, RemoteAddr: "192.0.2.1:80", Status: 1}).Error; err != nil {
					t.Fatal(err)
				}
			}
		}
		counter := &forwardQueryCounter{Interface: db.Logger}
		old := db.Logger
		db.Logger = counter
		res := postJSON(t, router, userToken, "/api/v1/forward/list", map[string]any{})
		db.Logger = old
		if res.Code != 0 {
			t.Fatalf("unexpected response: %+v", res)
		}
		t.Logf("total=%d visible=%d SELECTs including auth=%d", n, len(res.Data.([]any)), counter.selects)
		if len(res.Data.([]any)) != 1 {
			t.Fatal("unexpected visible rows")
		}
		if n == 1 {
			baseline = counter.selects
			continue
		}
		if counter.selects > baseline {
			t.Error("list queries scale with other users' rules")
		}
	}
}

func TestForwardRegressionRejectedUpdateRollsBack(t *testing.T) {
	a, router, token := setupForwardReconciliation(t, func(cmd cleanupAgentCommand) ws.CommandResult {
		if (cmd.Type == "UpdateService" || cmd.Type == "AddService") && strings.Contains(string(cmd.Data), "192.0.2.2:443") {
			return ws.CommandResult{Message: "simulated update failure"}
		}
		return ws.CommandResult{Success: true}
	})
	get := func() model.Forward {
		var f model.Forward
		if err := a.h.repo.DB().First(&f, 31).Error; err != nil {
			t.Fatal(err)
		}
		return f
	}
	before := get()
	res := postJSON(t, router, token, "/api/v1/forward/update", map[string]any{"id": 31, "remoteAddr": "192.0.2.2:443"})
	after := get()
	t.Logf("code=%d before=%s after=%s updatedTime changed=%v", res.Code, before.RemoteAddr, after.RemoteAddr, before.UpdatedTime != after.UpdatedTime)
	if res.Code == 0 || before.RemoteAddr != after.RemoteAddr {
		t.Fatal("expected failed update followed by rollback")
	}
	if len(a.commandsOfType("AddService")) != 0 {
		t.Error("a rejected update must not fall back to AddService")
	}
}

func TestForwardMonthlyResetRetriesOfflineResume(t *testing.T) {
	a, _, _ := setupForwardReconciliation(t, nil)
	now := time.Date(2026, 12, 1, 0, 0, 5, 0, time.Local)
	r := a.h.repo
	if err := r.DB().Model(&model.User{}).Where("id = 2").Updates(map[string]any{
		"flow_reset_at":   now.AddDate(0, -1, 0).UnixMilli(),
		"flow_reset_time": 1,
		"flow_mib":        1,
		"in_flow":         1048576,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.UpdateForwardStatusWithReason(31, 0, model.ForwardPauseReasonQuota, now.Add(-time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Create(&model.Forward{
		ID: 32, UserID: 2, UserName: "review", Name: "manual", TunnelID: 10,
		RemoteAddr: "192.0.2.1:81", Strategy: "fifo", Status: 0, PauseReason: model.ForwardPauseReasonManual,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.DB().Create(&model.ForwardPort{ForwardID: 32, NodeID: 1, Port: 30002}).Error; err != nil {
		t.Fatal(err)
	}

	// Simulate the monthly reset happening while the node is offline.
	offline := &Handler{repo: r}
	offline.runResetAndExpiryJob(now)

	f31, err := a.h.getForwardRecord(31)
	if err != nil || f31.Status != 0 || f31.ResumePending != 1 || f31.PauseReason != model.ForwardPauseReasonQuota {
		t.Fatalf("expected forward 31 pending resume while offline, got %+v err=%v", f31, err)
	}
	f32, err := a.h.getForwardRecord(32)
	if err != nil || f32.Status != 0 || f32.ResumePending != 0 || f32.PauseReason != model.ForwardPauseReasonManual {
		t.Fatalf("manual pause must not be queued for auto-resume, got %+v err=%v", f32, err)
	}

	// Once the node reconnects, pending resume completes automatically.
	a.h.onNodeOnline(1)
	f31, err = a.h.getForwardRecord(31)
	if err != nil || f31.Status != 1 || f31.ResumePending != 0 || f31.PauseReason != model.ForwardPauseReasonNone {
		t.Fatalf("expected forward 31 auto-resumed on reconnect, got %+v err=%v", f31, err)
	}
	f32, err = a.h.getForwardRecord(32)
	if err != nil || f32.Status != 0 || f32.PauseReason != model.ForwardPauseReasonManual {
		t.Fatalf("manual pause should stay paused after reconnect, got %+v err=%v", f32, err)
	}
}

func TestForwardUpdateSwitchTunnelEmptyPortAutoAllocates(t *testing.T) {
	a, router, token := setupForwardReconciliation(t, nil)
	db := a.h.repo.DB()
	for _, row := range []any{
		&model.Node{ID: 2, Name: "other", Secret: "other-test-node", ServerIP: "192.0.2.2", Port: "32000-32005", Status: 0},
		&model.Tunnel{ID: 11, Name: "target", Type: 1, Protocol: "tls", TrafficRatio: 1, Flow: 1, Status: 1},
		&model.ChainTunnel{TunnelID: 11, ChainType: "1", NodeID: 2},
		&model.UserTunnel{ID: 52, UserID: 2, TunnelID: 11, Status: 1},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}

	// Explicitly requesting an out-of-range port on the target tunnel must still fail.
	bad := postJSON(t, router, token, "/api/v1/forward/update", map[string]any{"id": 31, "tunnelId": 11, "inPort": 30001})
	if bad.Code == 0 {
		t.Fatal("expected explicit out-of-range port on target tunnel to fail")
	}

	// Clearing inPort (null) while switching tunnels auto-allocates from the target tunnel range.
	ok := postJSON(t, router, token, "/api/v1/forward/update", map[string]any{"id": 31, "tunnelId": 11, "inPort": nil})
	if ok.Code != 0 {
		t.Fatalf("expected auto-allocated migration to succeed, got %+v", ok)
	}
	ports, err := a.h.listForwardPorts(31)
	if err != nil || len(ports) != 1 || ports[0].NodeID != 2 || ports[0].Port < 32000 || ports[0].Port > 32005 {
		t.Fatalf("unexpected migrated ports: %+v err=%v", ports, err)
	}
}

func TestNodePortSpecValidationAndEmptySegments(t *testing.T) {
	_, router, token := setupForwardReconciliation(t, nil)
	if res := postJSON(t, router, token, "/api/v1/node/create", map[string]any{
		"name": "bad-port-node", "serverIp": "192.0.2.9", "port": "100-99",
	}); res.Code == 0 {
		t.Fatal("expected invalid node port range to be rejected")
	}
	if res := postJSON(t, router, token, "/api/v1/node/create", map[string]any{
		"name": "comma-only-node", "serverIp": "192.0.2.9", "port": ",",
	}); res.Code == 0 {
		t.Fatal("expected comma-only node port spec to be rejected")
	}
	if res := postJSON(t, router, token, "/api/v1/node/create", map[string]any{
		"name": "trailing-comma-node", "serverIp": "192.0.2.10", "port": "30000-30010,31000,",
	}); res.Code != 0 {
		t.Fatalf("expected trailing-comma port spec to succeed, got %+v", res)
	}
}

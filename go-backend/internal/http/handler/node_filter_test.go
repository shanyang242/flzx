package handler

import (
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"go-backend/internal/kernel"
	"go-backend/internal/store/model"
	"go-backend/internal/ws"
)

func TestNodeFilterApplyAndRollback(t *testing.T) {
	var supported, reject, missing atomic.Bool
	a, router, tok := setupForwardReconciliation(t, func(c cleanupAgentCommand) ws.CommandResult {
		switch c.Type {
		case "KernelStatus":
			v := 0
			if supported.Load() {
				v = 1
			}
			return ws.CommandResult{Success: true, Data: map[string]any{"tcpFilterVersion": v}}
		case "KernelApply":
			if reject.Load() {
				return ws.CommandResult{Message: "入口被占用"}
			}
			var p struct {
				TCPFilter *kernel.TCPFilter `json:"tcpFilter"`
			}
			if err := json.Unmarshal(c.Data, &p); err != nil {
				t.Error(err)
			}
			if p.TCPFilter != nil && !missing.Load() {
				return ws.CommandResult{Success: true, Data: map[string]any{"tcpFilter": map[string]any{"listeners": 1, "blockedHttp": 3}}}
			}
		}
		return ws.CommandResult{Success: true}
	})
	update := func(changes map[string]any, success bool) {
		t.Helper()
		changes["id"] = 1
		res := postJSON(t, router, tok, "/api/v1/node/update", changes)
		if (res.Code == 0) != success {
			t.Fatalf("update %v: %+v", changes, res)
		}
	}
	check := func(want model.ProtocolBlock) {
		t.Helper()
		n, err := a.h.repo.GetNodeRecord(1)
		if err != nil || n.ProtocolBlock != want {
			t.Fatalf("record = %+v, want %+v, err %v", n, want, err)
		}
	}
	last := func() (string, string, *kernel.TCPFilter) {
		t.Helper()
		cmds := a.commandsOfType("KernelApply")
		if len(cmds) == 0 {
			t.Fatal("no apply")
		}
		var p struct {
			Hash      string
			Files     []kernel.File
			TCPFilter *kernel.TCPFilter
			Ports     []struct {
				Port    int
				Network string
			}
		}
		if err := json.Unmarshal(cmds[len(cmds)-1].Data, &p); err != nil {
			t.Fatal(err)
		}
		if len(p.Ports) != 1 || p.Ports[0].Port != 30001 || p.Ports[0].Network != "tcp,udp" {
			t.Fatalf("meter %+v", p.Ports)
		}
		return p.Hash, p.Files[0].Content, p.TCPFilter
	}
	check(model.ProtocolBlock{})
	for _, v := range []any{1, "true", nil, true} {
		update(map[string]any{"blockHttp": v}, false)
	}
	if len(a.commandsOfType("KernelApply")) != 0 {
		t.Fatal("invalid policy or unsupported node received a command")
	}
	supported.Store(true)
	update(map[string]any{"blockHttp": true}, true)
	check(model.ProtocolBlock{BlockHTTP: true})
	hash, config, plan := last()
	if plan == nil || plan.Block != (kernel.BlockPolicy{HTTP: true}) || len(plan.Listeners) != 1 || plan.Listeners[0].Listen != "[::]:30001" ||
		!strings.Contains(config, "127.0.0.1:{FLZX_TCP}") || strings.Count(config, "[::]:30001") != 1 || !strings.Contains(config, "no_tcp = true, use_udp = true") {
		t.Fatalf("invalid filtered config: %+v %s", plan, config)
	}
	list := postJSON(t, router, tok, "/api/v1/node/list", map[string]any{})
	raw, _ := json.Marshal(list.Data)
	if !strings.Contains(string(raw), `"blockHttp":true`) || !strings.Contains(string(raw), `"blockedHttp":3`) {
		t.Fatalf("missing policy/stats: %s", raw)
	}
	update(map[string]any{"remark": "unchanged filter"}, true)
	if len(a.commandsOfType("KernelApply")) != 1 {
		t.Fatal("metadata edit restarted Realm")
	}
	update(map[string]any{"blockTls": true}, true)
	hash2, _, _ := last()
	if hash == hash2 {
		t.Fatal("policy not included in hash")
	}
	reject.Store(true)
	update(map[string]any{"blockSocks": true}, false)
	check(model.ProtocolBlock{BlockHTTP: true, BlockTLS: true})
	reject.Store(false)
	missing.Store(true)
	update(map[string]any{"blockSocks": true}, false)
	check(model.ProtocolBlock{BlockHTTP: true, BlockTLS: true})
	missing.Store(false)
	update(map[string]any{"blockTls": false, "blockHttp": false}, true)
	check(model.ProtocolBlock{})
	_, direct, plan := last()
	if plan != nil || strings.Contains(direct, "FLZX_TCP") || strings.Count(direct, "[[endpoints]]") != 1 || !strings.Contains(direct, "[::]:30001") {
		t.Fatalf("direct mode: %s", direct)
	}
}

func TestNodeFilterProxyAndIPHash(t *testing.T) {
	a, _, _ := setupForwardReconciliation(t, nil)
	r := a.h.repo
	if err := r.DB().Model(&model.Node{}).Where("id=1").Updates(map[string]any{"block_socks": true, "udp_listen_addr": "127.0.0.2"}).Error; err != nil {
		t.Fatal(err)
	}
	for _, receive := range []int{0, 1} {
		if err := r.DB().Model(&model.Forward{}).Where("id=31").Updates(map[string]any{
			"strategy": "hash", "remote_addr": "192.0.2.1:80,192.0.2.2:80", "proxy_protocol_receive": receive, "proxy_protocol_send": 2,
		}).Error; err != nil {
			t.Fatal(err)
		}
		eps, _, err := a.h.realmNodeEndpoints(1, realmRenderOptions{})
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := kernel.RenderRealm(eps)
		if err != nil || cfg.TCPFilter == nil {
			t.Fatalf("render: %+v %v", cfg, err)
		}
		l := cfg.TCPFilter.Listeners[0]
		if !l.IPHash || l.AcceptProxy != (receive == 1) || l.SendProxyV1 != (receive == 0) {
			t.Fatalf("listener %+v", l)
		}
		for _, s := range []string{"127.0.0.2:30001", "send_proxy_version = 2", "accept_proxy = true", "iphash: 1, 1"} {
			if !strings.Contains(cfg.Files[0].Content, s) {
				t.Fatalf("missing %s in %s", s, cfg.Files[0].Content)
			}
		}
	}
}

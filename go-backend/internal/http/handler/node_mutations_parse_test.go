package handler

import (
	"database/sql"
	"encoding/json"
	"testing"

	"go-backend/internal/store/model"
	"go-backend/internal/ws"
)

func TestParseNodeMutationInputBoundaries(t *testing.T) {
	t.Run("create defaults, whitespace normalization, and IPv6 acceptance", func(t *testing.T) {
		in, err := parseNodeMutationInput(map[string]interface{}{
			"name":          "  edge-hk  ",
			"serverIp":      "  [2001:db8::10]:6365  ",
			"serverIpV4":    "  203.0.113.10 ",
			"serverIpV6":    "  2001:db8::10 ",
			"interfaceName": "  eth0  ",
			"extraIPs":      " 203.0.113.11 ",
			"remark":        "  primary relay  ",
			"renewalCycle":  "  QUARTER  ",
			"tcpListenAddr": "  ",
			"udpListenAddr": " 0.0.0.0 ",
		}, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if in.Name != "edge-hk" || in.ServerIP != "[2001:db8::10]:6365" {
			t.Fatalf("unexpected identity fields: name=%q serverIp=%q", in.Name, in.ServerIP)
		}
		if in.PortSpec != defaultNodePortSpec {
			t.Fatalf("expected default port %q, got %q", defaultNodePortSpec, in.PortSpec)
		}
		if in.TCPListenAddr != defaultNodeListenAddr || in.UDPListenAddr != "0.0.0.0" {
			t.Fatalf("unexpected listen addrs: tcp=%q udp=%q", in.TCPListenAddr, in.UDPListenAddr)
		}
		if in.InterfaceName != "eth0" || in.Remark != "primary relay" || in.RenewalCycle != "quarter" {
			t.Fatalf("unexpected optional fields: iface=%q remark=%v renewal=%v", in.InterfaceName, in.Remark, in.RenewalCycle)
		}
		if in.ServerIPV4 != "203.0.113.10" || in.ServerIPV6 != "2001:db8::10" || in.ExtraIPs != "203.0.113.11" {
			t.Fatalf("unexpected ip fields: v4=%v v6=%v extra=%v", in.ServerIPV4, in.ServerIPV6, in.ExtraIPs)
		}
		if in.ExpiryTime.Valid {
			t.Fatalf("expected omitted expiryTime to be invalid on create, got %+v", in.ExpiryTime)
		}
	})

	t.Run("create rejects missing required fields, bad JSON types, and invalid addresses", func(t *testing.T) {
		cases := []struct {
			name string
			req  map[string]interface{}
		}{
			{"nil_req", nil},
			{"missing_name", map[string]interface{}{"serverIp": "203.0.113.10"}},
			{"blank_name", map[string]interface{}{"name": "   ", "serverIp": "203.0.113.10"}},
			{"bool_name", map[string]interface{}{"name": false, "serverIp": "203.0.113.10"}},
			{"number_name", map[string]interface{}{"name": json.Number("123"), "serverIp": "203.0.113.10"}},
			{"missing_server_ip", map[string]interface{}{"name": "n1"}},
			{"bool_false_server_ip", map[string]interface{}{"name": "n1", "serverIp": false}},
			{"bool_true_server_ip", map[string]interface{}{"name": "n1", "serverIp": true}},
			{"number_server_ip", map[string]interface{}{"name": "n1", "serverIp": json.Number("12345")}},
			{"array_server_ip", map[string]interface{}{"name": "n1", "serverIp": []interface{}{"203.0.113.10"}}},
			{"url_server_ip", map[string]interface{}{"name": "n1", "serverIp": "https://203.0.113.10"}},
			{"non_numeric_port_server_ip", map[string]interface{}{"name": "n1", "serverIp": "demo.invalid:abc"}},
			{"out_of_range_host_port_server_ip", map[string]interface{}{"name": "n1", "serverIp": "demo.invalid:70000"}},
			{"whitespace_server_ip", map[string]interface{}{"name": "n1", "serverIp": "not a valid host"}},
			{"bad_ipv4_field", map[string]interface{}{"name": "n1", "serverIp": "203.0.113.10", "serverIpV4": "2001:db8::1"}},
			{"bad_ipv6_field", map[string]interface{}{"name": "n1", "serverIp": "203.0.113.10", "serverIpV6": "203.0.113.10"}},
			{"bool_tcp_listen", map[string]interface{}{"name": "n1", "serverIp": "203.0.113.10", "tcpListenAddr": false}},
			{"bad_port_range", map[string]interface{}{"name": "n1", "serverIp": "203.0.113.10", "port": "200-100"}},
			{"out_of_range_port", map[string]interface{}{"name": "n1", "serverIp": "203.0.113.10", "port": "70000"}},
			{"bool_port", map[string]interface{}{"name": "n1", "serverIp": "203.0.113.10", "port": true}},
			{"invalid_expiry", map[string]interface{}{"name": "n1", "serverIp": "203.0.113.10", "expiryTime": "not-a-ts"}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := parseNodeMutationInput(tc.req, nil); err == nil {
					t.Fatalf("expected error for case %s", tc.name)
				}
			})
		}
	})

	t.Run("update preserves all omitted fields while allowing explicit clear and rejecting invalid inputs", func(t *testing.T) {
		existing := &model.Node{
			Name:          "existing-node",
			ServerIP:      "198.51.100.20",
			ServerIPV4:    sql.NullString{String: "198.51.100.20", Valid: true},
			ServerIPV6:    sql.NullString{String: "2001:db8::20", Valid: true},
			Port:          "20000-20002",
			InterfaceName: sql.NullString{String: "eth1", Valid: true},
			ExtraIPs:      sql.NullString{String: "198.51.100.21", Valid: true},
			Remark:        sql.NullString{String: "keep-me", Valid: true},
			ExpiryTime:    sql.NullInt64{Int64: 1900000000000, Valid: true},
			RenewalCycle:  sql.NullString{String: "year", Valid: true},
			TCPListenAddr: "127.0.0.1",
			UDPListenAddr: "127.0.0.1",
		}

		// Name-only update must preserve every other existing field.
		in, err := parseNodeMutationInput(map[string]interface{}{
			"name": "renamed-only",
		}, existing)
		if err != nil {
			t.Fatalf("unexpected error on name-only update: %v", err)
		}
		if in.Name != "renamed-only" || in.ServerIP != "198.51.100.20" {
			t.Fatalf("unexpected identity: name=%q ip=%q", in.Name, in.ServerIP)
		}
		if in.PortSpec != "20000-20002" || in.TCPListenAddr != "127.0.0.1" || in.UDPListenAddr != "127.0.0.1" {
			t.Fatalf("expected port/listen preserved, got port=%q tcp=%q udp=%q", in.PortSpec, in.TCPListenAddr, in.UDPListenAddr)
		}
		if in.InterfaceName != "eth1" || in.Remark != "keep-me" || in.RenewalCycle != "year" {
			t.Fatalf("expected optional fields preserved, got iface=%q remark=%v renewal=%v", in.InterfaceName, in.Remark, in.RenewalCycle)
		}
		if in.ServerIPV4 != "198.51.100.20" || in.ServerIPV6 != "2001:db8::20" || in.ExtraIPs != "198.51.100.21" {
			t.Fatalf("expected IP fields preserved, got v4=%v v6=%v extra=%v", in.ServerIPV4, in.ServerIPV6, in.ExtraIPs)
		}
		if !in.ExpiryTime.Valid || in.ExpiryTime.Int64 != 1900000000000 {
			t.Fatalf("expected omitted expiryTime preserved, got %+v", in.ExpiryTime)
		}

		invalidUpdates := []struct {
			name string
			req  map[string]interface{}
		}{
			{"explicit_empty_name", map[string]interface{}{"name": "  "}},
			{"explicit_null_name", map[string]interface{}{"name": nil}},
			{"explicit_empty_server_ip", map[string]interface{}{"serverIp": ""}},
			{"explicit_null_server_ip", map[string]interface{}{"serverIp": nil}},
			{"explicit_bool_server_ip", map[string]interface{}{"serverIp": false}},
			{"explicit_bad_port_in_server_ip", map[string]interface{}{"serverIp": "demo.invalid:abc"}},
			{"explicit_spaces_in_server_ip", map[string]interface{}{"serverIp": "not a valid host"}},
			{"invalid_server_ip_scheme", map[string]interface{}{"serverIp": "http://198.51.100.20/path"}},
			{"explicit_empty_port", map[string]interface{}{"port": ""}},
			{"explicit_null_port", map[string]interface{}{"port": nil}},
			{"invalid_expiry_number", map[string]interface{}{"expiryTime": json.Number("-5")}},
		}
		for _, tc := range invalidUpdates {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := parseNodeMutationInput(tc.req, existing); err == nil {
					t.Fatalf("expected error for update case %s", tc.name)
				}
			})
		}
	})
}

func TestNodeCreateAndUpdateSharedParsingHTTPContract(t *testing.T) {
	router, r := setupConfigAccessTestRouter(t)
	adminToken := mustConfigSession(t, r, 1)

	// Invalid serverIp forms (boolean, bad port, spaces) must be rejected on create.
	for _, raw := range []string{
		`{"name":"bad-bool","serverIp":false}`,
		`{"name":"bad-port","serverIp":"demo.invalid:abc"}`,
		`{"name":"bad-space","serverIp":"not a valid host"}`,
	} {
		if res := postRawJSON(t, router, adminToken, "/api/v1/node/create", raw); res.Code == 0 {
			t.Fatalf("expected node/create rejection for %s", raw)
		}
	}

	createRes := postRawJSON(t, router, adminToken, "/api/v1/node/create", `{
		"name": "  hk-1  ",
		"serverIp": " 203.0.113.5 ",
		"serverIpV4": " 203.0.113.5 ",
		"serverIpV6": " 2001:db8::5 ",
		"port": "20000-20002",
		"tcpListenAddr": "127.0.0.1",
		"udpListenAddr": "127.0.0.1",
		"interfaceName": " eth1 ",
		"extraIPs": " 203.0.113.6 ",
		"remark": "  edge note  ",
		"renewalCycle": " YEAR ",
		"expiryTime": "1900000000000"
	}`)
	if createRes.Code != 0 {
		t.Fatalf("node/create failed: code=%d msg=%q", createRes.Code, createRes.Msg)
	}

	// Valid bare IPv6 node creation also succeeds.
	v6CreateRes := postRawJSON(t, router, adminToken, "/api/v1/node/create", `{
		"name": "hk-v6",
		"serverIp": "2001:db8::99"
	}`)
	if v6CreateRes.Code != 0 {
		t.Fatalf("IPv6 node/create failed: code=%d msg=%q", v6CreateRes.Code, v6CreateRes.Msg)
	}

	// Partial update with ONLY id + name preserves listen addresses, port, iface, remark, IPs, cycle, and expiry.
	renameOnlyRes := postRawJSON(t, router, adminToken, "/api/v1/node/update", `{
		"id": 1,
		"name": "hk-1-renamed-only"
	}`)
	if renameOnlyRes.Code != 0 {
		t.Fatalf("node/update rename-only failed: code=%d msg=%q", renameOnlyRes.Code, renameOnlyRes.Msg)
	}
	afterRename, err := r.GetNodeByID(1)
	if err != nil || afterRename == nil {
		t.Fatalf("GetNodeByID(1) after rename-only: %v", err)
	}
	if afterRename.Name != "hk-1-renamed-only" || afterRename.ServerIP != "203.0.113.5" {
		t.Fatalf("unexpected identity after rename-only: %+v", afterRename)
	}
	if afterRename.Port != "20000-20002" || afterRename.TCPListenAddr != "127.0.0.1" || afterRename.UDPListenAddr != "127.0.0.1" {
		t.Fatalf("expected port/listen preserved on rename-only, got port=%q tcp=%q udp=%q", afterRename.Port, afterRename.TCPListenAddr, afterRename.UDPListenAddr)
	}
	if !afterRename.InterfaceName.Valid || afterRename.InterfaceName.String != "eth1" {
		t.Fatalf("expected interfaceName preserved, got %+v", afterRename.InterfaceName)
	}
	if !afterRename.Remark.Valid || afterRename.Remark.String != "edge note" {
		t.Fatalf("expected remark preserved, got %+v", afterRename.Remark)
	}
	if !afterRename.ServerIPV4.Valid || afterRename.ServerIPV4.String != "203.0.113.5" ||
		!afterRename.ServerIPV6.Valid || afterRename.ServerIPV6.String != "2001:db8::5" ||
		!afterRename.ExtraIPs.Valid || afterRename.ExtraIPs.String != "203.0.113.6" {
		t.Fatalf("expected IP fields preserved, got v4=%+v v6=%+v extra=%+v", afterRename.ServerIPV4, afterRename.ServerIPV6, afterRename.ExtraIPs)
	}
	if !afterRename.RenewalCycle.Valid || afterRename.RenewalCycle.String != "year" {
		t.Fatalf("expected renewalCycle preserved, got %+v", afterRename.RenewalCycle)
	}
	if !afterRename.ExpiryTime.Valid || afterRename.ExpiryTime.Int64 != 1900000000000 {
		t.Fatalf("expected expiryTime preserved, got %+v", afterRename.ExpiryTime)
	}

	// Explicit invalid updates must fail without mutating DB.
	for _, body := range []string{
		`{"id":1,"name":""}`,
		`{"id":1,"serverIp":"  "}`,
		`{"id":1,"serverIp":false}`,
		`{"id":1,"serverIp":"demo.invalid:abc"}`,
		`{"id":1,"serverIp":"not a valid host"}`,
		`{"id":1,"serverIp":"https://203.0.113.5"}`,
		`{"id":1,"port":"bad"}`,
		`{"id":1,"port":""}`,
	} {
		if res := postRawJSON(t, router, adminToken, "/api/v1/node/update", body); res.Code == 0 {
			t.Fatalf("expected rejection for body=%s", body)
		}
	}
	unchanged, err := r.GetNodeByID(1)
	if err != nil || unchanged == nil {
		t.Fatalf("GetNodeByID(1) after invalid updates: %v", err)
	}
	if unchanged.Name != "hk-1-renamed-only" || unchanged.ServerIP != "203.0.113.5" || unchanged.Port != "20000-20002" {
		t.Fatalf("invalid update mutated node: %+v", unchanged)
	}

	// Explicit clearing of optional fields and explicit empty listen addresses (resets listen to "[::]") while updating IPv6 serverIp.
	clearRes := postRawJSON(t, router, adminToken, "/api/v1/node/update", `{
		"id": 1,
		"name": "hk-1-cleared",
		"serverIp": "[2001:db8::5]:6365",
		"serverIpV4": "",
		"serverIpV6": null,
		"extraIPs": "  ",
		"remark": "   ",
		"interfaceName": "",
		"renewalCycle": "unknown",
		"tcpListenAddr": "",
		"udpListenAddr": null,
		"expiryTime": 0
	}`)
	if clearRes.Code != 0 {
		t.Fatalf("clear optional fields failed: code=%d msg=%q", clearRes.Code, clearRes.Msg)
	}
	cleared, err := r.GetNodeByID(1)
	if err != nil || cleared == nil {
		t.Fatalf("GetNodeByID(1) after clear: %v", err)
	}
	if cleared.Name != "hk-1-cleared" || cleared.ServerIP != "[2001:db8::5]:6365" {
		t.Fatalf("unexpected updated node: %+v", cleared)
	}
	if cleared.Port != "20000-20002" {
		t.Fatalf("expected omitted port preserved as 20000-20002, got %q", cleared.Port)
	}
	if cleared.TCPListenAddr != defaultNodeListenAddr || cleared.UDPListenAddr != defaultNodeListenAddr {
		t.Fatalf("expected explicit blank listen addresses reset to %q, got tcp=%q udp=%q", defaultNodeListenAddr, cleared.TCPListenAddr, cleared.UDPListenAddr)
	}
	if cleared.Remark.Valid || cleared.InterfaceName.Valid || cleared.RenewalCycle.Valid || cleared.ExpiryTime.Valid ||
		cleared.ServerIPV4.Valid || cleared.ServerIPV6.Valid || cleared.ExtraIPs.Valid {
		t.Fatalf("expected optional fields cleared, got %+v", cleared)
	}
}

func TestNodeUpdateRenameOnlyDoesNotTriggerRealmSync(t *testing.T) {
	a, router, tok := setupForwardReconciliation(t, func(c cleanupAgentCommand) ws.CommandResult {
		return ws.CommandResult{Success: true}
	})
	if err := a.h.repo.DB().Model(&model.Node{}).Where("id = ?", 1).Updates(map[string]any{
		"tcp_listen_addr": "127.0.0.1",
		"udp_listen_addr": "127.0.0.1",
		"interface_name":  "eth0",
		"port":            "20000-20002",
	}).Error; err != nil {
		t.Fatal(err)
	}

	beforeApplies := len(a.commandsOfType("KernelApply"))
	res := postRawJSON(t, router, tok, "/api/v1/node/update", `{"id":1,"name":"relay-renamed"}`)
	if res.Code != 0 {
		t.Fatalf("rename-only update failed: %+v", res)
	}
	if afterApplies := len(a.commandsOfType("KernelApply")); afterApplies != beforeApplies {
		t.Fatalf("expected rename-only update not to trigger KernelApply, before=%d after=%d", beforeApplies, afterApplies)
	}
	n, err := a.h.repo.GetNodeByID(1)
	if err != nil || n == nil {
		t.Fatalf("get node 1: %v", err)
	}
	if n.TCPListenAddr != "127.0.0.1" || n.UDPListenAddr != "127.0.0.1" || n.Port != "20000-20002" || !n.InterfaceName.Valid || n.InterfaceName.String != "eth0" {
		t.Fatalf("expected listen/port/iface preserved, got %+v", n)
	}
}

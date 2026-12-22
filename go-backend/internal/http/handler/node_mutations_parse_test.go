package handler

import (
	"database/sql"
	"encoding/json"
	"testing"

	"go-backend/internal/store/model"
)

func TestParseNodeMutationInputBoundaries(t *testing.T) {
	t.Run("create defaults and whitespace normalization", func(t *testing.T) {
		in, err := parseNodeMutationInput(map[string]interface{}{
			"name":          "  edge-hk  ",
			"serverIp":      "  203.0.113.10  ",
			"serverIpV4":    "  203.0.113.10 ",
			"serverIpV6":    "   ",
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
		if in.Name != "edge-hk" || in.ServerIP != "203.0.113.10" {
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
		if in.ServerIPV4 != "203.0.113.10" || in.ServerIPV6 != nil || in.ExtraIPs != "203.0.113.11" {
			t.Fatalf("unexpected ip fields: v4=%v v6=%v extra=%v", in.ServerIPV4, in.ServerIPV6, in.ExtraIPs)
		}
		if in.ExpiryTime.Valid {
			t.Fatalf("expected omitted expiryTime to be invalid on create, got %+v", in.ExpiryTime)
		}
	})

	t.Run("create rejects missing required fields and invalid inputs", func(t *testing.T) {
		cases := []struct {
			name string
			req  map[string]interface{}
		}{
			{"nil_req", nil},
			{"missing_name", map[string]interface{}{"serverIp": "203.0.113.10"}},
			{"blank_name", map[string]interface{}{"name": "   ", "serverIp": "203.0.113.10"}},
			{"missing_server_ip", map[string]interface{}{"name": "n1"}},
			{"url_server_ip", map[string]interface{}{"name": "n1", "serverIp": "https://203.0.113.10"}},
			{"bad_port_range", map[string]interface{}{"name": "n1", "serverIp": "203.0.113.10", "port": "200-100"}},
			{"out_of_range_port", map[string]interface{}{"name": "n1", "serverIp": "203.0.113.10", "port": "70000"}},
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

	t.Run("update preserves omitted identity and expiry while rejecting explicit empty", func(t *testing.T) {
		existing := &model.Node{
			Name:       "existing-node",
			ServerIP:   "198.51.100.20",
			ExpiryTime: sql.NullInt64{Int64: 1900000000000, Valid: true},
		}

		in, err := parseNodeMutationInput(map[string]interface{}{
			"port":         "30000-30020",
			"renewalCycle": "2m",
		}, existing)
		if err != nil {
			t.Fatalf("unexpected error on partial update: %v", err)
		}
		if in.Name != "existing-node" || in.ServerIP != "198.51.100.20" {
			t.Fatalf("expected omitted name/serverIp preserved, got name=%q ip=%q", in.Name, in.ServerIP)
		}
		if !in.ExpiryTime.Valid || in.ExpiryTime.Int64 != 1900000000000 {
			t.Fatalf("expected omitted expiryTime preserved, got %+v", in.ExpiryTime)
		}
		if in.RenewalCycle != "2m" {
			t.Fatalf("expected canonical renewalCycle 2m, got %v", in.RenewalCycle)
		}

		invalidUpdates := []struct {
			name string
			req  map[string]interface{}
		}{
			{"explicit_empty_name", map[string]interface{}{"name": "  ", "serverIp": "198.51.100.20"}},
			{"explicit_null_name", map[string]interface{}{"name": nil, "serverIp": "198.51.100.20"}},
			{"explicit_empty_server_ip", map[string]interface{}{"name": "existing-node", "serverIp": ""}},
			{"explicit_null_server_ip", map[string]interface{}{"name": "existing-node", "serverIp": nil}},
			{"invalid_server_ip", map[string]interface{}{"name": "existing-node", "serverIp": "http://198.51.100.20/path"}},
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

	createRes := postRawJSON(t, router, adminToken, "/api/v1/node/create", `{
		"name": "  hk-1  ",
		"serverIp": " 203.0.113.5 ",
		"serverIpV4": " 203.0.113.5 ",
		"interfaceName": " eth1 ",
		"remark": "  edge note  ",
		"renewalCycle": " YEAR ",
		"expiryTime": "1900000000000"
	}`)
	if createRes.Code != 0 {
		t.Fatalf("node/create failed: code=%d msg=%q", createRes.Code, createRes.Msg)
	}

	created, err := r.GetNodeByID(1)
	if err != nil || created == nil {
		t.Fatalf("GetNodeByID(1): node=%+v err=%v", created, err)
	}
	if created.Name != "hk-1" || created.ServerIP != "203.0.113.5" {
		t.Fatalf("unexpected created identity: %+v", created)
	}
	if created.Port != defaultNodePortSpec || created.TCPListenAddr != defaultNodeListenAddr || created.UDPListenAddr != defaultNodeListenAddr {
		t.Fatalf("unexpected defaults: port=%q tcp=%q udp=%q", created.Port, created.TCPListenAddr, created.UDPListenAddr)
	}
	if !created.InterfaceName.Valid || created.InterfaceName.String != "eth1" {
		t.Fatalf("unexpected interfaceName: %+v", created.InterfaceName)
	}
	if !created.Remark.Valid || created.Remark.String != "edge note" {
		t.Fatalf("unexpected remark: %+v", created.Remark)
	}
	if !created.RenewalCycle.Valid || created.RenewalCycle.String != "year" {
		t.Fatalf("unexpected renewalCycle: %+v", created.RenewalCycle)
	}
	if !created.ExpiryTime.Valid || created.ExpiryTime.Int64 != 1900000000000 {
		t.Fatalf("unexpected expiryTime: %+v", created.ExpiryTime)
	}

	// Update omitting name/serverIp/expiryTime preserves them, while updating other fields.
	omitRes := postRawJSON(t, router, adminToken, "/api/v1/node/update", `{
		"id": 1,
		"port": "30000-30050",
		"remark": "  updated note ",
		"renewalCycle": "3m",
		"tcpListenAddr": "0.0.0.0",
		"udpListenAddr": "0.0.0.0"
	}`)
	if omitRes.Code != 0 {
		t.Fatalf("node/update omitted identity failed: code=%d msg=%q", omitRes.Code, omitRes.Msg)
	}
	afterOmit, err := r.GetNodeByID(1)
	if err != nil || afterOmit == nil {
		t.Fatalf("GetNodeByID(1) after omit update: %v", err)
	}
	if afterOmit.Name != "hk-1" || afterOmit.ServerIP != "203.0.113.5" {
		t.Fatalf("expected name/serverIp preserved, got name=%q ip=%q", afterOmit.Name, afterOmit.ServerIP)
	}
	if !afterOmit.ExpiryTime.Valid || afterOmit.ExpiryTime.Int64 != 1900000000000 {
		t.Fatalf("expected expiryTime preserved, got %+v", afterOmit.ExpiryTime)
	}
	if afterOmit.Port != "30000-30050" || afterOmit.TCPListenAddr != "0.0.0.0" || afterOmit.UDPListenAddr != "0.0.0.0" {
		t.Fatalf("unexpected updated port/listen: port=%q tcp=%q udp=%q", afterOmit.Port, afterOmit.TCPListenAddr, afterOmit.UDPListenAddr)
	}
	if !afterOmit.Remark.Valid || afterOmit.Remark.String != "updated note" || !afterOmit.RenewalCycle.Valid || afterOmit.RenewalCycle.String != "quarter" {
		t.Fatalf("unexpected updated remark/renewalCycle: remark=%+v renewal=%+v", afterOmit.Remark, afterOmit.RenewalCycle)
	}

	// Explicit empty name or serverIp or invalid port must fail without mutating DB.
	for _, body := range []string{
		`{"id":1,"name":"","serverIp":"203.0.113.5","port":"30000-30050"}`,
		`{"id":1,"name":"hk-1","serverIp":"  ","port":"30000-30050"}`,
		`{"id":1,"name":"hk-1","serverIp":"https://203.0.113.5","port":"30000-30050"}`,
		`{"id":1,"name":"hk-1","serverIp":"203.0.113.5","port":"bad"}`,
	} {
		if res := postRawJSON(t, router, adminToken, "/api/v1/node/update", body); res.Code == 0 {
			t.Fatalf("expected rejection for body=%s", body)
		}
	}
	unchanged, err := r.GetNodeByID(1)
	if err != nil || unchanged == nil {
		t.Fatalf("GetNodeByID(1) after invalid updates: %v", err)
	}
	if unchanged.Name != "hk-1" || unchanged.ServerIP != "203.0.113.5" || unchanged.Port != "30000-30050" {
		t.Fatalf("invalid update mutated node: %+v", unchanged)
	}

	// Explicit clearing of optional fields and default listen addresses.
	clearRes := postRawJSON(t, router, adminToken, "/api/v1/node/update", `{
		"id": 1,
		"name": "hk-1-renamed",
		"serverIp": "203.0.113.9",
		"remark": "   ",
		"interfaceName": "",
		"renewalCycle": "unknown",
		"expiryTime": 0
	}`)
	if clearRes.Code != 0 {
		t.Fatalf("clear optional fields failed: code=%d msg=%q", clearRes.Code, clearRes.Msg)
	}
	cleared, err := r.GetNodeByID(1)
	if err != nil || cleared == nil {
		t.Fatalf("GetNodeByID(1) after clear: %v", err)
	}
	if cleared.Name != "hk-1-renamed" || cleared.ServerIP != "203.0.113.9" {
		t.Fatalf("unexpected renamed node: %+v", cleared)
	}
	if cleared.Port != defaultNodePortSpec || cleared.TCPListenAddr != defaultNodeListenAddr || cleared.UDPListenAddr != defaultNodeListenAddr {
		t.Fatalf("expected default port/listen after empty update, got port=%q tcp=%q udp=%q", cleared.Port, cleared.TCPListenAddr, cleared.UDPListenAddr)
	}
	if cleared.Remark.Valid || cleared.InterfaceName.Valid || cleared.RenewalCycle.Valid || cleared.ExpiryTime.Valid {
		t.Fatalf("expected optional fields cleared, got remark=%+v iface=%+v renewal=%+v expiry=%+v", cleared.Remark, cleared.InterfaceName, cleared.RenewalCycle, cleared.ExpiryTime)
	}
}

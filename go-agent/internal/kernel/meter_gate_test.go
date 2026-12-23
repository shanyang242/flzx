package kernel

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestMeterVerifyRequiresLiveBindings(t *testing.T) {
	ctrl := stubNftController(t)
	n := newNftCounters(t.TempDir())
	ports := []Port{{InboundID: 101, Port: 443, Network: "tcp,udp"}}
	if _, err := n.syncForScope(ports, false, "initial"); err != nil {
		t.Fatal(err)
	}
	live := ctrl.scripts[0]
	for _, change := range []struct{ from, to string }{
		{"tcp dport 443", "tcp dport 8443"},
		{"counter name out_101_udp", "counter name out_102_udp"},
		{"udp dport", "tcp dport"},
		{"chain output", "chain other"},
		{n.state.Marker, "unknown"},
	} {
		ctrl.scripts[0] = strings.Replace(live, change.from, change.to, 1)
		if err := n.verifyPorts(ports); err == nil {
			t.Fatalf("accepted mismatched binding %+v", change)
		}
	}
	ctrl.scripts[0] = strings.ReplaceAll(live, "counter name in_101_tcp", "counter name \"in_101_tcp\"")
	if err := n.verifyPorts(ports); err != nil {
		t.Fatal(err)
	}
	nftAvailable = func() error { return errNftDenied }
	if err := n.verifyPorts(ports); err == nil {
		t.Fatal("loss of permissions silently disabled an existing meter")
	}
	if err := newNftCounters(t.TempDir()).verifyPorts(ports); err != nil {
		t.Fatalf("first install on a host without nft permissions: %v", err)
	}
}

func TestManagerMeterGateRecovery(t *testing.T) {
	old := allowUntrustedKernelForTest
	allowUntrustedKernelForTest = true
	t.Cleanup(func() { allowUntrustedKernelForTest = old })
	bin := buildLoopbackRealmBin(t)
	for _, mode := range []string{"prepare", "replace", "rollback", "restore"} {
		t.Run(mode, func(t *testing.T) {
			meter := stubControllableLoopbackNft(t)
			dir := t.TempDir()
			m := NewManager(dir)
			m.pinnedRealm = bin
			defer func() { m.Shutdown() }()
			a, b := freeLoopbackPort(t), freeLoopbackPort(t)
			for b == a {
				b = freeLoopbackPort(t)
			}
			request := func(scope string, port int) ApplyRequest {
				cfg := fmt.Sprintf("listen = \"127.0.0.1:%d\"\n", port)
				if scope == "crash" {
					cfg += "crash = true\n"
				}
				return ApplyRequest{
					Type: "realm", Version: "2.9.6", Enabled: true, CounterScope: scope,
					Download: &Download{BinName: "realm", Archive: "zip"},
					Files:    []File{{Name: "config.toml", Content: cfg}}, Hash: hashString(cfg),
					Args:  []string{"-c", "{RUN_DIR}/config.toml"},
					Ports: []Port{{InboundID: 101, Port: port, Network: "tcp,udp"}},
				}
			}
			original, next := request("first", a), request("move", b)
			first, err := m.Apply(original)
			if err != nil || !first.Running || first.ReceiptID == "" {
				t.Fatalf("first apply: %+v %v", first, err)
			}
			ack := func(id string) {
				t.Helper()
				if err := m.ConfirmReceipt(id); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "restore" {
				m.Shutdown()
				meter.mu.Lock()
				meter.tablePresent = false
				meter.portToID, meter.counters = nil, nil
				meter.mu.Unlock()
				m = NewManager(dir)
				m.pinnedRealm = bin
				m.Restore()
				assertLoopbackPortRefused(t, a)
				if st, err := m.Control("realm", "restart"); err == nil || st.Running {
					t.Fatalf("manual restart bypassed missing table: %+v %v", st, err)
				}
			}
			prior, err := m.Apply(next)
			if err != nil || !prior.PriorReceipt || prior.ReceiptID != first.ReceiptID {
				t.Fatalf("prior receipt lost: %+v %v", prior, err)
			}
			assertLoopbackPortRefused(t, b)
			ack(first.ReceiptID)
			switch mode {
			case "prepare", "replace":
				path, run := m.nft.statePath, nftRunner
				if mode == "prepare" {
					m.nft.statePath = filepath.Join(path, "unwritable")
				} else {
					nftRunner = func(ctx context.Context, script string, args ...string) ([]byte, error) {
						if script != "" {
							return nil, errors.New("simulated nft failure")
						}
						return run(ctx, script, args...)
					}
				}
				failed, err := m.Apply(next)
				m.nft.statePath, nftRunner = path, run
				if err == nil || !failed.NftSyncPending || failed.ConfigHash != original.Hash || !failed.Running {
					t.Fatalf("failed switch must leave previous configuration running: %+v %v", failed, err)
				}
				assertLoopbackPortRefused(t, b)
				if _, _, counted := dialAndTransferLoopback(t, a, meter, 512); !counted {
					t.Fatal("previous listener lost metering")
				}
			case "rollback":
				// Same counter names, entirely different listeners. The failed
				// generation still owns a receipt until the panel confirms it.
				failed, err := m.Apply(request("crash", b))
				if err == nil || failed.Running || failed.ConfigHash != original.Hash || !failed.NftSyncPending {
					t.Fatalf("rollback restarted without the original rules: %+v %v", failed, err)
				}
				assertLoopbackPortRefused(t, a)
				assertLoopbackPortRefused(t, b)
				prior, err := m.Apply(original)
				if err != nil || !prior.PriorReceipt || prior.ReceiptID == "" || prior.Running {
					t.Fatalf("lost rollback receipt: %+v %v", prior, err)
				}
				ack(prior.ReceiptID)
				next = original
			case "restore":
				next = original
			}
			ready, err := m.Apply(next)
			if err != nil || ready.PriorReceipt || !ready.Running || ready.ReceiptID == "" || ready.ConfigHash != next.Hash {
				t.Fatalf("did not recover after receipt confirmation: %+v %v", ready, err)
			}
			if _, _, counted := dialAndTransferLoopback(t, next.Ports[0].Port, meter, 8192); !counted {
				t.Fatal("recovered port accepted unmetered traffic")
			}
			ack(ready.ReceiptID)
			status := m.Status("")
			var total int64
			for _, c := range status.Counters {
				total += c.Bytes
			}
			want := int64(12288)
			if mode == "prepare" || mode == "replace" {
				want += 768 // the previous listener remained metered
			}
			if !status.NftAvailable || status.NftSyncPending || total != want {
				t.Fatalf("after recovery: got %d bytes, want %d, status=%+v", total, want, status)
			}
		})
	}
}

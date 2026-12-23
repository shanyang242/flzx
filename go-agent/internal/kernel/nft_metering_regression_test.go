package kernel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
)

type nftController struct {
	mu                sync.Mutex
	tablePresent      bool
	listTablesErr     error
	listCountersErr   error
	applyErr          error
	listOut           string
	afterApplyListOut string
	scripts           []string
	applyAttempts     int
	listCountersCalls int
}

func stubNftController(t *testing.T) *nftController {
	t.Helper()
	ctrl := &nftController{}
	oldRunner, oldAvail := nftRunner, nftAvailable
	nftRunner = func(_ context.Context, stdin string, args ...string) ([]byte, error) {
		ctrl.mu.Lock()
		defer ctrl.mu.Unlock()
		joined := strings.Join(args, " ")
		switch {
		case joined == "-f -":
			ctrl.applyAttempts++
			if ctrl.applyErr != nil {
				return nil, ctrl.applyErr
			}
			ctrl.scripts = append(ctrl.scripts, stdin)
			ctrl.tablePresent = strings.Contains(stdin, "chain input")
			if ctrl.afterApplyListOut != "" {
				ctrl.listOut = ctrl.afterApplyListOut
			}
			return nil, nil
		case joined == "list tables":
			if ctrl.listTablesErr != nil {
				return nil, ctrl.listTablesErr
			}
			if !ctrl.tablePresent {
				return nil, nil
			}
			return []byte("table inet " + nftTable + "\n"), nil
		case joined == "list table inet "+nftTable && ctrl.tablePresent && len(ctrl.scripts) > 0:
			return []byte(ctrl.scripts[len(ctrl.scripts)-1]), nil
		case strings.HasPrefix(joined, "list counters"):
			ctrl.listCountersCalls++
			if ctrl.listCountersErr != nil {
				return nil, ctrl.listCountersErr
			}
			return []byte(ctrl.listOut), nil
		case joined == "delete table inet "+nftTable:
			ctrl.tablePresent = false
			return nil, nil
		}
		return nil, fmt.Errorf("unexpected nft call %q", joined)
	}
	nftAvailable = func() error { return nil }
	t.Cleanup(func() { nftRunner, nftAvailable = oldRunner, oldAvail })
	return ctrl
}

func applyReqWithPorts(srv *httptest.Server, config string, enabled bool, ports []Port) ApplyRequest {
	req := applyRequest(srv, config, enabled)
	req.Ports = ports
	return req
}

func copyRuleEpochs(in map[int64]string) map[int64]string {
	out := make(map[int64]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func TestNftSyncPreservesTableAndEpochOnCounterReadError(t *testing.T) {
	ctrl := stubNftController(t)
	nft := newNftCounters(t.TempDir())

	initialPorts := []Port{
		{InboundID: 101, Port: 20001, Network: "tcp"},
		{InboundID: 102, Port: 20002, Network: "tcp"},
	}
	if _, _, err := nft.sync(initialPorts); err != nil {
		t.Fatalf("initial sync: %v", err)
	}
	origSig := nft.state.Signature
	origEpoch := nft.state.Epoch
	origRuleEpochs := copyRuleEpochs(nft.state.RuleEpochs)
	origStateJSON, err := os.ReadFile(nft.statePath)
	if err != nil {
		t.Fatalf("read nft.json: %v", err)
	}

	ctrl.listCountersErr = errors.New("nft: netlink busy")
	nextPorts := []Port{
		{InboundID: 101, Port: 20001, Network: "tcp"},
		{InboundID: 103, Port: 20003, Network: "tcp"},
	}
	flushed, flushedEpoch, err := nft.sync(nextPorts)
	if err == nil {
		t.Fatal("expected sync error when reading existing counters fails")
	}
	if len(flushed) != 0 || flushedEpoch != "" {
		t.Fatalf("failed sync must not report flushed counters: %+v %q", flushed, flushedEpoch)
	}
	if ctrl.applyAttempts != 1 || len(ctrl.scripts) != 1 {
		t.Fatalf("failed counter read must not overwrite managed table: attempts=%d scripts=%d", ctrl.applyAttempts, len(ctrl.scripts))
	}
	if nft.state.Signature != origSig || nft.state.Epoch != origEpoch || !reflect.DeepEqual(nft.state.RuleEpochs, origRuleEpochs) {
		t.Fatalf("nft state mutated on read error: got %+v, want sig=%q epoch=%q rules=%+v", nft.state, origSig, origEpoch, origRuleEpochs)
	}
	afterStateJSON, err := os.ReadFile(nft.statePath)
	if err != nil {
		t.Fatalf("read nft.json after failure: %v", err)
	}
	if !bytes.Equal(afterStateJSON, origStateJSON) {
		t.Fatalf("nft.json mutated on read error:\ngot:  %s\nwant: %s", afterStateJSON, origStateJSON)
	}

	// Recovery still inherits surviving counters and keeps original epoch.
	ctrl.listCountersErr = nil
	ctrl.listOut = `table inet flzx_kernel {
	counter in_101_tcp {
		packets 12 bytes 4096
	}
	counter out_101_tcp {
		packets 8 bytes 2048
	}
	counter in_102_tcp {
		packets 5 bytes 1500
	}
	counter out_102_tcp {
		packets 4 bytes 900
	}
}
`
	flushed, flushedEpoch, err = nft.sync(nextPorts)
	if err != nil {
		t.Fatalf("recovery sync: %v", err)
	}
	if flushedEpoch != origEpoch || len(flushed) != 4 {
		t.Fatalf("unexpected flushed snapshot after recovery: epoch=%q counters=%+v", flushedEpoch, flushed)
	}
	if nft.state.Epoch != origEpoch || nft.state.RuleEpochs[101] != origRuleEpochs[101] {
		t.Fatalf("surviving epoch not preserved on recovery: got %+v", nft.state)
	}
	lastScript := ctrl.scripts[len(ctrl.scripts)-1]
	if !strings.Contains(lastScript, "counter in_101_tcp { packets 12 bytes 4096 }") ||
		!strings.Contains(lastScript, "counter out_101_tcp { packets 8 bytes 2048 }") ||
		!strings.Contains(lastScript, "counter in_103_tcp {}") {
		t.Fatalf("unexpected recovery script:\n%s", lastScript)
	}
}

func TestNftSyncPreservesTableAndEpochOnCounterParseError(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{
			name: "malformed byte value",
			raw:  "table inet flzx_kernel {\n\tcounter in_101_tcp {\n\t\tpackets 1 bytes bad\n\t}\n}\n",
		},
		{
			name: "truncated counter block",
			raw:  "table inet flzx_kernel {\n\tcounter in_101_tcp {\n",
		},
		{
			name: "counter block without bytes",
			raw:  "table inet flzx_kernel {\n\tcounter in_101_tcp {\n\t}\n}\n",
		},
		{
			name: "unexpected garbage output",
			raw:  "unexpected nft output\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := stubNftController(t)
			nft := newNftCounters(t.TempDir())

			if _, _, err := nft.sync([]Port{{InboundID: 101, Port: 20001, Network: "tcp"}}); err != nil {
				t.Fatalf("initial sync: %v", err)
			}
			origSig := nft.state.Signature
			origEpoch := nft.state.Epoch
			origRuleEpochs := copyRuleEpochs(nft.state.RuleEpochs)
			origStateJSON, err := os.ReadFile(nft.statePath)
			if err != nil {
				t.Fatalf("read nft.json: %v", err)
			}

			ctrl.listOut = tc.raw
			if _, _, err := nft.sync([]Port{
				{InboundID: 101, Port: 20001, Network: "tcp"},
				{InboundID: 102, Port: 20002, Network: "tcp"},
			}); err == nil {
				t.Fatal("expected parse error when updating ports")
			}
			if _, _, err := nft.sync(nil); err == nil {
				t.Fatal("expected parse error when clearing ports")
			}
			if ctrl.applyAttempts != 1 || len(ctrl.scripts) != 1 || !ctrl.tablePresent {
				t.Fatalf("parse error must not overwrite or drop existing table: attempts=%d scripts=%d present=%v", ctrl.applyAttempts, len(ctrl.scripts), ctrl.tablePresent)
			}
			if nft.state.Signature != origSig || nft.state.Epoch != origEpoch || !reflect.DeepEqual(nft.state.RuleEpochs, origRuleEpochs) {
				t.Fatalf("nft state mutated on parse error: got %+v", nft.state)
			}
			afterStateJSON, err := os.ReadFile(nft.statePath)
			if err != nil {
				t.Fatalf("read nft.json after parse error: %v", err)
			}
			if !bytes.Equal(afterStateJSON, origStateJSON) {
				t.Fatalf("nft.json mutated on parse error:\ngot:  %s\nwant: %s", afterStateJSON, origStateJSON)
			}
		})
	}

	t.Run("existing table without local epoch still refuses overwrite on read error", func(t *testing.T) {
		ctrl := stubNftController(t)
		ctrl.tablePresent = true
		ctrl.listCountersErr = errors.New("nft: transient read error")
		nft := newNftCounters(t.TempDir())

		if _, _, err := nft.sync([]Port{{InboundID: 101, Port: 20001, Network: "tcp"}}); err == nil {
			t.Fatal("expected sync error when existing table cannot be read")
		}
		if ctrl.applyAttempts != 0 || !ctrl.tablePresent {
			t.Fatalf("existing table must not be overwritten: attempts=%d present=%v", ctrl.applyAttempts, ctrl.tablePresent)
		}
	})
}

func TestManagerNftSyncErrorRetentionAndStatusPriority(t *testing.T) {
	ctrl := stubNftController(t)
	srv, _ := serveKernel(t, zipWith(t, map[string]string{"realm": fakeKernel}))
	m := NewManager(t.TempDir())
	defer m.Shutdown()

	ports1 := []Port{{InboundID: 101, Port: 20001, Network: "tcp"}}
	st, err := m.Apply(applyReqWithPorts(srv, `v = 1`, false, ports1))
	if err != nil {
		t.Fatalf("initial apply: %v", err)
	}
	if st.NftSyncPending || st.NftError != "" {
		t.Fatalf("initial apply must not be pending: %+v", st)
	}
	ctrl.listOut = `table inet flzx_kernel {
	counter in_101_tcp {
		packets 10 bytes 4096
	}
	counter out_101_tcp {
		packets 6 bytes 2048
	}
}
`
	if status := m.Status(""); !status.NftAvailable || status.NftSyncPending || status.NftError != "" {
		t.Fatalf("initial status: %+v", status)
	}

	// Next apply fails nft rebuild, while the old table remains readable.
	ctrl.applyErr = errors.New("nft: apply boom")
	ports2 := []Port{
		{InboundID: 101, Port: 20001, Network: "tcp"},
		{InboundID: 102, Port: 20002, Network: "tcp"},
	}
	st, err = m.Apply(applyReqWithPorts(srv, `v = 2`, false, ports2))
	if err != nil {
		t.Fatalf("nft failure must not fail apply: %v", err)
	}
	if !st.NftSyncPending || !strings.Contains(st.NftError, "apply boom") {
		t.Fatalf("state must surface pending sync error: %+v", st)
	}
	if len(st.FlushedCounters) != 0 || len(st.NewCounters) != 0 {
		t.Fatalf("failed sync must not return flushed or new counters: %+v", st)
	}
	rawState, err := json.Marshal(st)
	if err != nil {
		t.Fatalf("marshal state: %v", err)
	}
	if !strings.Contains(string(rawState), `"nftSyncPending":true`) ||
		!strings.Contains(string(rawState), `"nftError":`) ||
		strings.Contains(string(rawState), `"newCounters"`) {
		t.Fatalf("unexpected state json: %s", rawState)
	}

	// Status must prioritize retained error over readable old table and must not rebuild.
	attemptsBeforeStatus := ctrl.applyAttempts
	readsBeforeStatus := ctrl.listCountersCalls
	status := m.Status("")
	if status.NftAvailable || !status.NftSyncPending || !strings.Contains(status.NftError, "apply boom") {
		t.Fatalf("status must report retained nft error: %+v", status)
	}
	if len(status.Counters) != 0 || status.Epoch != "" {
		t.Fatalf("status must not serve stale counters while sync is pending: %+v", status)
	}
	if ctrl.applyAttempts != attemptsBeforeStatus || ctrl.listCountersCalls != readsBeforeStatus {
		t.Fatalf("status must not rebuild or read stale table while pending: attempts %d->%d reads %d->%d",
			attemptsBeforeStatus, ctrl.applyAttempts, readsBeforeStatus, ctrl.listCountersCalls)
	}
	rawStatus, err := json.Marshal(status)
	if err != nil {
		t.Fatalf("marshal status: %v", err)
	}
	if !strings.Contains(string(rawStatus), `"nftSyncPending":true`) || !strings.Contains(string(rawStatus), `"nftError":`) {
		t.Fatalf("unexpected status json: %s", rawStatus)
	}

	// Serial retry via KernelApply clears pending and error once sync succeeds.
	ctrl.applyErr = nil
	st, err = m.Apply(applyReqWithPorts(srv, `v = 2`, false, ports2))
	if err != nil {
		t.Fatalf("retry apply: %v", err)
	}
	if st.NftSyncPending || st.NftError != "" {
		t.Fatalf("successful retry must clear pending and error: %+v", st)
	}
	if len(st.FlushedCounters) != 2 || len(st.NewCounters) != 2 {
		t.Fatalf("expected flushed old counters and new zero baselines on retry: %+v", st)
	}
	rawState, err = json.Marshal(st)
	if err != nil {
		t.Fatalf("marshal recovered state: %v", err)
	}
	if strings.Contains(string(rawState), `"nftSyncPending"`) || strings.Contains(string(rawState), `"nftError"`) {
		t.Fatalf("cleared pending/error must be omitted from json: %s", rawState)
	}

	status = m.Status("")
	if !status.NftAvailable || status.NftSyncPending || status.NftError != "" {
		t.Fatalf("status after recovery: %+v", status)
	}
}

func TestManagerNftSyncPendingPriorityWhenPortsEmpty(t *testing.T) {
	ctrl := stubNftController(t)
	srv, _ := serveKernel(t, zipWith(t, map[string]string{"realm": fakeKernel}))
	m := NewManager(t.TempDir())
	defer m.Shutdown()

	st, err := m.Apply(applyReqWithPorts(srv, `v = 1`, false, []Port{{InboundID: 101, Port: 20001, Network: "tcp"}}))
	if err != nil {
		t.Fatalf("initial apply: %v", err)
	}
	origEpoch := m.nft.state.Epoch
	if st.NftSyncPending {
		t.Fatalf("unexpected pending on initial apply: %+v", st)
	}

	// Clearing all ports fails before deleting the table; final snapshot must be kept until retry.
	ctrl.listCountersErr = errors.New("nft: temporary read failure")
	st, err = m.Apply(applyReqWithPorts(srv, `v = 2`, false, nil))
	if err != nil {
		t.Fatalf("clear apply must not fail: %v", err)
	}
	if !st.NftSyncPending || !strings.Contains(st.NftError, "temporary read failure") {
		t.Fatalf("expected pending error on clear failure: %+v", st)
	}
	if !ctrl.tablePresent {
		t.Fatal("table must remain intact when final counter read fails")
	}

	// Even with zero ports, Status must prioritize retained error and must not rebuild/delete table.
	attemptsBeforeStatus := ctrl.applyAttempts
	status := m.Status("")
	if status.NftAvailable || !status.NftSyncPending || !strings.Contains(status.NftError, "temporary read failure") {
		t.Fatalf("status with zero ports must prioritize retained sync error: %+v", status)
	}
	if ctrl.applyAttempts != attemptsBeforeStatus || !ctrl.tablePresent {
		t.Fatalf("status must not modify table: attempts %d->%d present=%v", attemptsBeforeStatus, ctrl.applyAttempts, ctrl.tablePresent)
	}

	// Retry KernelApply flushes the final snapshot, drops the table, and clears pending.
	ctrl.listCountersErr = nil
	ctrl.listOut = `table inet flzx_kernel {
	counter in_101_tcp {
		packets 20 bytes 8192
	}
	counter out_101_tcp {
		packets 15 bytes 4096
	}
}
`
	st, err = m.Apply(applyReqWithPorts(srv, `v = 2`, false, nil))
	if err != nil {
		t.Fatalf("retry clear apply: %v", err)
	}
	if st.NftSyncPending || st.NftError != "" {
		t.Fatalf("expected pending cleared after retry: %+v", st)
	}
	if st.FlushedEpoch != origEpoch || len(st.FlushedCounters) != 2 || len(st.NewCounters) != 0 {
		t.Fatalf("expected final snapshot flushed with no new counters: %+v", st)
	}
	if ctrl.tablePresent {
		t.Fatal("table must be deleted after successful empty-port retry")
	}
	if status := m.Status(""); !status.NftAvailable || status.NftSyncPending || status.NftError != "" {
		t.Fatalf("status after final snapshot flush: %+v", status)
	}
}

func TestManagerNftSyncErrorAndDeniedPermissionKeepKernelServing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as fake kernel")
	}

	t.Run("sync failure keeps new config serving and retry does not restart", func(t *testing.T) {
		ctrl := stubNftController(t)
		srv, _ := serveKernel(t, zipWith(t, map[string]string{"realm": fakeKernel}))
		m := NewManager(t.TempDir())
		defer m.Shutdown()

		ports1 := []Port{{InboundID: 101, Port: 20001, Network: "tcp"}}
		st, err := m.Apply(applyReqWithPorts(srv, `v = 1`, true, ports1))
		if err != nil || !st.Running {
			t.Fatalf("initial apply: %+v %v", st, err)
		}
		ctrl.listOut = `table inet flzx_kernel {
	counter in_101_tcp {
		packets 2 bytes 512
	}
	counter out_101_tcp {
		packets 1 bytes 256
	}
}
`
		ctrl.applyErr = errors.New("nft: transient apply failure")
		ports2 := []Port{
			{InboundID: 101, Port: 20001, Network: "tcp"},
			{InboundID: 102, Port: 20002, Network: "tcp"},
		}
		st, err = m.Apply(applyReqWithPorts(srv, `v = 2`, true, ports2))
		if err != nil {
			t.Fatalf("apply with nft error must still succeed: %v", err)
		}
		if !st.Running || st.Pid == 0 || st.ConfigHash != hashString(`v = 2`) {
			t.Fatalf("new config must be running despite nft error: %+v", st)
		}
		if !st.NftSyncPending || !strings.Contains(st.NftError, "transient apply failure") {
			t.Fatalf("state must report pending nft error: %+v", st)
		}
		pidBeforeRetry := st.Pid

		ctrl.applyErr = nil
		st, err = m.Apply(applyReqWithPorts(srv, `v = 2`, true, ports2))
		if err != nil {
			t.Fatalf("retry apply: %v", err)
		}
		if !st.Running || st.Pid != pidBeforeRetry {
			t.Fatalf("retry with unchanged config must not restart kernel: pid %d -> %d, state=%+v", pidBeforeRetry, st.Pid, st)
		}
		if st.NftSyncPending || st.NftError != "" {
			t.Fatalf("retry must clear pending and error: %+v", st)
		}
	})

	t.Run("no nft permission keeps serving normally", func(t *testing.T) {
		oldAvail := nftAvailable
		nftAvailable = func() error { return errNftDenied }
		t.Cleanup(func() { nftAvailable = oldAvail })

		srv, _ := serveKernel(t, zipWith(t, map[string]string{"realm": fakeKernel}))
		m := NewManager(t.TempDir())
		defer m.Shutdown()

		req := applyReqWithPorts(srv, `v = 1`, true, []Port{{InboundID: 101, Port: 20001, Network: "tcp"}})
		st, err := m.Apply(req)
		if err != nil {
			t.Fatalf("apply without nft permission must succeed: %v", err)
		}
		if !st.Running || st.Pid == 0 {
			t.Fatalf("kernel must keep serving without nft permission: %+v", st)
		}
		if !st.NftSyncPending || st.NftError != errNftDenied.Error() {
			t.Fatalf("unexpected nft status on denied permission: %+v", st)
		}
		if len(st.NewCounters) != 0 {
			t.Fatalf("denied permission must not report new counters: %+v", st.NewCounters)
		}
		status := m.Status("realm")
		if status.NftAvailable || !status.NftSyncPending || status.NftError != errNftDenied.Error() {
			t.Fatalf("unexpected status without nft permission: %+v", status)
		}
		if len(status.Kernels) != 1 || !status.Kernels[0].Running {
			t.Fatalf("kernel must stay running in status: %+v", status.Kernels)
		}
		st2, err := m.Apply(req)
		if err != nil || !st2.Running || st2.Pid != st.Pid {
			t.Fatalf("re-applying unchanged config without nft permission must not disturb service: %+v %v", st2, err)
		}
	})
}

func TestManagerApplyNewCountersZeroBaseline(t *testing.T) {
	ctrl := stubNftController(t)
	srv, _ := serveKernel(t, zipWith(t, map[string]string{"realm": fakeKernel}))
	m := NewManager(t.TempDir())
	defer m.Shutdown()

	// 1. Initial creation emits zero-value baselines for all newly created rules.
	ports1 := []Port{
		{InboundID: 101, Port: 20001, Network: "tcp"},
		{InboundID: 102, Port: 20002, Network: "tcp,udp"},
	}
	st, err := m.Apply(applyReqWithPorts(srv, `v = 1`, false, ports1))
	if err != nil {
		t.Fatalf("initial apply: %v", err)
	}
	ep101 := m.nft.state.RuleEpochs[101]
	ep102 := m.nft.state.RuleEpochs[102]
	wantInitial := []Counter{
		{InboundID: 101, Proto: "tcp", Dir: "in", Bytes: 0, Epoch: ep101},
		{InboundID: 101, Proto: "tcp", Dir: "out", Bytes: 0, Epoch: ep101},
		{InboundID: 102, Proto: "tcp", Dir: "in", Bytes: 0, Epoch: ep102},
		{InboundID: 102, Proto: "tcp", Dir: "out", Bytes: 0, Epoch: ep102},
		{InboundID: 102, Proto: "udp", Dir: "in", Bytes: 0, Epoch: ep102},
		{InboundID: 102, Proto: "udp", Dir: "out", Bytes: 0, Epoch: ep102},
	}
	if !reflect.DeepEqual(st.NewCounters, wantInitial) {
		t.Fatalf("initial NewCounters:\ngot:  %+v\nwant: %+v", st.NewCounters, wantInitial)
	}
	rawInitial, err := json.Marshal(st)
	if err != nil {
		t.Fatalf("marshal initial state: %v", err)
	}
	if !strings.Contains(string(rawInitial), `"newCounters":[`) ||
		!strings.Contains(string(rawInitial), `"bytes":0`) ||
		!strings.Contains(string(rawInitial), `"epoch":"`+ep101+`"`) {
		t.Fatalf("unexpected initial state json: %s", rawInitial)
	}

	// 2. Unchanged apply must omit NewCounters.
	st, err = m.Apply(applyReqWithPorts(srv, `v = 1`, false, ports1))
	if err != nil {
		t.Fatalf("unchanged apply: %v", err)
	}
	if len(st.NewCounters) != 0 {
		t.Fatalf("unchanged apply must not return NewCounters: %+v", st.NewCounters)
	}
	rawNoop, err := json.Marshal(st)
	if err != nil {
		t.Fatalf("marshal noop state: %v", err)
	}
	if strings.Contains(string(rawNoop), `"newCounters"`) {
		t.Fatalf("empty NewCounters must be omitted from json: %s", rawNoop)
	}

	// 3. Updating rules returns ONLY newly added rule 103, not preserved non-zero 101 or preserved zero 102 tcp.
	ctrl.listOut = `table inet flzx_kernel {
	counter in_101_tcp {
		packets 12 bytes 4096
	}
	counter out_101_tcp {
		packets 8 bytes 2048
	}
	counter in_102_tcp {
		packets 0 bytes 0
	}
	counter out_102_tcp {
		packets 0 bytes 0
	}
	counter in_102_udp {
		packets 5 bytes 500
	}
	counter out_102_udp {
		packets 3 bytes 300
	}
}
`
	ports2 := []Port{
		{InboundID: 101, Port: 20001, Network: "tcp"},
		{InboundID: 102, Port: 20002, Network: "tcp"},
		{InboundID: 103, Port: 20003, Network: "tcp"},
	}
	st, err = m.Apply(applyReqWithPorts(srv, `v = 2`, false, ports2))
	if err != nil {
		t.Fatalf("update apply: %v", err)
	}
	ep103 := m.nft.state.RuleEpochs[103]
	if ep103 == "" || m.nft.state.RuleEpochs[101] != ep101 || m.nft.state.RuleEpochs[102] != ep102 {
		t.Fatalf("unexpected rule epochs after update: %+v", m.nft.state.RuleEpochs)
	}
	wantAdded := []Counter{
		{InboundID: 103, Proto: "tcp", Dir: "in", Bytes: 0, Epoch: ep103},
		{InboundID: 103, Proto: "tcp", Dir: "out", Bytes: 0, Epoch: ep103},
	}
	if !reflect.DeepEqual(st.NewCounters, wantAdded) {
		t.Fatalf("update NewCounters must only include new rule 103:\ngot:  %+v\nwant: %+v", st.NewCounters, wantAdded)
	}

	// 4. Adding a new protocol (udp) to existing rule 102 returns ONLY the newly created udp counters.
	ctrl.listOut = `table inet flzx_kernel {
	counter in_101_tcp {
		packets 14 bytes 5000
	}
	counter out_101_tcp {
		packets 10 bytes 2500
	}
	counter in_102_tcp {
		packets 1 bytes 100
	}
	counter out_102_tcp {
		packets 2 bytes 200
	}
	counter in_103_tcp {
		packets 0 bytes 0
	}
	counter out_103_tcp {
		packets 0 bytes 0
	}
}
`
	ports3 := []Port{
		{InboundID: 101, Port: 20001, Network: "tcp"},
		{InboundID: 102, Port: 20002, Network: "tcp,udp"},
		{InboundID: 103, Port: 20003, Network: "tcp"},
	}
	st, err = m.Apply(applyReqWithPorts(srv, `v = 3`, false, ports3))
	if err != nil {
		t.Fatalf("add proto apply: %v", err)
	}
	wantProto := []Counter{
		{InboundID: 102, Proto: "udp", Dir: "in", Bytes: 0, Epoch: ep102},
		{InboundID: 102, Proto: "udp", Dir: "out", Bytes: 0, Epoch: ep102},
	}
	if !reflect.DeepEqual(st.NewCounters, wantProto) {
		t.Fatalf("adding udp to 102 should only return new udp counters:\ngot:  %+v\nwant: %+v", st.NewCounters, wantProto)
	}

	// 5. Removing rule 102 without adding rules returns empty NewCounters.
	ctrl.listOut = `table inet flzx_kernel {
	counter in_101_tcp {
		packets 14 bytes 5000
	}
	counter out_101_tcp {
		packets 10 bytes 2500
	}
	counter in_102_tcp {
		packets 1 bytes 100
	}
	counter out_102_tcp {
		packets 2 bytes 200
	}
	counter in_102_udp {
		packets 1 bytes 64
	}
	counter out_102_udp {
		packets 1 bytes 64
	}
	counter in_103_tcp {
		packets 1 bytes 128
	}
	counter out_103_tcp {
		packets 1 bytes 128
	}
}
`
	ports4 := []Port{
		{InboundID: 101, Port: 20001, Network: "tcp"},
		{InboundID: 103, Port: 20003, Network: "tcp"},
	}
	st, err = m.Apply(applyReqWithPorts(srv, `v = 4`, false, ports4))
	if err != nil {
		t.Fatalf("remove rule apply: %v", err)
	}
	if len(st.NewCounters) != 0 {
		t.Fatalf("removing a rule must not return NewCounters: %+v", st.NewCounters)
	}

	// 6. If the table externally vanished, recreating it from zero emits zero baselines with fresh epochs.
	ctrl.tablePresent = false
	st, err = m.Apply(applyReqWithPorts(srv, `v = 4`, false, ports4))
	if err != nil {
		t.Fatalf("recreate vanished table apply: %v", err)
	}
	newEp101 := m.nft.state.RuleEpochs[101]
	newEp103 := m.nft.state.RuleEpochs[103]
	if newEp101 == "" || newEp101 == ep101 || newEp103 == "" || newEp103 == ep103 {
		t.Fatalf("recreated table must assign fresh epochs: 101=%q(old %q) 103=%q(old %q)", newEp101, ep101, newEp103, ep103)
	}
	wantRecreated := []Counter{
		{InboundID: 101, Proto: "tcp", Dir: "in", Bytes: 0, Epoch: newEp101},
		{InboundID: 101, Proto: "tcp", Dir: "out", Bytes: 0, Epoch: newEp101},
		{InboundID: 103, Proto: "tcp", Dir: "in", Bytes: 0, Epoch: newEp103},
		{InboundID: 103, Proto: "tcp", Dir: "out", Bytes: 0, Epoch: newEp103},
	}
	if !reflect.DeepEqual(st.NewCounters, wantRecreated) {
		t.Fatalf("recreated table NewCounters:\ngot:  %+v\nwant: %+v", st.NewCounters, wantRecreated)
	}

	// 7. Clearing all ports emits no NewCounters.
	ctrl.listOut = `table inet flzx_kernel {
	counter in_101_tcp {
		packets 1 bytes 50
	}
	counter out_101_tcp {
		packets 1 bytes 50
	}
	counter in_103_tcp {
		packets 1 bytes 50
	}
	counter out_103_tcp {
		packets 1 bytes 50
	}
}
`
	st, err = m.Apply(applyReqWithPorts(srv, `v = 5`, false, nil))
	if err != nil {
		t.Fatalf("clear ports apply: %v", err)
	}
	if len(st.NewCounters) != 0 {
		t.Fatalf("clearing ports must not return NewCounters: %+v", st.NewCounters)
	}

	// 8. Failed nft sync must not emit NewCounters.
	ctrl.applyErr = errors.New("nft: write failed")
	st, err = m.Apply(applyReqWithPorts(srv, `v = 6`, false, []Port{{InboundID: 104, Port: 20004, Network: "tcp"}}))
	if err != nil {
		t.Fatalf("failed nft sync apply: %v", err)
	}
	if len(st.NewCounters) != 0 || !st.NftSyncPending {
		t.Fatalf("failed sync must emit no NewCounters and set pending: %+v", st)
	}
}

func TestManagerApplyFailedStartupOmitsNewCounters(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as fake kernel")
	}
	ctrl := stubNftController(t)
	srv, _ := serveKernel(t, zipWith(t, map[string]string{"realm": fakeKernel}))
	m := NewManager(t.TempDir())
	defer m.Shutdown()

	ports1 := []Port{{InboundID: 101, Port: 20001, Network: "tcp"}}
	st, err := m.Apply(applyReqWithPorts(srv, `v = 1`, true, ports1))
	if err != nil || !st.Running || len(st.NewCounters) != 2 {
		t.Fatalf("initial apply: %+v %v", st, err)
	}

	ctrl.listOut = `table inet flzx_kernel {
	counter in_101_tcp {
		packets 2 bytes 256
	}
	counter out_101_tcp {
		packets 2 bytes 256
	}
}
`
	ports2 := []Port{
		{InboundID: 101, Port: 20001, Network: "tcp"},
		{InboundID: 102, Port: 20002, Network: "tcp"},
	}
	st, err = m.Apply(applyReqWithPorts(srv, `crash = true`, true, ports2))
	if err == nil {
		t.Fatal("expected startup failure on crashing config")
	}
	if !st.Running {
		t.Fatalf("expected rollback to keep previous config running: %+v", st)
	}
	if len(st.NewCounters) != 0 {
		t.Fatalf("failed apply must not report NewCounters: %+v", st.NewCounters)
	}
}

func TestManagerApplySnapshotCounters(t *testing.T) {
	t.Run("unchanged signature returns existing snapshot without rebuild and sets pending on read failure", func(t *testing.T) {
		ctrl := stubNftController(t)
		srv, _ := serveKernel(t, zipWith(t, map[string]string{"realm": fakeKernel}))
		m := NewManager(t.TempDir())
		defer m.Shutdown()

		ports := []Port{{InboundID: 101, Port: 20001, Network: "tcp"}}
		st, err := m.Apply(applyReqWithPorts(srv, `v = 1`, false, ports))
		if err != nil {
			t.Fatalf("initial apply: %v", err)
		}
		origEpoch := m.nft.state.Epoch
		origRuleEpoch := m.nft.state.RuleEpochs[101]
		if ctrl.applyAttempts != 1 {
			t.Fatalf("expected 1 initial nft apply, got %d", ctrl.applyAttempts)
		}

		// Verify JSON tag binding for snapshotCounters.
		rawReq, err := json.Marshal(applyReqWithPorts(srv, `v = 1`, false, ports))
		if err != nil {
			t.Fatalf("marshal default request: %v", err)
		}
		if strings.Contains(string(rawReq), `"snapshotCounters"`) {
			t.Fatalf("false snapshotCounters must be omitted: %s", rawReq)
		}
		var req ApplyRequest
		if err := json.Unmarshal([]byte(strings.TrimSuffix(string(rawReq), "}")+`,"snapshotCounters":true}`), &req); err != nil {
			t.Fatalf("unmarshal snapshotCounters request: %v", err)
		}
		if !req.SnapshotCounters {
			t.Fatal("expected SnapshotCounters=true after JSON unmarshal")
		}

		ctrl.listOut = `table inet flzx_kernel {
	counter in_101_tcp {
		packets 12 bytes 4096
	}
	counter out_101_tcp {
		packets 8 bytes 2048
	}
}
`
		st, err = m.Apply(req)
		if err != nil {
			t.Fatalf("snapshot apply: %v", err)
		}
		if ctrl.applyAttempts != 1 {
			t.Fatalf("unchanged signature with snapshotCounters must not rebuild table: attempts=%d", ctrl.applyAttempts)
		}
		if st.NftSyncPending || st.NftError != "" {
			t.Fatalf("successful snapshot must not set pending: %+v", st)
		}
		if st.FlushedEpoch != origEpoch {
			t.Fatalf("FlushedEpoch = %q, want %q", st.FlushedEpoch, origEpoch)
		}
		wantSnapshot := []Counter{
			{InboundID: 101, Proto: "tcp", Dir: "in", Bytes: 4096, Epoch: origRuleEpoch},
			{InboundID: 101, Proto: "tcp", Dir: "out", Bytes: 2048, Epoch: origRuleEpoch},
		}
		if st.SnapshotStatus != "complete" || st.SnapshotCount != len(wantSnapshot) {
			t.Fatalf("incomplete proof: %+v", st)
		}
		if !reflect.DeepEqual(st.FlushedCounters, wantSnapshot) {
			t.Fatalf("FlushedCounters:\ngot:  %+v\nwant: %+v", st.FlushedCounters, wantSnapshot)
		}
		if len(st.NewCounters) != 0 {
			t.Fatalf("unchanged snapshot must not emit NewCounters: %+v", st.NewCounters)
		}

		// Read failure on unchanged snapshot must set NftSyncPending and NftError.
		ctrl.listCountersErr = errors.New("nft: snapshot read failed")
		st, err = m.Apply(req)
		if err != nil {
			t.Fatalf("snapshot read error must not fail apply: %v", err)
		}
		if st.SnapshotStatus != "pending" || !st.NftSyncPending || !strings.Contains(st.NftError, "snapshot read failed") {
			t.Fatalf("expected pending error on snapshot read failure: %+v", st)
		}
		if len(st.FlushedCounters) != 0 || st.FlushedEpoch != "" {
			t.Fatalf("failed snapshot must not return partial counters: %+v", st)
		}
		status := m.Status("")
		if status.NftAvailable || !status.NftSyncPending || !strings.Contains(status.NftError, "snapshot read failed") {
			t.Fatalf("status must report pending snapshot read error: %+v", status)
		}

		// Parse failure on unchanged snapshot must also keep NftSyncPending set.
		ctrl.listCountersErr = nil
		ctrl.listOut = "table inet flzx_kernel {\n\tcounter in_101_tcp {\n\t\tpackets 1 bytes bad\n\t}\n}\n"
		st, err = m.Apply(req)
		if err != nil {
			t.Fatalf("snapshot parse error must not fail apply: %v", err)
		}
		if !st.NftSyncPending || st.NftError == "" {
			t.Fatalf("expected pending error on snapshot parse failure: %+v", st)
		}

		// Recovery retry (even without re-passing SnapshotCounters) flushes pending snapshot and clears pending.
		ctrl.listOut = `table inet flzx_kernel {
	counter in_101_tcp {
		packets 15 bytes 5000
	}
	counter out_101_tcp {
		packets 10 bytes 2500
	}
}
`
		retryReq := applyReqWithPorts(srv, `v = 1`, false, ports)
		st, err = m.Apply(retryReq)
		if err != nil {
			t.Fatalf("retry apply: %v", err)
		}
		if st.NftSyncPending || st.NftError != "" {
			t.Fatalf("successful retry must clear pending and error: %+v", st)
		}
		if ctrl.applyAttempts != 1 {
			t.Fatalf("retry of unchanged snapshot must not rebuild table: attempts=%d", ctrl.applyAttempts)
		}
		wantRecovered := []Counter{
			{InboundID: 101, Proto: "tcp", Dir: "in", Bytes: 5000, Epoch: origRuleEpoch},
			{InboundID: 101, Proto: "tcp", Dir: "out", Bytes: 2500, Epoch: origRuleEpoch},
		}
		if st.FlushedEpoch != origEpoch || !reflect.DeepEqual(st.FlushedCounters, wantRecovered) {
			t.Fatalf("expected pending snapshot delivered on retry: epoch=%q counters=%+v", st.FlushedEpoch, st.FlushedCounters)
		}

		// Subsequent normal unchanged apply returns no snapshot again.
		st, err = m.Apply(retryReq)
		if err != nil {
			t.Fatalf("subsequent noop apply: %v", err)
		}
		if len(st.FlushedCounters) != 0 || st.FlushedEpoch != "" {
			t.Fatalf("normal unchanged apply must not return snapshot: %+v", st)
		}
	})

	t.Run("real rebuild uses only old table snapshot and never reads new table", func(t *testing.T) {
		ctrl := stubNftController(t)
		srv, _ := serveKernel(t, zipWith(t, map[string]string{"realm": fakeKernel}))
		m := NewManager(t.TempDir())
		defer m.Shutdown()

		ports1 := []Port{{InboundID: 101, Port: 20001, Network: "tcp"}}
		if _, err := m.Apply(applyReqWithPorts(srv, `v = 1`, false, ports1)); err != nil {
			t.Fatalf("initial apply: %v", err)
		}
		origEpoch := m.nft.state.Epoch
		origRuleEpoch := m.nft.state.RuleEpochs[101]

		ctrl.listOut = `table inet flzx_kernel {
	counter in_101_tcp {
		packets 20 bytes 6000
	}
	counter out_101_tcp {
		packets 10 bytes 3000
	}
}
`
		ctrl.afterApplyListOut = `table inet flzx_kernel {
	counter in_101_tcp {
		packets 99 bytes 99999
	}
	counter out_101_tcp {
		packets 99 bytes 99999
	}
	counter in_102_tcp {
		packets 10 bytes 88888
	}
	counter out_102_tcp {
		packets 10 bytes 88888
	}
}
`
		readsBefore := ctrl.listCountersCalls
		req := applyReqWithPorts(srv, `v = 2`, false, []Port{
			{InboundID: 101, Port: 20001, Network: "tcp"},
			{InboundID: 102, Port: 20002, Network: "tcp"},
		})
		req.SnapshotCounters = true
		st, err := m.Apply(req)
		if err != nil {
			t.Fatalf("rebuild snapshot apply: %v", err)
		}
		if ctrl.listCountersCalls-readsBefore != 1 {
			t.Fatalf("rebuild must read only the old table once, got %d reads", ctrl.listCountersCalls-readsBefore)
		}
		wantOld := []Counter{
			{InboundID: 101, Proto: "tcp", Dir: "in", Bytes: 6000, Epoch: origRuleEpoch},
			{InboundID: 101, Proto: "tcp", Dir: "out", Bytes: 3000, Epoch: origRuleEpoch},
		}
		if st.FlushedEpoch != origEpoch || !reflect.DeepEqual(st.FlushedCounters, wantOld) {
			t.Fatalf("rebuild must only flush old table snapshot:\ngot:  epoch=%q counters=%+v\nwant: epoch=%q counters=%+v",
				st.FlushedEpoch, st.FlushedCounters, origEpoch, wantOld)
		}
		ep102 := m.nft.state.RuleEpochs[102]
		wantNew := []Counter{
			{InboundID: 102, Proto: "tcp", Dir: "in", Bytes: 0, Epoch: ep102},
			{InboundID: 102, Proto: "tcp", Dir: "out", Bytes: 0, Epoch: ep102},
		}
		if !reflect.DeepEqual(st.NewCounters, wantNew) {
			t.Fatalf("unexpected NewCounters on rebuild: %+v", st.NewCounters)
		}
	})

	t.Run("unknown epoch or missing rule cannot confirm empty snapshot", func(t *testing.T) {
		ctrl := stubNftController(t)
		srv, _ := serveKernel(t, zipWith(t, map[string]string{"realm": fakeKernel}))
		m := NewManager(t.TempDir())
		defer m.Shutdown()
		req := applyReqWithPorts(srv, "v = 1", false, []Port{{InboundID: 101, Port: 20001, Network: "tcp"}})
		if _, err := m.Apply(req); err != nil {
			t.Fatal(err)
		}
		req.SnapshotCounters = true
		ctrl.listOut = "table inet flzx_kernel {}"
		assertPending := func() {
			t.Helper()
			st, err := m.Apply(req)
			if err != nil || st.SnapshotStatus != "pending" || !st.NftSyncPending || ctrl.applyAttempts != 1 {
				t.Fatalf("unverified old table was cleared or accepted: %v %+v", err, st)
			}
		}
		assertPending()
		m.nft.state.Epoch = ""
		ctrl.listOut = "table inet flzx_kernel {\n counter in_101_tcp {\n packets 1 bytes 10\n }\n}\n"
		assertPending()
		req.Ports = append(req.Ports, Port{InboundID: 102, Port: 20002, Network: "tcp"})
		assertPending()
	})

	t.Run("initial table creation with snapshotCounters does not read new table", func(t *testing.T) {
		ctrl := stubNftController(t)
		ctrl.afterApplyListOut = `table inet flzx_kernel {
	counter in_201_tcp {
		packets 5 bytes 1234
	}
}
`
		srv, _ := serveKernel(t, zipWith(t, map[string]string{"realm": fakeKernel}))
		m := NewManager(t.TempDir())
		defer m.Shutdown()

		req := applyReqWithPorts(srv, `v = 1`, false, []Port{{InboundID: 201, Port: 20201, Network: "tcp"}})
		req.SnapshotCounters = true
		st, err := m.Apply(req)
		if err != nil {
			t.Fatalf("initial snapshot apply: %v", err)
		}
		if ctrl.listCountersCalls != 0 {
			t.Fatalf("initial creation must not read newly created table, got %d reads", ctrl.listCountersCalls)
		}
		if len(st.FlushedCounters) != 0 || st.FlushedEpoch != "" {
			t.Fatalf("initial creation must not return FlushedCounters: %+v", st)
		}
		if st.SnapshotStatus != "empty" || st.SnapshotCount != 0 {
			t.Fatalf("expected empty snapshot: %+v", st)
		}
		if len(st.NewCounters) != 2 {
			t.Fatalf("expected 2 zero-baseline NewCounters, got %+v", st.NewCounters)
		}
	})
}

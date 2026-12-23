package kernel

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const finalTCP = `table inet flzx_kernel {
	counter in_101_tcp { packets 20 bytes 8192 }
	counter out_101_tcp { packets 15 bytes 4096 }
}
`

var receiptPorts = []Port{{InboundID: 101, Port: 20001, Network: "tcp"}}

// Fail the first state write AFTER the kernel has accepted the replacement.
// Leave the real file exactly as a restarted meter would find it.
func failAfterReplace(t *testing.T, n *nftCounters) {
	t.Helper()
	run, path := nftRunner, n.statePath
	nftRunner = func(ctx context.Context, script string, args ...string) ([]byte, error) {
		out, err := run(ctx, script, args...)
		if script != "" && err == nil {
			n.statePath = filepath.Join(path, "unwritable")
			nftRunner = run
		}
		return out, err
	}
	t.Cleanup(func() { nftRunner = run })
}

func TestNftReceiptSurvivesLastPortWriteFailure(t *testing.T) {
	ctrl := stubNftController(t)
	dir := t.TempDir()
	n := newNftCounters(dir)
	if _, _, err := n.sync(receiptPorts); err != nil {
		t.Fatal(err)
	}
	epoch, rule := n.state.Epoch, n.ruleEpoch(101)
	ctrl.listOut = finalTCP
	failAfterReplace(t, n)
	if res, err := n.syncDetailed(nil, true); err == nil || ctrl.tablePresent || len(res.flushed) != 0 {
		t.Fatalf("expected a pending receipt after deletion: %+v %v", res, err)
	}
	restarted := newNftCounters(dir)
	got, err := restarted.syncDetailed(nil, true)
	if err != nil || got.flushedEpoch != epoch || len(got.flushed) != 2 ||
		got.flushed[0].Bytes != 8192 || got.flushed[1].Bytes != 4096 ||
		got.flushed[0].Epoch != rule || got.flushed[1].Epoch != rule || ctrl.applyAttempts != 2 {
		t.Fatalf("lost original counters after restart: %+v, %v, attempts=%d", got, err, ctrl.applyAttempts)
	}
}

func TestNftPrepareFailureLeavesOriginalTable(t *testing.T) {
	ctrl := stubNftController(t)
	n := newNftCounters(t.TempDir())
	if _, _, err := n.sync(receiptPorts); err != nil {
		t.Fatal(err)
	}
	path := n.statePath
	n.statePath = filepath.Join(path, "unwritable")
	ctrl.listOut = finalTCP
	if _, err := n.syncForScope(nil, true, "remove"); err == nil || !ctrl.tablePresent || ctrl.applyAttempts != 1 {
		t.Fatalf("changed table without a durable plan: %v, attempts=%d", err, ctrl.applyAttempts)
	}
	n.statePath = path
	ctrl.listOut = strings.Replace(finalTCP, "8192", "9000", 1)
	got, err := n.syncForScope(nil, true, "remove")
	if err != nil || len(got.flushed) != 2 || got.flushed[0].Bytes != 9000 {
		t.Fatalf("retry did not collect the still-live table: %+v, %v", got, err)
	}
}

func TestNftPreparedButNotAppliedReadsLiveTableAgain(t *testing.T) {
	ctrl := stubNftController(t)
	dir := t.TempDir()
	n := newNftCounters(dir)
	if _, _, err := n.sync(receiptPorts); err != nil {
		t.Fatal(err)
	}
	ctrl.listOut, ctrl.applyErr = finalTCP, errors.New("uncertain nft failure")
	moved := []Port{{InboundID: 101, Port: 29999, Network: "tcp"}}
	if _, err := n.syncForScope(moved, true, "move"); err == nil {
		t.Fatal("unexpected success")
	}
	ctrl.applyErr = nil
	ctrl.listOut = strings.Replace(finalTCP, "8192", "9234", 1)
	got, err := newNftCounters(dir).syncForScope(moved, true, "move")
	if err != nil || len(got.flushed) != 2 || got.flushed[0].Bytes != 9234 ||
		len(ctrl.scripts) != 2 || !strings.Contains(ctrl.scripts[1], "dport 29999") {
		t.Fatalf("reused stale counters or missed port change: %+v, %v", got, err)
	}
}

func TestNftReceiptCreationSurvivesRestartAndWorkerTransport(t *testing.T) {
	ctrl := stubNftController(t)
	dir := t.TempDir()
	n := newNftCounters(dir)
	failAfterReplace(t, n)
	if _, err := n.syncForScope(receiptPorts, true, "create"); err == nil || !ctrl.tablePresent {
		t.Fatalf("wanted a post-replacement error: %v", err)
	}
	ctrl.listOut = finalTCP
	parent, child := net.Pipe()
	done := make(chan error, 1)
	go func() { done <- ServeMeter(child, dir) }()
	t.Cleanup(func() {
		parent.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	c := &meterClient{link{conn: parent}}
	res, err := c.syncForScope(receiptPorts, true, "create")
	if err != nil || res.prior || len(res.receiptID) != 32 || len(res.flushed) != 0 ||
		len(res.newCounters) != 2 || res.newCounters[0].Epoch == "" ||
		res.newCounters[0].Bytes != 0 || res.newCounters[1].Bytes != 0 {
		t.Fatalf("missing zero baseline: %+v, %v", res, err)
	}
	if _, _, err := c.read(); err == nil {
		t.Fatal("status overtook the initial baseline")
	}
	if err := c.confirmReceipt(strings.Repeat("0", 32)); err == nil {
		t.Fatal("wrong ACK accepted")
	}
	again, err := c.syncForScope(receiptPorts, true, "create")
	if err != nil || !reflect.DeepEqual(again, res) || ctrl.applyAttempts != 1 {
		t.Fatalf("changed receipt or rebuilt live counters: %+v %v", again, err)
	}
	prior, err := c.syncForScope(nil, true, "other")
	if err != nil || !prior.prior || prior.receiptID != res.receiptID || !ctrl.tablePresent {
		t.Fatalf("new request overwrote the first receipt: %+v %v", prior, err)
	}
	if err := c.confirmReceipt(res.receiptID); err != nil {
		t.Fatal(err)
	}
	live, _, err := c.read()
	if err != nil || len(live) != 2 || live[0].Bytes != 8192 || live[1].Bytes != 4096 || live[0].Epoch != res.newCounters[0].Epoch {
		t.Fatalf("wrong counters after ack: %+v %v", live, err)
	}
	if got, err := newNftCounters(dir).syncForScope(receiptPorts, false, "create"); err != nil || got.receiptID != "" || len(got.newCounters) != 0 {
		t.Fatalf("ACK was not durable: %+v %v", got, err)
	}
}

func TestNftIncompleteJournalCannotConfirmEmpty(t *testing.T) {
	ctrl := stubNftController(t)
	dir := t.TempDir()
	for _, data := range []string{`{"prepared":{}}`, `{"pending":{}}`,
		`{"signature":"hash","pending":{"id":"11111111111111111111111111111111","epoch":"old"}}`} {
		if err := os.WriteFile(filepath.Join(dir, "nft.json"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		n := newNftCounters(dir)
		if _, err := n.syncForScope(nil, true, "remove"); err == nil || ctrl.applyAttempts != 0 {
			t.Fatalf("incomplete journal accepted: %s", data)
		}
	}
}

func TestNftReceiptAckWriteFailureKeepsPending(t *testing.T) {
	ctrl := stubNftController(t)
	dir := t.TempDir()
	n := newNftCounters(dir)
	created, err := n.syncForScope(receiptPorts, false, "create")
	if err != nil || created.receiptID == "" {
		t.Fatalf("missing creation receipt: %+v %v", created, err)
	}
	path := n.statePath
	n.statePath = filepath.Join(path, "unwritable")
	if err := n.confirmReceipt(created.receiptID); err == nil {
		t.Fatal("acknowledged an unpersisted receipt removal")
	}
	n.statePath = path
	for _, meter := range []*nftCounters{n, newNftCounters(dir)} {
		if _, _, err := meter.read(); err == nil {
			t.Fatal("polling overtook an unconfirmed receipt")
		}
		got, err := meter.syncForScope(receiptPorts, false, "create")
		if err != nil || !reflect.DeepEqual(got, created) || ctrl.applyAttempts != 1 {
			t.Fatalf("failed to replay the original receipt: %+v %v", got, err)
		}
	}
	if err := n.confirmReceipt(created.receiptID); err != nil {
		t.Fatal(err)
	}
	if err := newNftCounters(dir).confirmReceipt(created.receiptID); err != nil {
		t.Fatalf("duplicate ack failed: %v", err)
	}
}

func TestManagerReceiptSurvivesRestoreAndLostAck(t *testing.T) {
	ctrl := stubNftController(t)
	srv, _ := serveKernel(t, zipWith(t, map[string]string{"realm": fakeKernel}))
	dir := t.TempDir()
	m := NewManager(dir)
	initial := applyReqWithPorts(srv, "active", false, receiptPorts)
	if _, err := m.Apply(initial); err != nil {
		t.Fatal(err)
	}
	ctrl.listOut = finalTCP
	del := applyReqWithPorts(srv, "idle", false, nil)
	del.SnapshotCounters, del.CounterScope = true, "cutover"
	failAfterReplace(t, m.nft)
	st, err := m.Apply(del)
	if err != nil || st.SnapshotStatus != "pending" || !st.NftSyncPending || st.ReceiptID != "" {
		t.Fatalf("premature confirmation: %+v %v", st, err)
	}
	m.Shutdown()
	var first State
	for i := 0; i < 2; i++ {
		m = NewManager(dir)
		m.Restore()
		if status := m.Status(""); !status.NftSyncPending || status.NftAvailable {
			t.Fatalf("restore swallowed the receipt: %+v", status)
		}
		st, err = m.Apply(del)
		if err != nil || st.SnapshotStatus != "complete" || st.SnapshotCount != 2 ||
			st.ReceiptID == "" || st.PriorReceipt || st.FlushedCounters[0].Bytes != 8192 || st.FlushedCounters[1].Bytes != 4096 {
			t.Fatalf("wrong final receipt: %+v %v", st, err)
		}
		if i == 0 {
			first = st
			m.Shutdown()
		} else if !reflect.DeepEqual(first, st) {
			t.Fatalf("receipt changed after restart: %+v %+v", first, st)
		}
	}
	defer m.Shutdown()
	if err := m.ConfirmReceipt(first.ReceiptID); err != nil {
		t.Fatal(err)
	}
	st, err = m.Apply(del)
	if err != nil || st.SnapshotStatus != "empty" || st.ReceiptID != "" || ctrl.applyAttempts != 2 {
		t.Fatalf("real empty snapshot failed: %+v %v, attempts=%d", st, err, ctrl.applyAttempts)
	}
}

package kernel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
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

func TestManagerWithholdsNewPortWhilePriorReceiptUnconfirmed(t *testing.T) {
	ctrl := stubNftController(t)
	srv, _ := serveKernel(t, zipWith(t, map[string]string{"realm": fakeKernel}))
	dir := t.TempDir()
	m := NewManager(dir)
	defer m.Shutdown()

	first := applyReqWithPorts(srv, "v = 1", false, receiptPorts)
	first.CounterScope = "scope-1"
	st1, err := m.Apply(first)
	if err != nil || st1.ReceiptID == "" || st1.PriorReceipt {
		t.Fatalf("initial apply: %+v %v", st1, err)
	}

	// While receipt 1 is unconfirmed, adding port 20002 must deliver receipt 1
	// as PriorReceipt without switching the running config or writing the new config.
	ports2 := []Port{
		{InboundID: 101, Port: 20001, Network: "tcp"},
		{InboundID: 102, Port: 20002, Network: "tcp"},
	}
	second := applyReqWithPorts(srv, "v = 2", false, ports2)
	second.CounterScope = "scope-2"
	st2, err := m.Apply(second)
	if err != nil {
		t.Fatalf("second apply: %v", err)
	}
	if !st2.PriorReceipt || st2.ReceiptID != st1.ReceiptID {
		t.Fatalf("expected prior receipt %q, got %+v", st1.ReceiptID, st2)
	}
	if st2.ConfigHash != first.Hash {
		t.Fatalf("config switched before prior receipt confirmed: got hash %q, want old hash %q", st2.ConfigHash, first.Hash)
	}
	if ctrl.applyAttempts != 1 {
		t.Fatalf("nft table unexpectedly rebuilt before prior ack: attempts=%d", ctrl.applyAttempts)
	}
}

const loopbackRealmSrc = `package main

import (
	"fmt"
	"io"
	"net"
	"os"
	"strings"
)

func main() {
	if len(os.Args) >= 2 && os.Args[1] == "-v" {
		fmt.Println("realm 2.9.6 (loopback-test)")
		return
	}
	var cfgPath string
	for i := 1; i+1 < len(os.Args); i++ {
		if os.Args[i] == "-c" {
			cfgPath = os.Args[i+1]
		}
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if strings.Contains(string(raw), "crash = true") {
		fmt.Fprintln(os.Stderr, "simulated config crash")
		os.Exit(1)
	}
	var listeners []net.Listener
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "listen = ") {
			continue
		}
		addr := strings.Trim(strings.TrimPrefix(line, "listen = "), "\"")
		ln, err := net.Listen("tcp4", addr)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		listeners = append(listeners, ln)
		go func(l net.Listener) {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				go func(conn net.Conn) {
					defer conn.Close()
					n, _ := io.Copy(io.Discard, conn)
					reply := n / 2
					if reply > 0 {
						_, _ = conn.Write(make([]byte, reply))
					}
				}(c)
			}
		}(ln)
	}
	if len(listeners) == 0 {
		fmt.Fprintln(os.Stderr, "no listeners")
		os.Exit(1)
	}
	select {}
}
`

func buildLoopbackRealmBin(t *testing.T) string {
	t.Helper()
	srcDir := t.TempDir()
	srcFile := filepath.Join(srcDir, "main.go")
	if err := os.WriteFile(srcFile, []byte(loopbackRealmSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	binName := "realm"
	if runtime.GOOS == "windows" {
		binName = "realm.exe"
	}
	binPath := filepath.Join(srcDir, binName)
	cmd := exec.Command("go", "build", "-o", binPath, srcFile)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build loopback realm helper: %v\n%s", err, out)
	}
	return binPath
}

func freeLoopbackPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

type controllableLoopbackNft struct {
	mu           sync.Mutex
	tablePresent bool
	lastScript   string
	applyCount   int
	listTableErr error
	portToID     map[int]int64
	counters     map[string]int64
}

func stubControllableLoopbackNft(t *testing.T) *controllableLoopbackNft {
	t.Helper()
	c := &controllableLoopbackNft{
		portToID: make(map[int]int64),
		counters: make(map[string]int64),
	}
	oldRunner, oldAvail := nftRunner, nftAvailable
	nftRunner = func(_ context.Context, stdin string, args ...string) ([]byte, error) {
		c.mu.Lock()
		defer c.mu.Unlock()
		joined := strings.Join(args, " ")
		switch {
		case joined == "-f -":
			c.applyCount++
			c.lastScript = stdin
			c.portToID = make(map[int]int64)
			c.counters = make(map[string]int64)
			c.tablePresent = strings.Contains(stdin, "chain input")
			if c.tablePresent {
				for _, line := range strings.Split(stdin, "\n") {
					fields := strings.Fields(line)
					if len(fields) >= 2 && fields[0] == "counter" {
						name := fields[1]
						var b int64
						for i := 0; i+1 < len(fields); i++ {
							if fields[i] == "bytes" {
								b, _ = strconv.ParseInt(fields[i+1], 10, 64)
							}
						}
						c.counters[name] = b
					}
					if len(fields) >= 6 && fields[0] == "tcp" && fields[1] == "dport" && fields[4] == "name" {
						port, _ := strconv.Atoi(fields[2])
						parts := strings.Split(fields[5], "_")
						if len(parts) == 3 {
							id, _ := strconv.ParseInt(parts[1], 10, 64)
							c.portToID[port] = id
						}
					}
				}
			}
			return nil, nil
		case joined == "list tables":
			if !c.tablePresent {
				return nil, nil
			}
			return []byte("table inet " + nftTable + "\n"), nil
		case joined == "list table inet "+nftTable:
			if c.listTableErr != nil {
				return nil, c.listTableErr
			}
			return []byte(c.lastScript), nil
		case strings.HasPrefix(joined, "list counters"):
			if !c.tablePresent {
				return nil, errors.New("table missing")
			}
			names := make([]string, 0, len(c.counters))
			for k := range c.counters {
				names = append(names, k)
			}
			sort.Strings(names)
			var b strings.Builder
			b.WriteString("table inet " + nftTable + " {\n")
			for _, name := range names {
				fmt.Fprintf(&b, "\tcounter %s { packets 1 bytes %d }\n", name, c.counters[name])
			}
			b.WriteString("}\n")
			return []byte(b.String()), nil
		case joined == "delete table inet "+nftTable:
			c.tablePresent = false
			c.portToID = make(map[int]int64)
			c.counters = make(map[string]int64)
			return nil, nil
		}
		return nil, fmt.Errorf("unexpected nft call %q", joined)
	}
	nftAvailable = func() error { return nil }
	t.Cleanup(func() { nftRunner, nftAvailable = oldRunner, oldAvail })
	return c
}

func (c *controllableLoopbackNft) hasPortRule(port int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.portToID[port]
	return ok
}

// recordTCPTraffic simulates kernel netfilter counting: bytes are recorded
// only if the port already has an active rule in flzx_kernel.
func (c *controllableLoopbackNft) recordTCPTraffic(port int, inBytes, outBytes int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	id, ok := c.portToID[port]
	if !ok {
		return false
	}
	c.counters[fmt.Sprintf("in_%d_tcp", id)] += inBytes
	c.counters[fmt.Sprintf("out_%d_tcp", id)] += outBytes
	return true
}

func dialAndTransferLoopback(t *testing.T, port int, meter *controllableLoopbackNft, sendBytes int) (int64, int64, bool) {
	t.Helper()
	conn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err != nil {
		t.Fatalf("expected loopback port %d to accept TCP connection: %v", port, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	payload := bytes.Repeat([]byte("A"), sendBytes)
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("write to port %d: %v", port, err)
	}
	if tcpConn, ok := conn.(*net.TCPConn); ok {
		_ = tcpConn.CloseWrite()
	}
	reply, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("read from port %d: %v", port, err)
	}
	wantReply := sendBytes / 2
	if len(reply) != wantReply {
		t.Fatalf("port %d reply len=%d, want %d", port, len(reply), wantReply)
	}
	metered := meter.recordTCPTraffic(port, int64(sendBytes), int64(len(reply)))
	return int64(sendBytes), int64(len(reply)), metered
}

func assertLoopbackPortRefused(t *testing.T, port int) {
	t.Helper()
	conn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), 150*time.Millisecond)
	if err == nil {
		_ = conn.Close()
		t.Fatalf("new port %d accepted TCP connection while prior receipt was unconfirmed", port)
	}
}

func TestManagerWithholdsNewPortLoopbackTCPAndMetersFirstTraffic(t *testing.T) {
	oldAllow := allowUntrustedKernelForTest
	allowUntrustedKernelForTest = true
	t.Cleanup(func() { allowUntrustedKernelForTest = oldAllow })

	realmBin := buildLoopbackRealmBin(t)
	meter := stubControllableLoopbackNft(t)
	dir := t.TempDir()

	startManager := func() (*Manager, func()) {
		parent, child := net.Pipe()
		done := make(chan error, 1)
		go func() { done <- ServeMeter(child, dir) }()
		m := NewManager(dir)
		m.pinnedRealm = realmBin
		m.meter = &meterClient{link{conn: parent}}
		var once sync.Once
		cleanup := func() {
			once.Do(func() {
				m.Shutdown()
				_ = parent.Close()
				if err := <-done; err != nil {
					t.Errorf("ServeMeter exited with error: %v", err)
				}
			})
		}
		t.Cleanup(cleanup)
		return m, cleanup
	}

	port1 := freeLoopbackPort(t)
	port2 := freeLoopbackPort(t)
	port3 := freeLoopbackPort(t)

	makeReq := func(cfg, scope string, ports []Port) ApplyRequest {
		return ApplyRequest{
			Type:         "realm",
			Version:      "2.9.6",
			Download:     &Download{BinName: "realm", Archive: "zip"},
			Files:        []File{{Name: "config.toml", Content: cfg}},
			Args:         []string{"-c", "{RUN_DIR}/config.toml"},
			Hash:         hashString(cfg),
			Enabled:      true,
			Ports:        ports,
			CounterScope: scope,
		}
	}

	cfg1 := fmt.Sprintf("listen = \"127.0.0.1:%d\"\n", port1)
	cfg2 := fmt.Sprintf("listen = \"127.0.0.1:%d\"\nlisten = \"127.0.0.1:%d\"\n", port1, port2)
	cfgCrash := fmt.Sprintf("crash = true\nlisten = \"127.0.0.1:%d\"\n", port3)
	ports1 := []Port{{InboundID: 101, Port: port1, Network: "tcp"}}
	ports2 := []Port{{InboundID: 101, Port: port1, Network: "tcp"}, {InboundID: 102, Port: port2, Network: "tcp"}}
	ports3 := []Port{{InboundID: 101, Port: port1, Network: "tcp"}, {InboundID: 102, Port: port2, Network: "tcp"}, {InboundID: 103, Port: port3, Network: "tcp"}}

	m, closeM1 := startManager()
	req1 := makeReq(cfg1, "scope-1", ports1)
	st1, err := m.Apply(req1)
	if err != nil || !st1.Running || st1.ReceiptID == "" || st1.PriorReceipt {
		closeM1()
		t.Fatalf("initial apply failed: %+v %v", st1, err)
	}
	if !meter.hasPortRule(port1) {
		closeM1()
		t.Fatal("port1 metering rule missing after initial apply")
	}
	if _, _, metered := dialAndTransferLoopback(t, port1, meter, 2048); !metered {
		closeM1()
		t.Fatal("port1 traffic was not metered")
	}

	// 1. While receipt 1 is unconfirmed, adding port2 must NOT open port2 and must keep port1 running.
	req2 := makeReq(cfg2, "scope-2", ports2)
	for retry := 0; retry < 2; retry++ {
		stPrior, err := m.Apply(req2)
		if err != nil {
			closeM1()
			t.Fatalf("apply with unconfirmed prior receipt (try %d): %v", retry, err)
		}
		if !stPrior.PriorReceipt || stPrior.ReceiptID != st1.ReceiptID || stPrior.ConfigHash != req1.Hash || !stPrior.Running || stPrior.Pid != st1.Pid {
			closeM1()
			t.Fatalf("unexpected prior state (try %d): %+v (want receipt=%q hash=%q pid=%d)", retry, stPrior, st1.ReceiptID, req1.Hash, st1.Pid)
		}
		assertLoopbackPortRefused(t, port2)
		if meter.hasPortRule(port2) {
			closeM1()
			t.Fatal("port2 metering rule should not exist before prior receipt ack")
		}
		if status := m.Status(""); !status.NftSyncPending || status.NftAvailable {
			closeM1()
			t.Fatalf("status must stay pending while prior receipt unconfirmed: %+v", status)
		}
	}
	// Existing forward port1 keeps serving uninterrupted.
	if _, _, metered := dialAndTransferLoopback(t, port1, meter, 1024); !metered {
		closeM1()
		t.Fatal("existing port1 traffic was not metered")
	}

	// 2. Agent restart recovery: withheld config was never persisted, so port2 remains closed after Restore().
	closeM1()
	m, closeM2 := startManager()
	defer closeM2()
	m.Restore()
	assertLoopbackPortRefused(t, port2)
	if _, _, metered := dialAndTransferLoopback(t, port1, meter, 1024); !metered {
		t.Fatal("restored port1 did not serve or meter")
	}
	if status := m.Status(""); !status.NftSyncPending || status.NftAvailable {
		t.Fatalf("restored status must remain pending until prior receipt acked: %+v", status)
	}

	// 3. Failure path: meter verification error while prior receipt is unresolved must block opening port2.
	meter.mu.Lock()
	meter.listTableErr = errors.New("simulated marker read error")
	meter.mu.Unlock()
	if stFail, err := m.Apply(req2); err == nil || !stFail.NftSyncPending {
		t.Fatalf("expected error on meter verification failure: st=%+v err=%v", stFail, err)
	}
	assertLoopbackPortRefused(t, port2)
	meter.mu.Lock()
	meter.listTableErr = nil
	meter.mu.Unlock()

	// 4. Deliver and confirm prior receipt, then retry Apply: metering rule installs before port2 opens.
	stDeliver, err := m.Apply(req2)
	if err != nil || !stDeliver.PriorReceipt || stDeliver.ReceiptID != st1.ReceiptID {
		t.Fatalf("expected prior receipt redelivery: %+v %v", stDeliver, err)
	}
	if err := m.ConfirmReceipt(stDeliver.ReceiptID); err != nil {
		t.Fatalf("confirm prior receipt: %v", err)
	}
	assertLoopbackPortRefused(t, port2)

	stReady, err := m.Apply(req2)
	if err != nil || stReady.PriorReceipt || !stReady.Running || stReady.ConfigHash != req2.Hash || stReady.ReceiptID == "" {
		t.Fatalf("second apply after prior ack failed: %+v %v", stReady, err)
	}
	if !meter.hasPortRule(port2) {
		t.Fatal("port2 metering rule missing after second apply")
	}
	if len(stReady.NewCounters) != 2 || stReady.NewCounters[0].InboundID != 102 || stReady.NewCounters[0].Bytes != 0 || stReady.NewCounters[1].Bytes != 0 || stReady.NewCounters[0].Epoch == "" {
		t.Fatalf("missing zero baseline for port2: %+v", stReady.NewCounters)
	}
	// First-interval TCP traffic on port2 is now accepted and fully metered (8192 in, 4096 out = 12288).
	if _, _, metered := dialAndTransferLoopback(t, port2, meter, 8192); !metered {
		t.Fatal("first-interval traffic on port2 was not metered")
	}
	if err := m.ConfirmReceipt(stReady.ReceiptID); err != nil {
		t.Fatalf("confirm second receipt: %v", err)
	}
	status := m.Status("")
	if !status.NftAvailable || status.NftSyncPending || status.NftError != "" {
		t.Fatalf("unexpected status after confirming second receipt: %+v", status)
	}
	got := map[string]Counter{}
	for _, c := range status.Counters {
		got[fmt.Sprintf("%s_%d_%s", c.Dir, c.InboundID, c.Proto)] = c
	}
	if got["in_102_tcp"].Bytes != 8192 || got["out_102_tcp"].Bytes != 4096 || got["in_102_tcp"].Epoch != stReady.NewCounters[0].Epoch {
		t.Fatalf("port2 first-interval counters wrong: in=%+v out=%+v want (8192,4096) epoch=%q", got["in_102_tcp"], got["out_102_tcp"], stReady.NewCounters[0].Epoch)
	}
	if got["in_101_tcp"].Bytes != 4096 || got["out_101_tcp"].Bytes != 2048 {
		t.Fatalf("port1 preserved counters wrong: in=%+v out=%+v want (4096,2048)", got["in_101_tcp"], got["out_101_tcp"])
	}

	// 5. Failure path: startup failure on a subsequent new port rolls back and keeps port1/port2 serving.
	reqCrash := makeReq(cfgCrash, "scope-crash", ports3)
	if stCrash, err := m.Apply(reqCrash); err == nil || !stCrash.Running || stCrash.ConfigHash != req2.Hash || len(stCrash.NewCounters) != 0 {
		t.Fatalf("crashing apply must roll back without emitting new counters: %+v %v", stCrash, err)
	}
	assertLoopbackPortRefused(t, port3)
	if _, _, metered := dialAndTransferLoopback(t, port2, meter, 512); !metered {
		t.Fatal("port2 stopped working after rollback")
	}
}

func TestManagerWithholdsNewPortOnPreparedStateWriteFailure(t *testing.T) {
	oldAllow := allowUntrustedKernelForTest
	allowUntrustedKernelForTest = true
	t.Cleanup(func() { allowUntrustedKernelForTest = oldAllow })

	realmBin := buildLoopbackRealmBin(t)
	meter := stubControllableLoopbackNft(t)
	dir := t.TempDir()
	m := NewManager(dir)
	m.pinnedRealm = realmBin
	defer m.Shutdown()

	port1 := freeLoopbackPort(t)
	port2 := freeLoopbackPort(t)
	cfg1 := fmt.Sprintf("listen = \"127.0.0.1:%d\"\n", port1)
	cfg2 := fmt.Sprintf("listen = \"127.0.0.1:%d\"\nlisten = \"127.0.0.1:%d\"\n", port1, port2)
	makeReq := func(cfg, scope string, ports []Port) ApplyRequest {
		return ApplyRequest{
			Type:         "realm",
			Version:      "2.9.6",
			Download:     &Download{BinName: "realm", Archive: "zip"},
			Files:        []File{{Name: "config.toml", Content: cfg}},
			Args:         []string{"-c", "{RUN_DIR}/config.toml"},
			Hash:         hashString(cfg),
			Enabled:      true,
			Ports:        ports,
			CounterScope: scope,
		}
	}

	req1 := makeReq(cfg1, "scope-init", []Port{{InboundID: 101, Port: port1, Network: "tcp"}})
	origPath := m.nft.statePath
	failAfterReplace(t, m.nft)
	st1, err := m.Apply(req1)
	if err != nil || !st1.Running || !st1.NftSyncPending || st1.ReceiptID != "" {
		t.Fatalf("expected running port1 with pending state write failure: %+v %v", st1, err)
	}
	if !meter.hasPortRule(port1) {
		t.Fatal("port1 rule missing after kernel replace")
	}

	// While nft.json is still unwritable, adding port2 must fail without opening port2.
	req2 := makeReq(cfg2, "scope-add", []Port{{InboundID: 101, Port: port1, Network: "tcp"}, {InboundID: 102, Port: port2, Network: "tcp"}})
	if stFail, err := m.Apply(req2); err == nil || !stFail.NftSyncPending {
		t.Fatalf("expected error adding port2 while prepared state unwritable: %+v %v", stFail, err)
	}
	assertLoopbackPortRefused(t, port2)
	if _, _, metered := dialAndTransferLoopback(t, port1, meter, 1024); !metered {
		t.Fatal("existing port1 stopped serving")
	}

	// Once nft.json is writable again, Apply recovers Prepared -> Pending as PriorReceipt
	// and still withholds port2 until ConfirmReceipt completes.
	m.nft.statePath = origPath
	stPrior, err := m.Apply(req2)
	if err != nil || !stPrior.PriorReceipt || stPrior.ReceiptID == "" || stPrior.ConfigHash != req1.Hash {
		t.Fatalf("expected recovered prior receipt withholding port2: %+v %v", stPrior, err)
	}
	assertLoopbackPortRefused(t, port2)
	if err := m.ConfirmReceipt(stPrior.ReceiptID); err != nil {
		t.Fatalf("confirm recovered prior receipt: %v", err)
	}

	stReady, err := m.Apply(req2)
	if err != nil || stReady.PriorReceipt || !stReady.Running || stReady.ConfigHash != req2.Hash || len(stReady.NewCounters) != 2 {
		t.Fatalf("apply after confirming recovered prior receipt failed: %+v %v", stReady, err)
	}
	if _, _, metered := dialAndTransferLoopback(t, port2, meter, 8192); !metered {
		t.Fatal("first-interval traffic on port2 was not metered after recovery")
	}
}

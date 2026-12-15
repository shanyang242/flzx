package kernel

import (
	"strings"
	"testing"
)

func TestNftCountersPreserveSurvivingAndFlushRemovedOnPortChange(t *testing.T) {
	rec := stubNft(t)
	nft := newNftCounters(t.TempDir())

	// Initial sync creates two forward rules and establishes an epoch.
	flushed, epoch, err := nft.sync([]Port{
		{InboundID: 101, Port: 20001, Network: "tcp"},
		{InboundID: 102, Port: 20002, Network: "tcp"},
	})
	if err != nil {
		t.Fatalf("initial sync: %v", err)
	}
	if len(flushed) != 0 || epoch != "" {
		t.Fatalf("expected empty initial flush, got counters=%v epoch=%q", flushed, epoch)
	}
	initialEpoch := nft.state.Epoch
	if initialEpoch == "" {
		t.Fatal("expected initial epoch to be assigned")
	}

	// Simulate accumulated traffic before port 20002 is removed and port 20003 is added.
	rec.listOut = `table inet flzx_kernel {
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
	flushed, flushedEpoch, err := nft.sync([]Port{
		{InboundID: 101, Port: 20001, Network: "tcp"},
		{InboundID: 103, Port: 20003, Network: "tcp"},
	})
	if err != nil {
		t.Fatalf("second sync: %v", err)
	}
	if flushedEpoch != initialEpoch {
		t.Fatalf("flushedEpoch = %q, want %q", flushedEpoch, initialEpoch)
	}
	if nft.state.Epoch != initialEpoch {
		t.Fatalf("expected surviving epoch %q to be preserved, got %q", initialEpoch, nft.state.Epoch)
	}
	if len(flushed) != 4 {
		t.Fatalf("expected 4 flushed counter entries (including removed rule 102), got %+v", flushed)
	}
	lastScript := rec.scripts[len(rec.scripts)-1]
	if !strings.Contains(lastScript, "counter in_101_tcp { packets 12 bytes 4096 }") {
		t.Fatalf("surviving in_101_tcp counter not preserved in script:\n%s", lastScript)
	}
	if !strings.Contains(lastScript, "counter out_101_tcp { packets 8 bytes 2048 }") {
		t.Fatalf("surviving out_101_tcp counter not preserved in script:\n%s", lastScript)
	}
	if !strings.Contains(lastScript, "counter in_103_tcp {}") {
		t.Fatalf("new rule 103 should start at zero:\n%s", lastScript)
	}

	// Clearing all ports flushes final counters and clears epoch.
	flushed, flushedEpoch, err = nft.sync(nil)
	if err != nil {
		t.Fatalf("clear sync: %v", err)
	}
	if flushedEpoch != initialEpoch || len(flushed) == 0 {
		t.Fatalf("expected final flush before table deletion, got epoch=%q counters=%+v", flushedEpoch, flushed)
	}
	if nft.state.Epoch != "" {
		t.Fatalf("expected epoch cleared when table deleted, got %q", nft.state.Epoch)
	}
}

func TestNftCountersReaddedRuleGetsFreshRuleEpoch(t *testing.T) {
	rec := stubNft(t)
	nft := newNftCounters(t.TempDir())
	a := Port{InboundID: (1 << 40) + 31, Port: 30001, Network: "tcp,udp"}
	b := Port{InboundID: (1 << 40) + 32, Port: 30002, Network: "tcp,udp"}

	if _, _, err := nft.sync([]Port{a, b}); err != nil {
		t.Fatalf("initial sync: %v", err)
	}
	origTableEpoch := nft.state.Epoch
	origEpochA := nft.state.RuleEpochs[a.InboundID]
	origEpochB := nft.state.RuleEpochs[b.InboundID]
	if origEpochA == "" || origEpochB == "" {
		t.Fatalf("expected per-rule epochs assigned, got %+v", nft.state.RuleEpochs)
	}

	// Pause rule A while rule B stays active.
	rec.listOut = `table inet flzx_kernel {
	counter in_1099511627807_tcp {
		packets 10 bytes 1000
	}
	counter in_1099511627808_tcp {
		packets 1 bytes 100
	}
}
`
	flushed, flushedEpoch, err := nft.sync([]Port{b})
	if err != nil {
		t.Fatalf("pause sync: %v", err)
	}
	if flushedEpoch != origTableEpoch {
		t.Fatalf("flushedEpoch = %q, want %q", flushedEpoch, origTableEpoch)
	}
	var flushedA Counter
	for _, c := range flushed {
		if c.InboundID == a.InboundID {
			flushedA = c
		}
	}
	if flushedA.Bytes != 1000 || flushedA.Epoch != origEpochA {
		t.Fatalf("unexpected flushed counter for A: %+v (want bytes=1000 epoch=%q)", flushedA, origEpochA)
	}
	if nft.state.RuleEpochs[b.InboundID] != origEpochB {
		t.Fatalf("surviving rule B epoch changed: got %q want %q", nft.state.RuleEpochs[b.InboundID], origEpochB)
	}
	if _, exists := nft.state.RuleEpochs[a.InboundID]; exists {
		t.Fatalf("removed rule A should not remain in RuleEpochs: %+v", nft.state.RuleEpochs)
	}

	// Resume rule A: A starts at 0 with a brand-new per-rule epoch while B keeps its counter and epoch.
	rec.listOut = `table inet flzx_kernel {
	counter in_1099511627808_tcp {
		packets 2 bytes 200
	}
}
`
	if _, _, err := nft.sync([]Port{a, b}); err != nil {
		t.Fatalf("resume sync: %v", err)
	}
	newEpochA := nft.state.RuleEpochs[a.InboundID]
	if newEpochA == "" || newEpochA == origEpochA {
		t.Fatalf("expected re-added rule A to get a new epoch, orig=%q new=%q", origEpochA, newEpochA)
	}
	if nft.state.RuleEpochs[b.InboundID] != origEpochB {
		t.Fatalf("unaffected rule B epoch changed on A resume: got %q want %q", nft.state.RuleEpochs[b.InboundID], origEpochB)
	}
	script := rec.scripts[len(rec.scripts)-1]
	if !strings.Contains(script, "counter in_1099511627807_tcp {}") {
		t.Fatalf("expected re-added rule A counter to start at zero:\n%s", script)
	}
	if !strings.Contains(script, "counter in_1099511627808_tcp { packets 2 bytes 200 }") {
		t.Fatalf("expected unaffected rule B counter preserved:\n%s", script)
	}

	// Verify read() reports the new per-rule epoch for A and preserved epoch for B.
	rec.listOut = `table inet flzx_kernel {
	counter in_1099511627807_tcp {
		packets 2 bytes 200
	}
	counter in_1099511627808_tcp {
		packets 4 bytes 400
	}
}
`
	counters, tableEpoch, err := nft.read()
	if err != nil {
		t.Fatalf("read counters: %v", err)
	}
	if tableEpoch != origTableEpoch {
		t.Fatalf("tableEpoch = %q, want %q", tableEpoch, origTableEpoch)
	}
	gotEpochs := map[int64]string{}
	for _, c := range counters {
		gotEpochs[c.InboundID] = c.Epoch
	}
	if gotEpochs[a.InboundID] != newEpochA || gotEpochs[b.InboundID] != origEpochB {
		t.Fatalf("unexpected counter epochs from read(): %+v (want A=%q B=%q)", gotEpochs, newEpochA, origEpochB)
	}
}

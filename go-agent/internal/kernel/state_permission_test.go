package kernel

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMeterStateFailureCannotBecomeZeroOrSuccess(t *testing.T) {
	stubNft(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "nft.json")
	ports := []Port{{InboundID: 42, Port: 21212, Network: "tcp"}}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	bad := newNftCounters(dir)
	if bad.available() == nil {
		t.Fatal("corrupt state accepted")
	}
	if _, _, err := bad.sync(ports); err == nil {
		t.Fatal("overwrote unknown epoch")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	n := newNftCounters(dir)
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := n.sync(ports); err == nil {
		t.Fatal("ignored write failure")
	}
	if _, _, err := n.read(); err == nil {
		t.Fatal("read unpublished epoch")
	}
	if _, _, err := n.sync(ports); err == nil {
		t.Fatal("unchanged apply hid write failure")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := n.sync(ports); err != nil {
		t.Fatal(err)
	}
	if newNftCounters(dir).state.Epoch == "" {
		t.Fatal("epoch not recovered")
	}
}

package kernel

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net"
	"testing"
)

type stubMeter struct {
	calls int
	err   error
}

func (s *stubMeter) available() error         { return s.err }
func (s *stubMeter) verifyPorts([]Port) error { s.calls++; return s.err }
func (s *stubMeter) removeTables() error      { s.calls++; return s.err }
func (s *stubMeter) read() ([]Counter, string, error) {
	s.calls++
	return []Counter{{Bytes: 124, InboundID: 17}}, "before", s.err
}
func (s *stubMeter) confirmReceipt(string) error { s.calls++; return s.err }
func (s *stubMeter) pendingPrior([]Port, string) (nftSyncResult, bool, error) {
	s.calls++
	return nftSyncResult{}, false, s.err
}
func (s *stubMeter) syncForScope(p []Port, snapshot bool, scope string) (nftSyncResult, error) {
	s.calls++
	if snapshot && len(p) == 1 {
		return nftSyncResult{flushed: []Counter{{Bytes: 124}}, flushedEpoch: "before", newCounters: []Counter{{Epoch: "after"}}}, s.err
	}
	return nftSyncResult{}, s.err
}

func TestMeterBoundary(t *testing.T) {
	n := &stubMeter{}
	for _, r := range []meterRequest{
		{Op: "exec"}, {Op: "clear", Snapshot: true}, {Op: "read", Ports: []Port{}},
		{Op: "confirm"}, {Op: "confirm", ReceiptID: "bad"}, {Op: "read", Scope: "other"},
		{Op: "prior", Snapshot: true}, {Op: "prior", ReceiptID: "11111111111111111111111111111111"},
		{Op: "verify", Scope: "other"}, {Op: "verify", Snapshot: true}, {Op: "verify", ReceiptID: "unexpected"},
		{Op: "verify", Ports: []Port{{1, 65536, "tcp"}}}, {Op: "verify", Ports: []Port{{1, 21961, "icmp"}}},
		{Op: "prior", Ports: []Port{{1, 65536, "tcp"}}}, {Op: "prior", Ports: []Port{{1, 21961, "icmp"}}},
		{Op: "sync", Ports: make([]Port, maxKernelPortsPerApply+1)},
		{Op: "sync", Ports: []Port{{1, 65536, "tcp"}}}, {Op: "sync", Ports: []Port{{0, 4, "tcp"}}},
		{Op: "sync", Ports: []Port{{1, 21961, "tcp\nother"}}},
	} {
		if _, err := meterCommand(n, r); err == nil {
			t.Fatal("invalid operation accepted")
		}
	}
	if n.calls != 0 {
		t.Fatal("invalid request reached meter")
	}
	for _, data := range []string{`{"Op":"sync","script":"other"}`, `{"Op":"clear"}{}`, `{"Op":"read","table":"other"}`} {
		var b bytes.Buffer
		_ = binary.Write(&b, binary.BigEndian, uint32(len(data)))
		b.WriteString(data)
		if readFrame(&b, 1024, &meterRequest{}) == nil {
			t.Fatal("unexpected fields accepted")
		}
	}
	if readFrame(bytes.NewReader([]byte{0xff, 0xff, 0xff, 0xff}), 1024, &meterRequest{}) == nil {
		t.Fatal("unchecked length")
	}
}
func TestMeterLinkPreservesEpochAndErrors(t *testing.T) {
	parent, child := net.Pipe()
	defer parent.Close()
	done := make(chan error, 1)
	go func() {
		n := &stubMeter{}
		done <- serve(child, 1<<20, func(r meterRequest) (reply, error) {
			if r.Op == "clear" {
				n.err = errors.New("denied")
			}
			return meterCommand(n, r)
		})
	}()
	c := &meterClient{link{conn: parent}}
	if err := c.available(); err != nil {
		t.Fatal(err)
	}
	rows, ep, err := c.read()
	if err != nil || ep != "before" || len(rows) != 1 || rows[0].Bytes != 124 {
		t.Fatalf("missing read %v", err)
	}
	out, err := c.syncForScope([]Port{{17, 21961, "tcp,udp"}}, true, "")
	if err != nil || out.flushedEpoch != ep || out.flushed[0].Bytes != 124 || out.newCounters[0].Epoch != "after" {
		t.Fatal("snapshot changed")
	}
	if c.removeTables() == nil {
		t.Fatal("clear silently succeeded")
	}
	if _, _, err := c.read(); err == nil {
		t.Fatal("denied turned into a zero counter")
	}
	parent.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if c.available() == nil {
		t.Fatal("disconnected meter still available")
	}
}

package agent

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"flzx-agent/internal/kernel"
)

func TestOversizeReceiptPreservesRequestID(t *testing.T) {
	w := NewWebSocketReporter("example.com:443", "local-fixture")
	defer w.cancel()
	// Base64 and the authenticated envelope put this over the wire limit.
	request := CommandResponse{
		Type: "KernelApplyResponse", Success: true, RequestId: "apply-42",
		Data: strings.Repeat("a", wsMaxReadBytes*3/4),
	}
	msg, err := w.encodeResponse(request)
	if err != nil {
		t.Fatal(err)
	}
	if len(msg) > 1024 {
		t.Fatalf("wanted a small failure receipt, got %d bytes", len(msg))
	}
	var envelope struct {
		Encrypted bool
		Data      string
	}
	if err := json.Unmarshal(msg, &envelope); err != nil || !envelope.Encrypted {
		t.Fatalf("expected encrypted failure: %v", err)
	}
	raw, err := w.aesCrypto.Decrypt(envelope.Data)
	if err != nil {
		t.Fatal(err)
	}
	var reply CommandResponse
	if err := json.Unmarshal(raw, &reply); err != nil {
		t.Fatal(err)
	}
	if reply.RequestId != request.RequestId || reply.Type != request.Type || reply.Success || reply.Data != nil || !strings.Contains(reply.Message, "16 MiB") {
		t.Fatalf("invalid failure receipt: %+v", reply)
	}
}

func TestEncryptedFullNodeSnapshotsFitPanel(t *testing.T) {
	w := NewWebSocketReporter("example.com:443", "local-fixture")
	defer w.cancel()
	var counters []kernel.Counter
	for i := 1; i <= 10000; i++ {
		for _, proto := range []string{"tcp", "udp"} {
			for _, dir := range []string{"in", "out"} {
				counters = append(counters, kernel.Counter{InboundID: (1 << 40) + int64(i), Proto: proto, Dir: dir, Bytes: math.MaxInt64, Epoch: "0123456789abcdef"})
			}
		}
	}
	for typ, data := range map[string]any{
		"KernelStatusResponse": kernel.Status{Counters: counters, NftAvailable: true},
		"KernelApplyResponse":  kernel.State{FlushedCounters: counters, NewCounters: counters},
	} {
		msg, err := w.encodeResponse(CommandResponse{Type: typ, Success: true, RequestId: "id", Data: data})
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s: %d encrypted bytes", typ, len(msg))
		if len(msg) <= 4<<20 || len(msg) > wsMaxReadBytes {
			t.Fatalf("unexpected snapshot size: %d", len(msg))
		}
		var wrapper struct{ Data string }
		if err := json.Unmarshal(msg, &wrapper); err != nil {
			t.Fatal(err)
		}
		raw, err := w.aesCrypto.Decrypt(wrapper.Data)
		if err != nil {
			t.Fatal(err)
		}
		var response struct{ Success bool }
		if err := json.Unmarshal(raw, &response); err != nil || !response.Success {
			t.Fatalf("lost snapshot: %v", err)
		}
	}
}

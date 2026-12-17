package ws

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"go-backend/internal/security"
)

func TestKernelReplyPreservesIntegers(t *testing.T) {
	for _, typ := range []string{"KernelStatusResponse", "KernelApplyResponse"} {
		s := NewServer(nil, "unit")
		ch := make(chan CommandResult, 1)
		s.pending["local"] = pendingRequest{nodeID: 1, ch: ch}
		values := []int64{1<<53 + 1, 1<<63 - 1}
		raw, _ := json.Marshal(values)
		msg, _ := json.Marshal(commandResponse{Type: typ, RequestID: "local", Success: true, Data: raw})
		if !s.tryResolvePending(1, string(msg)) {
			t.Fatal("unmatched reply")
		}
		var got []int64
		if err := json.Unmarshal((<-ch).KernelData, &got); err != nil || len(got) != 2 || got[0] != values[0] || got[1] != values[1] {
			t.Fatal(got, err)
		}
	}
}

func TestOversizeCommandAndFailureReceipt(t *testing.T) {
	panel, node := websocketTestPipe(t)
	defer panel.Close()
	defer node.Close()
	crypt, err := security.NewAESCrypto("local-fixture")
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer(nil, "local-fixture")
	s.nodes[7] = &nodeSession{nodeID: 7, conn: &connWrap{conn: panel}, crypto: crypt}
	_, err = s.SendCommand(7, "KernelApply", strings.Repeat("a", wsNodeReadLimit*3/4), time.Second)
	if err == nil || !strings.Contains(err.Error(), "16 MiB") || len(s.pending) != 0 {
		t.Fatalf("oversize command not rejected cleanly: %v, pending=%d", err, len(s.pending))
	}

	ch := make(chan CommandResult, 1)
	s.pending["apply-42"] = pendingRequest{nodeID: 7, ch: ch}
	const receipt = `{"type":"KernelApplyResponse","success":false,"message":"节点响应加密后超过 16 MiB","requestId":"apply-42"}`
	if !s.tryResolvePending(7, receipt) || len(s.pending) != 0 {
		t.Fatal("failure receipt did not complete the matching request")
	}
	select {
	case result, ok := <-ch:
		if !ok || result.Success || !strings.Contains(result.Message, "16 MiB") || result.Data != nil {
			t.Fatalf("unexpected result: %+v", result)
		}
	default:
		t.Fatal("no failure delivered to waiting command")
	}
	if !s.tryResolvePending(7, receipt) {
		t.Fatal("late receipt must not be broadcast to dashboards")
	}
}

func TestLargeEncryptedCommandAndReceipt(t *testing.T) {
	panel, node := websocketTestPipe(t)
	defer panel.Close()
	defer node.Close()
	for _, conn := range []*websocket.Conn{panel, node} {
		conn.SetReadLimit(wsNodeReadLimit)
		_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	}
	crypt, err := security.NewAESCrypto("local-fixture")
	if err != nil {
		t.Fatal(err)
	}
	// A full config is already 4 MiB before JSON and the encrypted envelope.
	config := strings.Repeat("a", 4<<20)
	for _, pair := range [][2]*websocket.Conn{{panel, node}, {node, panel}} {
		message := config
		if pair[0] == node {
			raw, err := json.Marshal(commandResponse{Type: "KernelApplyResponse", RequestID: "large", Success: true, Data: json.RawMessage(`{"config":"` + config + `","flushedCounters":[{"bytes":9007199254740993},{"bytes":9223372036854775807}]}`)})
			if err != nil {
				t.Fatal(err)
			}
			message = string(raw)
		}
		encoded, err := crypt.Encrypt([]byte(message))
		if err != nil {
			t.Fatal(err)
		}
		payload, err := json.Marshal(encryptedMessage{Encrypted: true, Data: encoded})
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- writeWSMessage(&connWrap{conn: pair[0]}, websocket.TextMessage, payload) }()
		_, got, err := pair[1].ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, payload) {
			t.Fatal("partial WebSocket snapshot")
		}
		plain, ok := decryptNodePayload(got, crypt, "")
		if !ok || plain != message {
			t.Fatal("encrypted snapshot failed round trip")
		}
		if pair[0] == node {
			s := NewServer(nil, "local")
			ch := make(chan CommandResult, 1)
			s.pending["large"] = pendingRequest{nodeID: 1, ch: ch}
			if !s.tryResolvePending(1, plain) {
				t.Fatal("unmatched encrypted reply")
			}
			var state struct{ FlushedCounters []struct{ Bytes int64 } }
			if err := json.Unmarshal((<-ch).KernelData, &state); err != nil || len(state.FlushedCounters) != 2 || state.FlushedCounters[0].Bytes != 1<<53+1 || state.FlushedCounters[1].Bytes != 1<<63-1 {
				t.Fatalf("lost precision on encrypted reply: %+v %v", state, err)
			}
		}
	}
}

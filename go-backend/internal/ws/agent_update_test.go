package ws

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAgentStatusBoundToConnection(t *testing.T) {
	s := NewServer(nil, "")
	old := &nodeSession{nodeID: 1, version: "1.0.0 (alpine/amd64)"}
	s.nodes[1] = old
	metric := json.RawMessage(`{"agentUpdate":{"mode":"script","supported":true,"version":"1.0.0","phase":"downloading","jobId":"private-job"},"custom":123}`)
	s.handleNodeMetric(old, metric)
	if st, ok := s.AgentStatus(1); !ok || !st.Supported || st.JobID != "private-job" {
		t.Fatalf("invalid capability report: %+v", st)
	}
	if replay := s.lastMetric[1]; strings.Contains(replay, "agentUpdate") || strings.Contains(replay, "private-job") || !strings.Contains(replay, "custom") {
		t.Fatalf("dashboard replay: %s", replay)
	}
	next := &nodeSession{nodeID: 1, version: "1.0.1 (alpine/amd64)"}
	s.nodes[1] = next
	s.handleNodeMetric(old, metric)
	s.handleNodeMetric(next, metric)
	if st, ok := s.AgentStatus(1); !ok || st.Supported || st.JobID != "" || st.Version != "1.0.1" {
		t.Fatalf("inherited a stale capability: %+v", st)
	}
	next.version = "1.0.0 (docker/amd64)"
	s.handleNodeMetric(next, metric)
	if st, ok := s.AgentStatus(1); !ok || st.Supported || st.Mode != "docker" {
		t.Fatalf("container allowed online update: %+v", st)
	}
}

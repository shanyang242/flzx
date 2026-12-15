package handler

import (
	"testing"
	"time"
)

func TestStartNodeOnlineRedeploySkipsRecentReconnects(t *testing.T) {
	h := &Handler{
		nodeOnlineRedeployAt:     map[int64]time.Time{},
		nodeOnlineRedeployQueued: map[int64]struct{}{},
		nodeOnlineRedeploying:    map[int64]struct{}{},
	}
	now := time.Now()

	if !h.startNodeOnlineRedeploy(54, now) {
		t.Fatalf("expected first reconnect to redeploy")
	}
	h.finishNodeOnlineRedeploy(54)

	if h.startNodeOnlineRedeploy(54, now.Add(5*time.Second)) {
		t.Fatalf("expected recent reconnect to skip redeploy")
	}
}

func TestStartNodeOnlineRedeployAfterCooldown(t *testing.T) {
	h := &Handler{}
	now := time.Now()
	if !h.startNodeOnlineRedeploy(54, now) {
		t.Fatal("expected first reconnect to redeploy")
	}
	h.finishNodeOnlineRedeploy(54)
	if !h.startNodeOnlineRedeploy(54, now.Add(nodeOnlineRedeployCooldown)) {
		t.Fatal("expected reconnect at cooldown boundary to redeploy")
	}
	h.finishNodeOnlineRedeploy(54)
}

func TestStartNodeOnlineRedeployQueuesCooldownReconnect(t *testing.T) {
	h := &Handler{
		nodeOnlineRedeployAt:     map[int64]time.Time{},
		nodeOnlineRedeployQueued: map[int64]struct{}{},
		nodeOnlineRedeploying:    map[int64]struct{}{},
	}
	now := time.Now()

	if !h.startNodeOnlineRedeploy(54, now) {
		t.Fatalf("expected first reconnect to redeploy")
	}
	h.finishNodeOnlineRedeploy(54)

	if h.startNodeOnlineRedeploy(54, now.Add(5*time.Second)) {
		t.Fatalf("expected cooldown reconnect to skip immediate redeploy")
	}
	h.upgradeMu.Lock()
	_, queued := h.nodeOnlineRedeployQueued[54]
	h.upgradeMu.Unlock()
	if !queued {
		t.Fatalf("expected cooldown reconnect to queue a follow-up redeploy")
	}
}

func TestStartNodeOnlineRedeployQueuesOneRetryWhileInFlight(t *testing.T) {
	h := &Handler{}
	now := time.Now()
	if !h.startNodeOnlineRedeploy(54, now) {
		t.Fatal("expected first reconnect to redeploy")
	}
	defer h.finishNodeOnlineRedeploy(54)
	for i := 1; i <= 2; i++ {
		if h.startNodeOnlineRedeploy(54, now.Add(time.Duration(i)*time.Second)) {
			t.Fatal("concurrent reconnect started a parallel deployment")
		}
	}
	h.upgradeMu.Lock()
	defer h.upgradeMu.Unlock()
	if len(h.nodeOnlineRedeployQueued) != 1 {
		t.Fatalf("queued retries: %v", h.nodeOnlineRedeployQueued)
	}
}

func TestNextNodeOnlineRedeployFireAtDefersExpiredInFlightReconnect(t *testing.T) {
	now := time.Now()
	last := now.Add(-nodeOnlineRedeployCooldown - 5*time.Second)

	fireAt, start := nextNodeOnlineRedeployFireAt(last, now, true)
	if start {
		t.Fatalf("expected in-flight reconnect to queue instead of starting immediately")
	}

	want := now.Add(nodeOnlineRedeployCooldown)
	if !fireAt.Equal(want) {
		t.Fatalf("expected queued reconnect at %s, got %s", want, fireAt)
	}
}

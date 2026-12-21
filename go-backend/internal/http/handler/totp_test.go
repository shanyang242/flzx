package handler

import (
	"testing"
	"time"
)

func TestFactorChallengeBoundedLifetime(t *testing.T) {
	var tickets factorChallenges
	past := tickets.issue(factorChallenge{uid: 42, expires: time.Now().Add(-time.Second)})
	if _, ok := tickets.attempt(past, "", false); ok {
		t.Fatal("expired request accepted")
	}
	first := tickets.issue(factorChallenge{session: "mine", browser: true, expires: time.Now().Add(time.Minute)})
	second := tickets.issue(factorChallenge{session: "mine", browser: true, expires: time.Now().Add(time.Minute)})
	if _, ok := tickets.attempt(first, "mine", true); ok {
		t.Fatal("replaced setup accepted")
	}
	if tickets.consume(second, "other") {
		t.Fatal("cross-session cancel")
	}
	for i := 0; i < 6; i++ {
		if _, ok := tickets.attempt(second, "mine", true); ok != (i < 5) {
			t.Fatalf("attempt %d accepted=%t", i, ok)
		}
	}
	tickets.prune(time.Now().Add(time.Hour))
	if len(tickets.items) > 0 {
		t.Fatal("expired enrollment retained")
	}
}

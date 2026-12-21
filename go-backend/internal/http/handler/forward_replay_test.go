package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go-backend/internal/auth"
	"go-backend/internal/http/response"
	"go-backend/internal/ws"
)

const replayTestKey = "0123456789abcdef0123456789abcdef"

func sendForwardWrite(ctx context.Context, router http.Handler, token, action, key, body string) string {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/forward/"+action, strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("Authorization", token)
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec.Body.String()
}

func decodeForwardResult(t *testing.T, raw string) response.R {
	t.Helper()
	var result response.R
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		t.Fatalf("bad response %q: %v", raw, err)
	}
	return result
}

// Signal when the retry actually starts waiting rather than relying on sleeps.
type waitingContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (c *waitingContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

func TestForwardReplayDuringApply(t *testing.T) {
	for _, tc := range []struct {
		name, action, body string
		reject             bool
	}{
		{"fixed", "create", `{"name":"one","tunnelId":10,"inPort":30002,"remoteAddr":"192.0.2.9:80"}`, false},
		{"automatic", "create", `{"name":"auto","tunnelId":10,"inPort":0,"remoteAddr":"192.0.2.9:80"}`, false},
		{"rollback", "create", `{"name":"rollback","tunnelId":10,"inPort":30002,"remoteAddr":"192.0.2.9:80"}`, true},
		{"update", "update", `{"id":31,"inPort":30002}`, false},
		{"delete", "delete", `{"id":31}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			var first atomic.Bool
			a, router, tok := setupForwardReconciliation(t, func(cmd cleanupAgentCommand) ws.CommandResult {
				if cmd.Type == "KernelApply" && first.CompareAndSwap(false, true) {
					close(entered)
					select {
					case <-release:
					case <-time.After(6 * time.Second):
					}
					if tc.reject {
						return ws.CommandResult{Message: "simulated rejection"}
					}
				}
				return ws.CommandResult{Success: true}
			})
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			defer unblock()
			do := func(ctx context.Context) string {
				return sendForwardWrite(ctx, router, tok, tc.action, replayTestKey, tc.body)
			}
			ctx, drop := context.WithCancel(context.Background())
			defer drop()
			original, retry := make(chan string, 1), make(chan string, 1)
			go func() { original <- do(ctx) }()
			select {
			case <-entered:
			case raw := <-original:
				t.Fatalf("no apply: %s", raw)
			case <-time.After(5 * time.Second):
				t.Fatal("no apply")
			}
			drop()
			dup := &waitingContext{Context: context.Background(), waiting: make(chan struct{})}
			go func() { retry <- do(dup) }()
			select {
			case <-dup.waiting:
			case raw := <-retry:
				t.Fatalf("premature answer %s", raw)
			case <-time.After(3 * time.Second):
				t.Fatal("retry did not wait")
			}
			if tc.name == "fixed" {
				conflict := sendForwardWrite(context.Background(), router, tok, tc.action, "another-action-0001", tc.body)
				if !strings.Contains(conflict, "已被其他转发占用") {
					t.Fatalf("independent request did not conflict: %s", conflict)
				}
			}
			unblock()
			want := <-original
			if got := <-retry; got != want {
				t.Fatalf("retry %q, original %q", got, want)
			}
			if got := do(context.Background()); got != want {
				t.Fatalf("late retry %q, original %q", got, want)
			}
			result := decodeForwardResult(t, want)
			if (result.Code == 0) == tc.reject {
				t.Fatalf("original: %s", want)
			}
			rows, err := a.h.repo.ListForwards(0)
			mustWriteFixture(t, err)
			count := 1
			if tc.action == "create" && !tc.reject {
				count++
			}
			if tc.action == "delete" {
				count--
			}
			if len(rows) != count {
				t.Fatalf("got %d rules, want %d", len(rows), count)
			}
			if !tc.reject && len(a.commandsOfType("KernelApply")) != 1 {
				t.Error("duplicate apply")
			}
		})
	}
}

func TestForwardReplayScopesAndValidation(t *testing.T) {
	a, router, tok := setupForwardReconciliation(t, nil)
	ordinary, err := auth.GenerateToken(2, "review", 1, "local-review-key")
	mustWriteFixture(t, err)
	call := func(token, key, body string) response.R {
		return decodeForwardResult(t, sendForwardWrite(context.Background(), router, token, "create", key, body))
	}
	const body = `{"name":"rule","tunnelId":10,"inPort":30002,"remoteAddr":"192.0.2.9:80"}`
	if call(tok, "bad", body).Code == 0 || call(tok, replayTestKey, strings.Repeat(" ", defaultMaxJSONBodyBytes+1)).Code == 0 {
		t.Fatal("invalid key or body accepted")
	}
	if res := call(tok, replayTestKey, body); res.Code != 0 {
		t.Fatalf("first request: %+v", res)
	}
	if res := call(tok, replayTestKey, strings.Replace(body, "30002", "30003", 1)); res.Code == 0 || !strings.Contains(res.Msg, "请求标识") {
		t.Fatalf("key reused with another payload: %+v", res)
	}
	if res := call("", replayTestKey, body); res.Code != 401 {
		t.Fatalf("missing credentials: %+v", res)
	}
	if res := call(ordinary, replayTestKey, body); res.Code == 0 || res.Code == 401 {
		t.Fatalf("wrong account: %+v", res)
	}
	if res := call(tok, "", body); res.Code == 0 || !strings.Contains(res.Msg, "已被其他转发占用") {
		t.Fatalf("legacy conflict: %+v", res)
	}
	if len(a.commandsOfType("KernelApply")) != 1 {
		t.Fatal("validation triggered an apply")
	}
}

func TestForwardReplayExpiryAndCapacity(t *testing.T) {
	var c forwardReplayCache
	now := time.Now()
	hash := [32]byte{}
	key := forwardReplayKey{user: 1, id: replayTestKey}
	pending, _ := c.claim(key, hash, now)
	if item, created := c.claim(key, hash, now.Add(2*forwardReplayTTL)); item != pending || created {
		t.Fatal("pending entry expired")
	}
	pending.expires = now.Add(forwardReplayTTL)
	close(pending.done)
	if _, created := c.claim(key, hash, pending.expires); !created {
		t.Fatal("completed entry did not expire")
	}
	for i := 2; i <= forwardReplayLimit; i++ {
		c.claim(forwardReplayKey{user: int64(i)}, hash, now)
	}
	if item, ok := c.claim(forwardReplayKey{user: 99_999}, hash, now); ok || item != nil {
		t.Fatal("evicted a pending operation")
	}
}

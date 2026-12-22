package handler

import (
	"bytes"
	"crypto/sha256"
	"io"
	"net/http"
	"regexp"
	"sync"
	"time"

	"go-backend/internal/http/response"
)

// A connection through Realm may disappear after a mutation commits but
// before the node responds. A retransmission must observe that same result,
// including a failed apply and its rollback. Never deduplicate by port.
const (
	forwardReplayTTL     = 5 * time.Minute
	forwardReplayLimit   = 2048
	maxForwardReplyBytes = 16 << 10
)

var forwardRequestID = regexp.MustCompile(`^[a-zA-Z0-9_-]{16,128}$`)

type forwardReplayKey struct {
	user     int64
	role     int
	path, id string
}

type forwardReplay struct {
	bodyHash [32]byte
	done     chan struct{}
	expires  time.Time
	result   []byte
}

type forwardReplayCache struct {
	mu    sync.Mutex
	items map[forwardReplayKey]*forwardReplay
}

// Never evict a pending operation. A completed entry can be dropped early
// under pressure, but the number of retained replies is always bounded.
func (c *forwardReplayCache) claim(key forwardReplayKey, hash [32]byte, now time.Time) (*forwardReplay, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		c.items = make(map[forwardReplayKey]*forwardReplay)
	}
	if prev := c.items[key]; prev != nil {
		if prev.expires.IsZero() || now.Before(prev.expires) {
			return prev, false
		}
		delete(c.items, key)
	}
	if len(c.items) >= forwardReplayLimit {
		var oldest forwardReplayKey
		var expiry time.Time
		for k, v := range c.items {
			if !v.expires.IsZero() && (expiry.IsZero() || v.expires.Before(expiry)) {
				oldest, expiry = k, v.expires
			}
		}
		if expiry.IsZero() {
			return nil, false
		}
		delete(c.items, oldest)
	}
	item := &forwardReplay{bodyHash: hash, done: make(chan struct{})}
	c.items[key] = item
	return item, true
}

// These mutation handlers only return a JSON envelope with HTTP 200.
// Buffer it before writing to the client, whose connection may be gone.
type forwardReply struct {
	http.ResponseWriter
	buf bytes.Buffer
}

func (w *forwardReply) WriteHeader(int)             {}
func (w *forwardReply) Write(p []byte) (int, error) { return w.buf.Write(p) }

func (h *Handler) replayableForward(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		keys := r.Header.Values("Idempotency-Key")
		if len(keys) == 0 {
			next(w, r)
			return
		}
		if len(keys) != 1 || !forwardRequestID.MatchString(keys[0]) {
			response.WriteJSON(w, response.ErrDefault("无效的转发请求标识"))
			return
		}
		// The session middleware revalidates account status and role on every delivery.
		user, role, err := userRoleFromRequest(r)
		if err != nil {
			response.WriteJSON(w, response.Err(401, "无效的token或token已过期"))
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, defaultMaxJSONBodyBytes+1))
		_ = r.Body.Close()
		if err != nil || len(body) > defaultMaxJSONBodyBytes {
			response.WriteJSON(w, response.ErrDefault("请求参数错误"))
			return
		}
		hash := sha256.Sum256(body)
		key := forwardReplayKey{user: user, role: role, path: r.URL.Path, id: keys[0]}
		entry, owner := h.forwardReplays.claim(key, hash, time.Now())
		if entry == nil {
			response.WriteJSON(w, response.ErrDefault("转发操作繁忙，请稍后重试"))
			return
		}
		if !owner {
			if hash != entry.bodyHash {
				response.WriteJSON(w, response.ErrDefault("同一转发请求标识不能用于不同内容"))
				return
			}
			select {
			case <-r.Context().Done():
				return
			case <-entry.done:
				if entry.result == nil {
					response.WriteJSON(w, response.ErrDefault("操作结果未能确认，请刷新转发列表"))
					return
				}
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				_, _ = w.Write(entry.result)
				return
			}
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		reply := &forwardReply{ResponseWriter: w}
		func() {
			// Even a panic must unblock waiters without repeating the mutation.
			defer func() {
				h.forwardReplays.mu.Lock()
				entry.expires = time.Now().Add(forwardReplayTTL)
				close(entry.done)
				h.forwardReplays.mu.Unlock()
			}()
			next(reply, r)
			if reply.buf.Len() > 0 && reply.buf.Len() <= maxForwardReplyBytes {
				entry.result = reply.buf.Bytes()
			}
		}()
		_, _ = w.Write(reply.buf.Bytes())
	}
}

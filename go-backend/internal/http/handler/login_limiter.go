package handler

import (
	"crypto/sha256"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

const (
	loginRateWindow       = 5 * time.Minute
	loginMaxFailPerIP     = 15
	loginMaxFailPerIPUser = 8
	loginMaxFailPerUser   = 30
	loginMaxTrackedKeys   = 4096
	loginConcurrentTotal  = 16
	loginConcurrentIP     = 4
	loginConcurrentUser   = 3
	// Existing long names may sign in only to complete a required rename.
	maxLoginNameBytes = 4096
)

type loginRateLimiter struct {
	mu                     sync.Mutex
	total                  int
	byIP, byIPUser, byUser loginBudget
	nowFunc                func() time.Time
}

type loginBudget struct {
	failures               map[string][]time.Time
	active                 map[string]int
	maxFailures, maxActive int
}

func newLoginBudget(failures, active int) loginBudget {
	return loginBudget{make(map[string][]time.Time), make(map[string]int), failures, active}
}

func newLoginRateLimiter() *loginRateLimiter {
	return &loginRateLimiter{
		byIP:     newLoginBudget(loginMaxFailPerIP, loginConcurrentIP),
		byIPUser: newLoginBudget(loginMaxFailPerIPUser, loginConcurrentUser),
		byUser:   newLoginBudget(loginMaxFailPerUser, loginConcurrentUser),
		nowFunc:  time.Now,
	}
}

func pruneTimestamps(ts []time.Time, cutoff time.Time) []time.Time {
	idx := 0
	for idx < len(ts) && !ts[idx].After(cutoff) {
		idx++
	}
	if idx == 0 {
		return ts
	}
	if idx >= len(ts) {
		return nil
	}
	remaining := make([]time.Time, len(ts)-idx)
	copy(remaining, ts[idx:])
	return remaining
}

func pruneLimiterMap(m map[string][]time.Time, cutoff time.Time, maxKeys int) {
	for k, ts := range m {
		kept := pruneTimestamps(ts, cutoff)
		if len(kept) == 0 {
			delete(m, k)
		} else {
			m[k] = kept
		}
	}
	for len(m) >= maxKeys {
		var oldestKey string
		var oldestTime time.Time
		first := true
		for k, ts := range m {
			last := ts[len(ts)-1]
			if first || last.Before(oldestTime) {
				oldestKey = k
				oldestTime = last
				first = false
			}
		}
		if first {
			break
		}
		delete(m, oldestKey)
	}
}

type loginOutcome int

const (
	loginAborted loginOutcome = iota
	loginFailed
	loginSucceeded
)

// Reserve the expensive verification work and the remaining failure budget
// together. The caller releases the slots even on cancellation or DB errors.
func (l *loginRateLimiter) reserve(ip, username string) (func(loginOutcome), bool) {
	if len(username) > maxLoginNameBytes {
		return nil, false
	}
	digest := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(username))))
	userKey := string(digest[:])
	scopes := []struct {
		b   *loginBudget
		key string
	}{
		{&l.byUser, userKey}, {&l.byIP, ip}, {&l.byIPUser, ip + "\x00" + userKey},
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.total >= loginConcurrentTotal {
		return nil, false
	}
	cutoff := l.nowFunc().Add(-loginRateWindow)
	for _, s := range scopes {
		b, key := s.b, s.key
		ts := pruneTimestamps(b.failures[key], cutoff)
		if len(ts) == 0 {
			delete(b.failures, key)
		} else {
			b.failures[key] = ts
		}
		if b.active[key] >= b.maxActive || len(ts)+b.active[key] >= b.maxFailures {
			return nil, false
		}
	}
	for _, s := range scopes {
		s.b.active[s.key]++
	}
	l.total++
	return func(outcome loginOutcome) {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.total--
		now := l.nowFunc()
		cutoff := now.Add(-loginRateWindow)
		for _, s := range scopes {
			b, key := s.b, s.key
			b.active[key]--
			if b.active[key] == 0 {
				delete(b.active, key)
			}
			if outcome == loginSucceeded && b == &l.byIPUser {
				delete(b.failures, key)
			}
			if outcome != loginFailed {
				continue
			}
			if _, exists := b.failures[key]; !exists && len(b.failures) >= loginMaxTrackedKeys {
				pruneLimiterMap(b.failures, cutoff, loginMaxTrackedKeys)
			}
			b.failures[key] = append(pruneTimestamps(b.failures[key], cutoff), now)
		}
	}, true
}

func clientIPFromRequest(r *http.Request, trusted ...netip.Prefix) string {
	remote := strings.TrimSpace(r.RemoteAddr)
	if host, _, err := net.SplitHostPort(remote); err == nil {
		remote = host
	}
	peer, err := netip.ParseAddr(strings.Trim(remote, "[]"))
	if err != nil {
		return ""
	}
	peer = peer.Unmap()
	isTrusted := func(ip netip.Addr) bool {
		for _, p := range trusted {
			if p.Contains(ip) {
				return true
			}
		}
		return false
	}
	if !isTrusted(peer) {
		return peer.String()
	}
	headers := r.Header.Values("X-Forwarded-For")
	if len(headers) == 0 {
		headers = r.Header.Values("X-Real-IP")
	}
	current := peer
	for i := len(headers) - 1; i >= 0; i-- {
		hops := strings.Split(headers[i], ",")
		for j := len(hops) - 1; j >= 0; j-- {
			if !isTrusted(current) {
				return current.String()
			}
			ip, err := netip.ParseAddr(strings.Trim(strings.TrimSpace(hops[j]), "[]"))
			if err != nil || ip.Zone() != "" {
				return current.String()
			}
			current = ip.Unmap()
		}
	}
	return current.String()
}

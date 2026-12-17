package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"go-backend/internal/auth"
	"go-backend/internal/security"
	"go-backend/internal/store/repo"
)

func TestLoginBudgetConcurrentReservations(t *testing.T) {
	for _, tc := range []struct {
		name     string
		limit    int
		ip, user bool
	}{
		{"account", loginConcurrentUser, false, true},
		{"source", loginConcurrentIP, true, false},
		{"global", loginConcurrentTotal, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			limiter := newLoginRateLimiter()
			// Hold all admitted requests at a barrier until every caller has
			// attempted to reserve. No password hashing or HTTP traffic is needed.
			ready := make(chan func(loginOutcome), loginConcurrentTotal*2)
			for i := range cap(ready) {
				go func() {
					ip, user := fmt.Sprint(i), fmt.Sprint(i)
					if tc.ip {
						ip = "same"
					}
					if tc.user {
						user = "same"
					}
					done, _ := limiter.reserve(ip, user)
					ready <- done
				}()
			}
			var held []func(loginOutcome)
			for range cap(ready) {
				if done := <-ready; done != nil {
					held = append(held, done)
				}
			}
			if len(held) != tc.limit {
				t.Fatalf("admitted %d, want %d", len(held), tc.limit)
			}
			for _, done := range held {
				done(loginAborted)
			}
			if limiter.total != 0 || len(limiter.byUser.active)+len(limiter.byIP.active)+len(limiter.byIPUser.active) != 0 {
				t.Fatal("leaked login reservations")
			}
		})
	}
}

func TestLoginBudgetWindowAndCancellation(t *testing.T) {
	h := New(nil, "fixture")
	l := h.loginLimiter
	now := time.Now()
	l.nowFunc = func() time.Time { return now }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/", strings.NewReader(`{"username":"test","password":"local"}`))
	h.login(httptest.NewRecorder(), req)
	if l.total != 0 || len(l.byUser.failures) != 0 {
		t.Fatal("cancelled request retained budget")
	}
	if _, ok := l.reserve("test", strings.Repeat("x", maxLoginNameBytes+1)); ok {
		t.Fatal("accepted oversized name")
	}
	for range loginMaxFailPerIPUser - 1 {
		done, ok := l.reserve("ip", "user")
		if !ok {
			t.Fatal("blocked before budget full")
		}
		done(loginFailed)
	}
	last, ok := l.reserve("ip", "user")
	if !ok {
		t.Fatal("last slot not available")
	}
	if _, ok := l.reserve("ip", "USER"); ok {
		t.Fatal("double-booked final slot")
	}
	last(loginFailed)
	now = now.Add(loginRateWindow)
	done, ok := l.reserve("ip", "user")
	if !ok {
		t.Fatal("expired window still blocked")
	}
	done(loginSucceeded)
}

func TestLoginSourceTrustChain(t *testing.T) {
	proxy := netip.MustParsePrefix("172.28.0.3/32")
	outer := netip.MustParsePrefix("192.0.2.10/32")
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.RemoteAddr = "172.28.0.3:9000"
	r.Header.Add("X-Forwarded-For", "203.0.113.3")
	r.Header.Add("X-Forwarded-For", "10.0.0.7, 192.0.2.10")
	if got := clientIPFromRequest(r); got != "172.28.0.3" {
		t.Fatal(got)
	}
	if got := clientIPFromRequest(r, proxy); got != "192.0.2.10" {
		t.Fatal(got)
	}
	if got := clientIPFromRequest(r, proxy, outer); got != "10.0.0.7" {
		t.Fatal(got)
	}
	r.Header.Set("X-Forwarded-For", "203.0.113.3, invalid")
	if got := clientIPFromRequest(r, proxy); got != "172.28.0.3" {
		t.Fatal(got)
	}
}

func TestCredentialVersionAcrossLoginAndPasswordChanges(t *testing.T) {
	router, h, r, secret := setupUsersTestRouter(t)
	seedSecurityUser(t, r)
	const name = "review-user"
	oldHash, err := security.HashPassword("old-pass")
	if err != nil {
		t.Fatal(err)
	}
	nextHash, err := security.HashPassword("new-pass")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.UpdateUserNameAndPassword(2, name, oldHash, 100, 0); err != nil {
		t.Fatal(err)
	}
	changed := false
	interleaved := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		h.loginWithVerifier(w, req, func(hash, password string) bool {
			valid := security.VerifyPassword(hash, password)
			if !valid {
				t.Fatal("old credentials did not match fixture")
			}
			if err := r.UpdateUserNameAndPassword(2, name, nextHash, 100, 100); err != nil {
				t.Fatal(err)
			}
			changed = true
			return valid
		})
	})
	login := map[string]string{"username": name, "password": "old-pass"}
	if res := postJSON(t, interleaved, "", "/api/v1/user/login", login); res.Code == 0 || !changed {
		t.Fatal("login did not reject an interleaved password reset")
	}
	if err := r.UpdateUserNameAndPassword(2, name, oldHash, 101, 100); !errors.Is(err, repo.ErrCredentialsChanged) {
		t.Fatalf("lost update check: %v", err)
	}
	if err := r.RequirePasswordChangeAtVersion(2, 100); !errors.Is(err, repo.ErrCredentialsChanged) {
		t.Fatalf("stale flag update: %v", err)
	}
	stale, err := auth.GenerateSessionToken(2, name, 1, secret, 100)
	if err != nil {
		t.Fatal(err)
	}
	if res := postJSON(t, router, stale, "/api/v1/user/package", nil); res.Code != 401 {
		t.Fatalf("old version accepted with late iat, code %d", res.Code)
	}
	login["password"] = "new-pass"
	res := postJSON(t, router, "", "/api/v1/user/login", login)
	if res.Code != 0 {
		t.Fatalf("new login: %d", res.Code)
	}
	token := res.Data.(map[string]any)["token"].(string)
	claims, ok := auth.ValidateToken(token, secret)
	if !ok || claims.CredentialVersion == nil || *claims.CredentialVersion != 101 {
		t.Fatal("new session did not bind to next credential version")
	}
	if res := postJSON(t, router, token, "/api/v1/user/package", nil); res.Code != 0 {
		t.Fatalf("new session rejected: %d", res.Code)
	}
}

func TestProfileNameTokenRoundTripAndLegacyRecovery(t *testing.T) {
	router, _, r, secret := setupUsersTestRouter(t)
	seedSecurityUser(t, r)
	hash, err := security.HashPassword("fixture-old")
	if err != nil {
		t.Fatal(err)
	}
	legacy := strings.Repeat("名", 500)
	if err := r.UpdateUserNameAndPassword(2, legacy, hash, 1, 0); err != nil {
		t.Fatal(err)
	}
	login := func(name, password string, restricted bool) string {
		t.Helper()
		res := postJSON(t, router, "", "/api/v1/user/login", map[string]string{"username": name, "password": password})
		if res.Code != 0 {
			t.Fatalf("login failed: %d", res.Code)
		}
		data := res.Data.(map[string]any)
		token := data["token"].(string)
		if _, ok := auth.ValidateToken(token, secret); !ok || data["requirePasswordChange"] != restricted {
			t.Fatal("unusable session")
		}
		return token
	}
	token := login(legacy, "fixture-old", true)
	if got := postJSON(t, router, token, "/api/v1/user/package", nil); got.Code != 403 {
		t.Fatalf("expected limited session, got %d", got.Code)
	}
	rename := func(name string) int {
		return int(postJSON(t, router, token, "/api/v1/user/updatePassword", map[string]string{"newUsername": name, "currentPassword": "fixture-old", "newPassword": "fixture-new", "confirmPassword": "fixture-new"}).Code)
	}
	if rename(legacy) == 0 {
		t.Fatal("profile saved oversized username")
	}
	valid := strings.Repeat("名", security.MaxUsernameRunes)
	if code := rename(valid); code != 0 {
		t.Fatalf("rename failed: %d", code)
	}
	next := login(valid, "fixture-new", false)
	if got := postJSON(t, router, next, "/api/v1/user/package", nil); got.Code != 0 {
		t.Fatalf("relogin failed: %d", got.Code)
	}
}

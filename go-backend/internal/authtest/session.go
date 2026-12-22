package authtest

import (
	"net/http"
	"time"

	"go-backend/internal/auth"
	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
)

// Session creates a real SQLite session for an existing test user.
// Role and credential version come from the account, just as they do at login.
func Session(r *repo.Repository, uid int64, secret string) (string, error) {
	u, err := r.GetUserByID(uid)
	if err != nil {
		return "", err
	}
	if u == nil {
		return "", repo.ErrCredentialsChanged
	}
	value := auth.OpaqueID()
	now := time.Now()
	s := model.BrowserSession{
		Hash: auth.SessionDigest(value, secret), DeviceID: auth.OpaqueID(),
		UserID: u.ID, RoleID: u.RoleID, Version: u.PasswordChangedAt,
		CreatedAtMs: now.UnixMilli(), ActiveAtMs: now.UnixMilli(),
		ExpiresAtMs: now.Add(auth.BrowserLifetime).UnixMilli(),
	}
	return value, r.CreateBrowserSession(&s, "")
}

// Browser marks a same-origin request. Login has no cookie yet.
func Browser(req *http.Request, value string) {
	scheme := "http"
	if req.TLS != nil {
		scheme = "https"
	}
	req.Header.Set("Origin", scheme+"://"+req.Host)
	req.Header.Set(auth.BrowserHeader, "1")
	if value != "" {
		req.AddCookie(&http.Cookie{Name: auth.BrowserCookie, Value: value})
	}
}

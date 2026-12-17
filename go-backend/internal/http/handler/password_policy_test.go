package handler

import (
	"strings"
	"testing"
	"time"

	"go-backend/internal/auth"
	"go-backend/internal/security"
	"go-backend/internal/store/model"
)

func TestPasswordPolicyUnifiedAcrossUserEndpoints(t *testing.T) {
	router, _, r, secret := setupUsersTestRouter(t)
	adminToken, err := auth.GenerateToken(1, "admin_user", 0, secret)
	if err != nil {
		t.Fatalf("admin token: %v", err)
	}

	cases := []struct {
		name   string
		pwd    string
		wantOK bool
		noLeak string
	}{
		{"spaces_rejected", "      ", false, ""},
		{"unicode_spaces_rejected", "\t\u3000\u00a0\u0085\ufeff ", false, ""},
		{"surrounding_spaces_preserved", " pass ", true, ""},
		{"two_hanzi_6_bytes_rejected", "你好", false, ""},
		{"five_hanzi_rejected", "你好世界啊", false, ""},
		{"five_emoji_rejected", "😀😁😂🤣😃", false, ""},
		{"six_hanzi_18_bytes_accepted", "你好世界测试", true, ""},
		{"six_emoji_24_bytes_accepted", "😀😁😂🤣😃😄", true, ""},
		{"twenty_one_ascii_accepted", strings.Repeat("a", 21), true, ""},
		{"seventy_two_ascii_accepted", strings.Repeat("b", 72), true, ""},
		{"twenty_four_hanzi_72_bytes_accepted", strings.Repeat("中", 24), true, ""},
		{"seventy_three_ascii_rejected", strings.Repeat("c", 73), false, "bcrypt"},
		{"twenty_five_hanzi_75_bytes_rejected", strings.Repeat("中", 25), false, "bcrypt"},
	}

	// 1. /api/v1/user/create
	for i, tc := range cases {
		t.Run("create_"+tc.name, func(t *testing.T) {
			res := postJSON(t, router, adminToken, "/api/v1/user/create", map[string]any{
				"user":   "u_create_" + tc.name,
				"pwd":    tc.pwd,
				"status": 1,
			})
			if tc.wantOK && res.Code != 0 {
				t.Fatalf("case %d (%s): expected code=0, got code=%d msg=%q", i, tc.name, res.Code, res.Msg)
			}
			if !tc.wantOK {
				if res.Code == 0 {
					t.Fatalf("case %d (%s): expected rejection, got code=0", i, tc.name)
				}
				if tc.noLeak != "" && strings.Contains(strings.ToLower(res.Msg), tc.noLeak) {
					t.Fatalf("case %d (%s): leaked internal error in msg=%q", i, tc.name, res.Msg)
				}
			}
		})
	}

	// Seed a target normal user for /api/v1/user/update and /api/v1/user/updatePassword.
	seedPwd := "initialPass123"
	createRes := postJSON(t, router, adminToken, "/api/v1/user/create", map[string]any{
		"user":   "policy_target",
		"pwd":    seedPwd,
		"status": 1,
	})
	if createRes.Code != 0 {
		t.Fatalf("seed user failed: %+v", createRes)
	}
	targetUser, err := r.GetUserByUsername("policy_target")
	if err != nil || targetUser == nil {
		t.Fatalf("load target user: user=%+v err=%v", targetUser, err)
	}

	// 2. /api/v1/user/update
	for _, tc := range cases {
		t.Run("update_"+tc.name, func(t *testing.T) {
			res := postJSON(t, router, adminToken, "/api/v1/user/update", map[string]any{
				"id":     targetUser.ID,
				"user":   "policy_target",
				"pwd":    tc.pwd,
				"status": 1,
			})
			if tc.wantOK && res.Code != 0 {
				t.Fatalf("%s: expected code=0, got code=%d msg=%q", tc.name, res.Code, res.Msg)
			}
			if !tc.wantOK {
				if res.Code == 0 {
					t.Fatalf("%s: expected rejection, got code=0", tc.name)
				}
				if tc.noLeak != "" && strings.Contains(strings.ToLower(res.Msg), tc.noLeak) {
					t.Fatalf("%s: leaked internal error in msg=%q", tc.name, res.Msg)
				}
			}
		})
	}

	// Reset target user's password to seedPwd for self-service updatePassword tests.
	resetRes := postJSON(t, router, adminToken, "/api/v1/user/update", map[string]any{
		"id":     targetUser.ID,
		"user":   "policy_target",
		"pwd":    seedPwd,
		"status": 1,
	})
	if resetRes.Code != 0 {
		t.Fatalf("reset target password: %+v", resetRes)
	}

	// 3. /api/v1/user/updatePassword
	currentPwd := seedPwd
	for _, tc := range cases {
		t.Run("self_change_"+tc.name, func(t *testing.T) {
			u, err := r.GetUserByID(targetUser.ID)
			if err != nil || u == nil {
				t.Fatalf("reload target user: %v", err)
			}
			userTok, err := auth.GenerateSessionToken(u.ID, u.User, u.RoleID, secret, u.PasswordChangedAt)
			if err != nil {
				t.Fatalf("user token: %v", err)
			}
			res := postJSON(t, router, userTok, "/api/v1/user/updatePassword", map[string]any{
				"newUsername":     "policy_target",
				"currentPassword": currentPwd,
				"newPassword":     tc.pwd,
				"confirmPassword": tc.pwd,
			})
			if tc.wantOK {
				if res.Code != 0 {
					t.Fatalf("%s: expected code=0, got code=%d msg=%q", tc.name, res.Code, res.Msg)
				}
				currentPwd = tc.pwd
			} else {
				if res.Code == 0 {
					t.Fatalf("%s: expected rejection, got code=0", tc.name)
				}
				if res.Msg == "当前密码错误" {
					t.Fatalf("%s: failed on current password mismatch instead of new password policy", tc.name)
				}
				if tc.noLeak != "" && strings.Contains(strings.ToLower(res.Msg), tc.noLeak) {
					t.Fatalf("%s: leaked internal error in msg=%q", tc.name, res.Msg)
				}
			}
		})
	}

	// 4. Existing user with historical 2-hanzi password hash can still log in.
	legacyHash, err := security.HashPassword("你好")
	if err != nil {
		t.Fatalf("hash legacy password: %v", err)
	}
	now := time.Now().UnixMilli()
	if err := r.DB().Create(&model.User{
		User:        "legacy_hanzi_user",
		Pwd:         legacyHash,
		RoleID:      1,
		Status:      1,
		CreatedTime: now,
	}).Error; err != nil {
		t.Fatalf("insert legacy user: %v", err)
	}
	loginRes := postJSON(t, router, "", "/api/v1/user/login", map[string]any{
		"username": "legacy_hanzi_user",
		"password": "你好",
	})
	if loginRes.Code != 0 {
		t.Fatalf("expected legacy user login to succeed, got code=%d msg=%q", loginRes.Code, loginRes.Msg)
	}
}

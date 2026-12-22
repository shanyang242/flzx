package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go-backend/internal/store/model"
	"go-backend/internal/store/repo"
)

func TestLoginStatsCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.db")
	r, err := repo.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err = r.RecordLogin(model.LoginEvent{At: time.Now().UnixMilli(), IP: "2001:db8::7", Result: "success"}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err = loginStats(path, []string{"-since", "2h", "-ip", "2001:db8::7", "-result", "success"}, &out)
	if err != nil || !strings.Contains(out.String(), "2001:db8::7  成功 1  失败 0") {
		t.Fatal(out.String(), err)
	}
}

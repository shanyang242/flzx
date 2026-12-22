package repo

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"go-backend/internal/store/model"
)

func TestLoginStatsUpgradeReadOnlyAndRetention(t *testing.T) {
	path := filepath.Join(t.TempDir(), "login 1.db")
	if r, err := OpenLoginReader(path); err == nil {
		r.Close()
		t.Fatal("missing DB created")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("reader created a file")
	}
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = r.DB().Migrator().DropTable(&model.LoginEvent{}); err != nil {
		t.Fatal(err)
	}
	r.Close()
	r, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	now := time.Now()
	for i, result := range []string{"success", "failure", "captcha", "limited", "expired", "system"} {
		if err := r.RecordLogin(model.LoginEvent{At: now.UnixMilli() - int64(i), IP: "192.0.2.1", Result: result}); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.RecordLogin(model.LoginEvent{At: now.Add(-31 * 24 * time.Hour).UnixMilli(), IP: "192.0.2.2", Result: "failure"}); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenLoginReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if err = reader.RecordLogin(model.LoginEvent{}); err == nil {
		t.Fatal("read-only open accepted write")
	}
	report, err := reader.LoginStats(LoginQuery{IP: "::ffff:192.0.2.1"})
	if err != nil || len(report.Rows) != 1 || report.Rows[0] != (LoginStats{IP: "192.0.2.1", Success: 1, Failure: 1, Captcha: 1, Limited: 1, Expired: 1, System: 1, LastAt: now.UnixMilli()}) {
		t.Fatalf("%+v %v", report, err)
	}
	for _, q := range []LoginQuery{{Result: "bad"}, {IP: "bad"}, {Page: -1}, {From: 9, To: 2}, {From: 1, To: now.UnixMilli()}} {
		if _, err := r.LoginStats(q); !errors.Is(err, ErrLoginFilter) {
			t.Fatal("filter accepted")
		}
	}
	if err = r.PruneLoginEvents(now); err != nil {
		t.Fatal(err)
	}
	var n int64
	if err = r.DB().Model(&model.LoginEvent{}).Count(&n).Error; err != nil || n != 6 {
		t.Fatal("wrong retention", n, err)
	}
	var version model.SchemaVersion
	if err = r.DB().First(&version).Error; err != nil || version.Version != 12 {
		t.Fatal("1.0.2 schema changed")
	}
	// A read-only copy can have URI metacharacters in the file name.
	reader.Close()
	r.Close()
	if err := os.Rename(path, path+"#copy"); err != nil {
		t.Fatal(err)
	}
	copyDB, err := OpenLoginReader(path + "#copy")
	if err != nil {
		t.Fatal(err)
	}
	defer copyDB.Close()
	if report, err := copyDB.LoginStats(LoginQuery{}); err != nil || len(report.Rows) != 1 {
		t.Fatal("reader opened wrong DB", err)
	}
}

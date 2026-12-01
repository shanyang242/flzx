package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go-backend/internal/config"
)

func TestOpenRepositoryRejectsLegacyPostgresConfigWithoutCreatingSQLite(t *testing.T) {
	cases := []struct {
		name      string
		dbType    string
		dbURL     string
		wantError string
	}{
		{
			name:      "postgres DB_TYPE",
			dbType:    "postgres",
			wantError: "unsupported DB_TYPE",
		},
		{
			name:      "postgresql DB_TYPE with DATABASE_URL",
			dbType:    "postgresql",
			dbURL:     "postgresql://flux_panel:secret@postgres:5432/flux_panel?sslmode=disable",
			wantError: "unsupported DB_TYPE",
		},
		{
			name:      "default sqlite DB_TYPE with non-empty DATABASE_URL",
			dbType:    "sqlite",
			dbURL:     "postgresql://flux_panel:secret@postgres:5432/flux_panel?sslmode=disable",
			wantError: "DATABASE_URL is configured",
		},
		{
			name:      "empty DB_TYPE with non-empty DATABASE_URL",
			dbType:    "",
			dbURL:     "postgres://user:pass@db:5432/app",
			wantError: "DATABASE_URL is configured",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dbPath := filepath.Join(t.TempDir(), "should-not-exist.db")
			r, err := OpenRepository(config.Config{
				DBType:      tc.dbType,
				DBPath:      dbPath,
				DatabaseURL: tc.dbURL,
			})
			if r != nil {
				_ = r.Close()
			}
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			if !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("expected error containing %q, got %q", tc.wantError, err.Error())
			}
			if _, statErr := os.Stat(dbPath); !os.IsNotExist(statErr) {
				t.Fatalf("expected SQLite file %s not to be created on rejection (stat err: %v)", dbPath, statErr)
			}
		})
	}
}

func TestOpenRepositoryOpensSQLiteWhenNoPostgresConfigPresent(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "panel.db")
	r, err := OpenRepository(config.Config{
		DBType: "sqlite",
		DBPath: dbPath,
	})
	if err != nil {
		t.Fatalf("OpenRepository(sqlite) failed: %v", err)
	}
	t.Cleanup(func() { _ = r.Close() })

	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("expected SQLite file to be created: %v", err)
	}
}

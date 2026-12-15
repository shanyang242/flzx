package repo

import (
	"crypto/rand"
	"database/sql"
	"fmt"
	"log"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"

	gsqlite "github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"go-backend/internal/security"
	"go-backend/internal/store/model"
)

// ─── Type aliases for backward compatibility ─────────────────────────
// Handlers still reference repo.User, repo.Node, etc.

type User = model.User
type ViteConfig = model.ViteConfig
type UserTunnelDetail = model.UserTunnelDetail
type UserForwardDetail = model.UserForwardDetail
type StatisticsFlow = model.StatisticsFlow
type Node = model.Node

// ─── Repository ──────────────────────────────────────────────────────

type Repository struct {
	db                   *gorm.DB
	dbPath               string
	initialAdminUser     string
	initialAdminPassword string
	initialAdminCredPath string
	initialAdminSeeded   bool
}

// InitialAdminCredentials returns the initial admin username and password
// generated during this process's first-time database seed (in-memory only).
func (r *Repository) InitialAdminCredentials() (username, password string, seeded bool) {
	if r == nil || !r.initialAdminSeeded {
		return "", "", false
	}
	return r.initialAdminUser, r.initialAdminPassword, true
}

// InitialAdminCredentialsPath returns the path to the 0600 one-time credentials
// file created during first-time seed, if any.
func (r *Repository) InitialAdminCredentialsPath() string {
	if r == nil {
		return ""
	}
	return r.initialAdminCredPath
}

// ClearInitialAdminCredentialsFile removes the one-time initial credentials
// file and wipes the cached initial password from memory once changed.
func (r *Repository) ClearInitialAdminCredentialsFile() {
	if r == nil {
		return
	}
	r.initialAdminPassword = ""
	if r.initialAdminCredPath != "" {
		_ = os.Remove(r.initialAdminCredPath)
		r.initialAdminCredPath = ""
	} else if p := initialAdminCredentialsFilePath(r.dbPath); p != "" {
		_ = os.Remove(p)
	}
}

func initialAdminCredentialsFilePath(dbPath string) string {
	trimmed := strings.TrimSpace(dbPath)
	if trimmed == "" || trimmed == ":memory:" || strings.HasPrefix(trimmed, "file::memory:") {
		return ""
	}
	return filepath.Join(filepath.Dir(trimmed), "initial-admin-credentials.txt")
}

type FlowUploadCounterDelta struct {
	ForwardID    int64
	UserID       int64
	UserTunnelID int64
	InFlow       int64
	OutFlow      int64
}

func (r *Repository) DB() *gorm.DB {
	if r == nil {
		return nil
	}
	return r.db
}

// ─── Open / Close ────────────────────────────────────────────────────

func Open(path string) (*Repository, error) {
	if err := ensureParentDir(path); err != nil {
		return nil, err
	}

	dsn := "file:" + path +
		"?_pragma=busy_timeout(5000)" +
		"&_pragma=journal_mode(WAL)" +
		"&_pragma=synchronous(NORMAL)"

	db, err := gorm.Open(gsqlite.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return nil, err
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxOpenConns(1)

	if err := prepareSQLiteLegacyColumns(db); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("prepare sqlite legacy schema: %w", err)
	}
	if err := autoMigrateAll(db); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("auto migrate: %w", err)
	}

	repo := &Repository{db: db, dbPath: path}
	if err := repo.seedData(db); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("seed initial data: %w", err)
	}

	if err := migrateSchema(db); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}

	return repo, nil
}

func (r *Repository) Close() error {
	if r == nil || r.db == nil {
		return nil
	}
	sqlDB, err := r.db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}

func autoMigrateAll(db *gorm.DB) error {
	return autoMigrateModels(db)
}

func autoMigrateModels(db *gorm.DB) error {
	models := []interface{}{
		&model.User{},
		&model.Forward{},
		&model.ForwardPort{},
		&model.PendingForwardCleanup{},
		&model.Node{},
		&model.NodeUninstall{},
		&model.NftCounterState{},
		&model.StatisticsFlow{},
		&model.Tunnel{},
		&model.ChainTunnel{},
		&model.UserTunnel{},
		&model.ViteConfig{},
		&model.SchemaVersion{},
		&model.NodeKernel{},
		&model.CounterStream{},
		&model.CounterEpoch{},
	}

	m := db.Migrator()
	hasNode := m.HasTable(&model.Node{})
	hasTunnel := m.HasTable(&model.Tunnel{})
	hasForward := m.HasTable(&model.Forward{})

	for _, item := range models {
		if hasNode {
			if _, ok := item.(*model.Node); ok {
				continue
			}
		}
		if hasTunnel {
			if _, ok := item.(*model.Tunnel); ok {
				continue
			}
		}
		if hasForward {
			if _, ok := item.(*model.Forward); ok {
				continue
			}
		}
		if err := db.AutoMigrate(item); err != nil {
			return err
		}
	}

	return nil
}

const initialAdminPasswordAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"

func generateInitialAdminPassword(length int) (string, error) {
	if length <= 0 {
		length = 16
	}
	max := big.NewInt(int64(len(initialAdminPasswordAlphabet)))
	out := make([]byte, length)
	for i := range out {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		out[i] = initialAdminPasswordAlphabet[n.Int64()]
	}
	return string(out), nil
}

func (r *Repository) seedData(db *gorm.DB) error {
	var adminCount int64
	if err := db.Model(&model.User{}).Where("id = ?", 1).Count(&adminCount).Error; err != nil {
		return err
	}
	if adminCount == 0 {
		adminUsername := strings.TrimSpace(os.Getenv("FLZX_INIT_ADMIN_USER"))
		if adminUsername == "" {
			adminUsername = "admin_user"
		}
		presetPassword := strings.TrimSpace(os.Getenv("FLZX_INIT_ADMIN_PASSWORD"))
		rawPassword := presetPassword
		mustChange := 1
		if rawPassword != "" {
			if adminUsername != "admin_user" && rawPassword != "admin_user" && rawPassword != adminUsername && len(rawPassword) >= 8 {
				mustChange = 0
			}
		} else {
			generated, genErr := generateInitialAdminPassword(16)
			if genErr != nil {
				return fmt.Errorf("generate initial admin password: %w", genErr)
			}
			rawPassword = generated
		}

		adminPwd, err := security.HashPassword(rawPassword)
		if err != nil {
			return fmt.Errorf("hash initial admin password: %w", err)
		}
		adminUser := model.User{
			ID: 1, User: adminUsername, Pwd: adminPwd,
			RoleID: 0, ExpTime: 2727251700000, Flow: 99999, InFlow: 0, OutFlow: 0,
			FlowResetTime: 1, Num: 99999, CreatedTime: 1748914865000,
			UpdatedTime:        sql.NullInt64{Int64: 1754011744252, Valid: true},
			Status:             1,
			PasswordChangedAt:  1748914865000,
			MustChangePassword: mustChange,
		}
		var wroteCredPath string
		txErr := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Create(&adminUser).Error; err != nil {
				return err
			}
			if presetPassword == "" {
				if credPath := initialAdminCredentialsFilePath(r.dbPath); credPath != "" {
					content := fmt.Sprintf("username=%s\npassword=%s\n", adminUsername, rawPassword)
					if err := os.WriteFile(credPath, []byte(content), 0o600); err != nil {
						return fmt.Errorf("write initial admin credentials file %s: %w", credPath, err)
					}
					if err := os.Chmod(credPath, 0o600); err != nil {
						_ = os.Remove(credPath)
						return fmt.Errorf("chmod initial admin credentials file %s: %w", credPath, err)
					}
					wroteCredPath = credPath
				}
			}
			return nil
		})
		if txErr != nil {
			if wroteCredPath != "" {
				_ = os.Remove(wroteCredPath)
			}
			return txErr
		}
		r.initialAdminUser = adminUsername
		r.initialAdminPassword = rawPassword
		r.initialAdminSeeded = true
		if wroteCredPath != "" {
			r.initialAdminCredPath = wroteCredPath
			log.Printf("INITIAL ADMIN CREDENTIALS saved to %s (mode 0600); change username and password on first login", wroteCredPath)
		}
	}

	appNameConfig := model.ViteConfig{ID: 1, Name: "app_name", Value: "FLZX", Time: 1755147963000}
	if err := db.Where("id = ?", 1).FirstOrCreate(&appNameConfig).Error; err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	for name, value := range map[string]string{
		"hide_footer_brand": "false",
	} {
		cfg := model.ViteConfig{Name: name, Value: value, Time: now}
		if err := db.Where("name = ?", name).FirstOrCreate(&cfg).Error; err != nil {
			return err
		}
	}
	return nil
}

func nullableString(v sql.NullString) interface{} {
	if v.Valid {
		return v.String
	}
	return nil
}

func nullableInt64(v sql.NullInt64) interface{} {
	if v.Valid {
		return v.Int64
	}
	return nil
}

func unixMilliNow() int64 {
	return time.Now().UnixMilli()
}

func ensureParentDir(dbPath string) error {
	if dbPath == "" {
		return fmt.Errorf("empty db path")
	}
	dir := filepath.Dir(dbPath)
	if dir == "" || dir == "." {
		return nil
	}
	return osMkdirAll(dir)
}

var osMkdirAll = func(path string) error {
	return os.MkdirAll(path, 0o755)
}

// Suppress unused import warning for log
var _ = log.Printf

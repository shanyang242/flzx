package repo

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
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
	db     *gorm.DB
	dbPath string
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

	seedData(db)

	if err := migrateSchema(db); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}

	return &Repository{db: db, dbPath: path}, nil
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
		&model.SpeedLimit{},
		&model.StatisticsFlow{},
		&model.TrafficCursor{},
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

func seedData(db *gorm.DB) {
	var adminCount int64
	if err := db.Model(&model.User{}).Where("id = ?", 1).Count(&adminCount).Error; err == nil && adminCount == 0 {
		adminPwd, err := security.HashPassword("admin_user")
		if err != nil {
			log.Printf("seed admin password hash failed: %v", err)
		} else {
			adminUser := model.User{
				ID: 1, User: "admin_user", Pwd: adminPwd,
				RoleID: 0, ExpTime: 2727251700000, Flow: 99999, InFlow: 0, OutFlow: 0,
				FlowResetTime: 1, Num: 99999, CreatedTime: 1748914865000,
				UpdatedTime:       sql.NullInt64{Int64: 1754011744252, Valid: true},
				Status:            1,
				PasswordChangedAt: 1748914865000,
			}
			db.Create(&adminUser)
		}
	}

	appNameConfig := model.ViteConfig{ID: 1, Name: "app_name", Value: "FLZX", Time: 1755147963000}
	db.Where("id = ?", 1).FirstOrCreate(&appNameConfig)
	// Follow default brand renames while preserving any admin-customized site name.
	db.Model(&model.ViteConfig{}).Where("name = ? AND value IN ?", "app_name", []string{"flux", "FLVX", "FLYX"}).Update("value", "FLZX")
	now := time.Now().UnixMilli()
	for name, value := range map[string]string{
		"hide_footer_brand": "false",
	} {
		cfg := model.ViteConfig{Name: name, Value: value, Time: now}
		db.Where("name = ?", name).FirstOrCreate(&cfg)
	}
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

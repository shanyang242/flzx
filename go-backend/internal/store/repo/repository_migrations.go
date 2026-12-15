package repo

import (
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"go-backend/internal/store/model"
)

// prepareSQLiteLegacyColumns adds the columns an older SQLite database is
// missing to node, tunnel and forward. autoMigrateModels skips those three
// tables once they exist (GORM's SQLite migrator would rebuild them), so a
// field added to the model reaches an existing panel only through here.
// Every field of the model is checked, so a new one cannot be forgotten
// (node.nft_error was, and adding a server failed on older panels).
func prepareSQLiteLegacyColumns(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	m := db.Migrator()

	for _, t := range []struct {
		name  string
		model interface{}
	}{
		{"node", &model.Node{}},
		{"tunnel", &model.Tunnel{}},
		{"forward", &model.Forward{}},
	} {
		if !m.HasTable(t.model) {
			continue
		}
		stmt := &gorm.Statement{DB: db}
		if err := stmt.Parse(t.model); err != nil {
			return fmt.Errorf("parse %s model: %w", t.name, err)
		}
		for _, field := range stmt.Schema.Fields {
			if field.DBName == "" || field.PrimaryKey || m.HasColumn(t.model, field.DBName) {
				continue
			}
			if err := m.AddColumn(t.model, field.Name); err != nil {
				return fmt.Errorf("add %s.%s: %w", t.name, field.DBName, err)
			}
		}
	}

	return nil
}

// ─── Migration ───────────────────────────────────────────────────────

const currentSchemaVersion = 8

var migrateSpeedLimitTunnelBindingFn = migrateSpeedLimitTunnelBinding

func getSchemaVersion(db *gorm.DB) int {
	var v model.SchemaVersion
	if err := db.First(&v).Error; err != nil {
		db.Create(&model.SchemaVersion{Version: 0})
		return 0
	}
	return v.Version
}

func setSchemaVersion(db *gorm.DB, ver int) {
	db.Model(&model.SchemaVersion{}).Where("1=1").Update("version", ver)
}

func migrateSchema(db *gorm.DB) error {
	if db == nil {
		return errors.New("nil db")
	}

	if err := migrateLegacyPanelGithubMirrorConfig(db); err != nil {
		return err
	}

	ver := getSchemaVersion(db)
	if ver >= currentSchemaVersion {
		return nil
	}

	// Normalize strategy columns
	normalizeStrategy := func(modelRef interface{}, table, defaultValue string) error {
		result := db.Model(modelRef).Where("strategy IS NULL").Update("strategy", defaultValue)
		if result.Error != nil {
			msg := strings.ToLower(result.Error.Error())
			if strings.Contains(msg, "no such table") {
				return nil
			}
			return fmt.Errorf("normalize %s.strategy: %w", table, result.Error)
		}
		return nil
	}

	if err := normalizeStrategy(&model.Forward{}, "forward", "fifo"); err != nil {
		return err
	}
	if err := normalizeStrategy(&model.ChainTunnel{}, "chain_tunnel", "round"); err != nil {
		return err
	}

	if ver < 4 {
		if err := migrateSpeedLimitTunnelBindingFn(db); err != nil {
			return err
		}
	}

	// Existing SQLite tables may already have a nullable engine column.
	// The legacy column initializer only adds missing columns.
	if ver < 8 && db.Migrator().HasColumn(&model.Tunnel{}, "engine") {
		if err := db.Model(&model.Tunnel{}).Where("engine IS NULL").UpdateColumn("engine", "").Error; err != nil {
			return fmt.Errorf("normalize tunnel.engine: %w", err)
		}
	}

	setSchemaVersion(db, currentSchemaVersion)
	return nil
}

func migrateLegacyPanelGithubMirrorConfig(db *gorm.DB) error {
	if !db.Migrator().HasTable(&model.ViteConfig{}) {
		return nil
	}
	var cfg model.ViteConfig
	err := db.Where("name = ?", "github_proxy_url").First(&cfg).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read github_proxy_url config: %w", err)
	}
	if !IsLegacyPanelGithubMirrorURL(cfg.Value) {
		return nil
	}
	if err := db.Model(&model.ViteConfig{}).
		Where("name = ?", "github_proxy_url").
		Updates(map[string]interface{}{
			"value": "",
			"time":  unixMilliNow(),
		}).Error; err != nil {
		return fmt.Errorf("clear legacy github_proxy_url config: %w", err)
	}
	return nil
}

func migrateSpeedLimitTunnelBinding(db *gorm.DB) error {
	if db == nil {
		return errors.New("nil db")
	}

	if !db.Migrator().HasTable(&model.SpeedLimit{}) {
		return nil
	}

	if err := db.Model(&model.SpeedLimit{}).
		Where("tunnel_id IS NOT NULL OR tunnel_name IS NOT NULL").
		UpdateColumns(map[string]interface{}{
			"tunnel_id":   nil,
			"tunnel_name": nil,
		}).Error; err != nil {
		return fmt.Errorf("clear speed_limit tunnel binding: %w", err)
	}

	return nil
}

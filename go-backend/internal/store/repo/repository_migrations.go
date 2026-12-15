package repo

import (
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"go-backend/internal/security"
	"go-backend/internal/store/model"
)

// prepareSQLiteLegacyColumns adds any model column missing from existing
// node, tunnel, and forward tables (autoMigrateModels skips them once created).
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

const currentSchemaVersion = 10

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

	if err := normalizeStrategy(&model.Forward{}, "forward", "round"); err != nil {
		return err
	}
	if err := normalizeStrategy(&model.ChainTunnel{}, "chain_tunnel", "round"); err != nil {
		return err
	}
	if err := enforceDefaultAdminPasswordChange(db); err != nil {
		return err
	}

	setSchemaVersion(db, currentSchemaVersion)
	return nil
}

func enforceDefaultAdminPasswordChange(db *gorm.DB) error {
	if !db.Migrator().HasTable(&model.User{}) {
		return nil
	}
	var admin model.User
	err := db.Where("id = ? AND role_id = 0", 1).First(&admin).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read default admin for password policy migration: %w", err)
	}
	if admin.MustChangePassword != 0 {
		return nil
	}
	if matched, _ := security.VerifyPassword(admin.Pwd, "admin_user"); matched || admin.User == "admin_user" {
		if err := db.Model(&model.User{}).Where("id = ?", admin.ID).Update("must_change_password", 1).Error; err != nil {
			return fmt.Errorf("mark default admin must_change_password: %w", err)
		}
	}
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

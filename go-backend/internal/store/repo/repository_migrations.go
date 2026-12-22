package repo

import (
	"errors"

	"go-backend/internal/store/model"

	"gorm.io/gorm"
)

// Version 11 is the released 1.0.1 schema. Only additive auth tables are
// migrated. An older binary must refuse the upgraded database.
const currentSchemaVersion = 12

var ErrIncompatibleSchema = errors.New("数据库版本不兼容，请指定新的空数据卷或使用本版备份，原数据已保留")

func initializeSchema(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if tx.Migrator().HasTable(&model.SchemaVersion{}) {
			var schema model.SchemaVersion
			if err := tx.Take(&schema).Error; err != nil {
				return err
			}
			if schema.Version == 11 {
				m := tx.Migrator()
				if !m.HasColumn(&model.User{}, "PasswordChangedAt") || !m.HasTable(&model.Forward{}) || m.HasTable(&model.BrowserSession{}) || m.HasTable(&model.TOTPFactor{}) || m.HasTable(&model.RecoveryCode{}) {
					return ErrIncompatibleSchema
				}
				if err := tx.AutoMigrate(&model.BrowserSession{}, &model.TOTPFactor{}, &model.RecoveryCode{}); err != nil {
					return err
				}
				if err := tx.Model(&model.SchemaVersion{}).Where("version = ?", 11).Update("version", currentSchemaVersion).Error; err != nil {
					return err
				}
				schema.Version = currentSchemaVersion
			}
			if schema.Version != currentSchemaVersion || !tx.Migrator().HasTable(&model.BrowserSession{}) || !tx.Migrator().HasTable(&model.TOTPFactor{}) || !tx.Migrator().HasTable(&model.RecoveryCode{}) {
				return ErrIncompatibleSchema
			}
			// These independent tables do not change the v12 session or business
			// schema. A 1.0.2 rollback can ignore them. Never rebuild existing tables.
			for _, table := range []any{&model.LoginEvent{}, &model.TelegramSettings{}} {
				if !tx.Migrator().HasTable(table) {
					if err := tx.Migrator().CreateTable(table); err != nil {
						return err
					}
				}
			}
			return nil
		}

		var count int64
		if err := tx.Raw("SELECT count(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'").Scan(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return ErrIncompatibleSchema
		}

		if err := tx.AutoMigrate(
			&model.LoginEvent{}, &model.TelegramSettings{},
			&model.BrowserSession{}, &model.TOTPFactor{}, &model.RecoveryCode{},
			&model.User{},
			&model.Forward{},
			&model.ForwardPort{},
			&model.PendingForwardCleanup{},
			&model.PendingKernelSettlement{},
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
		); err != nil {
			return err
		}
		return tx.Create(&model.SchemaVersion{Version: currentSchemaVersion}).Error
	})
}

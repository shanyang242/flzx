package repo

import (
	"errors"

	"go-backend/internal/store/model"

	"gorm.io/gorm"
)

// Only fresh installations and restarts of this schema are supported.
const currentSchemaVersion = 11

var ErrIncompatibleSchema = errors.New("数据库版本不兼容，请指定新的空数据卷或使用本版备份，原数据已保留")

func initializeSchema(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if tx.Migrator().HasTable(&model.SchemaVersion{}) {
			var schema model.SchemaVersion
			if err := tx.Take(&schema).Error; err != nil {
				return err
			}
			if schema.Version != currentSchemaVersion {
				return ErrIncompatibleSchema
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

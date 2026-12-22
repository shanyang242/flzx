package repo

import (
	"errors"

	"go-backend/internal/store/model"
	"gorm.io/gorm"
)

func (r *Repository) TelegramSettings() (model.TelegramSettings, error) {
	var cfg model.TelegramSettings
	if err := r.ensureReady(); err != nil {
		return cfg, err
	}
	err := r.db.Where("id = ?", 1).Take(&cfg).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return model.TelegramSettings{ID: 1, Threshold: 5, WindowMinutes: 5, CooldownMinutes: 15}, nil
	}
	return cfg, err
}

func (r *Repository) SaveTelegramSettings(cfg model.TelegramSettings) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	cfg.ID = 1
	return r.db.Save(&cfg).Error
}

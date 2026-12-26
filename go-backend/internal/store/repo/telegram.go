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
		cfg = model.TelegramSettings{ID: 1, Threshold: 5, WindowMinutes: 5, CooldownMinutes: 15}
		err = nil
	}
	if cfg.DailyReport.Time == "" {
		cfg.DailyReport = model.TelegramDailyReport{Time: "08:00", Users: true, Tunnels: true, Forwards: true, Limit: 5}
	}
	return cfg, err
}

func (r *Repository) SaveTelegramSettings(cfg model.TelegramSettings) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	cfg.ID = 1
	// A test result or settings edit must never undo a delivery claim.
	return r.db.Omit("ReportDay").Save(&cfg).Error
}

// New node records have a NULL version until the first agent connection.
func (r *Repository) TelegramNodes() ([]model.Node, error) {
	if err := r.ensureReady(); err != nil {
		return nil, err
	}
	var nodes []model.Node
	err := r.db.Select("id", "name", "nft_error").Where("version IS NOT NULL").Find(&nodes).Error
	return nodes, err
}

// ClaimTelegramReport records a local send date before the first network call.
// Ambiguous network failures must not cause duplicate or partial replays.
func (r *Repository) ClaimTelegramReport(revision int64, day string) (bool, error) {
	if err := r.ensureReady(); err != nil {
		return false, err
	}
	result := r.db.Model(&model.TelegramSettings{}).
		Where("id = 1 AND revision = ? AND enabled = ? AND COALESCE(report_day, '') < ?", revision, true, day).
		UpdateColumn("report_day", day)
	return result.RowsAffected == 1, result.Error
}

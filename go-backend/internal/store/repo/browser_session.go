package repo

import (
	"strconv"
	"time"

	"go-backend/internal/auth"
	"go-backend/internal/store/model"
	"gorm.io/gorm"
)

// User state is checked even on a live session. An account change cannot
// re-authorize a device that belonged to an earlier credential version.
func liveSessions(tx *gorm.DB, now int64) *gorm.DB {
	return tx.Model(&model.BrowserSession{}).
		Where("expires_at_ms > ? AND (role_id <> 0 OR active_at_ms > ?)", now, now-auth.AdminIdle.Milliseconds())
}

func (r *Repository) CreateBrowserSession(s *model.BrowserSession, oldHash string) error {
	return r.CreateLoginSession(s, oldHash, nil)
}

// A failed transaction must not leave either a session or a success event.
func (r *Repository) CreateLoginSession(s *model.BrowserSession, oldHash string, event *model.LoginEvent) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	return r.db.Transaction(func(tx *gorm.DB) error {
		var user model.User
		if err := tx.Select("id", "role_id", "status", "password_changed_at").Where("id = ?", s.UserID).Take(&user).Error; err != nil {
			return err
		}
		if user.PasswordChangedAt != s.Version || user.RoleID != s.RoleID || user.Status != 1 {
			return ErrCredentialsChanged
		}
		if oldHash != "" {
			if err := tx.Where("hash = ?", oldHash).Delete(&model.BrowserSession{}).Error; err != nil {
				return err
			}
		}
		if err := tx.Create(s).Error; err != nil {
			return err
		}
		if event != nil {
			return tx.Create(event).Error
		}
		return nil
	})
}

func (r *Repository) BrowserClaims(hash string) (auth.Claims, bool) {
	if r.ensureReady() != nil || hash == "" {
		return auth.Claims{}, false
	}
	var row struct {
		model.BrowserSession
		Name string
	}
	err := r.db.Table("browser_session AS s").
		Select("s.*, u.user AS name").
		Joins("JOIN user AS u ON s.user_id = u.id AND s.version = u.password_changed_at AND s.role_id = u.role_id").
		Where("s.hash = ? AND u.status = 1 AND s.expires_at_ms > ? AND (s.role_id <> 0 OR s.active_at_ms > ?)", hash, time.Now().UnixMilli(), time.Now().Add(-auth.AdminIdle).UnixMilli()).
		Take(&row).Error
	if err != nil {
		return auth.Claims{}, false
	}
	return auth.Claims{Sub: strconv.FormatInt(row.UserID, 10), RoleID: row.RoleID, User: row.Name, Exp: row.ExpiresAtMs / 1000, CredentialVersion: &row.Version, SessionHash: hash}, true
}

func (r *Repository) ListBrowserSessions(userID, version, now int64) ([]model.BrowserSession, error) {
	if err := r.ensureReady(); err != nil {
		return nil, err
	}
	var devices []model.BrowserSession
	err := liveSessions(r.db, now).Where("user_id = ? AND version = ?", userID, version).Order("active_at_ms DESC").Find(&devices).Error
	return devices, err
}

func (r *Repository) TouchBrowserSession(hash string, now int64) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	result := liveSessions(r.db, now).Where("hash = ?", hash).Update("active_at_ms", gorm.Expr("MAX(active_at_ms, ?)", now))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrCredentialsChanged
	}
	return nil
}

func (r *Repository) RevokeBrowserSession(userID int64, hash, device string, all bool) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	q := r.db.Where("user_id = ?", userID)
	if !all {
		if device != "" {
			q = q.Where("device_id = ?", device)
		} else {
			q = q.Where("hash = ?", hash)
		}
	}
	return q.Delete(&model.BrowserSession{}).Error
}

func (r *Repository) PruneBrowserSessions(now int64) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	return r.db.Where("expires_at_ms <= ? OR (role_id = 0 AND active_at_ms <= ?)", now, now-auth.AdminIdle.Milliseconds()).Delete(&model.BrowserSession{}).Error
}

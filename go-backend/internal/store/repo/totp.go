package repo

import (
	"errors"
	"go-backend/internal/store/model"
	"gorm.io/gorm"
	"time"
)

func (r *Repository) GetTOTP(id int64) (*model.TOTPFactor, error) {
	if err := r.ensureReady(); err != nil {
		return nil, err
	}
	var f model.TOTPFactor
	err := r.db.Where("user_id = ?", id).Take(&f).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &f, nil
}

// The write, not the preceding code comparison, decides which concurrent
// attempt can consume this time step or recovery code.
func (r *Repository) UseTOTPStep(f *model.TOTPFactor, step int64) bool {
	used, _ := r.ConsumeTOTPStep(f, step)
	return used
}
func (r *Repository) ConsumeTOTPStep(f *model.TOTPFactor, step int64) (bool, error) {
	if err := r.ensureReady(); err != nil {
		return false, err
	}
	if f == nil {
		return false, nil
	}
	q := r.db.Model(&model.TOTPFactor{}).Where("user_id = ? AND encrypted_secret = ? AND last_step < ?", f.UserID, f.EncryptedSecret, step).Update("last_step", step)
	return q.Error == nil && q.RowsAffected == 1, q.Error
}

func (r *Repository) UseRecovery(id int64, digest string) bool {
	used, _ := r.ConsumeRecovery(id, digest)
	return used
}
func (r *Repository) ConsumeRecovery(id int64, digest string) (bool, error) {
	if err := r.ensureReady(); err != nil {
		return false, err
	}
	q := r.db.Where("user_id = ? AND digest = ?", id, digest).Delete(&model.RecoveryCode{})
	return q.Error == nil && q.RowsAffected == 1, q.Error
}

func deleteFactor(tx *gorm.DB, id int64) error {
	if err := tx.Where("user_id = ?", id).Delete(&model.RecoveryCode{}).Error; err != nil {
		return err
	}
	return tx.Where("user_id = ?", id).Delete(&model.TOTPFactor{}).Error
}

// Keep the verified device, but invalidate credentials issued before the change.
// A concurrent password reset, logout, timeout or rebind aborts the transaction.
func (r *Repository) ReplaceTOTP(id, version int64, hash, nextHash string, factor *model.TOTPFactor, digests []string) error {
	if err := r.ensureReady(); err != nil {
		return err
	}
	return r.db.Transaction(func(tx *gorm.DB) error {
		now := time.Now().UnixMilli()
		res := tx.Model(&model.User{}).Where("id = ? AND status = 1 AND password_changed_at = ?", id, version).Update("password_changed_at", nextCredentialVersion(now))
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrCredentialsChanged
		}
		var user model.User
		if err := tx.Select("id", "password_changed_at").First(&user, id).Error; err != nil {
			return err
		}
		res = liveSessions(tx, now).Where("user_id = ? AND hash = ? AND version = ?", id, hash, version).Updates(map[string]any{"version": user.PasswordChangedAt, "hash": nextHash})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrCredentialsChanged
		}
		if err := tx.Where("user_id = ? AND hash <> ?", id, nextHash).Delete(&model.BrowserSession{}).Error; err != nil {
			return err
		}
		if err := deleteFactor(tx, id); err != nil {
			return err
		}
		if factor == nil {
			return nil
		}
		if err := tx.Create(factor).Error; err != nil {
			return err
		}
		for _, d := range digests {
			if err := tx.Create(&model.RecoveryCode{UserID: id, Digest: d}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

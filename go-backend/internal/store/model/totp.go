package model

type TOTPFactor struct {
	UserID          int64  `gorm:"primaryKey;autoIncrement:false"`
	EncryptedSecret []byte `gorm:"not null"`
	LastStep        int64  `gorm:"not null"`
}

func (TOTPFactor) TableName() string { return "totp_factor" }

type RecoveryCode struct {
	UserID int64  `gorm:"primaryKey;autoIncrement:false"`
	Digest string `gorm:"primaryKey"`
}

func (RecoveryCode) TableName() string { return "recovery_code" }

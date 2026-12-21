package model

type BrowserSession struct {
	Hash        string `gorm:"primaryKey"`
	DeviceID    string `gorm:"uniqueIndex;not null"`
	UserID      int64  `gorm:"index;not null"`
	RoleID      int
	Version     int64
	Agent       string
	CreatedAtMs int64
	ActiveAtMs  int64
	ExpiresAtMs int64 `gorm:"index"`
}

func (BrowserSession) TableName() string { return "browser_session" }

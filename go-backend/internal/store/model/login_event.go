package model

// No request body, username, challenge, credential or user agent. Unknown
// accounts have UserID 0. There is deliberately no FK to live accounts.
type LoginEvent struct {
	ID     int64  `gorm:"primaryKey"`
	At     int64  `gorm:"not null;index;index:login_ip_at,priority:2"`
	IP     string `gorm:"not null;index:login_ip_at,priority:1"`
	UserID int64  `gorm:"not null"`
	Method string `gorm:"not null"`
	Result string `gorm:"not null"`
	Reason string `gorm:"not null"`
}

func (LoginEvent) TableName() string { return "login_event" }

package model

// Separate from vite_config and never part of the public configuration.
type TelegramSettings struct {
	ID              int    `gorm:"primaryKey;autoIncrement:false" json:"-"`
	Revision        int64  `json:"revision"`
	Enabled         bool   `json:"enabled"`
	EncryptedToken  []byte `json:"-"`
	ChatID          string `json:"chatId"`
	TopicID         int64  `json:"topicId"`
	Success         bool   `json:"success"`
	Failure         bool   `json:"failure"`
	Threshold       int    `json:"threshold"`
	WindowMinutes   int    `json:"windowMinutes"`
	CooldownMinutes int    `json:"cooldownMinutes"`
	LastTestAt      int64  `json:"lastTestAt"`
	LastTestResult  string `json:"lastTestResult"`
}

func (TelegramSettings) TableName() string { return "telegram_settings" }

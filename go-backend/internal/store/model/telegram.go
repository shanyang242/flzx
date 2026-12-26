package model

// TelegramDailyReport is stored as one optional configuration on the channel.
type TelegramDailyReport struct {
	Enabled  bool   `json:"enabled"`
	Time     string `json:"time"`
	TimeZone string `json:"timeZone"`
	Users    bool   `json:"users"`
	Tunnels  bool   `json:"tunnels"`
	Forwards bool   `json:"forwards"`
	Limit    int    `json:"limit"`
}

// Separate from vite_config and never part of the public configuration.
type TelegramSettings struct {
	ID              int                 `gorm:"primaryKey;autoIncrement:false" json:"-"`
	Revision        int64               `json:"revision"`
	Enabled         bool                `json:"enabled"`
	EncryptedToken  []byte              `json:"-"`
	ChatID          string              `json:"chatId"`
	TopicID         int64               `json:"topicId"`
	Success         bool                `json:"success"`
	Failure         bool                `json:"failure"`
	Threshold       int                 `json:"threshold"`
	WindowMinutes   int                 `json:"windowMinutes"`
	CooldownMinutes int                 `json:"cooldownMinutes"`
	LastTestAt      int64               `json:"lastTestAt"`
	LastTestResult  string              `json:"lastTestResult"`
	DailyReport     TelegramDailyReport `gorm:"serializer:json" json:"dailyReport"`
	ReportFrom      string              `json:"-"`
	ReportDay       string              `json:"-"`
}

func (TelegramSettings) TableName() string { return "telegram_settings" }

package model

// NodeKernel tracks a managed forwarding binary (realm) deployed on a node.
type NodeKernel struct {
	ID               int64  `gorm:"primaryKey;autoIncrement"`
	NodeID           int64  `gorm:"column:node_id;not null;uniqueIndex:idx_node_kernel_node_type"`
	KernelType       string `gorm:"column:kernel_type;type:varchar(20);not null;uniqueIndex:idx_node_kernel_node_type"`
	Version          string `gorm:"type:varchar(50);not null;default:'latest'"`
	InstalledVersion string `gorm:"column:installed_version;type:varchar(100);not null;default:''"`
	Status           string `gorm:"type:varchar(20);not null;default:'pending'"`
	LastError        string `gorm:"column:last_error;type:text;not null;default:''"`
	ConfigHash       string `gorm:"column:config_hash;type:varchar(64);not null;default:''"`
	AppliedHash      string `gorm:"column:applied_hash;type:varchar(64);not null;default:''"`
	Enabled          int    `gorm:"not null;default:1"`
	CreatedTime      int64  `gorm:"column:created_time;not null"`
	UpdatedTime      int64  `gorm:"column:updated_time;not null"`
}

func (NodeKernel) TableName() string { return "node_kernel" }

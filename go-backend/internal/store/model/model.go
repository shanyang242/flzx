// Package model defines GORM model structs for all SQLite database tables.
package model

import (
	"database/sql"
	"fmt"
)

// ─── Core Business Tables ────────────────────────────────────────────

// User maps to the "user" table.
type User struct {
	ID                int64         `gorm:"primaryKey;autoIncrement"`
	User              string        `gorm:"column:user;type:varchar(100);not null"`
	Pwd               string        `gorm:"type:varchar(100);not null"`
	RoleID            int           `gorm:"column:role_id;not null"`
	ExpTime           int64         `gorm:"column:exp_time;not null"`
	Flow              int64         `gorm:"not null"`
	FlowMiB           int64         `gorm:"column:flow_mib;not null;default:0"`
	InFlow            int64         `gorm:"column:in_flow;not null;default:0"`
	OutFlow           int64         `gorm:"column:out_flow;not null;default:0"`
	FlowResetTime     int64         `gorm:"column:flow_reset_time;not null"`
	FlowResetAt       int64         `gorm:"column:flow_reset_at;not null;default:0"`
	Num               int           `gorm:"not null"`
	CreatedTime       int64         `gorm:"column:created_time;not null"`
	UpdatedTime       sql.NullInt64 `gorm:"column:updated_time"`
	Status            int           `gorm:"not null"`
	PasswordChangedAt int64         `gorm:"column:password_changed_at;not null;default:0"`
	MaxConn           int           `gorm:"column:max_conn;not null;default:0"`
}

func (User) TableName() string { return "user" }

// Forward pause reasons distinguish manual user pauses from automatic quota,
// expiry, or administrative disable pauses so monthly/manual resets only
// auto-resume forwards paused due to quota exhaustion.
const (
	ForwardPauseReasonNone     = ""
	ForwardPauseReasonManual   = "manual"
	ForwardPauseReasonQuota    = "quota"
	ForwardPauseReasonExpired  = "expired"
	ForwardPauseReasonDisabled = "disabled"
)

// Forward maps to the "forward" table.
type Forward struct {
	ID                   int64         `gorm:"primaryKey;autoIncrement"`
	UserID               int64         `gorm:"column:user_id;not null;index"`
	UserName             string        `gorm:"column:user_name;type:varchar(100);not null"`
	Name                 string        `gorm:"type:varchar(100);not null"`
	TunnelID             int64         `gorm:"column:tunnel_id;not null;index"`
	RemoteAddr           string        `gorm:"column:remote_addr;type:text;not null"`
	Strategy             string        `gorm:"type:varchar(100);not null;default:'fifo'"`
	InFlow               int64         `gorm:"not null;default:0"`
	OutFlow              int64         `gorm:"column:out_flow;not null;default:0"`
	CreatedTime          int64         `gorm:"column:created_time;not null"`
	UpdatedTime          int64         `gorm:"column:updated_time;not null"`
	Status               int           `gorm:"not null"`
	PauseReason          string        `gorm:"column:pause_reason;type:varchar(32);not null;default:''"`
	PausePending         int           `gorm:"column:pause_pending;not null;default:0"`
	ResumePending        int           `gorm:"column:resume_pending;not null;default:0"`
	Inx                  int           `gorm:"not null;default:0"`
	SpeedID              sql.NullInt64 `gorm:"column:speed_id"`
	MaxConn              int           `gorm:"column:max_conn;not null;default:0"`
	IPMaxConn            int           `gorm:"column:ip_max_conn;not null;default:0"`
	IPSpeedID            sql.NullInt64 `gorm:"column:ip_speed_id"`
	ProxyProtocol        int           `gorm:"column:proxy_protocol;not null;default:0"`
	ProxyProtocolReceive int           `gorm:"column:proxy_protocol_receive;not null;default:0"`
	ProxyProtocolSend    int           `gorm:"column:proxy_protocol_send;not null;default:0"`
}

func (Forward) TableName() string { return "forward" }

// PendingForwardCleanup preserves the service identity across grant and tunnel deletion.
type PendingForwardCleanup struct {
	ID           int64 `gorm:"primaryKey;autoIncrement"`
	NodeID       int64 `gorm:"index;not null"`
	ForwardID    int64
	UserID       int64
	UserTunnelID int64
	Realm        bool
}

func (PendingForwardCleanup) TableName() string { return "pending_forward_cleanup" }

type ForwardPort struct {
	ID        int64          `gorm:"primaryKey;autoIncrement"`
	ForwardID int64          `gorm:"column:forward_id;not null;index"`
	NodeID    int64          `gorm:"column:node_id;not null;index"`
	Port      int            `gorm:"not null"`
	InIP      sql.NullString `gorm:"column:in_ip;type:text"`
}

func (ForwardPort) TableName() string { return "forward_port" }

type Node struct {
	ID                      int64          `gorm:"primaryKey;autoIncrement"`
	Name                    string         `gorm:"type:varchar(100);not null"`
	Remark                  sql.NullString `gorm:"column:remark;type:text"`
	ExpiryTime              sql.NullInt64  `gorm:"column:expiry_time"`
	RenewalCycle            sql.NullString `gorm:"column:renewal_cycle;type:varchar(20)"`
	Secret                  string         `gorm:"type:varchar(100);not null"`
	ServerIP                string         `gorm:"column:server_ip;type:varchar(100);not null"`
	ServerIPV4              sql.NullString `gorm:"column:server_ip_v4;type:varchar(100)"`
	ServerIPV6              sql.NullString `gorm:"column:server_ip_v6;type:varchar(100)"`
	ExtraIPs                sql.NullString `gorm:"column:extra_ips;type:text"`
	Port                    string         `gorm:"type:text;not null"`
	InterfaceName           sql.NullString `gorm:"column:interface_name;type:varchar(200)"`
	Version                 sql.NullString `gorm:"type:varchar(100)"`
	HTTP                    int            `gorm:"column:http;not null;default:0"`
	TLS                     int            `gorm:"column:tls;not null;default:0"`
	Socks                   int            `gorm:"not null;default:0"`
	CreatedTime             int64          `gorm:"column:created_time;not null"`
	UpdatedTime             sql.NullInt64  `gorm:"column:updated_time"`
	Status                  int            `gorm:"not null"`
	TCPListenAddr           string         `gorm:"column:tcp_listen_addr;type:varchar(100);not null;default:'[::]'"`
	UDPListenAddr           string         `gorm:"column:udp_listen_addr;type:varchar(100);not null;default:'[::]'"`
	Inx                     int            `gorm:"not null;default:0"`
	IsRemote                int            `gorm:"column:is_remote;default:0"`
	ForwardMode             string         `gorm:"column:forward_mode;type:varchar(20);not null;default:'agent'"`
	RemoteURL               sql.NullString `gorm:"column:remote_url;type:text"`
	RemoteToken             sql.NullString `gorm:"column:remote_token;type:text"`
	RemoteConfig            sql.NullString `gorm:"column:remote_config;type:text"`
	ExpiryReminderDismissed int            `gorm:"column:expiry_reminder_dismissed;not null;default:0"`
	// NftError is why the agent cannot use nftables (not installed, no
	// permission in a container), as last reported; empty when it can.
	NftError string `gorm:"column:nft_error;type:text;not null;default:''"`
	// The machine as its agent last described it (3.9.0 on); empty before.
	HostOS             string `gorm:"column:host_os;type:varchar(200);not null;default:''"`
	HostKernel         string `gorm:"column:host_kernel;type:varchar(200);not null;default:''"`
	HostArch           string `gorm:"column:host_arch;type:varchar(50);not null;default:''"`
	HostCPUName        string `gorm:"column:host_cpu_name;type:varchar(200);not null;default:''"`
	HostVirtualization string `gorm:"column:host_virtualization;type:varchar(50);not null;default:''"`
}

// RenewalCycleMonths is the length of a renewal cycle in months: "month",
// "quarter", "year", or "<n>m" / "<n>y" (1-120 months); 0 for none.
func RenewalCycleMonths(cycle string) int {
	switch cycle {
	case "month":
		return 1
	case "quarter":
		return 3
	case "year":
		return 12
	}
	if len(cycle) < 2 {
		return 0
	}
	n := 0
	for _, c := range cycle[:len(cycle)-1] {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int(c-'0')
		if n > 120 {
			return 0
		}
	}
	months := 0
	switch cycle[len(cycle)-1] {
	case 'm':
		months = n
	case 'y':
		months = n * 12
	}
	if months < 1 || months > 120 {
		return 0
	}
	return months
}

// CanonicalRenewalCycle stores a cycle of months the way older panels read
// it where possible ("month", "quarter", "year"), else "<n>m" or "<n>y".
func CanonicalRenewalCycle(months int) string {
	switch {
	case months <= 0 || months > 120:
		return ""
	case months == 1:
		return "month"
	case months == 3:
		return "quarter"
	case months == 12:
		return "year"
	case months%12 == 0:
		return fmt.Sprintf("%dy", months/12)
	}
	return fmt.Sprintf("%dm", months)
}

func (Node) TableName() string { return "node" }

type NftCounterState struct {
	ID            int64  `gorm:"primaryKey;autoIncrement"`
	NodeID        int64  `gorm:"column:node_id;not null;uniqueIndex:idx_nft_counter_state_key;index"`
	ForwardID     int64  `gorm:"column:forward_id;not null;uniqueIndex:idx_nft_counter_state_key;index"`
	Protocol      string `gorm:"type:varchar(10);not null;uniqueIndex:idx_nft_counter_state_key"`
	Direction     string `gorm:"type:varchar(20);not null;uniqueIndex:idx_nft_counter_state_key"`
	RuleHash      string `gorm:"column:rule_hash;type:varchar(128);not null;default:''"`
	Bytes         int64  `gorm:"not null;default:0"`
	Packets       int64  `gorm:"not null;default:0"`
	CollectedTime int64  `gorm:"column:collected_time;not null;default:0"`
	CreatedTime   int64  `gorm:"column:created_time;not null"`
	UpdatedTime   int64  `gorm:"column:updated_time;not null"`
}

func (NftCounterState) TableName() string { return "nft_counter_state" }

type SpeedLimit struct {
	ID          int64          `gorm:"primaryKey;autoIncrement"`
	Name        string         `gorm:"type:varchar(100);not null"`
	Speed       int            `gorm:"not null"`
	TunnelID    sql.NullInt64  `gorm:"column:tunnel_id"`
	TunnelName  sql.NullString `gorm:"column:tunnel_name;type:varchar(100)"`
	CreatedTime int64          `gorm:"column:created_time;not null"`
	UpdatedTime sql.NullInt64  `gorm:"column:updated_time"`
	Status      int            `gorm:"not null"`
}

func (SpeedLimit) TableName() string { return "speed_limit" }

type StatisticsFlow struct {
	ID          int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	UserID      int64  `gorm:"column:user_id;not null;index" json:"userId"`
	Flow        int64  `gorm:"not null" json:"flow"`
	TotalFlow   int64  `gorm:"column:total_flow;not null" json:"totalFlow"`
	Time        string `gorm:"type:varchar(100);not null" json:"time"`
	CreatedTime int64  `gorm:"column:created_time;not null;index" json:"-"`
}

func (StatisticsFlow) TableName() string { return "statistics_flow" }

type Tunnel struct {
	ID           int64          `gorm:"primaryKey;autoIncrement"`
	Name         string         `gorm:"type:varchar(100);not null"`
	TrafficRatio float64        `gorm:"column:traffic_ratio;not null;default:1.0"`
	Type         int            `gorm:"not null"`
	Protocol     string         `gorm:"type:varchar(10);not null;default:'tls'"`
	Flow         int64          `gorm:"not null"`
	CreatedTime  int64          `gorm:"column:created_time;not null"`
	UpdatedTime  int64          `gorm:"column:updated_time;not null"`
	Status       int            `gorm:"not null"`
	InIP         sql.NullString `gorm:"column:in_ip;type:text"`
	Inx          int            `gorm:"not null;default:0"`
	IPPreference string         `gorm:"column:ip_preference;type:varchar(10);not null;default:''"`
	// Engine runs the tunnel's forwards: "" = the agent's forwarder,
	// "realm" = realm on the entry nodes (port forward tunnels only).
	Engine string `gorm:"column:engine;type:varchar(20);not null;default:''"`
}

func (Tunnel) TableName() string { return "tunnel" }

type ChainTunnel struct {
	ID        int64          `gorm:"primaryKey;autoIncrement"`
	TunnelID  int64          `gorm:"column:tunnel_id;not null"`
	ChainType string         `gorm:"column:chain_type;type:varchar(10);not null"`
	NodeID    int64          `gorm:"column:node_id;not null"`
	Port      sql.NullInt64  `gorm:"column:port"`
	Strategy  sql.NullString `gorm:"type:varchar(10)"`
	Inx       sql.NullInt64  `gorm:"column:inx"`
	Protocol  sql.NullString `gorm:"type:varchar(10)"`
	ConnectIP sql.NullString `gorm:"column:connect_ip;type:varchar(45)"`
}

func (ChainTunnel) TableName() string { return "chain_tunnel" }

type UserTunnel struct {
	ID            int64         `gorm:"primaryKey;autoIncrement"`
	UserID        int64         `gorm:"column:user_id;not null;uniqueIndex:idx_user_tunnel_unique"`
	TunnelID      int64         `gorm:"column:tunnel_id;not null;uniqueIndex:idx_user_tunnel_unique"`
	SpeedID       sql.NullInt64 `gorm:"column:speed_id"`
	Num           int           `gorm:"not null"`
	Flow          int64         `gorm:"not null"`
	FlowMiB       int64         `gorm:"column:flow_mib;not null;default:0"`
	InFlow        int64         `gorm:"column:in_flow;not null;default:0"`
	OutFlow       int64         `gorm:"column:out_flow;not null;default:0"`
	FlowResetTime int64         `gorm:"column:flow_reset_time;not null"`
	FlowResetAt   int64         `gorm:"column:flow_reset_at;not null;default:0"`
	ExpTime       int64         `gorm:"column:exp_time;not null"`
	Status        int           `gorm:"not null"`
}

func (UserTunnel) TableName() string { return "user_tunnel" }

type ViteConfig struct {
	ID    int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	Name  string `gorm:"type:varchar(200);not null;uniqueIndex" json:"name"`
	Value string `gorm:"type:text;not null" json:"value"`
	Time  int64  `gorm:"not null" json:"time"`
}

func (ViteConfig) TableName() string { return "vite_config" }

type SchemaVersion struct {
	Version int `gorm:"not null;default:0"`
}

func (SchemaVersion) TableName() string { return "schema_version" }

// ─── View Structs (used by Repository, not GORM models) ─────────────
// These are used for JOIN query results that don't map 1:1 to a table.

// ForwardRecord is a minimal forward view used by control plane and flow policy.
type ForwardRecord struct {
	ID                   int64
	UserID               int64
	UserName             string
	Name                 string
	TunnelID             int64
	RemoteAddr           string
	Strategy             string
	Status               int
	PauseReason          string
	PausePending         int
	ResumePending        int
	SpeedID              sql.NullInt64
	MaxConn              int
	IPMaxConn            int
	IPSpeedID            sql.NullInt64
	ProxyProtocol        int
	ProxyProtocolReceive int
	ProxyProtocolSend    int
}

// TunnelRecord is a minimal tunnel view used by control plane.
type TunnelRecord struct {
	ID           int64
	Type         int
	Status       int
	Flow         int64
	TrafficRatio float64
	Protocol     string
	Engine       string
}

// ForwardPortRecord is a forward port mapping used by control plane.
type ForwardPortRecord struct {
	NodeID int64
	Port   int
	InIP   string
}

// NodeRecord is a node view used by control plane.
type NodeRecord struct {
	ID            int64
	Name          string
	ServerIP      string
	ServerIPv4    string
	ServerIPv6    string
	ExtraIPs      string
	Status        int
	PortRange     string
	TCPListenAddr string
	UDPListenAddr string
	InterfaceName string
	IsRemote      int
	ForwardMode   string
	RemoteURL     string
	RemoteToken   string
	RemoteConfig  string
}

type ChainNodeRecord struct {
	ChainType int
	Inx       int64
	NodeID    int64
	Port      int
	NodeName  string
	Protocol  string
	Strategy  string
	ConnectIP string
}

type UserTunnelLimiterInfo struct {
	UserTunnelID int64
	LimiterID    *int64
	Speed        *int
}

// ExpiredUserTunnel holds minimal info for an expired or disabled user_tunnel row.
type ExpiredUserTunnel struct {
	ID       int64
	UserID   int64
	TunnelID int64
	Status   int
}

// UserTunnelDetail is a joined view of user_tunnel + tunnel + speed_limit.
type UserTunnelDetail struct {
	ID            int64
	UserID        int64
	TunnelID      int64
	TunnelName    string
	Status        int
	TunnelFlow    int
	Flow          int64
	FlowMiB       int64 `gorm:"column:flow_mib"`
	InFlow        int64
	OutFlow       int64
	Num           int
	FlowResetTime int64
	ExpTime       int64
	SpeedID       sql.NullInt64
	SpeedLimit    sql.NullString
	Speed         sql.NullInt64
}

// UserForwardDetail is a joined view of forward + tunnel.
type UserForwardDetail struct {
	ID         int64
	Name       string
	TunnelID   int64
	TunnelName string
	InIP       string
	InPort     sql.NullInt64
	RemoteAddr string
	InFlow     int64
	OutFlow    int64
	Status     int
	CreatedAt  int64
}

// Package kernel runs the optional realm forwarding kernel next to the agent.
// The panel renders its configuration; this package installs the binary, writes
// files, supervises the process, and counts per-port traffic with nftables.
package kernel

import (
	"fmt"
	"net"
	"path/filepath"
	"regexp"
	"strings"
)

// Download describes how to fetch one binary. Integrity is mandatory: the
// digest comes from SHA256 (pinned, keyed by the mapped arch), a checksum file,
// or the GitHub release asset digest; without one the install is refused.
type Download struct {
	URL         string            `json:"url"`
	ChecksumURL string            `json:"checksumUrl"`
	Archive     string            `json:"archive"` // zip | tar.gz | raw
	BinName     string            `json:"binName"`
	ArchMap     map[string]string `json:"archMap"`
	SHA256      map[string]string `json:"sha256,omitempty"`
	GitHub      *GitHubRelease    `json:"github,omitempty"`
}

// GitHubRelease lets the agent resolve a release itself when the panel could
// not (URL still holds {VERSION}, or no digest for this arch).
type GitHubRelease struct {
	Repo  string `json:"repo"`  // owner/name
	Tag   string `json:"tag"`   // "" = latest
	Asset string `json:"asset"` // file name template with {VERSION} and {ARCH}
}

type File struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

type Port struct {
	InboundID int64  `json:"inboundId"`
	Port      int    `json:"port"`
	Network   string `json:"network"` // "tcp", "udp" or "tcp,udp"
}

// ApplyRequest is the KernelApply command body.
type ApplyRequest struct {
	TCPFilter        *TCPFilter `json:"tcpFilter,omitempty"`
	Type             string     `json:"type"`
	Version          string     `json:"version"`
	Download         *Download  `json:"download"`
	Files            []File     `json:"files"`
	Args             []string   `json:"args"`
	Hash             string     `json:"hash"`
	Enabled          bool       `json:"enabled"`
	Ports            []Port     `json:"ports"`
	SnapshotCounters bool       `json:"snapshotCounters,omitempty"`
	CounterScope     string     `json:"counterScope,omitempty"`
}

type State struct {
	TCPFilter       *FilterStats `json:"tcpFilter,omitempty"`
	Type            string       `json:"type"`
	Running         bool         `json:"running"`
	Enabled         bool         `json:"enabled"`
	Pid             int          `json:"pid"`
	Version         string       `json:"version"`
	ConfigHash      string       `json:"configHash"`
	Error           string       `json:"error"`
	Restarts        int          `json:"restarts"`
	StartedAt       int64        `json:"startedAt"`
	Logs            []string     `json:"logs,omitempty"`
	SnapshotStatus  string       `json:"snapshotStatus,omitempty"`
	SnapshotCount   int          `json:"snapshotCount,omitempty"`
	FlushedCounters []Counter    `json:"flushedCounters,omitempty"`
	FlushedEpoch    string       `json:"flushedEpoch,omitempty"`
	NewCounters     []Counter    `json:"newCounters,omitempty"`
	ReceiptID       string       `json:"receiptId,omitempty"`
	PriorReceipt    bool         `json:"priorReceipt,omitempty"`
	NftSyncPending  bool         `json:"nftSyncPending,omitempty"`
	NftError        string       `json:"nftError,omitempty"`
}

type Counter struct {
	InboundID int64  `json:"inboundId"`
	Proto     string `json:"proto"`
	Dir       string `json:"dir"` // "in" = client upload, "out" = client download
	Bytes     int64  `json:"bytes"`
	Epoch     string `json:"epoch,omitempty"`
}

type Status struct {
	TCPFilterVersion int       `json:"tcpFilterVersion,omitempty"`
	Kernels          []State   `json:"kernels"`
	Counters         []Counter `json:"counters"`
	Epoch            string    `json:"epoch"`
	NftAvailable     bool      `json:"nftAvailable"`
	NftError         string    `json:"nftError,omitempty"`
	NftSyncPending   bool      `json:"nftSyncPending,omitempty"`
}

type adapter struct {
	versionArgs []string
	// fixFile adjusts a rendered file to this host before it is written.
	fixFile func(name, content string) string
}

var adapters = map[string]adapter{
	// realm runs the forwards of realm-engine tunnels.
	"realm": {versionArgs: []string{"-v"}, fixFile: realmFixFile},
}

// realmFixFile listens on IPv4 only on hosts without IPv6 sockets: realm,
// unlike Go, cannot bind [::] there.
func realmFixFile(name, content string) string {
	if name != "config.toml" || ipv6Sockets() {
		return content
	}
	return strings.ReplaceAll(content, `listen = "[::]:`, `listen = "0.0.0.0:`)
}

var ipv6Sockets = func() bool {
	c, err := net.ListenPacket("udp6", "[::]:0")
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

var (
	safeNamePattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	safeVersionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,39}$`)
)

const (
	trustedRealmVersion    = "2.9.6"
	trustedRealmURL        = "https://github.com/zhboner/realm/releases/download/v2.9.6/realm-{ARCH}.tar.gz"
	trustedRealmURLPrefix  = "https://github.com/zhboner/realm/releases/download/"
	maxKernelConfigBytes   = 4 << 20
	maxKernelPortsPerApply = 10000
)

var trustedRealmArchMap = map[string]string{
	"amd64": "x86_64-unknown-linux-musl",
	"arm64": "aarch64-unknown-linux-musl",
	"arm":   "armv7-unknown-linux-musleabihf",
}

var trustedRealmSHA256 = map[string]string{
	"x86_64-unknown-linux-musl":      "b1cc335547bea8bb2a88178bef12ec7f2363e36200e7ea1d4e1e67627929bf65",
	"aarch64-unknown-linux-musl":     "f4c0318dd86854da483dcb7645b4f39cae2cc3f91c688fef969d53220b949488",
	"armv7-unknown-linux-musleabihf": "ceedaf367c78f911eac227b2b88b3132f964d05a8b71f7a6a7e429dc78ec1862",
}

var trustedDownloadHosts = map[string]struct{}{
	"github.com":                           {},
	"objects.githubusercontent.com":        {},
	"release-assets.githubusercontent.com": {},
}

// allowUntrustedKernelForTest is only toggled inside package tests that run a
// local httptest fake kernel. Production always enforces the pinned realm policy.
var allowUntrustedKernelForTest = false

func safeName(name string) bool {
	return safeNamePattern.MatchString(name) && !strings.Contains(name, "..")
}

func (r *ApplyRequest) validate() error {
	if _, ok := adapters[r.Type]; !ok {
		return fmt.Errorf("不支持的内核类型: %s", r.Type)
	}
	if r.Version == "" {
		r.Version = "latest"
	}
	if !safeVersionPattern.MatchString(r.Version) || strings.Contains(r.Version, "..") {
		return fmt.Errorf("版本号格式错误: %s", r.Version)
	}
	if err := r.Download.validate(); err != nil {
		return err
	}
	for _, f := range r.Files {
		if !safeName(f.Name) || filepath.Base(f.Name) != f.Name {
			return fmt.Errorf("非法配置文件名: %s", f.Name)
		}
		if len(f.Content) > maxKernelConfigBytes {
			return fmt.Errorf("配置文件过大: %s", f.Name)
		}
	}
	if !allowUntrustedKernelForTest {
		if err := r.validateTrustedRealmPolicy(); err != nil {
			return err
		}
	}
	if err := r.validatePorts(); err != nil {
		return err
	}
	return r.validateFilter()
}

func (r *ApplyRequest) validateTrustedRealmPolicy() error {
	if r.Type != "realm" {
		return fmt.Errorf("不支持的内核类型: %s", r.Type)
	}
	if r.Version != trustedRealmVersion {
		return fmt.Errorf("仅允许安装受信任的 realm 版本 %s，收到 %s", trustedRealmVersion, r.Version)
	}
	if err := r.Download.validateTrustedRealm(); err != nil {
		return err
	}
	if r.Enabled && (len(r.Files) != 1 || strings.TrimSpace(r.Files[0].Content) == "") {
		return fmt.Errorf("启用 realm 时必须提供非空的 config.toml")
	}
	if len(r.Files) > 1 {
		return fmt.Errorf("realm 仅允许单个配置文件 config.toml")
	}
	configName := "config.toml"
	if r.TCPFilter != nil {
		configName = filterTemplate
	}
	for _, f := range r.Files {
		if f.Name != configName {
			return fmt.Errorf("realm 仅允许写入 config.toml，拒绝 %s", f.Name)
		}
	}
	if len(r.Args) > 0 {
		if len(r.Args) != 2 || r.Args[0] != "-c" || r.Args[1] != "{RUN_DIR}/config.toml" {
			return fmt.Errorf("非法的 realm 启动参数")
		}
	} else if r.Enabled {
		return fmt.Errorf("启用 realm 时必须提供固定启动参数")
	}
	return nil
}

func (d *Download) validateTrustedRealm() error {
	if d == nil {
		return fmt.Errorf("缺少下载信息")
	}
	if d.BinName != "realm" {
		return fmt.Errorf("非法的 realm 二进制名称: %s", d.BinName)
	}
	if d.Archive != "tar.gz" {
		return fmt.Errorf("realm 仅允许 tar.gz 压缩包，收到 %s", d.Archive)
	}
	if d.GitHub != nil || strings.TrimSpace(d.ChecksumURL) != "" {
		return fmt.Errorf("禁止使用动态 GitHub 发布解析或外部校验文件")
	}
	if strings.TrimSpace(d.URL) != trustedRealmURL {
		return fmt.Errorf("非法的 realm 下载地址")
	}
	if len(d.ArchMap) == 0 {
		return fmt.Errorf("缺少架构映射")
	}
	for goarch, arch := range d.ArchMap {
		expected, ok := trustedRealmArchMap[goarch]
		if !ok || arch != expected {
			return fmt.Errorf("不支持或非法的架构映射: %s -> %s", goarch, arch)
		}
	}
	if len(d.SHA256) == 0 {
		return fmt.Errorf("缺少内置 SHA256 校验值")
	}
	for arch, sum := range d.SHA256 {
		expected, ok := trustedRealmSHA256[arch]
		if !ok || !strings.EqualFold(sum, expected) {
			return fmt.Errorf("SHA256 校验值与内置受信任版本不匹配")
		}
	}
	return nil
}

func (r *ApplyRequest) validatePorts() error {
	if len(r.Ports) > maxKernelPortsPerApply {
		return fmt.Errorf("端口数量超过上限 (%d)", maxKernelPortsPerApply)
	}
	for _, p := range r.Ports {
		if p.Port < 1 || p.Port > 65535 || p.InboundID <= 0 {
			return fmt.Errorf("非法端口: %d", p.Port)
		}
	}
	return nil
}

func (d *Download) validate() error {
	if d == nil || !safeName(d.BinName) {
		return fmt.Errorf("缺少下载信息")
	}
	switch d.Archive {
	case "zip", "tar.gz", "raw":
	default:
		return fmt.Errorf("不支持的压缩格式: %s", d.Archive)
	}
	for arch, sum := range d.SHA256 {
		if !sha256HexPattern.MatchString(sum) || len(sum) != 64 || !safeName(arch) {
			return fmt.Errorf("非法校验值")
		}
	}
	if g := d.GitHub; g != nil {
		if !githubRepoPattern.MatchString(g.Repo) || (g.Tag != "" && !safeVersionPattern.MatchString(strings.TrimPrefix(g.Tag, "v"))) {
			return fmt.Errorf("非法 GitHub 发布信息")
		}
	}
	return nil
}

var githubRepoPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

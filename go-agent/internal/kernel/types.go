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
	Type             string    `json:"type"`
	Version          string    `json:"version"`
	Download         *Download `json:"download"`
	Files            []File    `json:"files"`
	Args             []string  `json:"args"`
	Hash             string    `json:"hash"`
	Enabled          bool      `json:"enabled"`
	Ports            []Port    `json:"ports"`
	SnapshotCounters bool      `json:"snapshotCounters,omitempty"`
}

type State struct {
	Type            string    `json:"type"`
	Running         bool      `json:"running"`
	Enabled         bool      `json:"enabled"`
	Pid             int       `json:"pid"`
	Version         string    `json:"version"`
	ConfigHash      string    `json:"configHash"`
	Error           string    `json:"error"`
	Restarts        int       `json:"restarts"`
	StartedAt       int64     `json:"startedAt"`
	Logs            []string  `json:"logs,omitempty"`
	FlushedCounters []Counter `json:"flushedCounters,omitempty"`
	FlushedEpoch    string    `json:"flushedEpoch,omitempty"`
	NewCounters     []Counter `json:"newCounters,omitempty"`
	NftSyncPending  bool      `json:"nftSyncPending,omitempty"`
	NftError        string    `json:"nftError,omitempty"`
}

type Counter struct {
	InboundID int64  `json:"inboundId"`
	Proto     string `json:"proto"`
	Dir       string `json:"dir"` // "in" = client upload, "out" = client download
	Bytes     int64  `json:"bytes"`
	Epoch     string `json:"epoch,omitempty"`
}

type Status struct {
	Kernels        []State   `json:"kernels"`
	Counters       []Counter `json:"counters"`
	Epoch          string    `json:"epoch"`
	NftAvailable   bool      `json:"nftAvailable"`
	NftError       string    `json:"nftError,omitempty"`
	NftSyncPending bool      `json:"nftSyncPending,omitempty"`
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
	}
	return r.validatePorts()
}

func (r *ApplyRequest) validatePorts() error {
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

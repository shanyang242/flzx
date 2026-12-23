// Package kernel renders the configuration and download metadata for the
// optional realm port-forwarding engine.
package kernel

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

const (
	TypeRealm = "realm"
	// RealmVersion is the realm release the panel installs.
	RealmVersion = "2.9.6"
	// RealmCounterBase offsets forward ids in the agent's per-port counters.
	RealmCounterBase int64 = 1 << 40
)

// File is one configuration file the agent writes before (re)starting a kernel.
type File struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

// Rendered is everything the agent needs to run realm.
type Rendered struct {
	TCPFilter *TCPFilter `json:"tcpFilter,omitempty"`
	Files     []File     `json:"files"`
	Args      []string   `json:"args"`
	// Idle means there is nothing to run; the kernel is applied disabled.
	Idle bool   `json:"idle,omitempty"`
	Hash string `json:"hash"`
}

// Download describes where an agent fetches the realm binary.
type Download struct {
	URL     string                       `json:"url"`
	Archive string                       `json:"archive"`
	BinName string                       `json:"binName"`
	ArchMap map[string]string            `json:"archMap"`
	Pinned  map[string]map[string]string `json:"-"`
}

// Info describes a managed kernel binary (only realm is supported).
type Info struct {
	Type        string    `json:"type"`
	Name        string    `json:"name"`
	Implemented bool      `json:"implemented"`
	Versions    []string  `json:"versions,omitempty"`
	Download    *Download `json:"-"`
	Relay       bool      `json:"relay,omitempty"`
}

// realm publishes no checksum files; hashes are pinned per arch, checked
// against the release downloads (musl builds run on any distro).
var realmDownload = &Download{
	URL:     "https://github.com/zhboner/realm/releases/download/v{VERSION}/realm-{ARCH}.tar.gz",
	Archive: "tar.gz",
	BinName: "realm",
	ArchMap: map[string]string{
		"amd64": "x86_64-unknown-linux-musl",
		"arm64": "aarch64-unknown-linux-musl",
		"arm":   "armv7-unknown-linux-musleabihf",
	},
	Pinned: map[string]map[string]string{
		RealmVersion: {
			"x86_64-unknown-linux-musl":      "b1cc335547bea8bb2a88178bef12ec7f2363e36200e7ea1d4e1e67627929bf65",
			"aarch64-unknown-linux-musl":     "f4c0318dd86854da483dcb7645b4f39cae2cc3f91c688fef969d53220b949488",
			"armv7-unknown-linux-musleabihf": "ceedaf367c78f911eac227b2b88b3132f964d05a8b71f7a6a7e429dc78ec1862",
		},
	},
}

var realmInfo = Info{
	Type:        TypeRealm,
	Name:        "realm",
	Implemented: true,
	Versions:    []string{RealmVersion},
	Download:    realmDownload,
	Relay:       true,
}

// Lookup returns metadata for the given kernel type.
func Lookup(kernelType string) (Info, bool) {
	if strings.ToLower(strings.TrimSpace(kernelType)) == TypeRealm {
		return realmInfo, true
	}
	return Info{}, false
}

// ResolveVersion maps a requested version to an installable version.
func ResolveVersion(info Info, version string) (string, error) {
	version = strings.TrimPrefix(strings.TrimSpace(version), "v")
	if len(info.Versions) == 0 {
		if version == "" {
			return "latest", nil
		}
		return version, nil
	}
	if version == "" || strings.EqualFold(version, "latest") {
		return info.Versions[0], nil
	}
	for _, v := range info.Versions {
		if v == version {
			return version, nil
		}
	}
	return "", fmt.Errorf("%s 仅支持版本 %s", info.Name, strings.Join(info.Versions, " / "))
}

// ResolveDownload builds the agent download spec for an installable version.
func ResolveDownload(info Info, version string) (map[string]interface{}, error) {
	if info.Download == nil {
		return nil, fmt.Errorf("%s 没有下载信息", info.Name)
	}
	version, err := ResolveVersion(info, version)
	if err != nil {
		return nil, err
	}
	d := info.Download
	archMap := make(map[string]string, len(d.ArchMap))
	for k, v := range d.ArchMap {
		archMap[k] = v
	}
	sums, ok := d.Pinned[version]
	if !ok {
		return nil, fmt.Errorf("版本 %s 没有内置校验值，无法安装", version)
	}
	pinned := make(map[string]string, len(sums))
	for k, v := range sums {
		pinned[k] = v
	}
	for goarch, arch := range archMap {
		if _, ok := sums[arch]; !ok {
			delete(archMap, goarch)
		}
	}
	return map[string]interface{}{
		"archive": d.Archive,
		"binName": d.BinName,
		"archMap": archMap,
		"url":     strings.ReplaceAll(d.URL, "{VERSION}", version),
		"sha256":  pinned,
	}, nil
}

type BlockPolicy struct {
	HTTP  bool `json:"http"`
	TLS   bool `json:"tls"`
	SOCKS bool `json:"socks"`
}

// Listeners correspond in order to the TCP placeholders in the Realm template.
type TCPFilter struct {
	Block     BlockPolicy   `json:"block"`
	Listeners []TCPListener `json:"listeners"`
}

type TCPListener struct {
	Listen      string `json:"listen"`
	AcceptProxy bool   `json:"acceptProxy,omitempty"`
	SendProxyV1 bool   `json:"sendProxyV1,omitempty"`
	IPHash      bool   `json:"ipHash,omitempty"`
}

// RealmEndpoint is one forward port realm listens on.
type RealmEndpoint struct {
	Block     BlockPolicy
	ForwardID int64
	// Listen is host:port ("[::]:31001").
	Listen string
	// Remotes are the targets; more than one balances between them.
	Remotes []string
	// IPHash keeps each client on one remote; otherwise remotes take turns.
	IPHash bool
	// Interface binds outgoing connections to a network interface.
	Interface string
	// NoTCP / UseUDP override global [network] per endpoint (used when TCP and
	// UDP bind different listen addresses on the same node).
	NoTCP  bool
	UseUDP *bool
	// AcceptProxy / SendProxy: PROXY protocol from clients / to targets.
	AcceptProxy bool
	SendProxy   int // version, 0 = off
}

// RealmCounterID is the counter id of a forward's realm port.
func RealmCounterID(forwardID int64) int64 { return RealmCounterBase + forwardID }

// RealmForwardID returns the forward a counter id belongs to.
func RealmForwardID(counterID int64) (int64, bool) {
	if counterID <= RealmCounterBase {
		return 0, false
	}
	return counterID - RealmCounterBase, true
}

func tomlString(s string) string { return strconv.Quote(s) }

func hashRendered(r Rendered) string {
	h := sha256.New()
	for _, f := range r.Files {
		h.Write([]byte(f.Name))
		h.Write([]byte{0})
		h.Write([]byte(f.Content))
		h.Write([]byte{0})
	}
	for _, a := range r.Args {
		h.Write([]byte(a))
		h.Write([]byte{0})
	}
	if r.TCPFilter != nil {
		// Only value types and strings. Include the public bindings and policy,
		// never the transient loopback ports assigned by the agent.
		_ = json.NewEncoder(h).Encode(r.TCPFilter)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// RenderRealm renders realm's config for a node's forward ports; with none
// the kernel is idle (applied disabled).
func RenderRealm(endpoints []RealmEndpoint) (Rendered, error) {
	sorted := append([]RealmEndpoint(nil), endpoints...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].ForwardID != sorted[j].ForwardID {
			return sorted[i].ForwardID < sorted[j].ForwardID
		}
		if sorted[i].NoTCP != sorted[j].NoTCP {
			return !sorted[i].NoTCP && sorted[j].NoTCP
		}
		return sorted[i].Listen < sorted[j].Listen
	})
	var b strings.Builder
	var filter *TCPFilter
	b.WriteString("[log]\nlevel = \"warn\"\n\n[network]\nuse_udp = true\n")
	for _, e := range sorted {
		if e.Listen == "" || len(e.Remotes) == 0 {
			return Rendered{}, fmt.Errorf("转发 %d 缺少监听或目标地址", e.ForwardID)
		}
		if e.SendProxy < 0 || e.SendProxy > 2 {
			return Rendered{}, fmt.Errorf("转发 %d 的 PROXY Protocol 发送版本无效: %d", e.ForwardID, e.SendProxy)
		}
		if e.Block != (BlockPolicy{}) {
			if e.NoTCP || e.UseUDP == nil || *e.UseUDP {
				return Rendered{}, fmt.Errorf("转发 %d 的过滤入口必须单独监听 TCP", e.ForwardID)
			}
			if filter == nil {
				filter = &TCPFilter{Block: e.Block}
			}
			if filter.Block != e.Block {
				return Rendered{}, fmt.Errorf("服务器的协议屏蔽设置不一致")
			}
			filter.Listeners = append(filter.Listeners, TCPListener{
				Listen: e.Listen, AcceptProxy: e.AcceptProxy,
				SendProxyV1: !e.AcceptProxy && e.SendProxy > 0,
				IPHash:      e.IPHash && len(e.Remotes) > 1,
			})
			e.Listen = "127.0.0.1:{FLZX_TCP}"
			e.AcceptProxy = e.AcceptProxy || e.SendProxy > 0
		}
		fmt.Fprintf(&b, "\n[[endpoints]]\n# forward %d\nlisten = %s\nremote = %s\n", e.ForwardID, tomlString(e.Listen), tomlString(e.Remotes[0]))
		if len(e.Remotes) > 1 {
			extra := make([]string, len(e.Remotes)-1)
			weights := []string{"1"}
			for i, r := range e.Remotes[1:] {
				extra[i] = tomlString(r)
				weights = append(weights, "1")
			}
			mode := "roundrobin"
			if e.IPHash {
				mode = "iphash"
			}
			fmt.Fprintf(&b, "extra_remotes = [%s]\nbalance = %s\n", strings.Join(extra, ", "),
				tomlString(mode+": "+strings.Join(weights, ", ")))
		}
		if e.Interface != "" {
			fmt.Fprintf(&b, "interface = %s\n", tomlString(e.Interface))
		}
		if e.NoTCP || e.UseUDP != nil || (!e.NoTCP && (e.AcceptProxy || e.SendProxy > 0)) {
			var opts []string
			if e.NoTCP {
				opts = append(opts, "no_tcp = true")
			}
			if e.UseUDP != nil {
				opts = append(opts, fmt.Sprintf("use_udp = %t", *e.UseUDP))
			}
			if !e.NoTCP {
				if e.AcceptProxy {
					opts = append(opts, "accept_proxy = true")
				}
				if e.SendProxy > 0 {
					opts = append(opts, "send_proxy = true", fmt.Sprintf("send_proxy_version = %d", e.SendProxy))
				}
			}
			fmt.Fprintf(&b, "network = { %s }\n", strings.Join(opts, ", "))
		}
	}
	out := Rendered{
		Files: []File{{Name: "config.toml", Content: b.String()}},
		Args:  []string{"-c", "{RUN_DIR}/config.toml"},
		Idle:  len(sorted) == 0,
	}
	if filter != nil {
		// Older agents only accept config.toml. Reject before replacing their
		// live configuration even if the websocket connection changed mid-save.
		out.Files[0].Name = "config.toml.tmpl"
		out.TCPFilter = filter
	}
	out.Hash = hashRendered(out)
	return out, nil
}

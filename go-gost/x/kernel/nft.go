package kernel

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const nftTable = "flzx_kernel"

// nftRunner executes `nft` with a script on stdin (or arguments). It is a
// variable so tests can capture scripts without root.
var nftRunner = func(ctx context.Context, stdin string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "nft", args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return out, fmt.Errorf("nft: %s", msg)
	}
	return out, nil
}

// errNftDenied: nft is installed but the agent may not use it, as in
// unprivileged LXC/OpenVZ containers. Permissions do not change while the
// agent runs, so this is probed once.
var errNftDenied = errors.New("本机没有 nftables 权限（常见于 LXC、OpenVZ 等容器），无法统计流量")

var nftProbe struct {
	sync.Mutex
	denied bool
	ok     bool
}

var nftAvailable = func() error {
	if _, err := exec.LookPath("nft"); err != nil {
		return err
	}
	return probeNftPermission(nftRunner)
}

// probeNftPermission lists the tables once to tell a usable nft from one the
// kernel refuses. Only a definite answer is cached; a timeout is retried.
func probeNftPermission(run func(ctx context.Context, stdin string, args ...string) ([]byte, error)) error {
	nftProbe.Lock()
	defer nftProbe.Unlock()
	switch {
	case nftProbe.denied:
		return errNftDenied
	case nftProbe.ok:
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := run(ctx, "", "list", "tables")
	if err == nil {
		nftProbe.ok = true
		return nil
	}
	if nftPermissionError(err) {
		nftProbe.denied = true
		return errNftDenied
	}
	return nil // some other failure: let the real call report it
}

func nftPermissionError(err error) bool {
	msg := strings.ToLower(err.Error())
	for _, s := range []string{"operation not permitted", "permission denied", "you must be root"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// nftUnavailableText explains why nftables cannot be used.
func nftUnavailableText(err error) string {
	if errors.Is(err, errNftDenied) {
		return errNftDenied.Error()
	}
	return "未安装 nftables，无法统计流量"
}

type counterRule struct {
	InboundID int64
	Port      int
	Proto     string
}

func (c counterRule) name(dir string) string {
	return fmt.Sprintf("%s_%d_%s", dir, c.InboundID, c.Proto)
}

// expandPorts turns inbound ports into one rule per L4 protocol, sorted so
// the generated ruleset (and its signature) is stable.
func expandPorts(ports []Port) []counterRule {
	seen := make(map[counterRule]struct{})
	var rules []counterRule
	for _, p := range ports {
		for _, proto := range strings.Split(p.Network, ",") {
			proto = strings.TrimSpace(proto)
			if proto != "tcp" && proto != "udp" {
				continue
			}
			r := counterRule{InboundID: p.InboundID, Port: p.Port, Proto: proto}
			if _, ok := seen[r]; ok {
				continue
			}
			seen[r] = struct{}{}
			rules = append(rules, r)
		}
	}
	sort.Slice(rules, func(i, j int) bool {
		if rules[i].InboundID != rules[j].InboundID {
			return rules[i].InboundID < rules[j].InboundID
		}
		return rules[i].Proto < rules[j].Proto
	})
	return rules
}

// nftScript builds an atomic counting-only ruleset. Chains always have policy accept.
func nftScript(rules []counterRule) string {
	var b strings.Builder
	fmt.Fprintf(&b, "table inet %s {}\n", nftTable)
	fmt.Fprintf(&b, "delete table inet %s\n", nftTable)
	if len(rules) == 0 {
		return b.String()
	}
	fmt.Fprintf(&b, "table inet %s {\n", nftTable)
	for _, r := range rules {
		fmt.Fprintf(&b, "\tcounter %s {}\n", r.name("in"))
		fmt.Fprintf(&b, "\tcounter %s {}\n", r.name("out"))
	}
	b.WriteString("\tchain input {\n\t\ttype filter hook input priority -150; policy accept;\n")
	for _, r := range rules {
		fmt.Fprintf(&b, "\t\t%s dport %d counter name %s\n", r.Proto, r.Port, r.name("in"))
	}
	b.WriteString("\t}\n\tchain output {\n\t\ttype filter hook output priority -150; policy accept;\n")
	for _, r := range rules {
		fmt.Fprintf(&b, "\t\t%s sport %d counter name %s\n", r.Proto, r.Port, r.name("out"))
	}
	b.WriteString("\t}\n}\n")
	return b.String()
}

type nftState struct {
	Signature string `json:"signature"`
	Epoch     string `json:"epoch"`
}

// nftCounters owns the agent kernel nftables counter table. The epoch changes
// whenever the table is rebuilt so the panel knows counters restarted from zero.
type nftCounters struct {
	mu        sync.Mutex
	statePath string
	state     nftState
	lastErr   string
}

func newNftCounters(baseDir string) *nftCounters {
	n := &nftCounters{statePath: filepath.Join(baseDir, "nft.json")}
	if b, err := os.ReadFile(n.statePath); err == nil {
		var state nftState
		if json.Unmarshal(b, &state) == nil {
			n.state = state
		}
	}
	return n
}

// tableExists checks live nftables output using plain text rather than JSON:
// older nft builds (e.g. 1.0.6 in Debian bookworm) can segfault printing JSON.
func (n *nftCounters) tableExists(ctx context.Context) (bool, error) {
	out, err := nftRunner(ctx, "", "list", "tables")
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && fields[0] == "table" && fields[1] == "inet" && strings.Trim(fields[2], `"`) == nftTable {
			return true, nil
		}
	}
	return false, nil
}

func (n *nftCounters) removeTables() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if nftAvailable() != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	exists, err := n.tableExists(ctx)
	if err != nil {
		return err
	}
	if exists {
		if _, err := nftRunner(ctx, "", "delete", "table", "inet", nftTable); err != nil {
			return err
		}
	}
	n.state = nftState{}
	_ = os.Remove(n.statePath)
	return nil
}

func (n *nftCounters) sync(ports []Port) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := nftAvailable(); err != nil {
		n.lastErr = nftUnavailableText(err)
		if errors.Is(err, errNftDenied) {
			return err
		}
		return fmt.Errorf("未安装 nftables: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	exists, err := n.tableExists(ctx)
	if err != nil {
		n.lastErr = err.Error()
		return err
	}
	rules := expandPorts(ports)
	script := nftScript(rules)
	sig := hashString(script)

	if sig == n.state.Signature && (len(rules) == 0 || exists) {
		n.lastErr = ""
		return nil
	}
	if _, err := nftRunner(ctx, script, "-f", "-"); err != nil {
		n.lastErr = err.Error()
		return err
	}
	n.lastErr = ""
	n.state = nftState{Signature: sig, Epoch: newEpoch()}
	if b, err := json.Marshal(n.state); err == nil {
		_ = writeFileAtomic(n.statePath, b, 0o600)
	}
	return nil
}

// read returns the current counters together with the epoch they belong to.
func (n *nftCounters) read() ([]Counter, string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := nftAvailable(); err != nil {
		return nil, "", errors.New(nftUnavailableText(err))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := nftRunner(ctx, "", "list", "counters", "table", "inet", nftTable)
	if err != nil {
		return nil, "", err
	}
	counters, err := parseCounters(out)
	return counters, n.state.Epoch, err
}

type nftCounterValue struct {
	table, name string
	bytes       int64
}

// parseCounterListing reads `nft list counters` text:
//
//	table inet flzx_kernel {
//		counter in_7_tcp {
//			packets 3 bytes 1200
//		}
//	}
func parseCounterListing(raw []byte) ([]nftCounterValue, error) {
	var values []nftCounterValue
	var table, counter string
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		switch {
		case len(fields) == 0:
		case fields[0] == "table" && len(fields) >= 3:
			table, counter = strings.Trim(fields[2], `"`), ""
		case fields[0] == "counter" && len(fields) >= 2 && fields[1] != "{":
			counter = strings.Trim(fields[1], `"`)
		case fields[0] == "}":
			counter = ""
		case counter != "":
			for i := 0; i+1 < len(fields); i++ {
				if fields[i] != "bytes" {
					continue
				}
				bytes, err := strconv.ParseInt(fields[i+1], 10, 64)
				if err != nil {
					return nil, fmt.Errorf("解析 nft 计数失败: %q", strings.TrimSpace(line))
				}
				values = append(values, nftCounterValue{table: table, name: counter, bytes: bytes})
				counter = ""
				break
			}
		}
	}
	return values, nil
}

func parseCounters(raw []byte) ([]Counter, error) {
	values, err := parseCounterListing(raw)
	if err != nil {
		return nil, err
	}
	var counters []Counter
	for _, c := range values {
		if c.table != nftTable {
			continue
		}
		parts := strings.Split(c.name, "_")
		if len(parts) != 3 || (parts[0] != "in" && parts[0] != "out") {
			continue
		}
		id, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			continue
		}
		counters = append(counters, Counter{InboundID: id, Proto: parts[2], Dir: parts[0], Bytes: c.bytes})
	}
	return counters, nil
}

func newEpoch() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

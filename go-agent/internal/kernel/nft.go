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
	cmd.Env = childProcessEnv()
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
// When preserved contains existing counter values from the current epoch, surviving
// counters are initialized with their prior packets/bytes so traffic is not lost on
// port-set updates.
func nftScript(rules []counterRule) string {
	return nftScriptWithPreserved(rules, nil, "")
}

func nftScriptWithPreserved(rules []counterRule, preserved map[string]nftCounterValue, marker string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "table inet %s {}\n", nftTable)
	fmt.Fprintf(&b, "delete table inet %s\n", nftTable)
	if len(rules) == 0 {
		return b.String()
	}
	fmt.Fprintf(&b, "table inet %s {\n", nftTable)
	if marker != "" {
		// Unhooked and empty. It identifies this atomic replacement even
		// when only a port changed and every counter name stayed the same.
		fmt.Fprintf(&b, "\tchain flzx_tx_%s {}\n", marker)
	}
	for _, r := range rules {
		for _, dir := range []string{"in", "out"} {
			name := r.name(dir)
			if prev, ok := preserved[name]; ok && (prev.packets > 0 || prev.bytes > 0) {
				fmt.Fprintf(&b, "\tcounter %s { packets %d bytes %d }\n", name, prev.packets, prev.bytes)
			} else {
				fmt.Fprintf(&b, "\tcounter %s {}\n", name)
			}
		}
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
	Signature  string           `json:"signature"`
	Epoch      string           `json:"epoch"`
	RuleEpochs map[int64]string `json:"ruleEpochs,omitempty"`
	Marker     string           `json:"marker,omitempty"`
	Prepared   *nftState        `json:"prepared,omitempty"`
	Pending    *nftReceipt      `json:"pending,omitempty"`
}

func (n *nftCounters) ruleEpoch(inboundID int64) string {
	if ep := n.state.RuleEpochs[inboundID]; ep != "" {
		return ep
	}
	return n.state.Epoch
}

func (n *nftCounters) attachRuleEpochs(counters []Counter) {
	for i := range counters {
		counters[i].Epoch = n.ruleEpoch(counters[i].InboundID)
	}
}

// nftCounters owns the agent kernel nftables counter table. The epoch changes
// whenever the table is rebuilt so the panel knows counters restarted from zero.
type nftCounters struct {
	mu        sync.Mutex
	statePath string
	state     nftState
	stateErr  error
	dirty     bool
	lastErr   string
}

func newNftCounters(baseDir string) *nftCounters {
	n := &nftCounters{statePath: filepath.Join(baseDir, "nft.json")}
	b, err := os.ReadFile(n.statePath)
	if err == nil {
		err = json.Unmarshal(b, &n.state)
		if err == nil {
			err = n.state.validateJournal()
		}
	}
	if err != nil && !os.IsNotExist(err) {
		n.stateErr = fmt.Errorf("无法读取计费周期，拒绝重建计数: %w", err)
	}
	return n
}

// Never advance the in-memory cursor past the durable journal.
func (n *nftCounters) saveState(state nftState) error {
	b, err := json.Marshal(state)
	if err == nil {
		err = replaceFile(n.statePath, b, 0600, true)
	}
	n.dirty = err != nil
	if err != nil {
		return fmt.Errorf("保存计费周期失败: %w", err)
	}
	n.state = state
	return nil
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
	n.dirty = false
	if err := os.Remove(n.statePath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

type nftSyncResult struct {
	flushed      []Counter
	flushedEpoch string
	newCounters  []Counter
	receiptID    string
	prior        bool
}

func (n *nftCounters) sync(ports []Port) ([]Counter, string, error) {
	res, err := n.syncDetailed(ports, false)
	return res.flushed, res.flushedEpoch, err
}

func (n *nftCounters) syncDetailed(ports []Port, snapshotCounters bool) (nftSyncResult, error) {
	return n.syncForScope(ports, snapshotCounters, "")
}

func (n *nftCounters) syncForScope(ports []Port, snapshotCounters bool, scope string) (nftSyncResult, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.stateErr != nil {
		return nftSyncResult{}, n.stateErr
	}
	if err := nftAvailable(); err != nil {
		n.lastErr = nftUnavailableText(err)
		if errors.Is(err, errNftDenied) {
			return nftSyncResult{}, err
		}
		return nftSyncResult{}, fmt.Errorf("未安装 nftables: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	exists, err := n.tableExists(ctx)
	if err != nil {
		n.lastErr = err.Error()
		return nftSyncResult{}, err
	}
	rules := expandPorts(ports)
	sig := hashString(nftScript(rules))

	if n.state.Prepared != nil {
		if err := n.recoverPrepared(ctx, exists); err != nil {
			return nftSyncResult{}, err
		}
	}
	if n.state.Pending != nil {
		if exists && n.state.Marker != "" {
			marker, err := liveMeterMarker(ctx)
			if err != nil {
				return nftSyncResult{}, err
			}
			if marker != n.state.Marker {
				return nftSyncResult{}, errors.New("待结算回执与当前 nft 计量表不一致")
			}
		}
		return n.deliverReceipt(scope, sig, exists)
	}
	if n.dirty {
		if err := n.saveState(n.state); err != nil {
			return nftSyncResult{}, err
		}
	}
	unchanged := sig == n.state.Signature && (len(rules) != 0) == exists
	if unchanged && (!snapshotCounters || !exists) {
		n.lastErr = ""
		return nftSyncResult{}, nil
	}

	var (
		preserved    map[string]nftCounterValue
		preservedIDs map[int64]bool
		flushed      []Counter
		flushedEpoch string
		keepEpoch    bool
	)
	if exists {
		out, readErr := nftRunner(ctx, "", "list", "counters", "table", "inet", nftTable)
		if readErr != nil {
			err := fmt.Errorf("读取 nft 计数失败: %w", readErr)
			n.lastErr = err.Error()
			return nftSyncResult{}, err
		}
		values, parseErr := parseCounterListing(out)
		if parseErr != nil {
			n.lastErr = parseErr.Error()
			return nftSyncResult{}, parseErr
		}
		parsed := countersFromListing(values)
		if snapshotCounters || scope != "" {
			// An existing table with unidentifiable counters is not proof
			// of an empty snapshot. Leave it intact until it can be read.
			if len(parsed) != len(values) || (len(parsed) > 0 && n.state.Epoch == "") {
				n.lastErr = "无法确认旧 nft 计数的归属或周期"
				return nftSyncResult{}, errors.New(n.lastErr)
			}
			present := make(map[int64]bool, len(n.state.RuleEpochs))
			for _, counter := range parsed {
				present[counter.InboundID] = true
			}
			for id := range n.state.RuleEpochs {
				if !present[id] {
					n.lastErr = "旧 nft 计数快照缺少已记录的规则"
					return nftSyncResult{}, errors.New(n.lastErr)
				}
			}
			if unchanged {
				n.lastErr = ""
				if len(parsed) == 0 {
					return nftSyncResult{}, nil
				}
				n.attachRuleEpochs(parsed)
				res := nftSyncResult{flushed: parsed, flushedEpoch: n.state.Epoch}
				if scope != "" {
					state := n.state
					state.Pending = newNftReceipt(scope, res)
					if err := n.saveState(state); err != nil {
						return nftSyncResult{}, err
					}
					res.receiptID = state.Pending.ID
				}
				return res, nil
			}
		}
		if n.state.Epoch != "" {
			preserved = make(map[string]nftCounterValue, len(values))
			for _, v := range values {
				if v.table == nftTable {
					preserved[v.name] = v
				}
			}
			if len(parsed) > 0 {
				preservedIDs = make(map[int64]bool, len(parsed))
				for _, c := range parsed {
					preservedIDs[c.InboundID] = true
				}
				n.attachRuleEpochs(parsed)
				flushed = parsed
				flushedEpoch = n.state.Epoch
			}
			keepEpoch = true
		}
	}

	nextEpoch := newEpoch()
	var nextRuleEpochs map[int64]string
	var newCounters []Counter
	if len(rules) == 0 {
		nextEpoch = ""
	} else {
		if keepEpoch && n.state.Epoch != "" {
			nextEpoch = n.state.Epoch
		}
		nextRuleEpochs = make(map[int64]string)
		for _, r := range rules {
			if _, ok := nextRuleEpochs[r.InboundID]; ok {
				continue
			}
			if keepEpoch && preservedIDs[r.InboundID] {
				nextRuleEpochs[r.InboundID] = n.ruleEpoch(r.InboundID)
			} else {
				// Newly added or re-added rules start at zero and get a fresh per-rule epoch.
				nextRuleEpochs[r.InboundID] = newEpoch()
			}
		}
		for _, r := range rules {
			ep := nextRuleEpochs[r.InboundID]
			for _, dir := range []string{"in", "out"} {
				if keepEpoch {
					if _, existed := preserved[r.name(dir)]; existed {
						continue
					}
				}
				newCounters = append(newCounters, Counter{
					InboundID: r.InboundID,
					Proto:     r.Proto,
					Dir:       dir,
					Bytes:     0,
					Epoch:     ep,
				})
			}
		}
	}
	res := nftSyncResult{
		flushed:      flushed,
		flushedEpoch: flushedEpoch,
		newCounters:  newCounters,
	}
	next := nftState{Signature: sig, Epoch: nextEpoch, RuleEpochs: nextRuleEpochs, Pending: newNftReceipt(scope, res)}
	if len(rules) != 0 {
		next.Marker = next.Pending.ID
	}
	script := nftScriptWithPreserved(rules, preserved, next.Marker)
	prepared := n.state
	prepared.Prepared = &next
	if err := n.saveState(prepared); err != nil {
		return nftSyncResult{}, err
	}
	if _, err := nftRunner(ctx, script, "-f", "-"); err != nil {
		// Even a timeout can arrive after the kernel committed the transaction.
		n.lastErr = err.Error()
		return nftSyncResult{}, err
	}
	n.lastErr = ""
	applied := next
	if scope == "" {
		applied.Pending = nil
	} else {
		res.receiptID = next.Pending.ID
	}
	if err := n.saveState(applied); err != nil {
		return nftSyncResult{}, err
	}
	return res, nil
}

// verifyPorts is read-only. A pending receipt can describe either the old or
// the requested listeners. Even a failed save can follow a successful nft -f.
// Check the active generation and both directions before opening sockets.
func (n *nftCounters) verifyPorts(ports []Port) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.stateErr != nil {
		return n.stateErr
	}
	if err := nftAvailable(); err != nil {
		// Installations which never had access to nft can still forward.
		// Losing access to an existing meter is a different failure.
		if n.state.Signature == "" && n.state.Pending == nil && n.state.Prepared == nil &&
			(errors.Is(err, errNftDenied) || errors.Is(err, exec.ErrNotFound)) {
			return nil
		}
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	exists, err := n.tableExists(ctx)
	if err != nil {
		return err
	}
	if !exists {
		return errors.New("nft 计量表不存在")
	}
	out, err := nftRunner(ctx, "", "list", "table", "inet", nftTable)
	if err != nil {
		return err
	}
	marker, err := meterMarker(out)
	if err != nil {
		return err
	}
	active := &n.state
	if next := active.Prepared; next != nil && marker != "" && marker == next.Marker {
		active = next
	}
	if active.Epoch == "" || marker != active.Marker {
		return errors.New("无法确认当前 nft 计量周期")
	}
	return checkPortRules(out, ports)
}

// A rollback may need only a subset of the active table. Match the listener,
// protocol and counter owner, not just the presence of a counter with that ID.
func checkPortRules(out []byte, ports []Port) error {
	type binding struct{ chain, proto, field, port, counter string }
	want := make(map[binding]bool)
	for _, r := range expandPorts(ports) {
		port := strconv.Itoa(r.Port)
		want[binding{"input", r.Proto, "dport", port, r.name("in")}] = true
		want[binding{"output", r.Proto, "sport", port, r.name("out")}] = true
	}
	if len(want) == 0 && len(ports) != 0 {
		return errors.New("端口缺少有效的计量协议")
	}
	var chain string
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && fields[0] == "chain" {
			chain = strings.Trim(fields[1], `"`)
		}
		if len(fields) == 1 && fields[0] == "}" {
			chain = ""
		}
		if len(fields) != 6 || fields[3] != "counter" || fields[4] != "name" {
			continue
		}
		name := strings.Trim(fields[5], `"`)
		delete(want, binding{chain, fields[0], fields[1], fields[2], name})
	}
	if len(want) != 0 {
		return errors.New("端口的 nft 计量规则尚未就绪")
	}
	return nil
}

// read returns the current counters together with the epoch they belong to.
func (n *nftCounters) read() ([]Counter, string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.stateErr != nil {
		return nil, "", n.stateErr
	}
	if n.dirty || n.state.Prepared != nil || n.state.Pending != nil {
		return nil, "", errors.New("计费周期尚未持久化")
	}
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
	if err == nil {
		n.attachRuleEpochs(counters)
	}
	return counters, n.state.Epoch, err
}

type nftCounterValue struct {
	table, name string
	packets     int64
	bytes       int64
}

func parseCounterFields(table, counter, trimmed string, fields []string) (nftCounterValue, bool, error) {
	var packets, bytes int64
	var hasBytes bool
	for i := 0; i < len(fields); i++ {
		switch fields[i] {
		case "packets":
			if i+1 >= len(fields) {
				return nftCounterValue{}, false, fmt.Errorf("解析 nft 计数失败: %q", trimmed)
			}
			p, err := strconv.ParseInt(fields[i+1], 10, 64)
			if err != nil || p < 0 {
				return nftCounterValue{}, false, fmt.Errorf("解析 nft 计数失败: %q", trimmed)
			}
			packets = p
			i++
		case "bytes":
			if i+1 >= len(fields) {
				return nftCounterValue{}, false, fmt.Errorf("解析 nft 计数失败: %q", trimmed)
			}
			b, err := strconv.ParseInt(fields[i+1], 10, 64)
			if err != nil || b < 0 {
				return nftCounterValue{}, false, fmt.Errorf("解析 nft 计数失败: %q", trimmed)
			}
			bytes = b
			hasBytes = true
			i++
		}
	}
	if !hasBytes {
		return nftCounterValue{}, false, nil
	}
	return nftCounterValue{table: table, name: counter, packets: packets, bytes: bytes}, true, nil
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
	var inTable, inCounter, counterDone bool
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		fields := strings.Fields(trimmed)
		switch {
		case fields[0] == "table" && len(fields) >= 4:
			if inCounter || inTable {
				return nil, fmt.Errorf("解析 nft 计数失败: %q", trimmed)
			}
			name := strings.Trim(fields[2], `"`)
			last := fields[len(fields)-1]
			if last == "{}" || (len(fields) >= 5 && fields[len(fields)-2] == "{" && last == "}") {
				continue
			}
			if last != "{" {
				return nil, fmt.Errorf("解析 nft 计数失败: %q", trimmed)
			}
			table = name
			inTable = true
		case fields[0] == "counter" && len(fields) >= 2 && fields[1] != "{":
			if !inTable || inCounter {
				return nil, fmt.Errorf("解析 nft 计数失败: %q", trimmed)
			}
			counter = strings.Trim(fields[1], `"`)
			last := fields[len(fields)-1]
			if len(fields) == 3 && last == "{" {
				inCounter = true
				counterDone = false
				continue
			}
			if len(fields) > 3 && fields[2] == "{" {
				val, ok, err := parseCounterFields(table, counter, trimmed, fields[3:])
				if err != nil {
					return nil, err
				}
				if ok {
					values = append(values, val)
					if last == "}" {
						counter = ""
					} else {
						inCounter = true
						counterDone = true
					}
					continue
				}
				if last != "}" {
					inCounter = true
					counterDone = false
					continue
				}
			}
			return nil, fmt.Errorf("解析 nft 计数失败: %q", trimmed)
		case fields[0] == "}" && len(fields) == 1:
			if inCounter {
				if !counterDone {
					return nil, fmt.Errorf("解析 nft 计数失败: 计数器 %q 缺少数值", counter)
				}
				inCounter = false
				counter = ""
				counterDone = false
			} else if inTable {
				inTable = false
				table = ""
			} else {
				return nil, fmt.Errorf("解析 nft 计数失败: %q", trimmed)
			}
		case inCounter:
			if fields[0] == "comment" {
				continue
			}
			if counterDone {
				return nil, fmt.Errorf("解析 nft 计数失败: %q", trimmed)
			}
			val, ok, err := parseCounterFields(table, counter, trimmed, fields)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, fmt.Errorf("解析 nft 计数失败: %q", trimmed)
			}
			values = append(values, val)
			if fields[len(fields)-1] == "}" {
				inCounter = false
				counter = ""
				counterDone = false
			} else {
				counterDone = true
			}
		default:
			return nil, fmt.Errorf("解析 nft 计数失败: %q", trimmed)
		}
	}
	if inCounter || inTable {
		return nil, fmt.Errorf("解析 nft 计数失败: 输出不完整")
	}
	return values, nil
}

func countersFromListing(values []nftCounterValue) []Counter {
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
	return counters
}

func parseCounters(raw []byte) ([]Counter, error) {
	values, err := parseCounterListing(raw)
	if err != nil {
		return nil, err
	}
	return countersFromListing(values), nil
}

func newEpoch() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

package kernel

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"flzx-agent/internal/identity"
)

type instance struct {
	req     ApplyRequest
	binDir  string
	bin     string
	version string
	logs    *logRing
	proc    *process
	err     string
}

// Manager owns managed kernel instances (realm) on this agent. Apply/Control
// are serialized by applyMu (downloads can take minutes); mu guards the maps
// so Status stays responsive meanwhile.
type Manager struct {
	baseDir     string
	pinnedRealm string

	applyMu            sync.Mutex
	mu                 sync.Mutex
	instances          map[string]*instance
	nft                *nftCounters
	meter              counterStore
	lastNftErr         string
	nftSyncPending     bool
	nftSnapshotPending bool
	awaitingReceipt    string
	needsMeterSync     bool
	restoreOnce        sync.Once
}

var (
	defaultManagerOnce sync.Once
	defaultManager     *Manager
)

// Default uses FLZX_KERNEL_DIR, or the kernels directory alongside the agent.
func Default() *Manager {
	defaultManagerOnce.Do(func() {
		dir := strings.TrimSpace(os.Getenv("FLZX_KERNEL_DIR"))
		if dir == "" {
			dir = filepath.Join(identity.DataDir(), "kernels")
		}
		defaultManager = NewManager(dir)
	})
	return defaultManager
}

func NewManager(baseDir string) *Manager {
	local := newNftCounters(baseDir)
	return &Manager{
		baseDir:   baseDir,
		instances: make(map[string]*instance),
		nft:       local,
		meter:     local,
	}
}

func (m *Manager) statePath() string { return filepath.Join(m.baseDir, "state.json") }
func (m *Manager) runDir(t string) string {
	return filepath.Join(m.baseDir, t, "run")
}
func (m *Manager) binDir(t, version string) string {
	return filepath.Join(m.baseDir, t, "bin", version)
}

// Restore relaunches the kernels recorded by the last Apply so they come back
// after an agent restart even while the panel is unreachable.
func (m *Manager) Restore() {
	m.restoreOnce.Do(func() {
		m.restore()
	})
}

func (m *Manager) restore() {
	b, err := os.ReadFile(m.statePath())
	if err != nil {
		return
	}
	var reqs []ApplyRequest
	if err := json.Unmarshal(b, &reqs); err != nil {
		fmt.Printf("⚠️ 内核状态文件损坏: %v\n", err)
		return
	}
	for _, req := range reqs {
		if _, err := m.apply(req, true); err != nil {
			fmt.Printf("⚠️ 恢复内核 %s 失败: %v\n", req.Type, err)
		}
	}
}

func (m *Manager) persist() error {
	m.mu.Lock()
	reqs := make([]ApplyRequest, 0, len(m.instances))
	for _, inst := range m.instances {
		if inst.req.Type != "" {
			r := inst.req
			r.SnapshotCounters = false
			reqs = append(reqs, r)
		}
	}
	m.mu.Unlock()
	sort.Slice(reqs, func(i, j int) bool { return reqs[i].Type < reqs[j].Type })
	b, err := json.Marshal(reqs)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(m.baseDir, 0700); err != nil {
		return err
	}
	return writeFileAtomic(m.statePath(), b, 0o600)
}

func (m *Manager) allPorts() []Port {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ports []Port
	for _, inst := range m.instances {
		ports = append(ports, inst.req.Ports...)
	}
	return ports
}

func (m *Manager) portsWith(kernelType string, ports []Port) []Port {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Port, 0, len(ports))
	for t, inst := range m.instances {
		if t == kernelType {
			continue
		}
		out = append(out, inst.req.Ports...)
	}
	out = append(out, ports...)
	return out
}

func hasAddedPorts(prevPorts, nextPorts []Port) bool {
	existing := make(map[counterRule]struct{})
	for _, r := range expandPorts(prevPorts) {
		existing[r] = struct{}{}
	}
	for _, r := range expandPorts(nextPorts) {
		if _, ok := existing[r]; !ok {
			return true
		}
	}
	return false
}

func (m *Manager) recordNftErr(err error, snapshotCounters bool) {
	m.mu.Lock()
	logIt := err.Error() != m.lastNftErr
	m.lastNftErr = err.Error()
	m.nftSyncPending = true
	if snapshotCounters {
		m.nftSnapshotPending = true
	}
	if logIt {
		for _, inst := range m.instances {
			inst.logs.add("[flzx] nftables 规则同步失败: " + err.Error())
		}
	}
	m.mu.Unlock()
}

func (m *Manager) priorReceiptState(kernelType string, reqSnapshot bool, res nftSyncResult) State {
	st := m.state(kernelType, false)
	st.FlushedCounters = res.flushed
	st.FlushedEpoch = res.flushedEpoch
	if reqSnapshot || res.receiptID != "" {
		switch {
		case st.NftSyncPending || st.NftError != "":
			st.SnapshotStatus = "pending"
		case len(st.FlushedCounters) == 0:
			st.SnapshotStatus = "empty"
		default:
			st.SnapshotStatus = "complete"
			st.SnapshotCount = len(st.FlushedCounters)
		}
	}
	st.NewCounters = res.newCounters
	st.ReceiptID = res.receiptID
	st.PriorReceipt = true
	return st
}

// syncNft updates nftables traffic counters; counter failures are logged once
// and reported via Status/State without blocking kernel startup.
func (m *Manager) syncNft(snapshotCounters bool, scope string) nftSyncResult {
	m.mu.Lock()
	needSnapshot := snapshotCounters || m.nftSnapshotPending
	m.mu.Unlock()
	res, err := m.meter.syncForScope(m.allPorts(), needSnapshot, scope)
	if err == nil {
		m.mu.Lock()
		m.lastNftErr = ""
		m.nftSyncPending = false
		m.nftSnapshotPending = false
		m.awaitingReceipt = res.receiptID
		m.needsMeterSync = res.prior
		m.mu.Unlock()
		return res
	}
	m.recordNftErr(err, snapshotCounters)
	return nftSyncResult{}
}

// ensureBinary installs a binary into dir unless a runnable copy is already
// there. A copy that cannot run here (wrong CPU, missing dynamic loader) is
// removed and installed again, so a bad download does not stick forever.
func (m *Manager) ensureBinary(inst *instance, label string, d *Download, dir string) (string, error) {
	if m.pinnedRealm != "" {
		if err := verifyRealmBinary(m.pinnedRealm); err != nil {
			return "", err
		}
		return m.pinnedRealm, checkRunnable(m.pinnedRealm)
	}
	path := filepath.Join(dir, d.BinName)
	if _, err := os.Lstat(path); err == nil {
		bad := verifyRealmBinary(path)
		if bad == nil {
			bad = checkRunnable(path)
		}
		if bad == nil {
			return path, nil
		}
		inst.logs.add(fmt.Sprintf("[flzx] 已安装的 %s 无法在本机运行（%v），重新安装", label, bad))
		if err := os.RemoveAll(dir); err != nil {
			return "", fmt.Errorf("删除无法运行的 %s 失败: %v", label, err)
		}
	}
	inst.logs.add(fmt.Sprintf("[flzx] 安装 %s", label))
	if err := install(d, dir); err != nil {
		return "", fmt.Errorf("安装 %s 失败: %v", label, err)
	}
	if bad := checkRunnable(path); bad != nil {
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("安装的 %s 无法在本机运行: %v", label, bad)
	}
	inst.logs.add(fmt.Sprintf("[flzx] %s 安装完成", label))
	return path, nil
}

// Apply installs (if needed), writes the configuration and makes the process
// match req.Enabled. Unchanged running kernels are left alone.
func (m *Manager) Apply(req ApplyRequest) (State, error) {
	return m.apply(req, false)
}

func (m *Manager) apply(req ApplyRequest, restoring bool) (State, error) {
	if err := req.validate(); err != nil {
		return State{}, err
	}
	m.applyMu.Lock()
	defer m.applyMu.Unlock()

	scope := req.CounterScope
	if restoring {
		scope = localMeterScope
	}
	if !restoring {
		priorRes, hasPrior, priorErr := m.meter.pendingPrior(m.portsWith(req.Type, req.Ports), scope)
		if priorErr != nil {
			m.recordNftErr(priorErr, req.SnapshotCounters)
			m.mu.Lock()
			var prevPorts []Port
			if existing := m.instances[req.Type]; existing != nil {
				prevPorts = existing.req.Ports
			}
			m.mu.Unlock()
			if req.Enabled && hasAddedPorts(prevPorts, req.Ports) {
				st := m.state(req.Type, false)
				if req.SnapshotCounters {
					st.SnapshotStatus = "pending"
				}
				return st, priorErr
			}
		} else if hasPrior {
			// Deliver the unconfirmed receipt first without disturbing existing
			// forwards or opening new ports before their metering rules exist.
			m.mu.Lock()
			m.lastNftErr = ""
			m.nftSyncPending = false
			m.nftSnapshotPending = false
			m.awaitingReceipt = priorRes.receiptID
			m.needsMeterSync = true
			m.mu.Unlock()
			return m.priorReceiptState(req.Type, req.SnapshotCounters, priorRes), nil
		}
	}

	m.mu.Lock()
	inst := m.instances[req.Type]
	if inst == nil {
		inst = &instance{logs: &logRing{}}
		m.instances[req.Type] = inst
	}
	m.mu.Unlock()

	binDir := m.binDir(req.Type, req.Version)
	mainBin, err := m.ensureBinary(inst, req.Type+" "+req.Version, req.Download, binDir)
	if err != nil {
		m.setErr(inst, err)
		return m.state(req.Type, false), err
	}

	runDir := m.runDir(req.Type)
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		m.setErr(inst, err)
		return m.state(req.Type, false), err
	}
	m.mu.Lock()
	changed := inst.req.Hash != req.Hash || inst.bin != mainBin || !inst.req.sameFilter(req)
	running := false
	if inst.proc != nil {
		running, _, _, _, _ = inst.proc.snapshot()
	}
	prev := prevApply{req: inst.req, binDir: inst.binDir, bin: inst.bin, version: inst.version, running: running}
	m.mu.Unlock()

	files := req.Files
	if req.TCPFilter != nil {
		// The supervisor expands this template afresh on each process start.
		files = []File{{Name: "config.toml"}}
	}
	prev.files = readFiles(runDir, files)
	// A recovering filtered process also writes config.toml. Stop it before
	// switching back to a plain file so it cannot overwrite a direct apply.
	leavingFilter := prev.req.TCPFilter != nil && req.TCPFilter == nil
	if leavingFilter {
		m.stopProcess(inst)
	}
	fix := adapters[req.Type].fixFile
	for _, f := range req.Files {
		if f.Name == filterTemplate {
			continue
		}
		content := f.Content
		if fix != nil {
			content = fix(f.Name, content)
		}
		if err := writeFileAtomic(filepath.Join(runDir, f.Name), []byte(content), 0o600); err != nil {
			if leavingFilter && prev.req.Enabled && running {
				if restartErr := m.startProcess(inst); restartErr != nil {
					err = fmt.Errorf("%w，恢复上一次配置失败: %v", err, restartErr)
				}
			}
			m.setErr(inst, err)
			return m.state(req.Type, false), err
		}
	}

	m.mu.Lock()
	inst.req = req
	inst.binDir = binDir
	inst.bin = mainBin
	inst.err = ""
	needVersion := inst.version == "" || changed
	m.mu.Unlock()
	if needVersion {
		v := detectVersion(mainBin, adapters[req.Type].versionArgs)
		m.mu.Lock()
		inst.version = v
		m.mu.Unlock()
	}

	if !leavingFilter && (!req.Enabled || changed || !running) {
		m.stopProcess(inst)
	}
	syncRes := m.syncNft(req.SnapshotCounters, scope)
	if !restoring && syncRes.prior {
		// Defensive guard if a custom counterStore only discovers a prior
		// receipt during sync: do not start un-metered ports or persist req.
		if err := m.restorePrevious(inst, runDir, prev, false); err != nil {
			m.setErr(inst, err)
		}
		return m.priorReceiptState(req.Type, req.SnapshotCounters, syncRes), nil
	}
	if req.Enabled && (changed || !running) {
		if err := m.startProcess(inst); err != nil {
			// Don't publish a failed render or consume its outstanding receipt.
			// On boot the saved request itself is the recovery target.
			if !restoring {
				if restoreErr := m.restorePrevious(inst, runDir, prev, false); restoreErr != nil {
					err = fmt.Errorf("%w，恢复上一次配置失败: %v", err, restoreErr)
				}
			}
			st := m.state(req.Type, false)
			if req.SnapshotCounters {
				st.SnapshotStatus = "pending"
			}
			return st, err
		}
		time.Sleep(startupProbeIn)
	}

	filterTransition := !restoring && (req.TCPFilter != nil || leavingFilter)
	var failure error
	if req.Enabled && !m.state(req.Type, false).Running {
		failed := lastLines(inst.logs, 5)
		failure = fmt.Errorf("内核启动失败: %s", failed)
		if running && prev.req.Enabled || filterTransition {
			// Keep the node serving on the previous config instead of leaving it down.
			if err := m.restorePrevious(inst, runDir, prev, true); err != nil {
				failure = fmt.Errorf("恢复上一次配置失败: %w", err)
			} else if m.state(req.Type, false).Running {
				failure = fmt.Errorf("新配置无法启动，已恢复上一次的配置: %s", failed)
			}
			m.setErr(inst, failure)
		}
	}

	if err := m.persist(); err != nil && failure == nil {
		failure = fmt.Errorf("保存节点规则失败: %w", err)
		if filterTransition && (changed || prev.req.Enabled != req.Enabled) {
			if rollbackErr := m.restorePrevious(inst, runDir, prev, true); rollbackErr != nil {
				failure = fmt.Errorf("%w，恢复上一次配置失败: %v", failure, rollbackErr)
			}
		}
		m.setErr(inst, failure)
	}
	st := m.state(req.Type, false)
	st.FlushedCounters = syncRes.flushed
	st.FlushedEpoch = syncRes.flushedEpoch
	if req.SnapshotCounters || syncRes.receiptID != "" {
		switch {
		case failure != nil || st.NftSyncPending || st.NftError != "":
			st.SnapshotStatus = "pending"
		case len(st.FlushedCounters) == 0:
			st.SnapshotStatus = "empty"
		default:
			st.SnapshotStatus = "complete"
			st.SnapshotCount = len(st.FlushedCounters)
		}
	}
	if failure == nil {
		st.NewCounters = syncRes.newCounters
		st.ReceiptID = syncRes.receiptID
		st.PriorReceipt = syncRes.prior
	}
	return st, failure
}

// prevApply is what an instance ran before an apply, to go back to when the
// new config does not start.
type prevApply struct {
	req     ApplyRequest
	binDir  string
	bin     string
	version string
	files   map[string][]byte
	running bool
}

// Don't request another table transition on a failed meter check. There
// may still be a prepared transaction or a receipt awaiting delivery.
func (m *Manager) restorePrevious(inst *instance, runDir string, prev prevApply, resync bool) error {
	m.stopProcess(inst)
	var restoreErr error
	for name, content := range prev.files {
		path := filepath.Join(runDir, name)
		if content == nil {
			_ = os.Remove(path)
		} else if err := writeFileAtomic(path, content, 0o600); err != nil {
			restoreErr = err
		}
	}
	m.mu.Lock()
	if prev.req.Type == "" {
		delete(m.instances, inst.req.Type)
	}
	inst.req = prev.req
	inst.binDir = prev.binDir
	inst.bin = prev.bin
	inst.version = prev.version
	m.mu.Unlock()
	if resync {
		m.syncNft(false, localMeterScope)
	}
	if restoreErr != nil || !prev.req.Enabled || !prev.running {
		return restoreErr
	}
	if err := m.startProcess(inst); err != nil {
		return err
	}
	time.Sleep(startupProbeIn)
	if !m.state(prev.req.Type, false).Running {
		return fmt.Errorf("内核未运行: %s", lastLines(inst.logs, 5))
	}
	return nil
}

// readFiles returns the current contents of the files an apply is about to
// overwrite; nil marks a file that does not exist yet.
func readFiles(dir string, files []File) map[string][]byte {
	out := make(map[string][]byte, len(files))
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(dir, f.Name))
		if err != nil {
			out[f.Name] = nil
			continue
		}
		out[f.Name] = b
	}
	return out
}

func expandArgs(args []string, runDir, binDir string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		a = strings.ReplaceAll(a, "{RUN_DIR}", runDir)
		out[i] = strings.ReplaceAll(a, "{BIN_DIR}", binDir)
	}
	return out
}

func lastLines(r *logRing, n int) string {
	lines := r.tail(n)
	if len(lines) == 0 {
		return "无输出"
	}
	return strings.Join(lines, " | ")
}

func (m *Manager) setErr(inst *instance, err error) {
	m.mu.Lock()
	inst.err = err.Error()
	m.mu.Unlock()
	inst.logs.add("[flzx] " + err.Error())
}

func (m *Manager) startProcess(inst *instance) error {
	m.mu.Lock()
	req := inst.req
	runDir := m.runDir(req.Type)
	bin := inst.bin
	checkMeter := req.CounterScope != "" || m.needsMeterSync
	m.mu.Unlock()

	// Acknowledging the previous receipt does not install the new rules.
	// Use the same check for Apply, rollback, Restore and manual starts.
	if checkMeter && len(req.Ports) > 0 {
		if err := m.meter.verifyPorts(req.Ports); err != nil {
			err = fmt.Errorf("等待端口计量就绪: %w", err)
			m.recordNftErr(err, req.SnapshotCounters)
			return err
		}
	}
	p := newProcess(bin, expandArgs(req.Args, runDir, filepath.Dir(bin)), runDir, inst.logs)
	if req.TCPFilter != nil {
		p.filterConfig = &filterConfig{plan: req.TCPFilter, template: req.Files[0].Content}
	}
	if !allowUntrustedKernelForTest {
		p.verify = verifyRealmBinary
	}
	m.mu.Lock()
	inst.proc = p
	m.mu.Unlock()
	p.start()
	return nil
}

func (m *Manager) stopProcess(inst *instance) {
	m.mu.Lock()
	p := inst.proc
	inst.proc = nil
	m.mu.Unlock()
	if p != nil {
		p.stop()
	}
}

// Control handles start / stop / restart / remove for an applied kernel.
func (m *Manager) Control(kernelType, action string) (State, error) {
	m.applyMu.Lock()
	defer m.applyMu.Unlock()

	m.mu.Lock()
	inst := m.instances[kernelType]
	m.mu.Unlock()

	if action == "remove" {
		if inst != nil {
			m.stopProcess(inst)
			m.mu.Lock()
			delete(m.instances, kernelType)
			m.mu.Unlock()
		}
		if _, ok := adapters[kernelType]; ok {
			_ = os.RemoveAll(filepath.Join(m.baseDir, kernelType))
		}
		persistErr := m.persist()
		m.syncNft(false, localMeterScope)
		return m.state(kernelType, false), persistErr
	}
	if inst == nil {
		return State{Type: kernelType}, fmt.Errorf("内核 %s 未部署", kernelType)
	}

	switch action {
	case "stop":
		m.stopProcess(inst)
		m.mu.Lock()
		inst.req.Enabled = false
		m.mu.Unlock()
	case "start", "restart":
		req := inst.req
		wasEnabled := req.Enabled
		req.Enabled = true
		if err := req.validate(); err != nil {
			return m.state(kernelType, false), err
		}
		if err := verifyRealmBinary(inst.bin); err != nil {
			return m.state(kernelType, false), err
		}
		m.stopProcess(inst)
		m.mu.Lock()
		inst.req.Enabled = true
		inst.err = ""
		m.mu.Unlock()
		m.syncNft(false, localMeterScope)
		if err := m.startProcess(inst); err != nil {
			m.mu.Lock()
			inst.req.Enabled = wasEnabled
			m.mu.Unlock()
			return m.state(kernelType, false), err
		}
		time.Sleep(startupProbeIn)
	default:
		return State{}, fmt.Errorf("未知操作: %s", action)
	}
	err := m.persist()
	return m.state(kernelType, false), err
}

func (m *Manager) state(kernelType string, withLogs bool) State {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst := m.instances[kernelType]
	st := State{
		Type:           kernelType,
		NftSyncPending: m.nftSyncPending,
		NftError:       m.lastNftErr,
	}
	if inst == nil {
		return st
	}
	st.Enabled = inst.req.Enabled
	st.ConfigHash = inst.req.Hash
	st.Version = inst.version
	st.Error = inst.err
	if inst.proc != nil {
		running, pid, restarts, lastErr, startedAt := inst.proc.snapshot()
		st.Running = running
		st.TCPFilter = inst.proc.filterStats()
		st.Pid = pid
		st.StartedAt = startedAt
		st.Restarts = restarts
		if !running && st.Error == "" && lastErr != "" {
			st.Error = lastErr + ": " + lastLines(inst.logs, 3)
		}
	}
	if withLogs {
		st.Logs = inst.logs.tail(logRingSize)
	}
	return st
}

func (m *Manager) ConfirmReceipt(id string) error {
	m.applyMu.Lock()
	defer m.applyMu.Unlock()
	if err := m.meter.confirmReceipt(id); err != nil {
		return err
	}
	m.mu.Lock()
	if m.awaitingReceipt == id {
		m.awaitingReceipt = ""
	}
	m.mu.Unlock()
	return nil
}

// Do not let polling establish a non-zero initial baseline or retire the
// previous table generation while its receipt is in flight. Caller holds mu.
func (m *Manager) meterPending() bool {
	return m.nftSyncPending || m.awaitingReceipt != "" || m.needsMeterSync
}

// Status reports every kernel plus the nft traffic counters. logsFor selects
// one kernel whose recent output is included.
func (m *Manager) Status(logsFor string) Status {
	m.mu.Lock()
	types := make([]string, 0, len(m.instances))
	for t := range m.instances {
		types = append(types, t)
	}
	m.mu.Unlock()
	sort.Strings(types)

	out := Status{
		TCPFilterVersion: filterVersion(),
		Kernels:          make([]State, 0, len(types)),
	}
	for _, t := range types {
		out.Kernels = append(out.Kernels, m.state(t, t == logsFor))
	}
	m.mu.Lock()
	nftSyncPending := m.meterPending()
	lastNftErr := m.lastNftErr
	var ports []Port
	for _, inst := range m.instances {
		ports = append(ports, inst.req.Ports...)
	}
	m.mu.Unlock()
	if nftSyncPending || lastNftErr != "" {
		out.NftAvailable = false
		out.NftError = lastNftErr
		out.NftSyncPending = nftSyncPending
		return out
	}
	if len(ports) == 0 {
		if err := m.meter.available(); err != nil {
			out.NftError = nftUnavailableText(err)
		} else {
			out.NftAvailable = true
		}
		return out
	}
	counters, epoch, err := m.meter.read()
	m.mu.Lock()
	nftSyncPending = m.meterPending()
	lastNftErr = m.lastNftErr
	m.mu.Unlock()
	if nftSyncPending || lastNftErr != "" {
		out.NftAvailable = false
		out.NftError = lastNftErr
		out.NftSyncPending = nftSyncPending
		return out
	}
	if err != nil {
		out.NftError = err.Error()
		return out
	}
	out.NftAvailable = true
	out.Counters = counters
	out.Epoch = epoch
	return out
}

// Uninstall stops every kernel and removes the agent's nftables table.
func (m *Manager) Uninstall() error {
	m.Shutdown()
	if err := m.meter.removeTables(); err != nil {
		return err
	}
	m.mu.Lock()
	m.lastNftErr = ""
	m.nftSyncPending = false
	m.nftSnapshotPending = false
	m.awaitingReceipt = ""
	m.needsMeterSync = false
	m.mu.Unlock()
	return nil
}

// Shutdown stops every kernel process; persisted state is kept so the next
// agent start restores them.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	insts := make([]*instance, 0, len(m.instances))
	for _, inst := range m.instances {
		insts = append(insts, inst)
	}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, inst := range insts {
		wg.Add(1)
		go func(inst *instance) {
			defer wg.Done()
			m.stopProcess(inst)
		}(inst)
	}
	wg.Wait()
}

func detectVersion(bin string, args []string) string {
	if len(args) == 0 {
		return ""
	}
	cmd := exec.Command(bin, args...)
	cmd.Env = childProcessEnv()
	done := make(chan struct{})
	var out []byte
	go func() {
		out, _ = cmd.CombinedOutput()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-done
	}
	line := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	if len(line) > 100 {
		line = line[:100]
	}
	return line
}

func hashString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

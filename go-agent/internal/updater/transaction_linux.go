package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	binary   = "flzx-agent"
	previous = ".agent-previous"
	stage    = ".update-stage"
	restore  = ".update-restore"
	backup   = ".update-backup"
	journal  = ".update.json"
)

// The journal and all executable files live directly in the root-owned
// install directory. No paths are ever supplied by the agent.
type record struct {
	Status
	PreviousSHA string
	RestoreSHA  string
}

type manager struct {
	dir       string
	client    *http.Client
	restart   func() error
	preflight func(string, string) error
	timeout   time.Duration

	mu        sync.Mutex
	state     record
	confirm   chan chan error
	reloading bool
}

func (m *manager) path(name string) string { return filepath.Join(m.dir, name) }

func lock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func fileDigest(path string) string {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0022 != 0 || st.Size() <= 0 || st.Size() > maxBinary {
		return ""
	}
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (m *manager) syncDir() error {
	d, err := os.Open(m.dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func (m *manager) save(r record) error {
	f, err := os.CreateTemp(m.dir, ".update-journal-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = json.NewEncoder(f).Encode(r); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), m.path(journal)); err != nil {
		return err
	}
	return m.syncDir()
}

func (m *manager) status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state.Status
}

func (m *manager) load(version string) error {
	m.state = record{Status: Status{Mode: "script", Supported: versionPattern.MatchString(version), Version: version, Phase: "idle"}}
	b, err := os.ReadFile(m.path(journal))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || json.Unmarshal(b, &m.state) != nil {
		return errors.New("无法读取升级记录")
	}
	r := m.state
	switch r.Phase {
	case "checking", "restarting", "downloading", "verifying":
		l, err := lock(m.path(".update.lock"))
		if err != nil {
			return err
		}
		defer l.Close()
		m.finishFailure(r, "升级服务意外中断")
	default:
		if r.Version != version {
			return errors.New("升级记录与程序版本不符，请使用安装脚本修复")
		}
		if r.PreviousVersion != "" && (r.PreviousSHA == "" || fileDigest(m.path(previous)) != r.PreviousSHA) {
			m.state.PreviousVersion, m.state.PreviousSHA = "", ""
		}
	}
	return nil
}

func (m *manager) handle(req request) (Status, error) {
	if req.Command == "AgentUpdateStatus" {
		return m.status(), nil
	}
	if !jobPattern.MatchString(req.JobID) {
		return Status{}, errors.New("任务标识无效")
	}
	m.mu.Lock()
	if req.Command == "AgentUpdateConfirm" {
		c := m.confirm
		st := m.state
		m.mu.Unlock()
		if c == nil || st.Phase != "checking" || st.JobID != req.JobID || req.Version != st.TargetVersion {
			return Status{}, errors.New("没有匹配的待确认任务")
		}
		result := make(chan error, 1)
		select {
		case c <- result:
			// The socket has a deadline, but the daemon must reload even
			// if a slow fsync outlasts the caller.
			err := <-result
			return m.status(), err
		case <-time.After(time.Second):
			return Status{}, errors.New("任务已结束或确认超时")
		}
	}
	defer m.mu.Unlock()
	r := m.state
	if req.Command != "AgentUpdate" || !r.Supported || req.Version != r.Version || m.reloading {
		return Status{}, errors.New("当前版本不支持在线升级")
	}
	if req.JobID == r.JobID {
		return r.Status, nil
	}
	target := strings.TrimPrefix(req.Tag, "agent-")
	switch req.Action {
	case "upgrade":
		if !newer(target, r.Version) || !digestPattern.MatchString(req.InstallerSHA) {
			return Status{}, errors.New("目标版本或摘要无效")
		}
	case "rollback":
		if req.Tag != r.PreviousVersion || !newer(r.Version, req.Tag) || req.InstallerSHA != "" || !digestPattern.MatchString(r.PreviousSHA) {
			return Status{}, errors.New("没有匹配的回退版本")
		}
	default:
		return Status{}, errors.New("未知的更新操作")
	}
	l, err := lock(m.path(".update.lock"))
	if err != nil {
		return Status{}, errors.New("节点有更新任务正在执行")
	}
	r.JobID, r.TargetVersion, r.Phase, r.Message, r.RestoreSHA = req.JobID, target, "downloading", "", ""
	if req.Action == "rollback" {
		r.Phase = "verifying"
	}
	if err = m.save(r); err != nil {
		l.Close()
		return Status{}, errors.New("无法保存更新任务")
	}
	m.state = r
	go m.run(l, req, r)
	return r.Status, nil
}

func (m *manager) publish(r record) {
	m.mu.Lock()
	m.state = r
	m.mu.Unlock()
}

func (m *manager) run(l *os.File, req request, r record) {
	defer l.Close()
	defer os.Remove(m.path(stage))
	defer os.Remove(m.path(backup))
	os.Remove(m.path(stage))
	os.Remove(m.path(restore))
	os.Remove(m.path(backup))
	if err := m.prepare(req, &r); err != nil {
		m.finishFailure(r, err.Error())
		return
	}
	// Commit the recovery point before replacing anything. A crash on either
	// side of the rename can then be handled on the updater's next start.
	r.Phase = "restarting"
	if m.save(r) != nil || os.Rename(m.path(stage), m.path(binary)) != nil {
		// The old image is still in place. Do not interrupt live traffic.
		r.Phase = "failed"
		m.finishFailure(r, "程序替换失败")
		return
	}
	if m.syncDir() != nil {
		m.finishFailure(r, "无法持久化替换结果")
		return
	}
	m.publish(r)
	if m.restart() != nil {
		m.finishFailure(r, "新版本重启失败")
		return
	}
	r.Phase = "checking"
	c := make(chan chan error)
	m.mu.Lock()
	m.state, m.confirm = r, c
	m.mu.Unlock()
	timer := time.NewTimer(m.timeout)
	defer timer.Stop()
	var result chan error
	select {
	case result = <-c:
	case <-timer.C:
	}
	m.mu.Lock()
	m.confirm = nil
	m.mu.Unlock()
	if result == nil {
		m.finishFailure(r, "未在期限内收到主控健康确认")
		return
	}

	// Preserve just the last confirmed version. Explicit rollback consumes
	// its backup and cannot be used to toggle arbitrarily between releases.
	next := r
	if req.Action == "upgrade" {
		if os.Link(m.path(restore), m.path(backup)) != nil || os.Rename(m.path(backup), m.path(previous)) != nil {
			m.finishFailure(r, "保存回退版本失败")
			result <- errors.New("保存回退版本失败")
			return
		}
		next.PreviousVersion, next.PreviousSHA = r.Version, r.RestoreSHA
	} else {
		next.PreviousVersion, next.PreviousSHA = "", ""
	}
	next.Version, next.Phase, next.RestoreSHA = r.TargetVersion, "succeeded", ""
	if m.save(next) != nil {
		m.finishFailure(r, "写入升级结果失败")
		result <- errors.New("写入升级结果失败")
		return
	}
	os.Remove(m.path(restore))
	if req.Action == "rollback" {
		os.Remove(m.path(previous))
	}
	m.mu.Lock()
	m.state = next
	m.reloading = true
	m.mu.Unlock()
	result <- nil
}

func (m *manager) prepare(req request, r *record) error {
	start := time.Now()
	if req.Action == "rollback" {
		if fileDigest(m.path(previous)) != r.PreviousSHA || os.Link(m.path(previous), m.path(stage)) != nil {
			return errors.New("回退文件已丢失或校验失败")
		}
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		err := stageRelease(ctx, m.client, req, m.path(stage), func() {
			r.Phase = "verifying"
			m.publish(*r)
		})
		if err != nil {
			return err
		}
	}
	if err := m.preflight(m.path(stage), r.TargetVersion); err != nil {
		return err
	}
	r.RestoreSHA = fileDigest(m.path(binary))
	if r.RestoreSHA == "" || os.Link(m.path(binary), m.path(restore)) != nil {
		return errors.New("备份当前程序失败")
	}
	// Even a local rollback must let the agent send its acceptance first.
	if delay := time.Second - time.Since(start); delay > 0 {
		time.Sleep(delay)
	}
	return nil
}

func (m *manager) finishFailure(r record, message string) {
	if r.Phase == "restarting" || r.Phase == "checking" {
		// A second crash can occur after restoring the path but before
		// persisting the terminal state. Recovery must be idempotent.
		restored := fileDigest(m.path(binary)) == r.RestoreSHA
		if !restored && digestPattern.MatchString(r.RestoreSHA) && fileDigest(m.path(restore)) == r.RestoreSHA {
			restored = os.Rename(m.path(restore), m.path(binary)) == nil
		}
		if !digestPattern.MatchString(r.RestoreSHA) || !restored || m.syncDir() != nil || m.restart() != nil {
			r.Phase, r.Message, r.Supported = "failed", message+"，自动恢复失败，请手动检查节点", false
		} else {
			r.Phase, r.Message = "rolled_back", message+"，已恢复原程序"
		}
	} else {
		r.Phase, r.Message = "failed", message
		os.Remove(m.path(restore))
	}
	if r.PreviousVersion != "" && fileDigest(m.path(previous)) != r.PreviousSHA {
		r.PreviousVersion, r.PreviousSHA = "", ""
	}
	if err := m.save(r); err != nil {
		log.Printf("保存更新失败状态异常: %v", err)
	}
	m.publish(r)
}

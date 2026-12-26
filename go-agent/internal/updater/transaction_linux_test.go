package updater

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// All test executables, sockets, backups and locks are below t.TempDir.
// Never invoke a host service manager or make external network requests.
func testAgent(version string) string {
	return fmt.Sprintf("#!/bin/sh\ncase \"$1\" in\n-V) echo 'flzx-agent %s (test)' ;;\n-check-config) test \"$(cat \"$2\")\" = private ;;\n*) exit 1 ;;\nesac\n", version)
}

func testManager(t *testing.T) (*manager, request) {
	t.Helper()
	req, _, client := fixture(testAgent("1.10.0"))
	m := &manager{dir: t.TempDir(), timeout: 4 * time.Second, preflight: preflight, client: client}
	m.restart = func() error { return exec.Command(m.path(binary), "-V").Run() }
	for key, value := range map[string]string{binary: testAgent(req.Version), "config.json": "private", "meter.json": "counter", "rules.json": "rules"} {
		if err := os.WriteFile(m.path(key), []byte(value), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.load(req.Version); err != nil {
		t.Fatal(err)
	}
	return m, req
}

func waitPhase(t *testing.T, m *manager, phase string) Status {
	t.Helper()
	for until := time.Now().Add(6 * time.Second); time.Now().Before(until); {
		st := m.status()
		if st.Phase == phase {
			return st
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("wanted %s, got %+v", phase, m.status())
	return Status{}
}

func TestLinuxUpdateAndRollback(t *testing.T) {
	m, req := testManager(t)
	ln, err := m.listen(uint32(os.Getgid()))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.AcceptUnix()
			if err != nil {
				return
			}
			m.serveOne(c, uint32(os.Getuid()))
		}
	}()
	query := func(version, command string, data any) Status {
		t.Helper()
		st, err := Query(m.dir, version, false, command, data)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	if st := query(req.Version, "AgentUpdateStatus", nil); !st.Supported || st.Mode != "script" {
		t.Fatal(st)
	}
	for i := 0; i < 2; i++ {
		target := strings.TrimPrefix(req.Tag, "agent-")
		started := query(req.Version, "AgentUpdate", req)
		if started.JobID != req.JobID || started.TargetVersion != target {
			t.Fatal(started)
		}
		duplicate := req
		duplicate.JobID = strings.Repeat("d", 32)
		if _, err := m.handle(duplicate); err == nil {
			t.Fatal("overlapping request accepted")
		}
		waitPhase(t, m, "checking")
		if fileDigest(m.path(binary)) != digest(testAgent(target)) {
			t.Fatal("wrong version")
		}
		if _, err := m.handle(request{Command: "AgentUpdateConfirm", JobID: req.JobID, Version: req.Version}); err == nil {
			t.Fatal("old agent confirmed update")
		}
		st := query(target, "AgentUpdateConfirm", map[string]string{"jobId": req.JobID})
		if st.Phase != "succeeded" || st.Version != target || st.JobID != req.JobID || st.TargetVersion != target {
			t.Fatal(st)
		}
		loaded := &manager{dir: m.dir}
		if err := loaded.load(target); err != nil || loaded.status() != st {
			t.Fatalf("persisted result: %+v %v", loaded.status(), err)
		}
		if i == 0 {
			// Simulate the updater's exec after its confirmation reply.
			m.mu.Lock()
			m.reloading = false
			m.mu.Unlock()
			if st.PreviousVersion != req.Version {
				t.Fatal("missing rollback point")
			}
			req = request{Command: "AgentUpdate", Version: target, Action: "rollback", Tag: st.PreviousVersion, JobID: strings.Repeat("b", 32)}
		} else if st.PreviousVersion != "" {
			t.Fatal("rollback did not consume backup")
		}
	}
	for k, v := range map[string]string{"config.json": "private", "meter.json": "counter", "rules.json": "rules"} {
		if fileDigest(m.path(k)) != digest(v) {
			t.Fatalf("changed %s", k)
		}
	}
}

func TestLinuxFailurePaths(t *testing.T) {
	for _, mode := range []string{"restart", "timeout", "preflight", "digest", "interrupted", "lock", "forged-backup"} {
		t.Run(mode, func(t *testing.T) {
			m, req := testManager(t)
			var calls atomic.Int32
			m.restart = func() error {
				if calls.Add(1) == 1 && mode == "restart" {
					return errors.New("simulated restart failure")
				}
				return nil
			}
			switch mode {
			case "interrupted":
				r := m.state
				r.Phase = "restarting"
				r.RestoreSHA = fileDigest(m.path(binary))
				if m.save(r) != nil || os.Rename(m.path(binary), m.path(restore)) != nil || os.WriteFile(m.path(binary), []byte("broken"), 0700) != nil {
					t.Fatal("setup failed")
				}
				if err := m.load("1.10.0"); err != nil {
					t.Fatal(err)
				}
			case "lock":
				l, err := lock(m.path(".update.lock"))
				if err != nil {
					t.Fatal(err)
				}
				defer l.Close()
				if _, err := m.handle(req); err == nil {
					t.Fatal("installer lock ignored")
				}
				return
			case "forged-backup":
				req.Action, req.Tag, req.InstallerSHA = "rollback", "1.0.0", ""
				if _, err := m.handle(req); err == nil {
					t.Fatal("unavailable backup accepted")
				}
				return
			case "timeout":
				m.timeout = 50 * time.Millisecond
			case "preflight":
				os.Remove(m.path("config.json"))
			case "digest":
				req.InstallerSHA = digest("wrong")
			}
			if mode != "interrupted" {
				if _, err := m.handle(req); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "preflight" || mode == "digest" {
				waitPhase(t, m, "failed")
				if calls.Load() != 0 {
					t.Fatal("restarted before validation")
				}
			} else {
				waitPhase(t, m, "rolled_back")
				if mode != "interrupted" && calls.Load() != 2 {
					t.Fatal("missing fallback restart")
				}
			}
			if fileDigest(m.path(binary)) != digest(testAgent("1.9.0")) {
				t.Fatal("original binary lost")
			}
		})
	}
}

func TestLinuxSocketCredentials(t *testing.T) {
	m, _ := testManager(t)
	ln, err := m.listen(uint32(os.Getgid()))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	c, err := net.Dial("unix", m.path(socket))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	peer, err := ln.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if allowedPeer(peer, uint32(os.Getuid()+1)) || !allowedPeer(peer, uint32(os.Getuid())) {
		t.Fatal("invalid UID check")
	}
}

func TestLinuxSecondInterruption(t *testing.T) {
	m, req := testManager(t)
	r := m.state
	r.RestoreSHA = fileDigest(m.path(binary))
	r.Phase = "restarting"
	if err := m.save(r); err != nil {
		t.Fatal(err)
	}
	// The first recovery has already renamed the backup to the live path.
	if err := m.load(req.Version); err != nil {
		t.Fatal(err)
	}
	if st := m.status(); !st.Supported || st.Phase != "rolled_back" || st.Version != req.Version {
		t.Fatal(st)
	}
}

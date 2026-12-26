package updater

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const installDir = "/etc/flzx-agent"

func preflight(path, version string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	v, err := exec.CommandContext(ctx, path, "-V").Output()
	if err != nil || !strings.HasPrefix(string(v), binary+" "+version+" (") {
		return errors.New("已下载程序的版本或架构不符")
	}
	if exec.CommandContext(ctx, path, "-check-config", filepath.Join(filepath.Dir(path), "config.json")).Run() != nil {
		return errors.New("新版本配置预检失败")
	}
	return nil
}

func restartAgent() error {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if _, err := os.Stat("/run/systemd/system"); err == nil {
		return exec.CommandContext(ctx, "systemctl", "restart", "flzx-agent.service").Run()
	}
	return exec.CommandContext(ctx, "rc-service", "flzx-agent", "restart").Run()
}

func allowedPeer(c *net.UnixConn, uid uint32) bool {
	raw, err := c.SyscallConn()
	if err != nil {
		return false
	}
	var peer *unix.Ucred
	err = raw.Control(func(fd uintptr) {
		peer, _ = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	})
	return err == nil && peer != nil && peer.Uid == uid
}

func (m *manager) serveOne(c *net.UnixConn, uid uint32) bool {
	defer c.Close()
	if !allowedPeer(c, uid) {
		return false
	}
	_ = c.SetDeadline(time.Now().Add(4 * time.Second))
	line, err := bufio.NewReaderSize(c, 1024).ReadSlice('\n')
	if err != nil {
		return false
	}
	req, err := decodeRequest(line)
	if err != nil {
		return false
	}
	st, err := m.handle(req)
	resp := reply{Status: st}
	if err != nil {
		resp.Error = err.Error()
	}
	_ = json.NewEncoder(c).Encode(resp)
	return err == nil && req.Command == "AgentUpdateConfirm" && st.Phase == "succeeded"
}

func (m *manager) listen(gid uint32) (*net.UnixListener, error) {
	path := m.path(socket)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if os.Chown(path, -1, int(gid)) != nil || os.Chmod(path, 0660) != nil {
		listener.Close()
		return nil, errors.New("无法设置本地更新通道权限")
	}
	return listener, nil
}

func Run(version string, uid, gid uint32) error {
	for _, path := range []string{installDir, filepath.Join(installDir, binary)} {
		fi, err := os.Lstat(path)
		if err != nil || fi.Sys().(*syscall.Stat_t).Uid != 0 || fi.Mode().Perm()&0022 != 0 ||
			(path == installDir && !fi.IsDir()) || (path != installDir && !fi.Mode().IsRegular()) {
			return errors.New("更新服务要求 root 管理的安装目录和程序")
		}
	}
	unix.Umask(0077)
	m := &manager{dir: installDir, client: githubReleaseClient(), timeout: 120 * time.Second, restart: restartAgent, preflight: preflight}
	singleton, err := lock(m.path(".updater.lock"))
	if err != nil {
		return fmt.Errorf("无法独占更新服务: %w", err)
	}
	defer singleton.Close()
	if err = m.load(version); err != nil {
		return err
	}
	// Reload the updater itself from the confirmed binary. This also handles
	// recovery on boot when the restored version is different from this one.
	reload := func() error {
		exe := m.path(binary)
		return syscall.Exec(exe, []string{exe, "-updater"}, os.Environ())
	}
	if st := m.status(); st.Version != version && st.Phase == "rolled_back" {
		return reload()
	}
	ln, err := m.listen(gid)
	if err != nil {
		return err
	}
	defer ln.Close()
	slots := make(chan struct{}, 8)
	for {
		conn, err := ln.AcceptUnix()
		if err != nil {
			return err
		}
		select {
		case slots <- struct{}{}:
			go func() {
				defer func() { <-slots }()
				if m.serveOne(conn, uid) {
					// The listening descriptor is close-on-exec. Closing it here would
					// race the accept loop returning from main before exec.
					if err := reload(); err != nil {
						os.Exit(1)
					}
				}
			}()
		default:
			conn.Close()
		}
	}
}

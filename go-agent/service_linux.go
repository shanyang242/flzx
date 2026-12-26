package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"

	"flzx-agent/internal/agent"
	"flzx-agent/internal/kernel"
	"flzx-agent/internal/updater"
	"golang.org/x/sys/unix"
)

const serviceDir = "/etc/flzx-agent"

func runUpdater() error {
	if agent.InContainer() || os.Geteuid() != 0 {
		return errors.New("仅脚本安装的宿主机服务可运行更新程序")
	}
	id, err := serviceID("agent")
	if err != nil {
		return err
	}
	return updater.Run(version, id.Uid, id.Gid)
}

func serviceID(name string) (*syscall.Credential, error) {
	u, err := user.Lookup("flzx-" + name)
	if err != nil {
		return nil, fmt.Errorf("请使用安装脚本创建服务账户: %w", err)
	}
	uid, e1 := strconv.ParseUint(u.Uid, 10, 32)
	gid, e2 := strconv.ParseUint(u.Gid, 10, 32)
	if e1 != nil || e2 != nil || uid == 0 || gid == 0 {
		return nil, errors.New("非法服务账户")
	}
	return &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}, nil
}

func checkRole(id *syscall.Credential, meter bool) error {
	var caps [2]unix.CapUserData
	h := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	if err := unix.Capget(&h, &caps[0]); err != nil {
		return err
	}
	var want uint32
	if meter {
		want = 1 << unix.CAP_NET_ADMIN
	}
	groups, err := os.Getgroups()
	if err != nil || len(groups) != 0 || os.Getuid() != int(id.Uid) || os.Geteuid() != int(id.Uid) || os.Getegid() != int(id.Gid) ||
		caps[0].Effective != want || caps[0].Permitted != want || caps[0].Inheritable & ^want != 0 || caps[1] != (unix.CapUserData{}) {
		return errors.New("服务账户或能力集不符合要求，拒绝启动")
	}
	return nil
}

func privatePair() (*os.File, *os.File, error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	return os.NewFile(uintptr(fds[0]), "parent"), os.NewFile(uintptr(fds[1]), "child"), nil
}
func consumeSocket(f *os.File) (net.Conn, error) {
	if f == nil {
		return nil, errors.New("缺少组件通道")
	}
	defer f.Close()
	return net.FileConn(f)
}

func startWorker(exe, role string, id *syscall.Credential, files ...*os.File) (*exec.Cmd, error) {
	cmd := exec.Command(exe, "-role", role)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "GODEBUG=disablethp=1", "FLZX_KERNEL_DIR=" + serviceDir + "/realm-state"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: id}
	if role == "meter" {
		cmd.SysProcAttr.AmbientCaps = []uintptr{unix.CAP_NET_ADMIN}
	}
	cmd.ExtraFiles = files
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	err := cmd.Start()
	for _, f := range files {
		f.Close()
	}
	if err != nil {
		return nil, fmt.Errorf("启动 %s 失败，请检查账户及计费 NET_ADMIN 权限: %w", role, err)
	}
	return cmd, nil
}

// Migrate the last applied configuration and the counter epoch once, before
// handing a new directory to its service account. Never traverse a directory
// already owned by that account as root.
func provisionState(dir, legacy string, id *syscall.Credential) error {
	if info, err := os.Lstat(dir); err == nil {
		st := info.Sys().(*syscall.Stat_t)
		if !info.IsDir() || st.Uid != id.Uid || st.Gid != id.Gid || info.Mode().Perm() != 0700 {
			return fmt.Errorf("请检查 %s 的属主和权限", dir)
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	tmp, err := os.MkdirTemp(".", ".state-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	src := filepath.Join("kernels", legacy)
	if b, err := os.ReadFile(src); err == nil {
		path := filepath.Join(tmp, legacy)
		if err = os.WriteFile(path, b, 0600); err != nil {
			return err
		}
		if err = os.Chown(path, int(id.Uid), int(id.Gid)); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if err = os.Chown(tmp, int(id.Uid), int(id.Gid)); err != nil {
		return err
	}
	return os.Rename(tmp, dir)
}

func prepareFiles(a, r, m *syscall.Credential) error {
	info, err := os.Lstat(".")
	if err != nil || info.Sys().(*syscall.Stat_t).Uid != 0 || info.Mode().Perm()&0022 != 0 {
		return errors.New("安装目录须由 root 管理且其他用户不可写")
	}
	if err = os.Chmod(".", 0755); err != nil {
		return err
	}
	if _, err = os.Lstat(".uninstalled"); os.IsNotExist(err) {
		if err = os.WriteFile(".uninstalled", nil, 0600); err != nil {
			return err
		}
	}
	var marker unix.Stat_t
	if err = unix.Lstat(".uninstalled", &marker); err != nil || marker.Mode&unix.S_IFMT != unix.S_IFREG || marker.Nlink != 1 {
		return errors.New("非法停用标记")
	}
	if marker.Size > 0 {
		return nil
	}
	if err = os.Chmod(".uninstalled", 0600); err != nil {
		return err
	}
	if err = os.Chown(".uninstalled", int(a.Uid), int(a.Gid)); err != nil {
		return err
	}
	if err = ApplyEnvConfig("config.json"); err != nil {
		return err
	}
	var st unix.Stat_t
	if err = unix.Lstat("config.json", &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Uid != 0 {
		return errors.New("请检查 root 管理的 config.json")
	}
	if err = os.Chown("config.json", 0, int(a.Gid)); err != nil {
		return err
	}
	if err = os.Chmod("config.json", 0640); err != nil {
		return err
	}
	if err = provisionState("realm-state", "state.json", r); err != nil {
		return err
	}
	return provisionState("meter-state", "nft.json", m)
}

func startService(role string) (bool, error) {
	if err := os.Chdir(serviceDir); err != nil {
		return true, err
	}
	exe, err := os.Executable()
	if err != nil {
		return true, err
	}
	// Re-exec once so every Go thread inherits NoNewPrivileges, including
	// under OpenRC and Docker. systemd already sets it before exec.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	nnp, err := unix.PrctlRetInt(unix.PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0)
	if err != nil {
		return true, err
	}
	if nnp != 1 {
		if err = unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
			return true, err
		}
		return true, syscall.Exec(exe, os.Args, os.Environ())
	}
	if role != "" {
		if role != "realm" && role != "meter" {
			return true, errors.New("未知服务角色")
		}
		id, err := serviceID(role)
		if err != nil {
			return true, err
		}
		if err = checkRole(id, role == "meter"); err != nil {
			return true, err
		}
		parent, err := consumeSocket(os.NewFile(3, "command"))
		if err != nil {
			return true, err
		}
		if role == "meter" {
			return true, kernel.ServeMeter(parent, "meter-state")
		}
		meter, err := consumeSocket(os.NewFile(4, "meter"))
		if err != nil {
			return true, err
		}
		bin := serviceDir + "/bin/realm"
		if exe == "/usr/local/bin/flzx-agent" {
			bin = "/usr/local/share/flzx-agent/realm"
		}
		return true, kernel.ServeKernel(parent, meter, bin)
	}
	if os.Geteuid() != 0 {
		return true, errors.New("请通过宿主机服务启动隔离组件")
	}
	a, err := serviceID("agent")
	if err != nil {
		return true, err
	}
	r, err := serviceID("realm")
	if err != nil {
		return true, err
	}
	m, err := serviceID("meter")
	if err != nil {
		return true, err
	}
	if a.Uid == r.Uid || a.Uid == m.Uid || m.Uid == r.Uid || a.Gid == r.Gid || a.Gid == m.Gid || m.Gid == r.Gid {
		return true, errors.New("服务账户和组必须相互独立")
	}
	agent.ServiceStateDir = serviceDir
	if err = prepareFiles(a, r, m); err != nil {
		return true, err
	}
	revoked := agent.AgentUninstalled()
	var commands *os.File
	var workers []*exec.Cmd
	if !revoked {
		client, worker, err := privatePair()
		if err != nil {
			return true, err
		}
		metering, helper, err := privatePair()
		if err != nil {
			return true, err
		}
		meter, err := startWorker(exe, "meter", m, helper)
		if err != nil {
			return true, err
		}
		realm, err := startWorker(exe, "realm", r, worker, metering)
		if err != nil {
			return true, err
		}
		commands = client
		workers = []*exec.Cmd{meter, realm}
	}
	// Set*id uses the Linux all-thread syscalls in the static Go build.
	if err = syscall.Setgroups(nil); err != nil {
		return true, err
	}
	if err = syscall.Setgid(int(a.Gid)); err != nil {
		return true, err
	}
	if err = syscall.Setuid(int(a.Uid)); err != nil {
		return true, err
	}
	if err = checkRole(a, false); err != nil {
		return true, err
	}
	if revoked {
		idleAfterUninstall()
		return true, nil
	}
	conn, err := consumeSocket(commands)
	if err != nil {
		return true, err
	}
	if err = kernel.ConnectWorker(conn); err != nil {
		return true, err
	}
	for _, w := range workers {
		go func() {
			_ = w.Wait()
			if !stopping.Load() && !agent.AgentUninstalled() {
				fmt.Fprintln(os.Stderr, "隔离组件退出，停止节点")
				os.Exit(1)
			}
		}()
	}
	return false, nil
}

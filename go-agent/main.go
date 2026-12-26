package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"runtime"
	"sync/atomic"
	"syscall"

	"flzx-agent/internal/agent"
	"flzx-agent/internal/kernel"
)

var stopping atomic.Bool

func main() {
	log.SetFlags(log.LstdFlags | log.Lshortfile | log.Lmicroseconds)

	var printVersion bool
	flag.BoolVar(&printVersion, "V", false, "print version")
	checkConfig := flag.String("check-config", "", "validate a config file and exit without starting services")
	role := flag.String("role", "", "internal service role")
	updateService := flag.Bool("updater", false, "run the local script-install update service")
	flag.Parse()

	if *updateService {
		if err := runUpdater(); err != nil {
			log.Fatal(err)
		}
		return
	}

	if printVersion {
		fmt.Fprintf(os.Stdout, "flzx-agent %s (%s %s/%s)\n",
			version, runtime.Version(), runtime.GOOS, runtime.GOARCH)
		os.Exit(0)
	}

	if *checkConfig != "" {
		cfg, err := LoadConfig(*checkConfig)
		if err != nil || cfg.Secret == "" {
			fmt.Fprintln(os.Stderr, "配置预检失败，请检查 JSON、节点密钥及 HTTPS/WSS 面板地址。")
			os.Exit(1)
		}
		return
	}
	if err := disableCoreDumps(); err != nil {
		fmt.Printf("⚠️ 关闭 core dump 失败: %v\n", err)
	}
	if done, err := startService(*role); err != nil {
		log.Fatal("节点权限隔离启动失败: ", err)
	} else if done {
		return
	}
	if removed, freed := removeCoreDumps("."); removed > 0 {
		fmt.Printf("🧹 已清理 %d 个 core dump 文件，释放 %.1f MB\n", removed, float64(freed)/(1<<20))
	}

	// Before the container env recreates config.json and reconnects.
	if agent.AgentUninstalled() {
		idleAfterUninstall()
	}

	if agent.ServiceStateDir == "" {
		if err := ApplyEnvConfig("config.json"); err != nil {
			fmt.Printf("❌ 写入环境变量配置失败: %v\n", err)
			os.Exit(1)
		}
	}
	config, err := LoadConfig("config.json")
	if err != nil {
		fmt.Printf("❌ 配置加载失败: %v\n", err)
		fmt.Println("请检查 config.json；Docker / Docker Compose 安装请检查面板后端地址和 FLZX_AGENT_ADDR 环境变量")
		os.Exit(1)
	}

	fmt.Printf("✅ 配置加载成功 - addr: %s\n", config.Addr)

	distro := agent.DetectDistro()
	if agent.InContainer() {
		distro = "docker" // the image's base OS says nothing about the host
	}
	fullVersion := fmt.Sprintf("%s (%s/%s)", version, distro, runtime.GOARCH)

	reporter := agent.StartWebSocketReporter(config.Addr, config.Secret, fullVersion)
	go kernel.Active().Restore()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig

	stopping.Store(true)
	reporter.Stop()
	kernel.Active().Shutdown()
}

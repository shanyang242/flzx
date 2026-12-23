// Command flzx-tcp-filter runs a single standalone FLZX TCP filter.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"flzx-agent/internal/tcpfilter"
)

func main() {
	var cfg tcpfilter.Config
	flag.StringVar(&cfg.Listen, "listen", "127.0.0.1:0", "TCP 监听 IP:端口，0 表示自动分配端口")
	flag.StringVar(&cfg.Upstream, "upstream", "", "本机上游 IP:端口，必填，仅支持回环地址")
	flag.BoolVar(&cfg.Block.HTTP, "block-http", false, "屏蔽常见明文 HTTP 请求")
	flag.BoolVar(&cfg.Block.TLS, "block-tls", false, "屏蔽 TLS 握手，包括 HTTPS")
	flag.BoolVar(&cfg.Block.SOCKS, "block-socks", false, "屏蔽 SOCKS4/5 握手")
	flag.BoolVar(&cfg.ServerFirst, "server-first", false, "允许上游先发送欢迎消息")
	flag.BoolVar(&cfg.SendProxyV1, "send-proxy-v1", false, "向支持 PROXY Protocol v1 的本机上游发送客户端地址")
	flag.BoolVar(&cfg.RealmIPHash, "realm-ip-hash", false, "保留 Realm 2.9.6 等权 IP 哈希分流，需要 IPv4 回环上游")
	flag.DurationVar(&cfg.InspectTimeout, "inspect-timeout", 0, "整个协议识别的超时，默认 5s")
	flag.DurationVar(&cfg.DialTimeout, "dial-timeout", 0, "连接本机上游的超时，默认 3s")
	flag.IntVar(&cfg.MaxConnections, "max-connections", 0, "并发连接上限，默认 1024，另受缓冲预算限制")
	socketKiB := flag.Int("socket-buffer-kib", tcpfilter.DefaultSocketBuffer>>10, "每个 TCP 套接字的单向缓冲区大小（KiB）")
	budgetMiB := flag.Int64("buffer-budget-mib", tcpfilter.DefaultBufferBudget>>20, "过滤器连接的缓冲区总预算（MiB）")
	flag.Parse()
	if flag.NArg() != 0 {
		log.Fatal("FLZX TCP 过滤器不接受位置参数，请使用 -help 查看用法")
	}
	if *socketKiB < 8 || *socketKiB > 4096 || *budgetMiB < 1 || *budgetMiB > 1<<20 {
		log.Fatal("FLZX TCP 过滤器要求单向缓冲区 8–4096 KiB，总预算 1–1048576 MiB")
	}
	cfg.SocketBufferBytes = *socketKiB << 10
	cfg.Budget = tcpfilter.NewBufferBudget(*budgetMiB << 20)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv, err := tcpfilter.Start(ctx, cfg)
	if err != nil {
		log.Fatal("FLZX TCP 过滤器启动失败：", err)
	}
	log.Printf("FLZX TCP 过滤器已监听 %s，上游 %s，IP 哈希 %t，最多 %d 个并发连接",
		srv.Addr(), cfg.Upstream, cfg.RealmIPHash, srv.Capacity())
	err = srv.Wait()
	if encodeErr := json.NewEncoder(os.Stdout).Encode(srv.Stats()); encodeErr != nil {
		log.Print("FLZX TCP 过滤器统计输出失败：", encodeErr)
	}
	if err != nil {
		log.Fatal("FLZX TCP 过滤器退出：", err)
	}
}

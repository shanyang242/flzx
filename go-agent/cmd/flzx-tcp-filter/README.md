# FLZX 独立 TCP 协议过滤器

这是供本机验证的独立命令。面板的[协议屏蔽](../../../doc/guide/servers.md#屏蔽协议)由 Linux Agent 直接调用同一个 Go 包，无需额外部署此命令。

## 本机试跑

在 `go-agent` 目录执行。测试会自动启动临时回环监听，无需安装 Realm。

```sh
go test ./internal/tcpfilter -count=1
```

手动试跑时，先在 `127.0.0.1:28080` 准备一个测试服务。下面的命令只在本机监听，屏蔽明文 HTTP 和 SOCKS，允许 TLS 通过。

```sh
go run ./cmd/flzx-tcp-filter -listen 127.0.0.1:18080 -upstream 127.0.0.1:28080 -block-http -block-socks
```

按 Ctrl+C 停止。命令在标准输出打印该次运行的 JSON 统计，不记录请求内容。上游必须是固定的回环 IP 和端口，且端口须与入口不同。省略 `-listen` 时系统会在 `127.0.0.1` 上分配临时端口。

| 参数 | 行为 |
| --- | --- |
| `-block-http` | 识别 GET、POST、PUT、DELETE、HEAD、OPTIONS、PATCH、CONNECT、TRACE 加空格，以及明文 HTTP/2 连接前言 |
| `-block-tls` | 识别 TLS ClientHello 开头，会影响正常 HTTPS。不会解密流量 |
| `-block-socks` | 识别 SOCKS4/4a CONNECT、BIND 请求头和 SOCKS5 方法协商 |
| `-inspect-timeout` | 默认 5 秒，整个识别过程共用同一截止时间，无法及时判定就断开 |
| `-dial-timeout` | 连接本机上游的超时，默认 3 秒 |
| `-max-connections` | 每个监听器的连接上限，默认 1024。开启缓冲预算后两项取较小值 |
| `-socket-buffer-kib` | 过滤器两端各自的单向 TCP 缓冲申请值，默认 128 KiB，可设 8–4096 KiB |
| `-buffer-budget-mib` | 过滤器缓冲总预算，默认 256 MiB。按默认单向缓冲值最多同时接收 227 个连接 |
| `-server-first` | 允许服务端先发欢迎消息。此时会提前连接上游，客户端数据仍须通过检查 |
| `-send-proxy-v1` | 用实际 TCP 连接地址生成 PROXY v1 头。仅对已启用对应接收功能的本机上游开启 |
| `-realm-ip-hash` | 为 FLZX 的多目标等权 IP 哈希规则保留分流结果。需使用 IPv4 回环上游 |

默认先检查客户端数据，命中时不连接上游。只检查每条连接的开头，最多缓存 257 字节，支持跨多次读取判定。放行后原样转发已读数据，再双向中继。特征匹配可能误判或漏判，无法识别加密内容中的协议或连接中途切换的协议。

## Realm IP 哈希

[Realm 2.9.6](https://github.com/zhboner/realm/blob/v2.9.6/realm_core/src/tcp/middle.rs) 先根据 TCP 连接对端选择目标，之后才读取 PROXY 头。请给使用 `iphash` 的入口设置 `Config.RealmIPHash` 或命令行开关。下面的示例假定 Realm 在 `127.0.0.1:28080` 监听并已设置 `accept_proxy = true`。

```sh
go run ./cmd/flzx-tcp-filter -listen 127.0.0.1:18080 -upstream 127.0.0.1:28080 -block-socks -realm-ip-hash -send-proxy-v1
```

过滤器按客户端 IP 查找 [Realm 哈希环](../../internal/tcpfilter/realm_iphash.go)上的区间，用同一区间的 `127.77.x.x` 地址连接本机 Realm。整个进程只需一张固定表，无需按客户保存状态。入口可用 IPv4、IPv6 或双栈。上游必须能接受来自该回环地址段的 TCP 连接。无法绑定选定地址时连接失败，不降级为固定源地址。

该模式针对 FLZX 生成的等权目标列表和 Realm 2.9.6。自定义权重不适用。升级 Realm 时需重新对比直连和经过过滤器的选路。PROXY 头仍使用真实连接地址，需要传递真实来源时另外启用 `-send-proxy-v1`。不要把回环地址当作客户端身份。

## 内存和并发

Linux 在监听和连接前设置收发缓冲上限，并把每次中继的数据块限制在 64 KiB。每个新连接提前预留 `8 × 单向缓冲申请值 + 2 × 64 KiB`，覆盖两端收发缓冲按 Linux 双倍记账和两个方向的中继块。默认每条连接预留 1,152 KiB。预算不足时只拒绝新连接，拦截、出错和关闭都会归还额度。

同进程内的监听器默认共享一份预算，也可以将同一个 `tcpfilter.NewBufferBudget(字节数)` 传给多份 `Config.Budget`。独立进程分别计数。用 `Capacity()` 查询独占预算时的连接上限，用 `Stats().ReservedBytes`、`BufferLimited` 和 `OverLimit` 区分当前预留量、预算拒绝数和连接数拒绝量。

预算只覆盖过滤器管理的缓冲。Realm、客户端、目标服务和其他进程的套接字仍按各自的系统设置分配。给节点规划内存时，需要另外预留这些开销。

### 独立网络的压测配置

在拥有**独立网络命名空间**的测试环境中，过滤器与 Realm 共用回环网络。下列配置将该命名空间内 TCP 自动调优的收发上限设为 1 MiB。只在专用网络中使用，并按真实带宽和往返时间调整。高延迟线路可能需要更大的窗口。

```yaml
sysctls:
  net.ipv4.tcp_rmem: "4096 131072 1048576"
  net.ipv4.tcp_wmem: "4096 16384 1048576"
```

此配置不会由过滤器自动执行。现有 Agent 使用宿主网络时不要套用此片段或改动宿主机全局参数。仅限过滤器缓冲无法约束 Realm 到目标这一段的内存，宿主网络环境需另行核算承载量。

## Agent 接入

- 每个需要过滤的 TCP 入口调用一次 [tcpfilter.Start](../../internal/tcpfilter/server.go)，传入上下文和 `Config`。可在同一进程中管理多个监听器。启动失败应保留原配置或回滚端口变更。
- 用 `Policy.Enabled()` 判断是否需要过滤。三项全关时保留 Realm 直连，`Start` 和 `UpdatePolicy` 均返回 `ErrDisabled`，不会创建透明中继或擅自切换端口。运行中更新为非空策略只影响之后接受的连接。
- `Stats()` 返回每个监听器的连接和拦截计数。取消上下文后用 `Wait()` 等待退出，或调用 `Close()` 停止监听并关闭存量连接。统计不参与流量计费。
- [Agent 内核管理器](../../internal/kernel/filter.go)在启动时为每个过滤入口分配回环端口并验证所属进程。UDP 保持原监听配置，计费只使用原入口。开启接收 PROXY 的规则通过 `Config.AcceptProxy` 保留一个 TCP v1/v2 头，再检查后续业务数据。面板修改开关时会重载整个转发配置。

# 安装节点 agent

agent 安装在实际承载转发的服务器上，负责连接面板、执行线路配置和上报状态。当前发布支持 Linux AMD64 / ARM64。

## 生成安装命令

1. 在 **设置 → 基本** 保存节点可访问的面板后端地址。
2. 在 **服务器** 页创建服务器，填写它的地址和允许使用的端口范围。
3. 打开该服务器的 **安装** 窗口，选择脚本、Docker 或 Docker Compose，复制对应命令到这台服务器执行。
4. 等待面板中的服务器状态变为在线。

每台服务器使用自己的节点密钥。安装命令含此密钥，不应放进公开文档或代码仓库。

## 脚本安装

使用 Release 中的 `install.sh`。脚本安装纯 Go 编写的 `flzx-agent`（无 UPX 加壳）到 `/etc/flzx-agent`，服务名为 `flzx-agent`，并在 `/etc/flzx-agent/kernels/realm/bin/` 预装经 SHA256 校验的 `realm` 二进制。支持 systemd；Alpine 使用 OpenRC，并由脚本准备 Bash、curl 和 CA 证书等运行依赖。卸载时会完整停止 `realm`、清理 `inet flzx_kernel` nftables 表、服务文件与 `/etc/flzx-agent` 目录。

安装或重装时，直接运行该节点在面板中生成的命令。脚本先校验程序摘要和配置，再替换程序。若新服务启动失败，会尝试恢复原程序、配置和服务文件。手动运行脚本时可选择安装或卸载。

查看服务：

```bash
# systemd
systemctl status flzx-agent
journalctl -u flzx-agent -n 100 --no-pager

# Alpine / OpenRC
rc-service flzx-agent status
```

## Docker 安装

使用面板生成的命令或 Compose 配置，保持节点配置目录的持久化挂载。镜像为 `ghcr.io/shanyang242/flzx-agent`（内置校验版 `realm` 与 `nftables`）；与宿主机共用网络以监听转发端口。

生成窗口同时提供普通（`NET_ADMIN`）与特权模式。需要通过 `nftables` 统计流量时至少具备 `NET_ADMIN` 权限，不需要额外系统能力时使用普通模式。修改或重建已有节点容器前，沿用它的配置目录和密钥。

## 连接协议

仅支持 `https://` / `wss://` TLS 加密连接（未填写协议时默认按 TLS 连接）。明文 `http://` / `ws://` 已被禁止，证书验证或连接失败时不会降级。请确保域名证书有效，且反向代理能正常转发 `/system-info` WebSocket 请求。

# 安装节点 agent

agent 安装在实际承载转发的服务器上，负责连接面板、执行线路配置和上报状态。当前发布支持 Linux AMD64 / ARM64。

## 生成安装命令

1. 在 **设置 → 基本** 保存节点可访问的面板后端地址。
2. 在 **服务器** 页创建服务器，填写它的地址和允许使用的端口范围。
3. 打开该服务器的 **安装** 窗口，选择脚本、Docker 或 Docker Compose，复制对应命令到这台服务器执行。
4. 等待面板中的服务器状态变为在线。

每台服务器使用自己的节点密钥。安装命令含此密钥，不应放进公开文档或代码仓库。

## 脚本安装

使用 Release 中的 `install.sh`。脚本安装到 `/etc/flzx-agent`，服务名为 `flzx-agent`。支持 systemd；Alpine 使用 OpenRC，并由脚本准备 Bash、curl 和 CA 证书等运行依赖。

查看服务：

```bash
# systemd
systemctl status flzx-agent
journalctl -u flzx-agent -n 100 --no-pager

# Alpine / OpenRC
rc-service flzx-agent status
```

## Docker 安装

使用面板生成的命令或 Compose 配置，保持节点配置目录的持久化挂载。镜像为 `ghcr.io/shanyang242/flzx-agent`；与宿主机共用网络以监听转发端口。

生成窗口同时提供普通与特权模式。按实际引擎和所需系统能力选择，不需要额外系统能力时使用普通模式。修改或重建已有节点容器前，沿用它的配置目录和密钥。

## 连接协议

`https://` / `wss://` 使用 TLS，`http://` / `ws://` 明确使用明文连接；没有协议的地址默认使用 TLS。证书验证或连接失败时不会自动降级为明文。

在 HTTP 测试环境中，应把地址明确写成 `http://IP:端口`。使用 HTTPS 时确保域名证书有效，反向代理能转发 `/system-info` WebSocket 与 `/flow/` 请求。

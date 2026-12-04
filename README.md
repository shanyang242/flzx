# FLZX

一个自用转发面板，基于 [FLYX](https://github.com/kure29/flyx) 二次开发，按个人使用需求进行功能精简和调整。

主要用于管理自己的服务器、隧道和转发规则，目前处于测试阶段。

## 功能

- TCP / UDP 端口转发、隧道转发与多跳线路。
- 多用户管理、隧道授权、流量配额和到期时间。
- 限速规则、流量统计与转发诊断。
- Docker Compose 部署面板，使用 SQLite 保存数据；面板镜像与节点支持 Linux AMD64 / ARM64。

## 使用文档

- [快速上手](doc/guide/getting-started.md)
- [安装面板](doc/guide/install.md) · [安装节点](doc/guide/agent.md)
- [升级与数据备份](doc/guide/upgrade.md)
- [AI Skill](doc/ai-skill.md)
- [版本下载](https://github.com/shanyang242/flzx/releases) · [更新日志](doc/changelog.md)

## 致谢

感谢以下项目的作者和所有贡献者，感谢你们的开源分享，让这个自用版本有了继续修改和完善的基础：

- [FLYX — kure29/flyx](https://github.com/kure29/flyx)
- [FLVX — Sagit-chu/flvx](https://github.com/Sagit-chu/flvx)
- [flux-panel — bqlpfy/flux-panel](https://github.com/bqlpfy/flux-panel)

也感谢项目所使用的其他开源组件及其维护者。

## 开源许可

本项目沿用仓库中的 [GPLv3 许可证](LICENSE)，并保留上游项目的版权及许可声明，详见 [NOTICE](NOTICE) 和 [Apache-2.0 许可证](LICENSE-APACHE)。

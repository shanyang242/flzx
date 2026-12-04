---
layout: home

hero:
  name: FLZX
  text: 轻量多用户流量转发面板
  tagline: 0.0.1 test版本。使用 Go、SQLite 和 React 管理服务器、隧道、转发规则、用户配额与限速。
  actions:
    - theme: brand
      text: 快速上手
      link: /guide/getting-started
    - theme: alt
      text: AI Skill
      link: /ai-skill
    - theme: alt
      text: GitHub
      link: https://github.com/shanyang242/flzx

features:
  - title: 端口与隧道转发
    details: 管理 TCP / UDP 转发、入口与出口、多跳线路；默认使用 GOST，端口转发可选择 realm。
  - title: 多用户与独立配额
    details: 为普通用户分配可用隧道、流量、到期时间、规则数和每月重置日，并为单条隧道设置独立权限。
  - title: 限速与流量统计
    details: 管理 Mbps 限速规则和隧道授权绑定，设置计费方式、流量倍率并查看用量。
  - title: 两个面板容器
    details: Go 后端使用 SQLite，前端由 Nginx 提供服务；面板和节点镜像支持 Linux AMD64 / ARM64。
---

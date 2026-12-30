---
layout: home

hero:
  name: FLZX
  text: 轻量多用户流量转发面板
  tagline: 集中管理 Realm 转发节点，查看 TCP 与 UDP 流量，为用户分配隧道与配额。
  actions:
    - theme: brand
      text: 快速上手
      link: /guide/getting-started
    - theme: alt
      text: 在线演示
      link: https://shanyang242.github.io/flzx/demo/
    - theme: alt
      text: 界面预览
      link: /guide/preview
    - theme: alt
      text: GitHub
      link: https://github.com/shanyang242/flzx

features:
  - title: Realm 端口转发
    details: 支持 TCP / UDP 单跳转发、多入口、多目标轮询、IP 哈希和 PROXY Protocol。管理员可按服务器屏蔽 TCP 连接上的 HTTP、TLS 和 SOCKS。
  - title: 多用户与独立配额
    details: 为普通用户分配可用隧道、流量、到期时间、规则数和每月重置日，并为单条隧道设置独立权限。节点重新下发规则时会复核账号与授权。
  - title: 运行概览
    details: 查看服务器、隧道、转发和近 24 小时流量。管理员可在线升级和卸载支持的脚本安装节点、查看到期提醒并订阅 Telegram 运维通知和每日流量报告，普通用户可查看套餐余量。
  - title: nftables 流量统计
    details: 通过节点侧 nftables（inet flzx_kernel）按端口统计流量，支持单/双向计费模式、流量倍率与超额自动停用/重置恢复。切换计量表时，节点可补交未确认的计量回执，面板按回执去重。
  - title: 账号安全
    details: 账号只使用网页会话，最长 24 小时，可查看和退出登录设备。用户可自行启用动态验证码。管理员可启用 Turnstile 人机验证和 Telegram 提醒，并按来源 IP 查询登录结果。
  - title: 两个面板容器
    details: Go 后端使用 SQLite，前端由 Nginx 提供服务。同一版本内可单独更新前端，面板和节点镜像支持 Linux AMD64 / ARM64。新版节点将控制、转发和计费分开运行，启动 Realm 前核对程序摘要。
---

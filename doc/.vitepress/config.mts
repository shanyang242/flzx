import { defineConfig } from "vitepress";

export default defineConfig({
  lang: "zh-CN",
  title: "FLZX",
  description: "轻量多用户流量转发面板",
  base: "/flzx/",
  cleanUrls: true,
  lastUpdated: true,
  head: [["link", { rel: "icon", type: "image/png", href: "/flzx/logo.png" }]],
  themeConfig: {
    logo: "/logo.png",
    nav: [
      { text: "指南", link: "/guide/getting-started" },
      { text: "在线演示", link: "https://shanyang242.github.io/flzx/demo/" },
      { text: "登录与接口权限", link: "/ai-skill" },
      { text: "更新日志", link: "/changelog" },
      { text: "下载", link: "https://github.com/shanyang242/flzx/releases" },
    ],
    sidebar: [
      {
        text: "开始使用",
        items: [
          { text: "界面预览", link: "/guide/preview" },
          { text: "基本概念", link: "/guide/concepts" },
          { text: "快速上手", link: "/guide/getting-started" },
          { text: "安装面板", link: "/guide/install" },
          { text: "安装节点", link: "/guide/agent" },
        ],
      },
      {
        text: "转发管理",
        items: [
          { text: "服务器设置", link: "/guide/servers" },
          { text: "隧道与转发", link: "/guide/forward" },
          { text: "用户与配额", link: "/guide/users" },
        ],
      },
      {
        text: "维护与集成",
        items: [
          { text: "版本升级与数据恢复", link: "/guide/upgrade" },
          { text: "登录与接口权限", link: "/ai-skill" },
          { text: "常见问题", link: "/guide/faq" },
          { text: "更新日志", link: "/changelog" },
        ],
      },
    ],
    socialLinks: [{ icon: "github", link: "https://github.com/shanyang242/flzx" }],
    search: { provider: "local" },
    outline: { level: [2, 3], label: "本页目录" },
    docFooter: { prev: "上一页", next: "下一页" },
    lastUpdated: { text: "最后更新" },
    returnToTopLabel: "回到顶部",
    sidebarMenuLabel: "菜单",
    darkModeSwitchLabel: "外观",
    footer: { message: "基于 GPLv3 发布" },
  },
});

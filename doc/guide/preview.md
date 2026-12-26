# 界面预览

打开 [FLZX 在线演示](https://shanyang242.github.io/flzx/demo/)，可在浮窗中切换管理员和普通用户。演示站在浏览器中模拟接口，修改不会保存，刷新后还原。

下方每组截图都使用相同的示例数据和窗口尺寸。你可以在 **设置 → 外观** 中选择浅色、深色或跟随系统，外观偏好保存在当前浏览器。

## 桌面端

### 管理员概览

先看顶部的服务器、隧道和转发规则状态，再从右侧图表查看近 24 小时的流量峰值。将鼠标移到柱形上可查看该小时的用量。点击右上角的铃铛，查看[服务器到期提醒](./servers.md#到期提醒)。

| 浅色 | 深色 |
| :---: | :---: |
| ![管理员概览与流量图，浅色](../screenshots/desktop-overview-light.png) | ![管理员概览与流量图，深色](../screenshots/desktop-overview-dark.png) |

### 服务器监控

在[服务器](./servers.md)页面按 CPU、内存或到期时间排序。每张卡片显示节点运行时长、资源占用和上下行速率。下图中「日本 东京」的橙色标记表示距离续费还有 6 天。

| 浅色 | 深色 |
| :---: | :---: |
| ![服务器卡片与续费提醒，浅色](../screenshots/desktop-servers-light.png) | ![服务器卡片与续费提醒，深色](../screenshots/desktop-servers-dark.png) |

### 转发规则

分组视图按用户和隧道排列规则。以「上海移动 → 香港」为例，入口是 `192.0.2.21:31001`，目标是 `203.0.113.11:443`。右侧开关可以暂停或启用这条[转发规则](./forward.md)。

| 浅色 | 深色 |
| :---: | :---: |
| ![按用户和隧道分组的转发规则，浅色](../screenshots/desktop-rules-light.png) | ![按用户和隧道分组的转发规则，深色](../screenshots/desktop-rules-dark.png) |

## 移动端

### 管理员首页

点按顶部的状态摘要进入相应列表。点按「近 24 小时流量」可以直接跳到完整图表，轻点柱形查看每小时的流量。

| 浅色 | 深色 |
| :---: | :---: |
| ![手机端运行概览与流量摘要，浅色](../screenshots/mobile-overview-light.png) | ![手机端运行概览与流量摘要，深色](../screenshots/mobile-overview-dark.png) |

### 服务器列表

按名称或 IP 搜索服务器，点按「需关注」筛选节点。切换到表格视图后，可以左右滑动查看其他列。

| 浅色 | 深色 |
| :---: | :---: |
| ![手机端服务器负载与网速，浅色](../screenshots/mobile-servers-light.png) | ![手机端服务器负载与网速，深色](../screenshots/mobile-servers-dark.png) |

### 转发列表

在底部导航选择「转发」。规则名称下方是入口和目标地址，开关下方是累计原始流量。点按规则名称打开详情。

| 浅色 | 深色 |
| :---: | :---: |
| ![手机端转发规则与流量，浅色](../screenshots/mobile-rules-light.png) | ![手机端转发规则与流量，深色](../screenshots/mobile-rules-dark.png) |

### 规则详情

「上海移动 → 香港」在列表中显示 38 GB，详情中可以看到上行 32 GB、下行 6 GB。启用不同的[计费倍率](./forward.md#计费设置)后，计费流量可能与原始流量不同。点按「诊断」可检查这条线路的连通性。

| 浅色 | 深色 |
| :---: | :---: |
| ![手机端原始流量、计费流量和诊断入口，浅色](../screenshots/mobile-rule-details-light.png) | ![手机端原始流量、计费流量和诊断入口，深色](../screenshots/mobile-rule-details-dark.png) |

### 普通用户概览

普通用户登录后，可以查看[套餐用量](./users.md#用户总配额)、重置日、剩余有效期和自己的转发。下图中的账号已使用 48.2 GB，套餐上限为 200 GB，每月 1 日重置。

| 浅色 | 深色 |
| :---: | :---: |
| ![手机端套餐余量和有效期，浅色](../screenshots/mobile-account-light.png) | ![手机端套餐余量和有效期，深色](../screenshots/mobile-account-dark.png) |

---
title: 状态和路线图
description: 了解 Mistgate 已发布版本的功能、当前测试内容、后续计划、1.0 发布条件，以及当前版本的已知限制。
meta:
  阶段: 测试版
  当前版本: v0.2.4
  1.0 之前: API 和节点协议可能变化
---

Mistgate 目前处于**测试版（Beta）**；当前发布版本为 `v0.2.4`。它已用于生产环境，但在 1.0 之前，API、存储设置和节点协议仍可能发生变化。本文档的其他部分仅描述当前代码的实际行为；计划集中在本页。计划没有日期：「下一步」和「以后」表示顺序，不代表时间安排。

```roadmap
- status: released
  title: 已发布
  meta: v0.1.0 – v0.2.4
  lead: 以下功能已包含在发布版本和文档中。先介绍当前版本带来的内容，再按管理后台的分区介绍其他内容。
  cards:
    - title: 当前版本的新内容
      icon: tag
      release: v0.2.4
      tag: 0.2.x
      current: true
      points:
        - "**v0.2.4 中的修复。** 某些发往 VLESS（XHTTP）服务器的请求不再使节点的 Agent 停止运行。请更新带有此类协议配置的节点；只更新面板是不够的。"
        - "**v0.2.3 新增：节点检查。** 每个节点都有**检查**标签页：节点地址的国家和信誉，以及从该地址能获得什么；哪些网站能打开、在哪一步被拦；俄罗斯能否看到节点端口；延迟地图和丢包；每周测一次到你在俄罗斯的节点的速度。**节点 → 检查**比较整个节点群。每个节点每天访问约二十个外部服务。参见[节点检测工具](../reference/mcp/checks.md)。"
        - "**Mist 和 DNS 隧道（均为实验性）。** Mist 是 Mistgate 自有协议：切换网络或中转时，进行中的下载不会中断；它的协议配置用普通向导创建，只有 Mistgate 应用能用它连接。DNS 隧道是藏在 DNS 查询里的应急通道，现在可以在管理后台中设置并检查记录。参见[协议配置](../guide/profiles.md)和 [DNS 隧道](../guide/dns-tunnel.md)。"
        - "**新的订阅页面。** 公告、“更新内容”、五种语言的常见问题；每台服务器显示能打开什么、从俄罗斯连接的情况；还可以按 YouTube、Discord 等服务挑选服务器；页面不再显示节点地址。参见[用户页面](../guide/user-page.md)。"
        - "**面板防火墙与集成。** **服务器**标签页上的**防护**卡片用 UFW 关闭服务器的多余端口；如果 SSH 失去响应，更改会回滚。所有集成列在一处，状态统一显示，并有**需要关注**区块；新增五种告警。参见[服务器](../guide/nodes/server.md#服务器)。"
        - "**通知，以及一次修改多人。** 用户的 AmneziaWG 密钥所在服务器不可用时会收到通知，恢复后也会收到（默认每条消息先由你批准）；通过 API、助手和 MCP 可以一步修改多个用户的节点；OpenCode Go 成为助手的内置提供商。参见[面向用户的通知](../guide/notifications.md)。"
        - "**从 v0.2.2 升级。** 先备份，先更新面板，再更新节点。面板启动时执行数据库迁移 00173 至 00179；迁移 00173 会删除已退役节点留下的入站，不可撤销。订阅链接和设备密钥不变。面板防火墙、节点检查、Mist、DNS 隧道和测速需要新 Agent；请用本版本重新部署监视器 Worker。"
        - "**v0.2.3 中的修复。** iOS 上的 Happ 不再因隧道内存上限而停止；留在已退役节点上的协议配置现在可以删除；公告开关重新能隐藏公告；节点群表格显示到俄罗斯的速度；节点向导能识别已经在运行节点的服务器。"
        - "**v0.2.2 新增：给用户的通知。** 面板通过自己的 Telegram 机器人和 Mistgate 应用给用户发消息：期限或流量即将用完、发放了新链接、删除了设备；某人的所有服务器都不可用时发一条消息；还可以从 **用户 → 群发** 发送群发消息。参见[通知](../guide/notifications.md)。"
        - "**放在家里 NAT 后面的面板。** 一个节点可以作为订阅主机：在子域名上提供订阅地址和代理连接。参见[订阅主机](../guide/subscription-host.md)。"
        - "**通过 IPv6 的中转和自定义服务器顺序。** 中转入口与出口之间的链路可以走 IPv6，Auto 模式的中转会自行在 IPv4 和 IPv6 之间切换；**节点** 页的 **排序** 和 **配置 → 编辑顺序** 决定所有订阅格式中的顺序。参见[中转](../guide/relays.md)。"
        - "**从 v0.2.1 升级。** 升级前从面板服务中删除 `--admin-listen` 和 `MISTGATE_ADMIN_LISTEN`；三个内置的俄罗斯 DNS 预设开始屏蔽 Max 通讯软件；IPv6 中转链路、订阅主机和 DNS 隧道需要新代理。"
        - "**整个界面重新设计。** 每个页面、窗口、手机布局和用户自己的页面；在**用户**页的**用户**标签中，**二维码与发送**会打开一个窗口，里面有链接、二维码和页面密码。参见[客户端应用](../guide/client-apps.md)。"
        - "**伪装站点：站点库和模板站点。** 带草稿和版本的站点库，站点可放到节点或面板自己的地址上；**从模板创建**为十种类型之一、十七个国家之一生成站点，使用该国语言；填入你自己免费的 Pexels 或 Pixabay 密钥后，站点会有真实照片，由节点提供。参见[从模板创建站点](../guide/decoy-site.md#从模板创建站点)。"
        - "**多个服务共用一个 TCP 443。** VLESS（REALITY 和 TLS）、TrustTunnel 和 MTProto 可以共用节点的一个 TCP 端口，按客户端请求的名称区分；端口被占用时，配置窗口会提供**并排放在 443**，附带名称和需要添加的 DNS 记录。参见[一个 443，多个服务共用](../guide/shared-port.md)。"
        - "**TrustTunnel 与中转桥接（均为实验性）。** TrustTunnel 是在普通 HTTPS 内运行的 VPN，使用真实证书，配合官方 TrustTunnel 应用使用，按用户单独开启。当中转的入口连不上出口时，桥接让出口主动连接入口；中转的**方式**可选**自动（推荐）**、**仅转发**或**仅桥接**。参见 [TrustTunnel](../guide/trusttunnel.md) 和[中转](../guide/relays.md)。"
        - "**分组与订阅。** 一个用户可以属于多个分组：主分组决定 DNS、Mihomo 模板、响应头和颜色，附加分组补充配置和节点。**新节点**窗口会询问**节点分发给谁**：**所有人**、**部分分组**或**暂不分发**。自有 Mihomo 模板、响应头以及 Happ 和 INCY 的路由在**订阅**中设置；一个 DNS 预设按社区列表让俄罗斯网站直连。参见[用户和分组](../guide/users-and-groups.md)和 [DNS](../guide/dns.md)。"
        - "**节点上的新功能。** **协议配置**标签页的**查找附近的站点**会扫描节点所在的 /24 子网，为节点找出专属的 REALITY 目标；节点**服务器**标签页的**测量通道**对你自己的节点做每个方向 8 路并发、各 10 秒的测试，只在你下达命令时运行；每 15 分钟每个节点通过自己的 WARP 获取一批网站，WARP+ 密钥在**出口**标签页设置；国内的路由器或你自己的服务器可以作为自有探测点（实验性），从它所在的网络检查你的节点。参见[节点](../guide/nodes.md)、[WARP](../guide/warp.md) 和[自有探测点](../operations/probes.md)。"
        - "**从 v0.1.89 升级。** 先备份，然后先更新面板，再更新所有节点。使用旧 Agent 的节点继续工作，但 TrustTunnel、共用的 TCP 443、中转桥接、测量通道和伪装站点库需要新 Agent。在某一步执行期间取消滚动更新，对节点更新和系统更新的处理一致；更新也不再因为在更新前就已通不过检查的配置而回滚节点。使用过新功能后，不要手动把 v0.1.89 的二进制文件换回已升级的数据，请恢复更新前的备份。参见[更新](../operations/updates.md)。"
        - "**v0.2.1 的修复。** 通过桥接的中转不再截断传输的末尾；更新了两个带有漏洞警告的库；在 Android 版 Firefox 中，下载的配置文件保留 `.conf` 文件名。"
    - title: 协议配置
      section: profiles
      points:
        - "[Hysteria2](../guide/hysteria2.md) 使用官方核心和 Salamander 混淆。"
        - "[AmneziaWG](../guide/amneziawg.md) 2.0 和 3.1，可运行于用户态或内核模块；每个节点可配置多个协议配置。"
        - "[VLESS](../guide/vless.md) 使用 xray-core：REALITY 可通过 XHTTP 或 TCP（RAW + Vision）运行，目标可以是节点自己的站点或其他站点；TLS 可通过 XHTTP 或 WebSocket 运行，支持直连或通过 CDN。"
        - "[同一节点上运行 VLESS 和 Hysteria2](../guide/vless-and-hysteria2.md)，包括 TCP 443。"
        - "[MTProto](../guide/mtproto.md)，实验性：带 Fake TLS 的 Telegram 应用代理，每人一个密钥。"
        - "[TrustTunnel](../guide/trusttunnel.md)（实验性）：在普通 HTTPS 内运行的 VPN，使用真实证书，按用户单独开启。"
        - "Mist（实验性）：Mistgate 自有协议，供 Mistgate 应用使用。参见[协议配置](../guide/profiles.md)。"
        - "[DNS 隧道](../guide/dns-tunnel.md)（实验性）：用于只有 DNS 能出去的网络的应急通道。"
    - title: 节点
      section: nodes
      points:
        - "[通过 SSH 安装节点](../getting-started/ssh-install.md)，也可以通过 MCP 在所有者审批后安装：固定主机密钥，在更改前检查，安装任务可取消、重试，并能在中断后继续。"
        - "[用命令注册节点](../operations/troubleshooting.md#注册失败)：`mistgate-node enroll` 会解释 TLS 握手被拒绝的原因（面板前有 CDN 或反向代理）并指出解决问题的参数。"
        - "加密保存 SSH 凭据，并验证密码更改；面板自己的 SSH 密钥，在节点卡片中管理服务器的 `authorized_keys`，并为通过命令安装的节点连接访问。"
        - "[WARP 出口](../guide/warp.md)在 WARP 连接中断时会停止转发；所有节点都支持[BT 下载拦截](../guide/torrent-protection.md)。"
        - "[检测端口](../guide/nodes/entries.md#端口)：从集群中的另一节点检测节点每个端口的 UDP 可达性和 TCP 连接。"
        - "[测量节点网络带宽](../guide/nodes/server.md#测量网络带宽)。"
        - "[每个节点的伪装站点](../guide/decoy-site.md#节点三种选项)：使用内置站点、面板站点或自己的站点压缩包。"
        - "[通过入口节点中转](../guide/relays.md)：启用前检查，每 5 分钟监测一次，订阅中提供该服务器的副本；AmneziaWG 服务器也可以，经入口的路径使用单独的密钥。"
        - "[IPv6 入口](../guide/nodes/entries.md#ipv6-入口)：节点的服务器使用其某个 IPv6 地址，开启前从外部检测。"
        - "[资源与负载](../guide/nodes/list.md#负载)：节点和 Mistgate 自身占用多少服务器资源、显示还能容纳多少人的**负载**视图、单个节点的[调试抓取](../operations/troubleshooting.md#单个节点的调试抓取)，以及集群地图和图形化的入口。"
        - "[节点检查](../reference/mcp/checks.md)（**检查**标签页和节点群视图），以及从面板用防火墙关闭服务器的多余端口（v0.2.3）。"
    - title: 用户
      section: users
      points:
        - "[用户和分组](../guide/users-and-groups.md)：支持按周期统计流量配额、有效期、[按设备 ID 区分的设备](../guide/users-and-groups.md#设备和设备上限)（设备上限有三种模式），以及每用户和每设备限速；分组还决定成员可以使用哪些节点。"
        - "用户标签页可按任意列排序并显示设备数，支持一次对多个用户执行批量操作。"
        - "30 天未连接的设备会释放它在限额中的名额（v0.1.88）。期限在**订阅**中设置，7 到 365 天，也可关闭；设备不会被删除，其密钥仍然有效（在试用版本 v0.2.4-dev.4 中，**限制**和**严格**模式下，名额全部占满时这些密钥不工作）。"
    - title: 订阅
      section: subscriptions
      points:
        - "每人一个[订阅链接](../guide/subscriptions.md)：为 Happ 等应用提供链接列表，为使用 mihomo 内核的应用提供 Mihomo YAML，为使用 Xray 和 sing-box 内核的应用提供 [Xray JSON 与 sing-box JSON](../guide/subscriptions/link.md#xray-json-与-sing-box-json)。"
        - "[订阅类应用的设备上限](../guide/subscriptions/apps.md#订阅类应用的设备上限)有三种模式：**仅计数**、**限制**和**严格**。"
        - "[用户页面](../guide/user-page.md)：按平台提供说明、公告、“更新内容”和常见问题、二维码、供 AmneziaVPN 使用的 `vpn://` 密钥，以及用户自己的设备；用户可以[重命名和删除](../guide/user-page.md#自助管理设备)这些设备，页面上还有复制链接的按钮。"
        - "提供 [DNS 预设](../guide/dns.md)，可用国家列表设置「直连」（中国：国内网站直连），以及[在应用中拦截广告](../guide/dns.md#广告和跟踪器)；用户可以在用户页面中为订阅类应用选择 DNS，并为密钥按服务器选择 DNS。"
        - "[自动选择服务器](../guide/subscriptions/link.md#自动选择服务器)：Mihomo 和 sing-box 配置中的 **Auto** 组以及 Xray JSON 中的 `Auto` 配置，让应用自动切换到可用的服务器。"
    - title: 运行状况
      section: health
      points:
        - "[客户端视角检测](../operations/health/checks.md)：面板每 5 分钟像应用一样连接到服务器，包括 VLESS（REALITY 和 TLS，直连或通过 CDN）。"
        - "来自节点的[连接计数](../guide/nodes/page.md#协议配置)：连接次数、连接后立即断开、被拒绝的密钥、未完成的握手、在线时长和未知密钥，在用户页面按可归属的设备显示，在节点上按协议配置显示。统计 Hysteria2 和 AmneziaWG 的事件计数，并统计 VLESS 会话时长以及（v0.1.79 及以上版本 Agent 的）未知密钥；Hysteria2 还会记录连接如何结束（路径**冻结**、客户端**静默**或主动关闭）以及延迟和丢包；只有计数，保留 7 天（168 小时）。"
        - "[节点运行记录](../guide/nodes/page.md#运行记录)：每个节点 Agent 及其引擎 7 天内的警告和错误，不含客户端地址，所有管理员均可查看，也可通过 MCP 获取。"
        - "[节点诊断](../operations/health/doctor.md)：检查主机并安全修复问题，其中[**刷新服务单元**](../operations/health/doctor.md#修复)可在管理后台中重写 Agent 的 systemd 单元；服务器关闭自动安全更新时的警告，以及 Debian 和 Ubuntu 上的修复**开启安全更新**。"
        - "[可达性](../operations/reachability.md)：独立的部分，显示每个节点最近一周的情况；通过 Globalping 使用俄罗斯境内的探测点，使用 cheburcheck 的志愿者探测点和 bsbord 的移动 SIM 探测点（包括克里米亚，设有每月上限），比对 antifilter 封锁名单，从你在俄罗斯的节点运行 TSPU 探测，并接收 kl!ck 用户从自己网络发来的报告；每个来源单独开启，默认关闭；节点从该国无法连接时会打开告警；节点的 IPv6 可用时，也会按其 IPv6 地址检测。"
        - "[通过已建立隧道的响应时间与单独显示的连接时间](../operations/health/checks.md#数字的含义)，以及[面板主机丢失 UDP 时的提示](../operations/health/checks.md#面板服务器丢失-udp-时)。"
        - "在管理后台和 Telegram 中接收[告警](../operations/health/alerts.md)。"
        - "[面板监视器](../operations/panel-watcher.md)：Cloudflare Worker 每分钟检查一次面板，并在其无响应时向 Telegram 发送消息。"
        - "[关闭告警](../operations/health/alerts.md#关闭)直到问题消失，以及节点诊断的 [25 项检查](../operations/health/doctor.md#检查项目)（试用版本 v0.2.4-dev.4 为 26 项），其中包括 CPU steal、连接跟踪和 Agent 打开的文件。"
    - title: 更新
      section: updates
      points:
        - "[更新内容](../operations/updates.md#更新内容)：显示你当前版本与可用版本之间的发布说明，语言与界面一致。"
        - "[签名的节点 Agent 更新](../operations/updates.md)：一次更新一个节点，可立即更新或定时更新；更新后检查失败时会自动回滚。"
        - "[服务器系统更新](../operations/updates/os.md#服务器操作系统)：从面板为单个节点安装安全更新并重启，面板会等节点回来，检查内核和节点的配置，之后才显示完成，节点会拒绝不安全的重启并说明原因（v0.1.86）；也可以一次运行更新整个节点群（v0.1.88）：最空闲的节点先作为金丝雀，其余的逐台或分批跟上，回答“稍后再试”的节点会等待并重试，真正的失败会让运行停下，并给出“重试”“跳过并继续”“关闭”的选择。除安全更新外，也可以安装普通软件包。"
        - "面板可从已签名的 GitHub 发布版本自我更新；新面板无法持续运行时会自动回滚。"
        - "面板及其节点的[发布渠道](../operations/updates/channels.md#发布渠道)（稳定版、测试版、开发版），以及面板自我更新前提供的备份。"
        - "[单行命令安装面板](../getting-started/install-panel.md#一行安装)，并验证发布签名。"
        - "[可复现发布版本](../operations/releases.md)，使用标签离线签名。"
        - "[适用于慢速链路的下载窗口](../operations/updates/nodes.md#单节点更新过程)，默认 30 分钟，并在滚动更新中显示每个节点的下载进度。"
    - title: 集成
      section: integrations
      points:
        - "[API 令牌](../reference/api.md)支持只读、操作员和管理员权限级别。"
        - "[MCP 服务器](../reference/mcp.md)支持计划 / 执行和所有者审批，现已包含日常更改、一次调用的读取、节点之间的探测、诊断和计划任务；[AI 智能体指南](../getting-started/ai-agents.md)提供可直接使用的提示词。"
        - "[Telegram 告警](../operations/telegram-alerts.md)会发送给关联聊天的管理员：包括运行状况、发布版本、备份失败、等待审批的计划和登录安全事件。"
        - "[助手](../guide/assistant.md)：与云端模型聊天并以卡片形式准备更改，含[定时回访](../guide/assistant.md#定时回访)和[计划任务](../guide/assistant.md#计划任务)。"
        - "[面向用户的通知](../guide/notifications.md)（Telegram 和 Mistgate 应用）以及所有者群发（v0.2.2）。"
        - "所有集成列在一处，状态统一显示，并有**需要关注**区块（v0.2.3）。"
    - title: 设置
      section: settings
      points:
        - "管理后台、用户页面、节点安装页面、Telegram 消息和本文档提供英语、俄语和简体中文，管理后台和用户页面还提供波斯语和土耳其语；支持使用通行密钥或密码加身份验证器验证码登录，可选 Cloudflare Turnstile，并提供审计日志。参见[安全](../operations/security.md)。"
        - "代码审计（v0.1.84）检查了登录、订阅、节点连接、MCP 和助手；发现的问题均已修复。参见[安全](../operations/security.md)。"
        - "**安全修复。** 面板与节点连接审查后的修复（v0.1.88 和 v0.1.89）：先更新面板，再更新所有节点。面板自身的更新通道从 root 拥有的文件 `/etc/mistgate/panel-update-channel` 读取；没有该文件时为 stable。"
        - "[伪装站点](../guide/decoy-site.md)会显示在面板地址上，向陌生人隐藏管理后台。"
        - "支持定时将[加密备份](../operations/backups.md)保存到 Cloudflare R2 并设置保留期限，或保存为所有者电脑上的文件；可在面板中恢复，或用安装程序在新服务器上恢复。"
        - "所有者可用的[面板日志、保留时间、导出和指标](../operations/troubleshooting.md#面板日志保留时间导出和指标)，以及出现动画（默认开启，可在**设置 → 界面**中针对本设备关闭）。"
- status: now
  title: 进行中
  meta: v0.1.34 – v0.2.4-dev.4
  lead: "已经发布、但仍在验证中的内容：先是面板的试用版本（不用于生产面板）和 Windows 应用的试用版本，然后是 v0.2.3 的新增内容、v0.2.0 的实验性部分以及 Windows 应用（一个独立项目），最后是更早的发布新增的内容。"
  cards:
    - title: 面板的试用版本
      section: updates
      release: v0.2.4-dev.4
      tag: 试用版本
      text: "不用于生产面板。先更新面板，再更新节点，并且更新前请先备份：数据库迁移只能向前，旧面板可能无法使用新数据库。以下是试用版本在 v0.2.3 之上增加的内容。更新前请阅读 [v0.2.4-dev.2](https://github.com/Mistgate/mistgate/releases/tag/v0.2.4-dev.2) 的发布说明：其中写明了要在面板服务器上检查哪个文件。"
      points:
        - "**原版 WireGuard**，用于路由器、NAS 和电视盒子：单独的协议配置，每台设备一个 `.conf` 文件或二维码；密钥只由所有者和助手发放。尚未在真实面板和真实设备上试过。参见 [WireGuard](../guide/wireguard.md)。"
        - "**订阅镜像**在**设置 → 域名**中开启，用户卡片里有第二个链接。面板会拒绝让节点上的镜像停止工作的更改。参见[订阅镜像](../guide/subscriptions/link.md#订阅镜像)。"
        - "**用户的链接和二维码**在同一个窗口中；页面密码在其区块的菜单里更改和移除。"
        - "**闲置设备。** 在**限制**和**严格**模式下，用户的名额全部占满时，长时间没有动静的设备的密钥不工作；打开的连接和来自设备的流量算作使用。参见[设备限制](../guide/subscriptions/apps.md#订阅类应用的设备上限)。"
        - "**更新与恢复。** 被拒绝时用管理界面的语言说明原因；仍有节点在执行作业的系统更新，即使暂停或取消也会挡住其他更新；中断的备份恢复会说明结果；无法安全恢复时，面板会事先拒绝。参见[备份](../operations/backups.md)。"
        - "**协议配置。** 列表显示每个协议配置的节点运行哪个版本的 Hysteria、Xray 或 Mist；**需要处理**区块集中列出需要注意的事项；新建协议配置的向导会询问它的用途。参见[协议配置](../guide/profiles.md)。"
        - "**一个入口，多个出口。** 入口节点的页面一步创建中转（**转发更多节点…**）：你选出口，应用里的 Auto 分组照常选择最快的路径。来自 [#47](https://github.com/Mistgate/mistgate/issues/47)。参见[中转](../guide/relays.md)。"
        - "**伪造的 DNS 回答。** 节点收到“没有这个网站”时会用 TCP 再问一次；Mihomo 和 sing-box 订阅通过 TCP 或预设的 DoH 查询节点自己的地址。"
        - "**节点自己的 DNS 解析器。** 默认在所有节点上关闭。开启后，它也查询应用发来的网站域名；手动设置用的地址显示在面板中。在俄罗斯，只能在代理版本为 v0.2.4-dev.4 或更新的节点上开启。目前正在一个真实节点上测试，因此暂时不要提供给用户。参见 [DNS](../guide/dns.md#mistgate-解析器)。"
        - "**用户页面与订阅。** 设备按密钥类型分组，TrustTunnel 密钥有单独的窗口，所有者可以显示节点的名称和地址（默认关闭）；链接列表会为支持压缩的应用压缩。参见[用户页面](../guide/user-page.md)。"
        - "**AmneziaWG 的“俄罗斯服务直连”密钥**保持使用你选择的 DNS。已经持有这种密钥的人需要重新下载并导入。"
        - "**API 令牌看不到节点地址**，除非所有者允许；助手有单独的开关。节点检查的外部来源可以逐个关闭。参见 [API](../reference/api.md)。"
        - "**节点与可靠性。** 节点上的修复；告警能挺过 Telegram 故障；超过 2 GiB 的数据库也能备份；应用请求时，Mist 每台设备最多支持 256 个连接（Windows 应用自 0.1.14 起）。"
        - "**订阅主机**在 80 端口关闭时也能获得证书。参见[订阅主机](../guide/subscription-host.md)。"
        - "**Keenetic 路由器**在用户设备中有了单独的卡片。Keenetic 客户端仍在试用，尚未发布。"
    - title: Windows 应用的试用版本
      section: settings
      release: "0.1.15"
      tag: 试用版本
      text: "Mistgate 应用的 0.1.13、0.1.14 和 0.1.15 作为试用版本发布；稳定版本是 0.1.12。"
      points:
        - "**0.1.13：对付 DNS 伪造。** **绕过**模式不接受伪造的“没有这个网站”；当系统 DNS 找不到订阅或服务器地址时，应用会通过 DoH 和基于 TCP 的 DNS 查询；网络检查会显示伪造迹象和没有生效的防火墙规则。还没有在真正伪造 DNS 的网络上验证过。"
        - "**0.1.14。** 连接前应用会刷新订阅；Mist 会话在 v0.2.4-dev.2 节点上最多支持 64 个连接（原来是 16 个），在 v0.2.4-dev.3 节点上最多 256 个；使用稳定版 v0.2.4 节点时仍是 16 个；**绕过**模式对 Discord 和 QUIC 支持更好；断开没有响应的 Hysteria2 服务器不再卡住。"
        - "**0.1.15：VPN 会自动恢复。** 订阅续期后，只要你没有主动断开，应用就会自动连接；续期按钮和套餐卡片会打开订阅页面；管理员可以请求诊断信息，但在你按下**发送**之前不会发出任何内容。"
        - "**0.1.15：可靠性。** 高速下载不再中断或损坏；服务不再因大量 UDP 流量而崩溃；当 kill switch 关闭网络时，应用会明确说明，按一个按钮即可恢复上网。"
        - "**0.1.15 的已知问题。** 如果下载占满整个处理器，新连接的打开速度可能比 0.1.14 慢；**绕过**模式下的 Discord 语音没有修复；真正重启电脑的情况，以及在封锁这些服务的网络上使用**绕过**模式，都还没有测试。完整列表见[发布说明](https://github.com/Mistgate/mistgate-client/releases/tag/v0.1.15)。"
    - title: 在生产环境中使用 Mist
      section: profiles
      text: "v0.2.3 新增，实验性。只有 Mistgate 应用能用它连接：先给一两个人使用，确认它在他们的网络中可用。参见[协议配置](../guide/profiles.md)。"
    - title: 在生产环境中使用 DNS 隧道
      section: profiles
      text: "实验性，v0.2.3 起可在管理后台设置。需要你自己的域名、每个节点两条 DNS 记录和空闲的 53 端口。尚未在俄罗斯测量过，应用也还没有在真实服务器上试过。参见 [DNS 隧道](../guide/dns-tunnel.md)。"
    - title: 在生产环境中测试节点检查
      section: health
      text: "v0.2.3 新增。先看一两个节点的结果，并与用户实际遇到的情况对比，再根据它们下结论。参见[节点检测工具](../reference/mcp/checks.md)。"
    - title: 在生产环境中使用面板防火墙
      section: nodes
      text: "v0.2.3 新增。先在一个节点上关闭多余端口，确认用户仍能连接，再处理其他节点。参见[服务器](../guide/nodes/server.md#服务器)。"
    - title: 在生产环境中使用 TrustTunnel
      section: profiles
      text: "v0.2.0 新增，实验性。先把密钥给一两个人，确认官方应用能从他们的网络连上，再大范围分发。参见 [TrustTunnel](../guide/trusttunnel.md)。"
    - title: 在生产环境中使用中转桥接
      section: nodes
      text: "v0.2.0 新增，实验性，仅限 TCP。现有中转的方式为**自动（推荐）**，因此中转可能在两次检查失败后自行改走桥接：第一次切换后，请查看该中转的事件，并确认用户已重新连上。参见[中转](../guide/relays.md)。"
    - title: 在生产环境中使用自有探测点
      section: reachability
      text: "v0.2.0 新增，实验性。国内的路由器（带 Entware 的 Keenetic）或你自己的服务器，从它所在的网络检查你的节点：先从一个探测点开始，把它的结果与「从俄罗斯访问」列中的其他来源对比，再决定是否依赖它。参见[自有探测点](../operations/probes.md)。"
    - title: 在生产环境中使用模板站点
      section: settings
      text: "v0.2.0 新增。放到节点上之前，请先看预览，并在浏览器中打开保存好的站点。照片来自 Pexels 或 Pixabay，一个来源拒绝请求时，面板不会自动切换到另一个。参见[从模板创建站点](../guide/decoy-site.md#从模板创建站点)。"
    - title: "适用于 Windows 的 Mistgate 应用"
      section: settings
      text: "一个独立项目 [mistgate-client](https://github.com/Mistgate/mistgate-client)，稳定版本 0.1.12：把 Hysteria2、AmneziaWG、VLESS 和 TrustTunnel 放在一个应用里，另有实验性的 Mist 和经由 DNS 隧道的备用路径；按站点和按程序路由，带**绕过**模式和 kill switch。在 0.1.12 中，应用会提醒已开启的其他 VPN，在网络检查中测量能到达服务器的最大数据包，并说明 Auto 为什么换了路径。它可配合这些面板（通过所有者在**订阅 → 下发规则**中的开关）使用，也可用于普通订阅链接。macOS 版本正在准备中。"
    - title: 在生产环境中测试 VLESS
      section: profiles
      text: "v0.1.34 起支持 REALITY，v0.1.35 起支持以节点自己的站点为目标，v0.1.36 起支持 TLS 和 CDN。尚未通过真实 CDN 测试 VLESS：端到端测试中由节点自身模拟 CDN。参见 [VLESS 通过 CDN 接入](../guide/vless.md#vless-经-cdn-连接)。"
    - title: 在生产环境中测试按设备 ID 区分的设备
      section: subscriptions
      text: "现有面板运行在**仅计数**模式，因此你可以在切换到**限制**之前先看到谁超出了上限。参见[如何从「仅计数」切换到「限制」](../guide/subscriptions/apps.md#如何从仅计数切换到限制)。"
    - title: 在生产环境中测试 Xray JSON 与 sing-box JSON
      section: subscriptions
      text: "默认没有规则下发 Xray JSON：请为需要的应用添加规则，或先在其链接末尾加上 `?format=xray-json` 试用。参见[下发规则](../guide/subscriptions/link.md#下发规则)。"
    - title: 在每个节点上使用伪装站点
      section: nodes
      text: "每个节点都可以使用内置站点、面板站点或自己的站点压缩包。v0.1.36 之前创建的节点会继续使用内置页面，直到你选择其他选项。参见[自己的伪装站点](../guide/decoy-site.md#节点三种选项)。"
    - title: 在生产环境中测试国家视角检测
      section: health
      text: "所有来源默认关闭。请先开启其中一个，观察「从俄罗斯访问」列，再决定是否依赖它的告警：Globalping 探测点不属于面板，而 `listed`（在名录中）只是名录中的标记，不是实测结果。参见[可达性](../operations/reachability.md)。"
    - title: 在生产环境中使用中转
      section: nodes
      text: "v0.1.65 新增。面板从境外检测中转，因此只有境内用户才会遇到的卡顿会出现在 kl!ck 报告和 bsbord 中，而不是面板自己的检测里。参见 [中转](../guide/relays.md)。"
    - title: 在生产环境中使用 IPv6 入口
      section: nodes
      text: "v0.1.66 新增，管理后台中的卡片自 v0.1.67 起提供。只适用于主机商那边 IPv6 正常的节点。境内用户能否经由它连接，会最先体现在 kl!ck 报告中。参见 [IPv6 入口](../guide/nodes/entries.md#ipv6-入口)。"
    - title: 在生产环境中使用设备端广告拦截
      section: subscriptions
      text: "v0.1.67 新增。Happ 使用它自带 geo 文件中的列表，默认来自 Loyalsoldier，其中约有 195,000 个域名，所以那里拦得更多，也更常误拦。自 v0.2.3 起，面板在 iPhone 和 iPad 上不再把该列表放进 Happ：它超出了 VPN 的内存。参见 [广告和跟踪器](../guide/dns.md#广告和跟踪器)。"
    - title: 在生产环境中使用安全更新修复
      section: health
      text: "v0.1.67 新增。它会在服务器上安装软件包：先在一个节点上使用，查看那里的诊断结果，再用于其他节点。参见 [修复](../operations/health/doctor.md#修复)。"
    - title: 在生产环境中使用分组可用节点
      section: users
      text: "v0.1.68 新增。为分组关闭某个节点会立即对组内所有人生效，即使某人的用户卡片上也勾选了该节点，该节点上的协议配置也不再提供给他。参见 [用户与分组](../guide/users-and-groups.md#分组标签页)。"
    - title: 在生产环境中使用 MTProto
      section: profiles
      text: "v0.1.69 新增，实验性。它尚未在真实封锁环境中验证过：先把链接给一两个人，确认 Telegram 能从他们的网络连上，再大范围分发。参见 [MTProto](../guide/mtproto.md)。"
    - title: 在生产环境中使用助手
      section: integrations
      text: "v0.1.81 新增。它会把对话和工具读取的内容发给你选择的提供商，所以连接提供商之前请先看清它的数据去向，并设置月度预算。先在**谁可以使用**中选择**仅我自己**，按下**应用**之前先读一遍计划卡片的措辞。参见[提供商与数据去向](../guide/assistant.md#提供商与数据去向)。"
    - title: 在生产环境中测试封锁诊断
      section: health
      text: "v0.1.81 新增。`block_diagnosis` 和 `access_report` 对节点的计数和国家视角检测应用固定规则；两种原因看起来一样时，它们会如实说明，并标明低置信度。每次发布涉及诊断的版本之前，模拟封锁实验环境都会检验其中七类（地址、端口、UDP、TCP 冻结、白名单、单一运营商、节点故障）；协议识别和地区只在人为构造的计数上测试过。握手计数需要 Agent v0.1.81。迁移用户之前，请先读一遍它列出的依据。参见[助手](../guide/assistant.md#排查哪些连不上)。"
    - title: 在家中 NAT 后运行面板
      section: settings
      text: "v0.2.2 新增，尚未在生产环境中试用：一个节点作为订阅主机，在子域名上承载订阅地址和 agent 链接，面板主动向节点自有站点建立桥接，因此面板无需公网地址。仅限 VPS 版；所有 agent 都需要 `ws-link/1` 和 `panel-link/1`，要从这样的面板更新还需要 `link-fetch/1`。请先用一个备用节点试用。见[在家中 NAT 后运行面板](../guide/subscription-host.md)。"
    - title: 面向用户的通知
      section: integrations
      text: "v0.2.2 新增，尚未在生产环境中试用；AmneziaWG 密钥所在服务器不可用的消息自 v0.2.3 起提供。专用的 Telegram 机器人会通知用户有效期、流量、访问变更和故障；所有者在管理员机器人里批准草稿，当某个用户的所有服务器都无法使用时，他会收到一条消息，之后被编辑为“已恢复”。管理后台有机器人与通知类型、用户通知以及所有者群发的页面；Mistgate 应用也会收到通知。请先用几个人试用。见[面向用户的通知](../guide/notifications.md)。"
- status: next
  title: 下一步
  lead: 队列中的下一批计划。
  cards:
    - title: 从另一个节点分发更新
      section: updates
      text: "与面板连接较差的节点，从舰队中已下载好更新文件的相邻节点获取该文件。目前备用来源只有 GitHub。参见[下载来源](../operations/updates/trust.md#下载来源)。"
    - title: 连接来自哪个运营商
      section: reachability
      text: "按小时统计每个连接所属的网络（ASN），绝不记录地址：按运营商汇总（默认开启）和按人记录的模式（默认关闭），都保留 7 天。这样诊断能区分不同运营商。目前面板只能从国家检测的探测点和 kl!ck 用户的报告中得知运营商。参见[助手](../guide/assistant.md#排查哪些连不上)。"
    - title: 一键更换 IPv6 地址
      section: nodes
      text: "IPv6 入口和通过 IPv6 的可达性检测自 v0.1.65 起已在发布版本中。节点 Agent 已能在服务器的出口网卡上保留一个额外地址；缺少的是面板这一半：一键用服务器自己 /64 网段中的新地址替换入口地址。参见 [IPv6 入口](../guide/nodes/entries.md#ipv6-入口)。"
    - title: 你的用户在哪里
      section: settings
      text: "首次设置和设置中的地区：DNS 预设、直连列表、推荐应用和可达性检测都跟随你选择的国家。与中国相关的部分已经有了（v0.1.64 起「国内网站直连」；v0.1.78 起节点诊断中的 AliDNS、DNSPod 和百度检查）；地区设置本身还没有。"
    - title: 让 Cloudflare 版具备与 VPS 版相同的功能
      icon: layers
      text: "为六个 Worker 的版本补齐目前尚未提供的功能："
      points:
        - "加密备份和恢复；"
        - "MCP、助手、计划任务和新 API 令牌；"
        - "探测、调试抓取、面板日志和负载视图；"
        - "客户端视角隧道检测；"
        - "从管理后台更新面板；"
        - "实时节点日志和节点自有站点伪装。"
    - title: 通过 cloud-init 安装
      section: settings
      text: "从云服务器的 user-data 无人值守地安装面板和节点，并提供常见云平台的现成示例。"
- status: later
  title: 以后
  lead: 已计划，但尚未进入下一批队列。
  cards:
    - title: 社区维护的路由列表
      section: subscriptions
      text: "由社区维护、会自动更新的现成规则集。第一个（让俄罗斯网站“直连”）已作为 DNS 预设包含在 v0.2.0 中；完整的本地网站列表和针对移动白名单的模式仍在计划中。"
    - title: 按节点选择协议内核
      section: updates
      text: "协议内核（Xray、Hysteria2）内置于节点 Agent 中，因此目前节点运行的是其 Agent 构建时所带的内核。如果某个内核将来的改动使旧客户端无法连接，且无法在服务器端兼容，面板将提供两个 Agent 构建版本（旧内核与新内核），并允许为每个节点选择其一，使用同样的签名发布与回滚流程。在此之前，新内核会带着旧客户端所需的兼容性发布。"
    - title: 更多协议
      section: profiles
      text: "候选：TUIC、NaiveProxy 和 MASQUE。每个都通过协议接口接入同一个订阅链接。"
    - title: 提供更多功能的 Telegram 机器人
      section: integrations
      text: "目前管理员机器人发送告警、关联管理员聊天，并向所有者展示面向用户通知的草稿卡片（带按钮）；面向用户的独立机器人已经有了（见[面向用户的通知](../guide/notifications.md)）。未来计划：通过 Telegram 管理集群。参见 [Telegram 告警](../operations/telegram-alerts.md)。"
    - title: 共享的封锁地图
      section: reachability
      text: "由面板所有者自愿开启后，面板发送简短的匿名故障报告（国家、大型运营商、协议类型、具体故障），项目每周发布任何人都可镜像的公开汇总。地址、名称、端口和用户信息不会离开面板；汇总只显示故障，并标注为未经核实。默认关闭。目前尚未开发：先提供本地预览，显示将会发送的内容。"
    - title: 在 VPS 版和 Cloudflare 版之间迁移
      icon: refresh
      text: "在两个版本之间迁移用户、节点和订阅链接，同时保持链接可用。目前要使用另一个版本，需要重新配置集群。参见[迁移](../getting-started/install-edge.md#在-vps-面板和-cloudflare-版之间迁移)。"
    - title: 在真实账户上运行 Cloudflare 版
      icon: globe
      tag: 预览版
      text: "首次在真实 Cloudflare 账户上运行 `mistgate edge deploy`：六个 Worker、带域名的路由器和 `--rollback`。目前只在模拟的 Cloudflare 环境中测试过命令和面板。参见[安装 Cloudflare 版](../getting-started/install-edge.md)。"
- status: goal
  title: 迈向 1.0
  lead: 1.0 的发布条件。达到这些条件前仍可能有不兼容变更。
  cards:
    - title: 固定节点协议和存储设置
      text: "不同 1.x 版本的面板和 Agent 可以互相理解；面板数据可以在不同版本间迁移，无需手动操作。"
    - title: 测试旧版本升级
      text: "每个发布版本都通过自动升级测试：从旧版本升级包含数据且连接了节点的面板。"
    - title: 稳定的 API
      text: "1.x 版本内的 API、API 令牌和 MCP 工具不会发生不兼容变更。参见 [API](../reference/api.md) 和 [MCP](../reference/mcp.md)。"
```

## 已知限制

- Mist 和 DNS 隧道是实验性功能；只有 Windows 版 Mistgate 应用能用它们连接（Mist 自 0.1.11 起，DNS 隧道自 0.1.12 起）。DNS 隧道尚未在俄罗斯测量过，应用也还没有在真实服务器上试过。
- Mistgate 应用目前只有 Windows 版；macOS 版本正在准备中。
- 如果节点 Agent 没有报告所需能力，客户端视角检测会跳过 VLESS。v0.1.34 之前的 Agent 没有 VLESS 引擎；TLS 协议配置还需要 `vless-tls/1`（v0.1.36 或更高版本）。
- **检测端口**只从一个位置检测：集群中的另一节点或面板主机。对于 VLESS 端口，它会使用预期名称执行 TLS 握手，不会执行 REALITY 握手。
- SSH 安装使用面板自己的密钥、密码，或一次性使用所有者自己的私钥登录，节点卡片可以管理 `authorized_keys`。在 sshd 中关闭密码登录和轮换面板密钥，目前尚未提供。见[通过 SSH 安装节点](../getting-started/ssh-install.md)。
- 备份可保存到 Cloudflare R2 或所有者电脑上的文件。恢复功能在 VPS 版中提供（面板和安装程序）；Cloudflare 版的数据保存在 D1 中，暂不支持恢复。
- 面板不会创建 Cloudflare 账户、存储桶或令牌；你需要提供一个仅限存储桶且具有读取、写入和删除权限的令牌。
- Cloudflare 版仍处于预览阶段，尚未在真实 Cloudflare 账户上试过，也尚未提供部分功能（参见[列表](../getting-started/install-edge.md#此版本中尚不可用的功能)），也无法在 Cloudflare 版和 VPS 面板之间迁移集群。
- 设备 ID 由应用自己报告。拉黑会拒绝该 ID；报告其他 ID 的应用算作新设备，并占用一个空闲名额。要让被转给他人的链接失效，还需要重新签发一个新链接。
- **每用户限速**按节点计算，因此同时连接两个节点的用户最多可获得上限的 2 倍。v0.1.39 之前的节点 Agent 会把每台设备限制在两个限速中较小的一个。
- 在 Cloudflare 版中，面板记录的已发送到节点的内容摘要必须放进 D1 的一行（2 MB），约合每个节点 38,000 个凭据。参见[此版本的限制](../getting-started/install-edge.md#此版本中尚不可用的功能)。
- sing-box JSON 没有 XHTTP，也无法按指纹校验自签名的 Hysteria2 证书；Gecko 和 AmneziaWG 只通过 Mihomo YAML 下发。格式无法承载的服务器不会出现在该格式中。参见[各格式支持哪些协议配置](../guide/subscriptions/link.md#各格式支持哪些协议配置)。
- 国家视角检测只从少数探测点观察，而不是从每个网络观察，封锁名单也只覆盖俄罗斯。`listed`（在名录中）表示地址在名录里，不表示它的流量被丢弃。
- 部分默认值因国家而异（俄罗斯使用 Yandex DNS，中国使用 AliDNS 和 DNSPod，诊断使用各国对应的检测域名，DNS 分流预设）；这些都可以在设置中修改。
- 助手会把对话、它的指令、你的备注和工具读取的内容发给你连接的云端提供商，因此适用该提供商的数据政策。你填写的价格只是估算，月度预算按它计算。参见[提供商与数据去向](../guide/assistant.md#提供商与数据去向)。
- 助手、MCP、计划任务、探测、测速、调试抓取、面板日志、面板资源和负载视图仅在 VPS 版中提供；节点检查、TrustTunnel、Mist、DNS 隧道、订阅主机、服务器系统更新、自有探测点和查找邻近网站也只在 VPS 版中提供。参见[清单](../getting-started/install-edge.md#此版本中尚不可用的功能)。
- 诊断的好坏取决于计数。VLESS 没有尝试次数的计数，内核版 AmneziaWG 后端分不清握手的发起和应答；两种原因看起来一样时，`block_diagnosis` 会如实说明并标明低置信度。早于 v0.1.81 的 Agent 不会统计握手为什么失败，也不统计节点机器缺什么：面板会显示「未知」。
- 计划任务遵循面板固定的 UTC 偏移，不会自动跟随夏令时：本地时间改变时请重新设置偏移。

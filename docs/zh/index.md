---
title: Mistgate 文档
seoTitle: "Mistgate 文档：安装、节点、协议、API"
description: 文档包含哪些内容、在哪里查找，以及阅读顺序。
---

Mistgate 是供你管理自己的 VPN 集群的自托管面板：一个二进制文件用于面板，一个用于节点 Agent；Hysteria2、VLESS REALITY 和 AmneziaWG 共用一份订阅。本文档说明代码目前的行为；仍在开发的功能会标为 **计划中**。

## 文档内容

| 部分 | 内容 |
|:--|:--|
| [入门](getting-started/overview.md) | 基本概念、所需条件，以及从一台空服务器到首位用户获得可用订阅的步骤。 |
| [使用指南](guide/nodes.md) | 管理后台中的日常操作：节点、协议配置、协议、WARP、用户、订阅、客户端应用、用户页面和 DNS。 |
| [运维](operations/health.md) | 保持集群健康、更新和安全，以及发生故障时的处理方法。 |
| [路线图](roadmap/status.md) | 已完成的内容、正在测试的内容、后续计划和已知限制。 |
| [参考](reference/cli.md) | 准确的命令、标志、环境变量、API、MCP 服务器，以及各部分的配合方式。 |

*从哪里开始*

## 从空服务器到第一位用户

四步：面板、节点、协议配置与用户，以及链接。下面各节说明每一步该做什么，更多细节见它们所链接的页面。按阅读顺序：

1. [概览](getting-started/overview.md)和[系统要求](getting-started/requirements.md)：了解面板、节点和协议配置是什么，以及需要哪些服务器。
2. 从官方发布版本[安装面板](getting-started/install-panel.md)，手动安装，或使用 [AI 智能体指南](getting-started/ai-agents.md)中的安装提示词。也可以部署到 [Cloudflare Workers](getting-started/install-edge.md)（预览版），无需自备服务器。
3. [通过 SSH 安装节点](getting-started/ssh-install.md)，或使用自行运行的命令[添加节点](getting-started/add-node.md)。
4. [首批用户](getting-started/first-users.md)：在节点上部署协议配置、创建分组和用户，并发送订阅链接。
5. 向其他人提供链接前，先了解[运行状况](operations/health.md)、[安全](operations/security.md)和[加密备份](operations/backups.md)。
6. 按需阅读使用指南页面；编写脚本或自动化时查阅参考。

*开始之前*

## 你需要准备什么

面板用一台 Linux 服务器，节点用一台或多台 Linux 服务器，再加一个域名。完整清单见[系统要求](getting-started/requirements.md)。

- **面板服务器。** amd64 或 arm64 的 Linux，带 systemd，有 root 权限。域名的 A 记录直接指向它，TCP 80 和 443 空闲。让面板独占一台服务器：同一主机上的节点会与它争用这些端口。
- **节点服务器。** Ubuntu 22.04 及以上或 Debian 12 及以上，amd64 或 arm64，带 systemd，至少 256 MiB 内存和公网 IPv4 地址。SSH 安装程序从面板服务器以 root 登录，或以可免密使用 `sudo -n` 的用户登录。
- **节点端口。** 入站：Hysteria2 用 UDP 443，每个 AmneziaWG 协议配置用 10000 到 60000 之间的随机 UDP 端口，VLESS 以及 Hysteria2 向非客户端展示的 HTTPS 站点用 TCP 443，端口空闲时 Let’s Encrypt 用 TCP 80。出站：TCP 443 到面板。没有管理端口：Agent 自己连接面板。
- **`nft` 命令。** Debian 13 的云镜像里没有它。通过 SSH 安装时会自动安装 `nftables` 软件包；手动安装时请以 root 运行 `apt-get install -y nftables`。

*示意图*

## 各部分如何配合

应用只在获取链接时与面板通信。VPN 流量由应用直接发往节点，再到互联网，不经过面板。

![Mistgate 各部分的关系：你使用管理后台，用户的应用从面板获取链接，VPN 流量从应用直接流向节点并连接互联网，节点与面板保持一个连接](diagrams/how-it-fits.svg)

- **面板。** 每次安装一个。保存用户、协议设置和服务器，提供管理后台、订阅和用户页面。
- **节点和 Agent。** 承载流量的 Linux 服务器，以及其上的 `mistgate-node` 服务。
- **协议配置。** 一组现成的协议设置。放到节点上之前什么也不做。
- **分组。** 一组协议配置。每个用户属于一个或多个分组，并获得这些分组中的协议配置。
- **用户。** 有访问权限的人：分组、流量配额、有效期和设备数上限。
- **订阅链接。** 每人一个保密链接：应用得到服务器，浏览器得到此人的页面。

所有概念见[概览](getting-started/overview.md)。

*第一步*

## 安装面板

在干净的 Linux 服务器上（amd64 或 arm64，带 systemd），域名直接指向服务器，TCP 80 和 443 空闲，以 root 运行：

```domain
面板域名: panel.example.com
```

```sh
curl -fsSL https://mistgate.app/install.sh | sudo bash -s -- --public-url https://panel.example.com
```

安装程序会下载最新发布版本、校验签名、运行 `mistgate setup` 并安装 systemd 服务。结束时它会输出一个 30 分钟内有效的一次性链接：打开它并创建所有者（推荐使用通行密钥；也可以用密码加验证器应用的验证码）。第一个管理员即所有者，向导还会创建一个空的「所有人」分组，供第一批用户使用。

访问管理后台的方式只在安装时选择一次：默认是面板地址上的保密路径，另外两种是保密主机名和单独的本地端口。之后无法更改：重新开始意味着使用新的数据目录，并重新注册每个节点。请立即备份数据目录（`/var/lib/mistgate`）：其中有主密钥，没有它就必须重新注册所有节点。完整说明见[安装面板](getting-started/install-panel.md)；Cloudflare 版（预览版）有[单独的页面](getting-started/install-edge.md)。

*第二步*

## 添加节点

常规方式是通过 SSH 自动安装：**节点 → 添加节点**，选择**通过 SSH**。面板自行连接服务器、检查它、安装 Agent，并等待其上线。确认主机密钥之前，先把它的 SHA-256 指纹与托管商控制台显示的指纹核对。服务器需要 Ubuntu 22.04 及以上或 Debian 12 及以上、至少 256 MiB 内存、以 root 或可用 `sudo -n` 的用户通过 SSH 登录，以及公网地址。如果面板无法通过 SSH 连接，或你想自己运行命令，请[手动添加节点](getting-started/add-node.md)：以 root 运行一条一次性命令。详情见[通过 SSH 安装节点](getting-started/ssh-install.md)。

```tour
添加节点
[服务器]* (1) [登录] (2) [检查] (3) [安装] (4)

SSH 服务器地址 {203.0.113.10} | SSH 端口 {22}
[检查服务器]*
```

1. **服务器。** SSH 地址和端口。面板读取服务器的主机密钥；此时还不会发送用户名或密码。
2. **登录。** 将密钥指纹与服务商控制台核对，填写节点信息并选择登录方式。
3. **检查。** 系统、内存、nftables 以及与面板的连接。启动前服务器不会被更改。
4. **安装。** 任务分阶段进行。可以关闭窗口，安装会在后台继续。

*第三步*

## 协议配置、分组与用户

用户要连上，需要四样东西：已连接的节点、节点上的协议配置、包含该协议配置的分组，以及该分组里的用户。概览页有一张**快速开始**卡片，列出相同的步骤，并自行勾选每一步。

- **协议配置。** **协议配置 → 新建协议配置**。Hysteria2 用于订阅类应用（Happ，或基于 mihomo 内核的 kl!ck、Clash Verge、FlClash）：一个链接包含所有服务器。AmneziaWG 用于 AmneziaVPN：每台设备都有自己的密钥。默认值适合入门。Hysteria2 只需留意一个字段，即证书：Let’s Encrypt 需要一个 A 记录指向节点的域名，且节点开放 TCP 80 和 443；自签名（固定指纹）证书对纯 IP 也适用。
- **分组。** 设置向导已创建「所有人」分组。协议配置表单底部的**创建后立即**区域会一次性把协议配置部署到你的节点并加入该分组。没有协议配置的分组不会授予访问权限。
- **用户。** **用户 → 新建用户**：名称和分组。默认值：配额 100 GB、每月重置、有效期 30 天、5 台设备、全部节点。订阅链接会立即复制到剪贴板。

详情见[首批用户](getting-started/first-users.md)。

```tour
用户 [新建用户]* (1)

名称 {Alice} (2) | 分组 {所有人} (2)
流量配额 {100} (3) | 有效期 {30} (3) | 设备 {5} (3)
[创建]* (4)
```

1. **新建用户。** 用户 → 新建用户。
2. **名称和分组。** 分组决定用户获得哪些协议配置。
3. **限制。** 流量配额、有效期和设备数量。默认值足以起步。
4. **创建。** 订阅链接会立即复制到剪贴板。

*第四步*

## 发送链接

在用户页面上，**订阅链接**按钮会显示链接、二维码和**复制以发送**。通过私信发送链接：打开后会看到该用户平台的说明、需要安装的应用，以及添加订阅的按钮。如果在**订阅 → 用户页面**中启用了**页面上的设备**，使用 AmneziaVPN 的用户可以在同一页面为设备生成密钥。如果启用了页面密码，**复制以发送**会把链接和密码放在同一条消息中。**生成新链接**会立即替换旧链接：当链接被转发得超出预期时使用它，并删除不认识的设备。

如何确认一切正常：用户的**设备**列表中出现设备，用户在节点页面和概览页显示在线，流量开始计数。更多内容见[用户页面](guide/user-page.md)。

*接下来*

## 分发链接之前

- [运行状况](operations/health.md)：客户端视角检测、节点诊断和告警。
- [安全](operations/security.md)：管理员登录、角色、会话、伪装站点和隐藏的管理后台。
- [面板加密备份](operations/backups.md)：配置 R2、保管离线恢复密钥以及恢复面板。

## 所有页面

### 入门

**了解**

- [概览](getting-started/overview.md)：Mistgate 是什么，以及其基本概念：面板、节点、协议配置、节点上的服务器、用户、分组、设备、订阅和用户页面。
- [系统要求](getting-started/requirements.md)：面板和节点的要求，以及从源代码构建所需的条件。

**面板**

- [安装面板](getting-started/install-panel.md)：从一台全新的 Linux 服务器到在管理后台创建所有者账户。
- [安装 Cloudflare 版](getting-started/install-edge.md)：使用 `mistgate edge deploy` 在 Cloudflare Workers 上运行面板，而非使用服务器（预览版）。

**节点**

- [添加节点](getting-started/add-node.md)：添加节点的两种方式、手动安装命令以及移除节点。
- [通过 SSH 安装节点](getting-started/ssh-install.md)：面板自行安装 Agent、安装任务和已保存的 SSH 凭据。

**AI**

- [AI 智能体指南](getting-started/ai-agents.md)：用于安装面板、通过 MCP 管理集群和参与代码开发的现成提示词。

**用户**

- [首批用户](getting-started/first-users.md)：在节点上部署协议配置、将其提供给分组、创建用户并发送链接。

### 使用指南

**节点与协议配置**

- [节点](guide/nodes.md)：节点页面、状态以及 Agent 在主机上的工作。
  - [列表与批量操作](guide/nodes/list.md)：列表的列和筛选、节点分发给谁、同时对多个节点操作、「负载」视图。
  - [节点页面](guide/nodes/page.md)：页眉和横幅，以及「概览」「协议配置」「出口」「历史」「诊断」标签页。
  - [入口](guide/nodes/entries.md)：用户如何到达节点、端口检查、IPv6 入口。
  - [服务器与测量](guide/nodes/server.md)：节点的字段、测量带宽和通道、退役节点。
  - [Agent 版本与状态漂移](guide/nodes/agent.md)：过时的 Agent、Agent 能力、状态漂移、时钟。
- [协议配置](guide/profiles.md)：协议配置是什么，以及它如何成为节点上的服务器。

**协议**

- [Hysteria2](guide/hysteria2.md)：Hysteria2 协议配置设置、证书和混淆。
- [VLESS REALITY](guide/vless.md)：TCP 和 XHTTP 上的 VLESS 协议配置、何时选择它而不是 Hysteria2、如何选择 REALITY 目标、端口和应用。
- [同一节点上的 VLESS 与 Hysteria2](guide/vless-and-hysteria2.md)：分别由什么监听端口、VLESS 占用 TCP 443 时 Hysteria2 站点和 Let’s Encrypt 会发生什么，以及如何让少数用户试用 VLESS。
- [一个 443，多个服务共用](guide/shared-port.md)：VLESS、TrustTunnel 和 MTProto 如何按名称共用同一节点的 TCP 443、哪些不能共用、陌生访问者会看到什么、DNS 记录、在管理后台和通过 MCP 的设置方法、端口卡片及其限制。
- [MTProto（Telegram 代理）](guide/mtproto.md)：仅供 Telegram 应用使用的代理（实验性）：握手中名称的两种选择、用户的密钥和链接、中转，以及它的局限。
- [TrustTunnel](guide/trusttunnel.md)：运行在普通 HTTPS 之上、各平台都有官方应用的 VPN（实验性）：它需要什么、各项设置、用户的 `tt://` 密钥，以及它的局限。
- [DNS 隧道](guide/dns-tunnel.md)：在只有 DNS 能出网的网络中，藏在 DNS 查询里的应急通道（实验性）：需要什么样的域名、在注册商处添加的两条记录及其检查、各项设置，以及谁会收到它。
- [AmneziaWG](guide/amneziawg.md)：AmneziaWG 2.0 和 3.1 协议配置、用户态或内核模块、设备和密钥。
- [WireGuard](guide/wireguard.md)：面向路由器、NAS 和电视盒子的普通 WireGuard，每台设备一个文件或二维码。
- [路由器远程登录](guide/router-remote-sign-in.md)：所有者如何从面板打开装有 Mistgate 的路由器页面：节点和域名、CAA 记录、家中的同意以及一次性链接。
- [WARP](guide/warp.md)：通过 Cloudflare WARP 转发协议配置的流量。
- [经入口节点中转](guide/relays.md)：中转何时能帮到网络封锁了节点的用户、它解决不了什么、入口能看到什么，以及如何添加。

**用户与订阅**

- [用户和分组](guide/users-and-groups.md)：用户、分组、设备、流量限制和有效期。
- [订阅](guide/subscriptions.md)：每人一个链接，以及每个应用会获得哪种格式。
  - [链接与格式](guide/subscriptions/link.md)：链接、六种格式、哪种协议配置在哪里可用、按 User-Agent 匹配的规则、链接保护。
  - [应用会收到什么](guide/subscriptions/apps.md)：响应头、服务器名称、设备上限、应用版本、被拒绝的设备会看到什么。
  - [模板与响应头](guide/subscriptions/templates.md)：自定义响应头、Mihomo 模板、Happ 和 INCY 的路由。
- [客户端应用](guide/client-apps.md)：各平台使用哪些应用、每个应用会收到什么、一键添加链接、kl!ck，以及如何在管理后台和通过 MCP 设置应用。
- [用户页面](guide/user-page.md)：用户自己的页面，包含说明、二维码和流量信息。
- [面向用户的通知](guide/notifications.md)：面向用户的 Telegram 机器人、通知类型及其模式、由所有者批准的草稿、访问中断时的事件，以及设置。

**网络与防护**

- [DNS](guide/dns.md)：用户和分组的 DNS 预设，以及节点的 DNS。
- [BT 下载拦截](guide/torrent-protection.md)：逐节点的 BitTorrent 拦截功能、拦截内容及事件显示的信息。
- [自有伪装站点](guide/decoy-site.md)：用自己的小型站点替换内置伪装页面，并提供让 AI 智能体生成独特站点的现成提示词。
- [在家中 NAT 后运行面板（订阅主机）](guide/subscription-host.md)：无需公网地址运行面板；由一个节点经面板主动建立的桥接在子域名上提供订阅地址和 agent 链接；前提条件、就绪、迁移、关闭、把公网面板搬回家。

**助手**

- [助手](guide/assistant.md)：管理后台中的云端模型，回答节点、用户和错误相关的问题并准备更改，由你来应用；提供商、数据去向、记忆和限制。

### 运维

**监控**

- [运行状况](operations/health.md)：客户端视角检测、节点诊断和告警。
  - [客户端视角检测](operations/health/checks.md)：面板如何像真实客户端一样检查每个协议配置：检测矩阵、数字、MTProto 和 UDP 提示。
  - [节点诊断](operations/health/doctor.md)：对主机的 26 项检查、十一项一键修复，以及将警告标记为正常。
  - [告警](operations/health/alerts.md)：告警如何打开和关闭、类型、角标、按钮和静默。
- [可达性](operations/reachability.md)：能否从某个国家境内访问节点：Globalping、封锁名单、TSPU 探测、每个节点的最近一周和告警。
- [自有探测点](operations/probes.md)：国境内由你控制的路由器或服务器从它自己的网络检查节点；Keenetic、安装、更新、删除、探测点做什么以及网络服务商能看到什么。
- [Telegram 告警](operations/telegram-alerts.md)：机器人、绑定聊天、发送内容和对象，以及面板监视器。
- [面板监视器](operations/panel-watcher.md)：Cloudflare 每分钟检查一次面板，并通过 Telegram 报告服务中断。

**更新**

- [更新](operations/updates.md)：节点自更新、立即或定时更新节点、回滚以及更新面板。
  - [信任与发布包](operations/updates/trust.md)：发布密钥、已签名的清单、节点发布包的来源和下载来源。
  - [更新节点](operations/updates/nodes.md)：带金丝雀节点的滚动更新、立即或稍后更新单个节点、安全保护、暂停、取消和回滚。
  - [更新面板](operations/updates/panel.md)：「更新面板」按钮、备份、自动回退、非 root 服务和手动更新。
  - [渠道与旧 Agent](operations/updates/channels.md)：稳定、测试和开发渠道，以及需要手动更新一次的 Agent。
  - [服务器操作系统](operations/updates/os.md)：在面板中管理服务器的内核、安全更新和重启，以及任务代码。
- [发布版本和签名](operations/releases.md)：发布密钥、可重现构建、签名和发布，以及自建发布包。

**防护**

- [加密备份](operations/backups.md)：配置 R2、妥善保管离线恢复私钥并恢复面板。
- [安全](operations/security.md)：管理后台登录、角色、再次验证、会话、审计、伪装站点和隐藏的管理后台、数据目录和备份，以及恢复访问权限。

**出现故障时**

- [故障排查](operations/troubleshooting.md)：常见问题及其原因查找方法。

### 路线图

- [状态与路线图](roadmap/status.md)：当前版本的功能、后续计划和已知限制。

### 参考

**命令与设置**

- [命令行](reference/cli.md)：所有 `mistgate` 和 `mistgate-node` 命令及标志。
  - [面板命令](reference/cli/panel.md)：`mistgate` 的全部命令：serve、setup、backup、auth、admin-address、mcp、release、edge 和 version。
  - [节点 Agent 命令](reference/cli/node.md)：`mistgate-node` 的全部命令及其标志和环境变量。
- [配置](reference/configuration.md)：所有 `serve` 和 `setup` 标志、每个 `MISTGATE_*` 环境变量以及数据目录布局。

**自动化**

- [API](reference/api.md)：Connect API、API 令牌及其权限级别。
- [MCP](reference/mcp.md)：MCP 服务器、stdio 代理、工具、计划 / 执行和审批。
  - [读取工具](reference/mcp/read.md)：不做任何修改的工具：各自返回什么，哪个权限级别能看到。
  - [变更工具](reference/mcp/write.md)：成对的 plan 和 apply：每个工具的参数，以及何处需要所有者。
  - [制定计划并执行](reference/mcp/plan.md)：“计划 → 执行”流程如何运作，哪些变更需要等待所有者。
  - [节点检测工具](reference/mcp/checks.md)：读取节点检测和集成状态的工具。

**工作原理**

- [架构](reference/architecture.md)：面板、各 Agent 和客户端之间的通信方式。
- [常见问题](reference/faq.md)：常见问题的简短解答。

**对比**

- [与其他面板的比较](reference/comparison.md)：Mistgate 与 3x-ui、Marzban、PasarGuard、Remnawave、Hiddify Manager 和 s-ui 的比较及来源。
- [基准测试](reference/benchmarks.md)：在同一台小型服务器上比较 Mistgate、3x-ui、Remnawave 和 PasarGuard 的内存、CPU、启动时间和负载，并说明方法和限制。
  - [结果](reference/benchmarks/results.md)：自 10 月以来的变化，以及单面板和带 Hysteria2 的单服务器的数据表。
  - [方法与性能剖析](reference/benchmarks/method.md)：Mistgate 的性能剖析、测量方法和引擎基准测试套件。

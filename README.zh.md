<div align="center">

<img src="web/public/favicon.svg" width="96" height="96" alt="Mistgate 徽标">

<h1>Mistgate</h1>

<p>一个自托管面板，用来管理小型 VPN：你自己的几台服务器，以及和你一起用它们的人。</p>

<p>
<a href="#稳定性如何"><img alt="状态：测试版" src="https://img.shields.io/badge/status-beta-f2c46b"></a>
<a href="https://github.com/Mistgate/mistgate/releases/latest"><img alt="最新发布版本" src="https://img.shields.io/github/v/release/Mistgate/mistgate?sort=semver&color=b8acf2"></a>
<a href="https://github.com/Mistgate/mistgate/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/Mistgate/mistgate/actions/workflows/ci.yml/badge.svg?branch=main"></a>
<a href="LICENSE"><img alt="许可证：AGPL-3.0" src="https://img.shields.io/github/license/Mistgate/mistgate?color=b8acf2"></a>
<a href="https://x.com/mistgateapp"><img alt="Mistgate 的 X 账号" src="https://img.shields.io/badge/X-%40mistgateapp-000000?logo=x&logoColor=white"></a>
</p>

<p><a href="https://mistgate.app/zh/docs/"><b>文档</b></a> · <a href="#快速开始"><b>安装</b></a> · <a href="#协议"><b>协议</b></a> · <a href="#功能"><b>功能</b></a> · <a href="#稳定性如何"><b>稳定性如何</b></a> · <a href="#与其他面板的对比"><b>对比</b></a></p>

<p><a href="README.md">English</a> · <a href="README.ru.md">Русский</a> · <a href="README.fa.md">فارسی</a> · <a href="README.tr.md">Türkçe</a></p>

</div>

<img alt="Mistgate 演示：在浏览器中通过 SSH 添加节点，节点获得协议配置后上线，并出现在用户页面上" src="docs/images/video/hero-zh.webp" width="100%">

面板装在一台服务器上，你的 VPN 服务器作为节点接入。其余操作都在浏览器里完成。

- **每人一个链接。** 应用从链接里获取这个人可以用的所有服务器。在浏览器里打开同一个链接，看到的是带说明的页面。
- **服务器由面板来配置。** 面板通过 SSH 登录，安装自己的 Agent，并应用你的协议设置。
- **面板也会检测它们。** 每 5 分钟，面板像应用那样连接每台服务器，连不上就发出告警。
- **VPN 流量不经过面板。** 应用直接连接节点，面板停机时节点照常工作。

不需要 Docker，也不需要数据库服务器：两个 Go 二进制文件，加上 SQLite 和 systemd。

## 快速开始

你需要：

- 一台给面板用的服务器：带 systemd 的 Linux，amd64 或 arm64，TCP 80 和 443 端口空闲；
- 一个直接指向这台服务器的域名，中间不经过 CDN（这里用 `panel.example.com`）；
- 至少再有一台服务器，用来跑 VPN：Ubuntu 22.04 或更新版本，或 Debian 12 或更新版本。

在面板服务器上运行：

```sh
curl -fsSL https://mistgate.app/install.sh | sudo bash -s -- --public-url https://panel.example.com
```

安装程序会检查发布版本的签名，通过 systemd 启动面板，并打印一个一次性的初始设置链接，30 分钟内有效。它不会改动防火墙。检查签名需要支持 `ssh-keygen -Y verify` 的 `openssh-client`，或者 OpenSSL 3.2 及以上版本。各种选项和手动安装见[安装面板](docs/zh/getting-started/install-panel.md)。

然后：

1. 打开初始设置链接，创建所有者账户：使用通行密钥，或使用密码加身份验证器验证码。
2. 在**节点 → 添加节点**中添加一台 VPN 服务器（[添加节点](docs/zh/getting-started/add-node.md)）。
3. 在**协议配置 → 新建协议配置**中建一个协议配置，放到节点上。一个协议配置就是一种协议的一组设置。
4. 在**用户**中添加一个人，把链接发给他（[首批用户](docs/zh/getting-started/first-users.md)）。

能运行 `ssh` 的 AI 智能体可以用[这段提示词](docs/zh/getting-started/ai-agents.md#使用-ai-智能体安装-mistgate)完成安装。所有者账户仍由你自己创建。

## 协议

| 协议 | 用什么打开 |
|:--|:--|
| **[Hysteria2](docs/zh/guide/hysteria2.md)**<br>UDP（QUIC），使用官方内核。支持 Salamander 混淆和端口跳跃。 | Happ、基于 Mihomo 内核的应用、sing-box 应用 |
| **[VLESS](docs/zh/guide/vless.md)**<br>TCP，使用 xray-core。REALITY，或 TLS（直连或放在 CDN 之后）。 | Happ、基于 Mihomo 内核的应用、sing-box 应用 |
| **[AmneziaWG](docs/zh/guide/amneziawg.md)**<br>UDP。3.1 版和 2.0 版，每台设备一个独立密钥。 | AmneziaVPN、基于 Mihomo 内核的应用 |
| **[TrustTunnel](docs/zh/guide/trusttunnel.md)**（实验性）<br>藏在普通 HTTPS 里的 VPN，使用真实证书。 | 官方 TrustTunnel 应用、Mistgate 应用 |
| **[MTProto](docs/zh/guide/mtproto.md)**（实验性）<br>只供 Telegram 使用的代理，不是 VPN。 | Telegram |
| **[Mist](docs/mist-v1.md)**（实验性）<br>Mistgate 自己的协议。设备从一个网络切换到另一个网络时连接不断。 | Mistgate 应用，0.1.11 或更新版本 |
| **[DNS 隧道](docs/zh/guide/dns-tunnel.md)**（实验性）<br>藏在 DNS 查询里的 TCP，用于其他流量都出不去的网络。速度慢：够发消息和打开轻量页面。 | Mistgate 应用，0.1.12 或更新版本 |

实验性协议还很新，没有经过实际使用的检验。先给一两个人试试。

订阅链接包含 Hysteria2、VLESS 和 AmneziaWG，面板根据请求它的应用选择格式。有些应用读不了所有协议配置，见[各格式支持哪些协议配置](docs/zh/guide/subscriptions/link.md#各格式支持哪些协议配置)。AmneziaVPN、TrustTunnel 和 Telegram 的密钥在用户页面上。

[Windows 版 Mistgate](https://github.com/Mistgate/mistgate-client) 是本项目自己的应用，可以配合这些面板，也可以用普通的订阅链接。

不支持 VMess、Trojan、Shadowsocks、TUIC 和普通 WireGuard。如何添加新协议，见[协议插件契约](docs/zh/reference/architecture.md#协议插件契约)。

## 功能

<img alt="Mistgate 各部分如何配合：你使用管理后台，应用从面板获取链接内容，VPN 流量从应用直达节点，节点与面板保持连接" src="docs/zh/diagrams/how-it-fits.svg" width="720">

下面的动图是真实的管理后台，数据是虚构的。

<table>
<tr>
<td width="50%">
<h3>在浏览器里添加服务器</h3>
<p>输入服务器地址，把它的 SSH 密钥和服务商显示的核对一下。面板用自己的密钥或密码登录，在已启用的 UFW 或 firewalld 中开放端口，并安装带签名的 Agent。你也可以自己在服务器上运行一条一次性命令，不给面板 SSH 权限。</p>
<p><a href="docs/zh/getting-started/add-node.md">文档 →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/addnode-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/addnode-light-en.webp"><img alt="“新节点”窗口：服务器地址、登录、检查和安装步骤，直到节点连上" src="docs/images/readme/addnode-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>每人一个链接和一个页面</h3>
<p>页面有五种语言，上面有适用于其手机或电脑的说明、剩余的天数和流量，以及他的设备。流量、期限和设备数量由你限制，分组决定每个人能用哪些服务器。</p>
<p><a href="docs/zh/guide/users-and-groups.md">用户与分组</a> · <a href="docs/zh/guide/user-page.md">文档 →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/link-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/link-light-en.webp"><img alt="管理后台的用户卡片：流量、订阅链接，以及显示二维码的窗口" src="docs/images/readme/link-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>客户端视角检测</h3>
<p>服务器在线，人却可能连不上。所以面板每 5 分钟为每个节点上的每个协议配置建立一条真实的隧道。连续失败两次，你会收到告警。每个节点还会对自己的服务器做 23 项检查。</p>
<p><a href="docs/zh/operations/health.md">文档 →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/health-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/health-light-en.webp"><img alt="检测表：节点与协议以及响应时间，出问题的节点展开后显示原因" src="docs/images/readme/health-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>多种协议共用一个 TCP 443</h3>
<p>许多网络只放行 TCP 443。一个节点可以在这个端口上同时提供 VLESS、TrustTunnel 和 MTProto。Agent 读取客户端请求的域名，把连接转交过去，不做解密。</p>
<p><a href="docs/zh/guide/shared-port.md">文档 →</a></p>
</td>
<td width="50%"><img alt="一个 TCP 443，多个服务：Agent 按客户端请求的域名把连接交给对应的服务" src="docs/zh/diagrams/shared-443.svg" width="100%"></td>
</tr>
<tr>
<td width="50%">
<h3>可以回滚的更新</h3>
<p>没有你的操作，节点不会更新。先更新一个节点，它有最多 5 分钟来通过检查，然后才轮到其余节点。没通过的节点会换回原来的版本，更新随之暂停。如果面板的新版本没能稳定运行，面板也会换回旧版本。</p>
<p><a href="docs/zh/operations/updates.md">文档 →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/updates-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/updates-light-en.webp"><img alt="“更新”页面：先更新并检查第一个节点，再继续更新其余节点" src="docs/images/readme/updates-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>AI 准备更改，由你批准</h3>
<p>助手基于云端模型运行，用的是你自己的 API 密钥，它读到的内容会发给该服务商。在你按下<b>应用</b>之前，什么都不会改变。外部智能体通过 MCP 接入：它对节点、协议配置和共用设置的更改要等你批准。改动少数几个用户不需要批准，默认每小时最多 10 个。</p>
<p><a href="docs/zh/reference/mcp.md">MCP</a> · <a href="docs/zh/guide/assistant.md">文档 →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/assistant-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/assistant-light-en.webp"><img alt="助手：一个问题、带建议更改的回答、“批准并应用”，以及说明已应用的一行" src="docs/images/readme/assistant-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>用模板生成伪装站点</h3>
<p>陌生人打开节点或面板，看到的是一个普通网站。选择一个国家和十种类型之一，面板就会生成一个使用该国语言的站点。也可以用你自己的站点。管理后台只能通过秘密路径或秘密主机名访问。</p>
<p><a href="docs/zh/guide/decoy-site.md#从模板创建站点">文档 →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/decoys-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/decoys-light-en.webp"><img alt="“从模板创建”窗口：国家、类型、新站点的预览和“另一个版本”按钮" src="docs/images/readme/decoys-dark-en.webp" width="100%"></picture><br><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/decoys-sites-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/decoys-sites-light-en.webp"><img alt="生成器做出的五种类型的站点依次划过" src="docs/images/readme/decoys-sites-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>加密备份</h3>
<p>副本保存到你的 Cloudflare R2 存储桶或文件，在离开面板之前就已加密。恢复时，面板先显示副本里有什么，再做更改；恢复前的数据也会保留。</p>
<p><a href="docs/zh/operations/backups.md">文档 →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/backups-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/backups-light-en.webp"><img alt="“从备份恢复”窗口：文件已检查，面板恢复数据后重新上线" src="docs/images/readme/backups-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>服务器系统的更新</h3>
<p>不用逐台登录，就能看到哪些服务器在等待安全更新或重启。可以更新一台，也可以勾选多台依次更新。遇到第一个真正的失败就会停下。</p>
<p><a href="docs/zh/operations/updates/os.md">文档 →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/os-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/os-light-en.webp"><img alt="“服务器系统”标签：各服务器的内核和待装更新，其中一台正在安装，已完成" src="docs/images/readme/os-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>经 WARP 出口</h3>
<p>协议配置可以让流量经 Cloudflare WARP 出去，每个节点一个账号。面板会检查隧道是否正常，以及哪些网站屏蔽了它。WARP 中断时，流量不会改从节点自己的地址出去。</p>
<p><a href="docs/zh/guide/warp.md">文档 →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/warp-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/warp-light-en.webp"><img alt="节点的 WARP 卡片：隧道正常、出口检查通过；下面一张卡片的隧道已中断" src="docs/images/readme/warp-dark-en.webp" width="100%"></picture></td>
</tr>
</table>

### 另外还有

- **应对封锁。** [中转](docs/zh/guide/relays.md)让用户经由你的另一个节点到达服务器。[可达性](docs/zh/operations/reachability.md)检测你的服务器在某个国家境内能否打开；它默认关闭，大多数来源只覆盖俄罗斯。
- **应用的 DNS。** [预设](docs/zh/guide/dns.md)用来选择 DNS 服务器、屏蔽广告，并让某个国家的网站不走 VPN。可以给一个分组，也可以给一个人。
- **Telegram。** 一个机器人[给管理员发告警](docs/zh/operations/telegram-alerts.md)。另一个在期限或流量用完、服务器不可用时[通知用户](docs/zh/guide/notifications.md)。在你设置之前，两个都是关闭的。
- **照看服务器。** 查看节点地址的信誉，以及从节点能打开哪些网站（自 [v0.2.3](https://github.com/Mistgate/mistgate/releases/tag/v0.2.3) 起），[用 UFW 关闭服务器的端口](docs/zh/guide/nodes/server.md#服务器)，[阻止 BitTorrent](docs/zh/guide/torrent-protection.md)。
- **面板不需要公网服务器。** 它可以[在家中的 NAT 后面](docs/zh/guide/subscription-host.md)运行，也可以[在 Cloudflare Workers 上](docs/zh/getting-started/install-edge.md)运行（预览版）。这两种方式都还没有经过实际使用的检验。

部分默认值是为俄罗斯的用户选的，都可以在设置里更改。

## 稳定性如何

这是测试版，而且很新：v0.1.0 发布于 2026 年 10 月 3 日。1.0 之前，API、已存储的设置和节点协议都可能变化。从旧版本升级目前还没有自动化测试。1.0 之前还要做什么，见[状态和路线图](docs/zh/roadmap/status.md)。

我自己就用它管理六台服务器，给家人和朋友用。

- **连接。** 面板停机时，节点按最后一次的设置继续工作；更改某个用户不会重启服务器。在[基准测试](docs/zh/reference/benchmarks.md)中，增删用户和重启面板都没有断开任何连接。
- **测试。** 每次 push 都运行 [CI](.github/workflows/ci.yml)：面板、Agent 和管理后台的测试，竞态检测，`govulncheck`，以及在 Debian 和 Ubuntu 上测试安装程序。使用真实客户端（Hysteria2、AmneziaWG、Xray、mihomo、sing-box）的[端到端测试](scripts/e2e-wsl.sh)在每次发布前手动运行。
- **签名的发布版本。** GitHub Actions 把每个标签构建成草稿版本。我在存有离线发布密钥的机器上从标签重新构建，只签名逐字节一致的二进制文件。面板和节点只安装已签名的构建。[发布版本和签名](docs/zh/operations/releases.md)

Mistgate 是借助 AI 编码智能体开发的。它们写的代码由我审阅，合并什么、发布什么由我决定；上面这些检查对它们的代码和对其他人的代码一视同仁。借助智能体完成的提交带有 `Co-Authored-By` 行，智能体要遵守的规则写在 [AGENTS.md](AGENTS.md) 中。

## 与其他面板的对比

**其他面板领先的地方**：协议数量、社区规模、管理员角色和 Telegram 机器人。如果你需要 VMess、Trojan、Shadowsocks、TUIC 或普通 WireGuard，需要多个管理员，或想在 Telegram 里管理面板，请选用其中一个。

**Mistgate 的不同之处**在于它怎样照看服务器：通过 SSH 添加，用真实的隧道检测，只安装已签名的更新。AmneziaWG 每台设备都有独立的密钥。

**内存。** 面板空闲时占用 39–44 MiB，3x-ui 为 73–76 MiB。如果 VPN 也跑在同一台服务器上，情况就反过来：Mistgate 92 MiB，3x-ui 81 MiB。

<details>
<summary>对照表：Mistgate、3x-ui、Remnawave、Hiddify、PasarGuard、s-ui</summary>

| | Mistgate | 3x-ui | Remnawave | Hiddify | PasarGuard | s-ui |
|:--|:--|:--|:--|:--|:--|:--|
| 无需 Docker 即可运行 | ✅ | ✅ | ❌ | ✅ | 🟡 部分 | ✅ |
| 数据库 | SQLite | SQLite 或 PostgreSQL | PostgreSQL + Redis | MySQL + Redis | SQLite、MySQL、MariaDB 或 PostgreSQL | SQLite |
| 面板空闲时占用 RAM | 39–44 MiB¹ | 73–76 MiB¹ | 436–464 MiB¹ | 未测量 | 273–277 MiB¹ | 未测量 |
| 在面板中添加节点（SSH） | ✅ | ❌ | ❌ | ❌ | ❌ | ? |
| Hysteria2 | ✅ 原生 | ✅ | 🟡 部分 | ✅ | ✅ | ✅ |
| VLESS REALITY | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ |
| AmneziaWG | ✅ 原生，2.0 和 3.1 | ✅ 3.1 | ❌ | ❌ | ❌ | ❌ |
| TrustTunnel | ✅ 实验性 | ❌ | ❌ | ❌ | ❌ | ❌ |
| Telegram 代理（MTProto） | ✅ 实验性 | ✅ | ❌ | ✅ | ✅ 源代码中包含 | ❌ |
| WireGuard | ❌ | ✅ | 🟡 仅通过内核配置 | ✅ | ✅ | ✅ |
| TUIC | ❌ | ✅ | ❌ | ✅ | 🟡 sing-box 内核，仅源代码中包含 | ✅ |
| VMess、Trojan、Shadowsocks | ❌ | ✅ | 🟡 部分 | ✅ | ✅ | ✅ |
| Xray JSON 或 sing-box 订阅 | ✅ 两者都有 | Xray JSON | ✅ 两者都有 | ✅ 两者都有 | ✅ 两者都有 | sing-box |
| 经入口节点中转 | ✅ | 🟡 出站链 | 🟡 手动配置桥接 | ✅ 中转域名 | ? | ? |
| 伪装站点 | ✅ | 🟡 仅 Hysteria2 | ? | ✅ | ? | ? |
| 设备限制 | ✅ | ✅ | ✅ | ? | ✅ | ? |
| 多个管理员和角色 | ❌ 仅一个管理员 | ? | ❌ | ✅ | ✅ | ? |
| 健康检查和告警 | ✅ 客户端视角检测、节点诊断、在某个国家境内检测可达性 | ✅ 隧道监控（需手动开启） | ✅ 状态、Prometheus | 🟡 部分 | 🟡 部分 | 🟡 仅状态 |
| Telegram 机器人 | 🟡 给管理员的告警、给用户的通知 | ✅ | 🟡 部分 | ✅ | ✅ | 🟡 仅第三方机器人 |
| 面向 AI 智能体的内置 MCP 服务器 | ✅ | ❌ | ❌ | ? | ? | ? |

¹ 整个面板进程组空闲时的私有内存，0 到 200 个用户，未连接节点，在 1 vCPU / 1 GB 的测试服务器上测得（3x-ui 包含它的 Xray 内核和 fail2ban）。方法、版本和局限见[基准测试](docs/zh/reference/benchmarks.md)。「?」表示该项目自己的 README 和文档中没有说明。其他项目的「❌」表示它自己明确这样说，或其源代码中没有提到该功能（2026-11-24 的代码搜索）。“原生”指节点上运行的是该协议自己的内核，而不是 Xray 或 sing-box 内的重新实现。

</details>

所有来源（2026 年 10 月 9 日核对，部分于 11 月 24 日复核）见[与其他面板的对比](docs/zh/reference/comparison.md)。

## 文档

全部内容在 [mistgate.app](https://mistgate.app/zh/docs/) 和 [`docs/`](docs/README.md) 中。

- 入门：[概览](docs/zh/getting-started/overview.md)、[系统要求](docs/zh/getting-started/requirements.md)、[首批用户](docs/zh/getting-started/first-users.md)
- 日常运维：[运行状况](docs/zh/operations/health.md)、[更新](docs/zh/operations/updates.md)、[备份](docs/zh/operations/backups.md)、[故障排查](docs/zh/operations/troubleshooting.md)
- 自动化：[CLI](docs/zh/reference/cli.md)、[API](docs/zh/reference/api.md)、[MCP](docs/zh/reference/mcp.md)、[架构](docs/zh/reference/architecture.md)

## 参与开发

欢迎提交缺陷报告、修复和文档改进。[CONTRIBUTING.md](CONTRIBUTING.md)（英文）介绍了构建方法、代码结构和各项检查。编码智能体可以看 [AGENTS.md](AGENTS.md) 和[现成的提示词](docs/zh/getting-started/ai-agents.md#使用编码智能体参与开发)。

## 安全

请私下报告漏洞，见 [SECURITY.md](SECURITY.md)。请备份面板的数据目录 `/var/lib/mistgate`：其中保存着数据库、主密钥和节点所信任的 CA。

## 许可证

[GNU Affero General Public License v3.0 only](LICENSE)。如果你为他人运行修改过的面板，其管理后台中的“源代码”链接（`serve --source-url`）应指向你的源代码。

## Star 历史

<a href="https://www.star-history.com/?repos=mistgate%2Fmistgate&type=date&legend=top-left">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/chart?repos=mistgate/mistgate&type=date&theme=dark&legend=top-left" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/chart?repos=mistgate/mistgate&type=date&legend=top-left" />
   <img alt="Star 历史图表" src="https://api.star-history.com/chart?repos=mistgate/mistgate&type=date&legend=top-left" />
 </picture>
</a>

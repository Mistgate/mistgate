---
title: 节点诊断
description: 每个节点的 Agent 对自身主机运行 26 项检查（v0.2.3 为 25 项，不含节点解析器）。检查只读取内容，任何更改都是单独确认的步骤。
---

每个节点 Agent 都会运行 26 项主机检查（v0.2.3 为 25 项，不含节点解析器）。这些检查只读取内容：`/proc` 和 `/sys` 下的文件、少量配置文件，以及只读命令（`systemctl list-*`、`nft list`、`timedatectl show`、`dmesg`、`journalctl -k`）。任何更改都必须通过另一个单独确认的步骤执行（见下文「修复」）。

## 运行时间

- Agent 连接约 30 秒后运行一次，之后每 10 分钟运行一次（最多增加一分钟随机抖动）。
- 在「运行状况 → 诊断」或节点的**诊断**标签页中选择**重新检查**，会立即请求节点检查，并等待最多 30 秒以获取报告。
- 每项检查最多 10 秒，整轮检查最多 30 秒。检查卡住，或无法在当前主机上运行（例如处于容器中、没有 systemd 或不是 root），会显示为**已跳过**并说明原因，不会报告为正常。
- 超过 25 分钟的报告视为过期：管理后台会将其灰显并显示报告的时间。离线节点仍会显示最近一次报告，但节点重新连接前无法执行修复。
- 早于节点诊断功能的 Agent 会显示为「Agent 版本过旧，无法运行诊断」。请在[更新](../updates.md)页面更新它。

每个项目有四种状态：**正常**、**需要关注**（警告）、**有问题**（失败）和**已跳过**。

## 检查项目

| 检查 | 检查内容 | 需要关注 | 有问题 | 修复 |
|---|---|---|---|---|
| 磁盘空间（`disk_space`） | 使用 `df` 的方式统计 `/` 和 Agent 状态目录所在卷的已用空间及 inode。 | 已用空间达到 80%，或可用空间少于 1 GB | 已用空间达到 92%、可用空间少于 300 MB，或 inode 已用 95% | 当日志至少为 300 MB 时清理日志 |
| 系统日志大小（`journald_size`） | 磁盘上的 systemd 日志大小。基线设置会将其限制为 200 MB。 | 超过 300 MB（限制未生效） | 超过 1 GB | 清理日志 |
| 挂起的进程（`dstate_tasks`） | 三次采样中处于不可中断休眠状态的进程（每次间隔 2 秒）、内核日志中的 QXL/TTM 错误，以及 CPU 空闲 10 分钟时负载仍达到 CPU 数量。 | 存在挂起进程 | 连续两轮检测到挂起进程、QXL/TTM 挂起，或出现空闲负载模式 | 无：从服务商控制面板重启服务器 |
| 时钟（`time_sync`） | 与面板时钟的偏差以及 NTP 是否同步。 | 偏差超过 2 秒，或 NTP 未同步 | 偏差超过 30 秒 | 无：启用 NTP（`timedatectl set-ntp true`） |
| 服务器 DNS 解析（`resolver`） | 检查主机自己的 DNS 解析器能否解析 `www.cloudflare.com`、`www.gstatic.com` 和 `www.google.com`；俄罗斯节点还检查 `gosuslugi.ru`，中国节点检查 `www.baidu.com`。每个域名检测 3 秒，并重试一次。 | 有一个域名解析失败，或响应中位时间超过 500 ms | 两个或更多域名解析失败，或节点所在国家的专属域名解析失败 | 只有在同一轮检测中推荐的 DNS 解析器均有响应时，才修复 DNS 解析器 |
| IPv6（`ipv6`） | 检查全局 IPv6 地址，并通过端口 443 连接两个公共解析器，测试 IPv6 出站连接。 | 有 IPv6 地址但无法建立出站连接（收到 AAAA 记录的客户端会卡住） | 无 | 无 |
| 其他 VPN 的残留（`foreign_vpn`） | 检查 x-ui、Xray、remnanode、hysteria-server 和 `wg-quick@` 的 systemd 单元，VPN 镜像的 Docker 容器，不属于 Mistgate 的 `wg*` 和 `awg*` 接口，以及正在运行的 `xray`、`x-ui` 和 `sing-box` 进程。 | 发现上述任一项 | 其中一项占用了协议配置端口 | 无：是否移除由你决定 |
| 非 Mistgate 防火墙规则（`foreign_nft`） | 检查不属于 Mistgate 的 nftables 表。此检查无法看到旧式 iptables 规则。 | 外部表包含 nat hook | 外部规则重定向、改写或丢弃协议配置端口或端口跳跃范围的流量 | 无 |
| 端口占用（`port_conflicts`） | 检查协议配置端口、端口跳跃范围，以及 Hysteria2 协议配置的 HTTPS 伪装站点和 ACME 的 TCP 端口上的监听套接字。 | 端口跳跃范围内有外部监听程序、TCP 端口被外部进程占用，或协议配置之前无法绑定端口但当前已空闲 | 外部进程占用了协议配置端口 | 仅重启未能绑定端口的协议配置 |
| 网络基线设置（`net_baseline`） | 检查 `fq` 默认 qdisc、BBR 拥塞控制、UDP 缓冲区最大值（`net.core.rmem_max` 和 `net.core.wmem_max`，至少 16 MiB）、Mistgate 的 sysctl 文件和 journald drop-in。新的 UDP 中继套接字从 `net.core.rmem_default` 和 `net.core.wmem_default` 继承的缓冲区至少为 1 MiB；`net.ipv4.udp_mem` 仍会限制 UDP 总内存。conntrack 表至少有 65,536 个条目和 16,384 个 bucket，同时保留更高的现有值。 | 设置与基线不符（conntrack 表是否快满由 `conntrack_fill` 判断） | 无 | 设置不符时恢复基线设置 |
| 证书（`cert_expiry`） | 检查每个 TLS 协议配置实际提供的证书及其是否匹配域名，还会检查 Agent 自身连接面板的证书。 | 协议配置证书剩余不到 14 天；Agent 证书剩余不到 5 天 | 证书剩余不到 3 天、已过期或域名不匹配；Agent 证书剩余不到 1 天 | 仅重启使用自签名证书的协议配置 |
| 内存（`memory_pressure`） | 检查可用内存、swap、内存压力（PSI）以及过去 24 小时内核日志中的 OOM 终止记录。 | 可用内存少于 12%、压力下 swap 使用率超过 50%，或发生 OOM 终止 | 可用内存少于 5%、压力严重，或 OOM killer 终止了 Agent 或 VPN 引擎 | 无 |
| CPU softirq（`cpu_softirq`） | 检查 10 分钟内 softirq 平均占比和 CPU 总使用率。采集到 30 个样本前会跳过。 | softirq 达到 50% | softirq 达到 90%，或 CPU 达到 97% | 无 |
| CPU 窃取时间（`cpu_steal`） | 同样 10 分钟内，虚拟化层分给同一宿主机上其他虚拟机的 CPU 时间平均占比。采集到 30 个样本前会跳过。 | 达到 10% | 达到 25% | 无：请服务商迁移服务器，或迁移节点 |
| 连接跟踪表（`conntrack_fill`） | 内核连接跟踪表的条目数与 `nf_conntrack_max` 之比，以及内核统计的丢弃数。表满时所有新连接都会被丢弃。未加载 conntrack 时跳过。 | 使用率达到 80% | 使用率达到 95% | 无：调大 `net.netfilter.nf_conntrack_max`，或迁移用户 |
| Agent 打开的文件（`agent_fds`） | Agent 打开的文件描述符数量（每条连接占一个）与其软限制之比；服务允许 65,536 个。 | 达到上限的 80% | 达到上限的 95% | 无：以服务方式运行 Agent，或迁移用户 |
| REALITY 目标站点（`reality_target`） | 每个启用的、展示其他站点的 VLESS REALITY 协议配置：目标站点有响应、支持 TLS 1.3 并选用后量子密钥交换 `X25519MLKEM768`（新版客户端会提供它，与不支持的目标握手会失败），且其证书是签发给该名称的、受信任且在有效期内。握手失败会重试一次。没有协议配置展示其他站点时跳过。 | 证书不是签发给该名称、不受信任、已过期或剩余不足 7 天 | 目标无响应、不支持 TLS 1.3，或不支持 `X25519MLKEM768` | 无：在协议配置里换一个目标 |
| 服务器防火墙（`host_firewall`） | 服务器上的防火墙：UFW（是否开启、入站默认策略、Mistgate 规则和其他规则各有多少，以及每个启用配置的端口和跳跃范围是否对所有人开放），或 firewalld 是否在运行。只读：Mistgate 只在 UFW 中开放自己的端口，从不修改其他规则或 firewalld。两者都未开启时配置照常工作，检查只是说明这一点。 | 其他 UFW 规则拒绝了配置端口，或入站默认丢弃且没有规则放行 | — | 无：删除或修改那条规则，或手动放行端口 |
| SSH 防护（`ssh_guard`） | Agent 的 SSH 防护：限制同一地址新建 SSH 连接频率的 nftables 链，以及它覆盖的 SSH 端口。已打开的会话不受影响。 | 防护未设置，或缺少 `nft` 命令 | — | 恢复基线设置（重新设置防护）；没有 `nft` 时请安装 nftables |
| Mistgate 解析器（`node_resolver`） | 节点自己的 DNS 解析器，依据其最近一次自检：是否回应、速度如何、自行解析还是经由服务器。解析器关闭且其地址未提供给任何人时，以及首次检查完成之前跳过。Agent 版本过旧时没有这项检查：节点的**诊断**标签页会有一行说明，并为所有者提供更新页面的链接。 | 自己找不到地址，正在询问备用服务器 | 完全没有回应，或在部分 AmneziaWG 隧道中没有回应 | 重启解析器；VPN 继续运行 |
| 内核头文件（`kernel_headers`） | 检查 AmneziaWG 内核模块所需的头文件、`dkms`、`make` 和 `gcc`。没有 AmneziaWG 协议配置时会跳过；仅当 AmneziaWG 运行在用户态时作为信息显示。 | 请求使用内核模式，但工具缺失且模块未运行 | 无 | 无：参见 [AmneziaWG](../../guide/amneziawg.md) |
| AmneziaWG 后端（`awg_backend`） | 检查 AmneziaWG 使用的后端：内核模块或用户态。没有 AmneziaWG 协议配置时会跳过。 | 主机防火墙丢弃转发流量（Docker 中常见）；内核模式因模块无法加载而在用户态回退运行 | 没有可用后端：缺少 `/dev/net/tun`、服务文件过旧，或内核模式下缺少模块 | 报告 `unit_outdated` 且 Agent 提供修复时刷新服务单元；处于回退时切回内核模块 |
| WARP 出口（`warp_path`） | 检查节点的 WARP 隧道及路由。节点没有 WARP 账户且没有协议配置经 WARP 出口时会跳过。 | 协议配置经 WARP 出口时，WARP 处于暂停状态；或隧道已建立，但最近一次检测失败 | 协议配置经 WARP 出口，但节点没有账户；主机与 WARP 的路由表、规则优先级或接口名称冲突；没有 WireGuard 后端；或 WARP 离线 | 隧道离线或最近一次检测失败时，检查 WARP；如果离线则重连 |
| 单元版本（`unit_generation`） | 检查运行 Agent 的 systemd 单元是否与当前构建版本一致。Agent 手动启动时会跳过。 | 单元版本早于当前构建 | 无 | 刷新服务单元；Agent 会重启，连接可能中断几秒 |
| 安全更新（`security_updates`） | 在 Debian 和 Ubuntu 上检查 unattended-upgrades 是否已安装、有效的 APT::Periodic 设置，以及两个 apt-daily 定时器是否已启用并在运行。此项只读取状态；不会安装更新。Debian 的默认软件源规则也可能包含稳定版更新。 | 未安装软件包，或设置/定时器已关闭 | 无 | 开启安全更新，需所有者确认（Agent 以 root 身份在 systemd 下运行时提供；否则诊断显示手动命令） |
| nftables（`nftables`） | 服务器上是否有 `nft` 命令。Debian 13 的云镜像不带 nftables 软件包，此时 SSH 防护、端口跳跃、WARP 地址伪装和 UDP 交付检测都无法工作：节点能运行，但只有一半功能可用。Agent 只会用节点事件 `nft_missing` 说明一次，而不是每次循环都写一行日志；恢复后记录 `nft_restored`。 | 缺少 `nft`，或上次安装失败 | 无 | 安装 nftables，需所有者确认（Agent 在 Debian 或 Ubuntu 上以 root 身份在 systemd 下运行时提供；否则诊断会显示手动命令 `apt-get install -y nftables`） |

没有 IPv6 但运行 WARP 的节点没有问题：WARP 使用 IPv4 端点；管理后台会将 IPv6 项显示为正常。

警告或问题会打开告警（见[「告警类型」](alerts.md#告警类型)）。证书检查是个例外：它会打开「证书即将到期」告警，而不是诊断告警。

## 修复

一共有 11 项修复。它们已编译进 Agent：面板只发送修复 ID，Agent 会检查参数（必须是节点正在运行的协议配置）。只有 `enable_security_updates` 和 `install_nftables` 会安装软件包，并且都需要所有者确认。修复不会删除数据。

```tour
运行状况
[告警] [用户] [检测] [诊断]* (1)

de1 [重新检查] (2)
正常 · 时钟
需要关注 · 系统日志大小 [清理日志] (3)

journalctl --vacuum-size=200M --vacuum-time=7d
[应用]* (4)
```

1. **「诊断」标签页。** 所有节点的报告。每一项处于四种状态之一。
2. **重新检查。** 让节点现在运行检查，并等待报告，最长 30 秒。
3. **修复按钮。** 节点先以不做任何更改的试运行作答，对话框显示计划。
4. **应用。** 严格执行这份计划。只有所有者可以应用修复。

| 按钮 | 执行内容 | 提供来源 |
|---|---|---|
| 清理日志 | `journalctl --vacuum-size=200M --vacuum-time=7d` | 系统日志大小、磁盘空间 |
| 恢复基线设置 | 重新写入 Mistgate 的 sysctl 文件（`/etc/sysctl.d/90-mistgate.conf`：设置 fq、BBR 和至少 16 MiB 的 UDP 缓冲区最大值）、journald drop-in（`/etc/systemd/journald.conf.d/90-mistgate.conf`：将日志限制为 200 MB）以及 SSH 防护（限制每个地址的新 SSH 连接速率）。 | 网络基线设置 |
| 重启协议配置 | 重启节点上的一个协议配置，或所有启动失败的协议配置。连接会中断几秒，然后自行恢复。 | 端口占用、证书（自签名） |
| 修复 DNS 解析器 | 将主机 DNS 解析器指向节点的**此节点的 DNS 服务器**（节点的**出口**标签页）；如果使用的是服务器自身的 DNS 解析器，则改为所在国家的节点默认设置：俄罗斯节点使用 Yandex DNS（`77.88.8.8`、`77.88.8.1`），中国节点使用 AliDNS 和 DNSPod（`223.5.5.5`、`119.29.29.29`），其他节点使用 `1.1.1.1` 和 `8.8.8.8`。如果使用 systemd-resolved，则写入 drop-in（`/etc/systemd/resolved.conf.d/90-mistgate.conf`）；否则重写 `/etc/resolv.conf`，并将原文件保存为 `/etc/resolv.conf.mistgate.bak`。 | 服务器 DNS 解析 |
| 检查 WARP / 离线时重连 | 立即重新运行 WARP 检查。只有隧道已离线或此次检查达到失败阈值时，才会使用同一账户重新创建已配置的隧道及其路由；否则不会更改任何内容。重连期间，经 WARP 的协议配置可能短暂无法传输流量。如果在点击应用前隧道已恢复，则不会执行任何更改。 | WARP 出口 |
| 刷新服务单元 | 使用固定的临时 systemd 单元运行已安装的二进制，以写入编译好的单元模板、重新加载 systemd 并重启 Agent。节点身份和状态保持不变；连接可能中断几秒。 | 单元版本；报告 `unit_outdated` 的 AmneziaWG 后端 |
| 允许 Mistgate 转发流量 | 在主机上每条默认策略为 `DROP` 的 `FORWARD` 链开头添加带标记的接受规则。规则只匹配：从 `mgawg*` 隧道进入的流量（客户端发起的新连接，但不包括去往容器网桥 `docker*` 和 `br-*` 的流量）、经 `mgawg*` 返回的属于客户端已建立连接的流量（不放行指向客户端的新连接；经 WARP 的客户端流量同样被覆盖），以及转发到当前 Mistgate 中继目标的 DNAT 流量（双向）。其他流量仍由主机防火墙处理。防火墙重载后，Agent 会在定期同步时恢复这些规则；节点退役时会删除这些规则。 | AmneziaWG 后端检测到转发流量被丢弃时 |
| 开启安全更新 | 在独立的临时 root systemd 单元中运行内置的 `host enable-security-updates` 命令。若未安装 unattended-upgrades，则从节点现有的 apt 软件源安装；只将已关闭的 APT::Periodic 设置写入 `/etc/apt/apt.conf.d/99mistgate-security-updates`，并取消屏蔽、启用并按原有计划启动 apt-daily 定时器（关闭期间错过的每日运行不会立即开始）。它绝不会运行 `apt-get upgrade` 或 `unattended-upgrade`，不会重启服务器，不会修改 `Automatic-Reboot`，也不会编辑 `50unattended-upgrades`。若另一个 apt 进程持有锁，最多可能需要 20 分钟。 | 安全更新 |
| 安装 nftables | 在独立的临时 root systemd 单元（`mistgate-install-nftables`）中运行内置的 `host install-nftables` 辅助程序。它会等待其他包管理器结束（最多 20 分钟），运行 `apt-get install nftables`（第一次失败时先 `apt-get update` 再试一次），不安装其他任何东西。Agent 不会重启：它会在下一次循环（一分钟内）自行找到 `nft`，并设置 SSH 防护、端口跳跃和 WARP 路由。如果失败，检查会说明原因并再次提供该修复。 | nftables |
| 切回内核模块 | 重新询问节点：当前运行内核的 AmneziaWG 模块是否已加载。若已加载，AmneziaWG 协议配置会在模块上重建，已连接设备最多暂停约 20 秒；若未加载，则不做任何更改，节点会提示先构建模块。它不构建也不安装任何内容。 | AmneziaWG 后端（处于用户态回退时） |
| 重启解析器 | 重新启动节点自己的 DNS 解析器、其套接字以及 AmneziaWG 隧道的规则，然后进行检查。VPN 继续运行，开关保持不变。如果端口被其他程序占用，则无济于事。不支持此操作的 Agent 不会提供该按钮：此时请在服务器上用 `systemctl restart mistgate-node` 重启 Agent，节点的 VPN 会中断几秒钟。 | Mistgate 解析器 |

如需手动撤销此修复，请删除 `/etc/apt/apt.conf.d/99mistgate-security-updates`。对于修复前处于禁用状态的每个定时器，请运行 `systemctl disable --now <timer>`（`apt-daily.timer` 或 `apt-daily-upgrade.timer`）。如果此修复安装了软件包，请运行 `apt-get remove unattended-upgrades` 将其删除。任务日志（`journalctl -u mistgate-security-updates`）会记录执行内容。

点击「应用」后任务会继续在后台运行：运行期间，重新检查显示**正在开启自动安全更新…**，结果会在下一次定时诊断（10 分钟内）或点击**重新检查**后出现。如果任务失败，该项会说明原因，并再次提供修复。

已经开始的 `apt-get install` 不会被任务的 20 分钟时限中断；只有服务自身 30 分钟的时限或重启可能在中途停止它。如果发生这种情况，apt 会提示 "dpkg was interrupted"：请以 root 身份运行 `dpkg --configure -a`，然后点击**重新检查**。

修复分为两步：

1. 点击诊断项目或其告警上的修复按钮。面板会请求节点说明将执行什么操作（「正在询问节点它会怎么做…」）；节点会返回一份不会更改任何内容的试运行计划。
2. 对话框会显示计划，例如修复前后的日志大小，或要重启的协议配置以及会中断的连接数。选择**应用**会严格执行该计划。

计划有效期为 10 分钟，只能使用一次，并且绑定到节点、修复及其参数。每个节点一次只能运行一项修复。两个步骤都会记入审计日志。修复成功后，节点会重新运行受影响的检查；已被修复解决的告警会以「已修复」状态关闭。刷新服务单元时，应用结果会在重启前发送到面板；Agent 重新连接后会再次报告。应用修复需要所有者权限。

修复失败时，对话框会说明原因：

| 错误 | 含义 |
|---|---|
| `unknown_fix` | 此节点的 Agent 不认识该修复 |
| `bad_params` | 节点拒绝了这些参数 |
| `not_applicable` | 问题已消失，或主机无法执行该修复 |
| `unsupported_host` | 此类主机不支持该修复 |
| `busy` | 节点正在执行其他修复 |

没有修复操作的检查会打开**手动处理**区块，并显示要在节点上运行的命令：启用时间同步、查找端口占用进程、读取防火墙规则，或提示从服务商控制面板重启服务器。

## 此节点属正常

有些警告是可以接受的实际情况：例如 Docker 自己的 nftables 表，或主机没有可用 IPv6。诊断项目或其告警上的**对此节点属正常**会阻止此项目触发告警，也不会将其计入角标。项目会显示为**已标记为正常**，并说明由谁在何时接受。

- 只能接受警告（需要关注），不能接受问题；证书警告也不能接受。
- 接受操作针对节点报告的具体情况（其 detail code）。节点针对该项报告了不同情况或检查转为问题时，接受状态会自行结束。无法发送 detail code 的旧 Agent 无法接受其警告。
- **重新计入**会撤销接受操作。
- 已接受警告对应的告警会以「已标记为正常」状态关闭。

## 后续步骤

- [告警](alerts.md)：告警如何打开、关闭和静默。
- [客户端视角检测](checks.md)：面板像真实客户端一样连接每个协议配置。
- [权限](../health.md#权限)：运行状况页面上的角色和 API 令牌。

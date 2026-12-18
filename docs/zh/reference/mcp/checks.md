---
title: "节点检测工具"
description: "节点检测与集成状态的读取工具：IP 地区、网站、从俄罗斯的可达性。"
meta:
  服务器: "面板的 MCP"
  访问: "API 令牌及其权限级别"
---

*表格*

## 节点检测工具

这些工具读取节点检测的结果和集成的状态。它们遵循[读取工具](read.md)的规则：参数仅接受 ID 和普通文本，不接受 URL，节点可使用其 ID 或精确名称指定。任何返回内容都不包含节点地址，无论完整还是打码：面板只在内存中判断地址，仅保存一个用于发现地址变化的标记。手动启动检测由所有者在管理后台完成，不是 MCP 工具。节点检测仅在 VPS 版中提供。

每个部分的工具会与其读取的检测一同加入该部分的表格：`| 工具 | 权限级别 | 返回内容 |`。

## IP 地区

| 工具 | 权限级别 | 返回内容 |
|---|---|---|
| `node_ip_region` | 只读 | 节点地址所在的国家，IPv4 与 IPv6 分别给出：GeoIP 数据源的共识（面板自带的离线数据和节点从公共服务取得的回答）、有多少回答及多少一致、与节点所设国家是否相符以及连续多少次检测不符（两次起告警）、不一致或未回答的数据源、显示国家的服务、各服务能否通过该地址使用的标志（无验证码搜索、YouTube Premium 与 Music、ChatGPT、访客访问 Reddit、Netflix）、近 30 天的变化，以及 IPv4 与 IPv6 是否不同。只读取已保存的结果，不会启动任何检测。 |
| `node_ip_reputation` | 只读 | 地址类型（托管、移动）、AS 号与组织、是否为已知匿名化服务、持有该地址的公开名单（Tor 出口、Spamhaus DROP），以及俄罗斯封锁名单是否包含它。只读取已保存的结果，不会启动任何检测。 |
| `node_check_sources` | 只读 | `check`（`ip_region` 或 `site_reach`，留空为两者）。节点检测所询问的公共服务的开关：IP 地区检测给出每个来源，网站访问检测给出每个网站和对照网站，各带 `host`、`group` 和是否开启（`enabled`），以及关闭的数量（`off`）。关闭的来源不会被任何节点询问，也不计入结论。`opt_in` 表示开启前一直关闭的来源；`canary` 表示没有它 IP 地区检测就无法运行的那一个。同一个 id 可以是一项检测的来源，也可以是另一项检测的网站，所以开关要用 `check` 和 `id` 一起指明。只读取已保存的结果，不会启动任何检测。 |

节点的已保存结果由所有者刷新：IP 地区检测对每个节点每天在各自的时间运行一次，节点地址变化时运行，也可由所有者在管理后台点击按钮运行。超过 36 小时的检测显示为 `stale`。

### 关闭某项服务

所有者可以关闭检测所询问的每一项公共服务（`node_check_sources` 列出它们，`node_check_source_plan` 修改其中一项）。之后面板不会把它放进发给节点的列表，任何节点都不会询问它。关闭的来源显示为 `disabled`：它不算在未答复的来源里，不会让一次运行变成 `partial`，也不参与投票，因此共识、“k / n” 数字、IPv4 与 IPv6 的分歧以及告警会立即随之变化，无需重新运行。来源已关闭的标志不再评判，其告警会关闭。金丝雀（`cloudflare`）是 IP 地区检测不可缺少的来源：它关闭时，检测状态为 `sources_off`，什么都不会运行。网站访问检测同样需要一个开启的对照网站和一个开启的网站。过旧、不认识该列表的代理会询问所有来源，所以面板从不向它发送空列表。

### 数据与署名

面板使用自带的离线数据投票，因此面板不会把节点地址发送给任何第三方：面板已保存的 IPtoASN 表，以及面板每月下载到数据目录的 DB-IP Lite Country 数据库。Tor 出口名单和 Spamhaus DROP 每天整体下载一次。节点本身从自己的地址向公开的“我的地址是什么”服务以及被检测的服务发起请求，与该地址的任何客户端一样。

IP Geolocation by DB-IP (<https://db-ip.com>)。DB-IP Lite Country 数据库采用 [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/) 许可。

通过离线数据库和各项服务判断的节点地址所在国家、各项服务的可用性标志以及地址信誉，IPv4 与 IPv6 分别给出。

## 网站

节点能访问所有者清单中的哪些网站：限制部分国家访问的网站，以及在俄罗斯被封锁的网站。

| 工具 | 权限级别 | 返回内容 |
|---|---|---|
| `node_site_access` | 只读 | `node`、`family`（4 或 6，留空为两者）。从节点自己的地址能打开哪些网站，IPv4 与 IPv6 分别给出，分为两组：`geo_restricted`（限制部分国家访问的网站）和 `blocked_in_ru`。每组给出：打开了多少（`available` / `answered`、`total`）、多少为 `geo_blocked`（网站自己的拒绝页面或 451）、多少为 `blocked_network`（DNS、连接或 TLS 被切断），以及未能打开的网站及其结论和停在的层（`dns_fail`、`dns_stub`、`tcp_refused`、`tcp_timeout`、`tls_reset`、`tls_cert`、`body_marker`、`redirect_region`、`http_status`）；打开的网站只计数。要求人工验证的网站（`challenge`）或没有明确答复的网站（`unknown`）不计入 `answered`。重定向和 Cloudflare 的 403 不算封锁。如果对照网站没有打开，状态为 `error` 且为 `control_failed`，之前的数据保留。只读取已保存的结果，不会启动任何检测。 |

网站检测从节点自己的地址访问每个网站：用节点的解析器解析域名，连接 443 端口并校验证书，发出一次请求，最多一次重定向和 64 KB 页面。每个节点每天在各自的时间运行一次，节点地址变化时运行，也可由所有者在管理后台点击按钮运行（同一节点至少间隔 30 分钟）。超过 36 小时的检测显示为 `stale`。网站清单保存在面板中；用来识别网站拒绝页面的短语是这项检测最脆弱的部分，因此没有被任何规则识别的页面保持 `unknown`，不会被算作封锁。清单的基础来自 [censorcheck](https://github.com/vernette/censorcheck)（MIT，© 2025 Nikita Skryabin）。

## 从俄罗斯的可达性

节点端口从俄罗斯境内看起来如何、通往节点的路径上的 DPI 阻断、延迟地图，以及整个节点集群的检测汇总表。

| 工具 | 权限级别 | 返回内容 |
|---|---|---|
| `node_tspu_matrix` | 只读 | `node`、`family`（4 或 6，默认 4）。根据各数据源（Globalping、TSPU 探测、自有探测点、cheburcheck）的最新一轮，给出节点端口从面板所观察国家看起来如何：每个端口和协议有多少站点能看到（`open` / `answered`、`pct`）、握手后被切断的（`dpi_cut`）、被拒绝的和无响应的、结论（80% 起 `ok`，50% 起 `partial`，`bad`，`unknown`）及其可信度（`eyeball`、`dc_only`、`uncertain`）；最多 30 个站点，含网络、类型和每个端口的状态；带 `address_shared` 标记的数据源（Globalping 和 cheburcheck 会拿到节点地址）及其状态。UDP 端口始终为 `unknown`。对位于该国家的节点还有 `outbound`：它自己的 TSPU 探测看到的其他节点。调用本身不做任何测量。只显示节点名称。 |
| `node_latency_map` | 只读 | `node`、`hours`（1 到 720，默认 24）。按分组（`ru`、`neighbors`、`europe`、`world`）给出到节点的往返时间和丢包：点数、最小、平均和最大值、`loss_pct`、有丢包或偏慢的点（`lossy_points`）以及最差的点。`no_points` 的分组没有被测量。数据来自 Globalping、自有探测点和集群中的其他节点。只显示节点名称。 |
| `fleet_checks_summary` | 只读 | 无参数。每个活动节点一行：声明的国家与数据库得出的国家、服务标志、能访问的网站、从俄罗斯有多少站点能看到其主端口（`tspu_open` / `tspu_answered`、`dpi_cuts`）、近 24 小时丢包最严重的分组，以及每项检测的状态。从未运行过的检测显示 `never_run`。包含到舰队中俄罗斯节点的最近一次成功测速：`speed_down_mbit_s`、`speed_up_mbit_s`、`speed_ping_ms`、`speed_at_unix`、`speed_target`（节点名称）。只显示节点名称。 |
| `node_speed` | 只读 | `node`、`weeks`（1 到 26，默认 12）。面板保存的该节点到舰队自有俄罗斯节点的每周速度：单个 TCP 连接的 `down_mbit_s` 和 `up_mbit_s`，`ping_ms`（中位数）和 `jitter_ms`，时间（`at_unix`），测速对端（`target_name`，名称），流量（MB），以及此前各周的 `history`（最新在前）。`state` 为 `done`、`stale`（超过 10 天）、`error`（带简短的 `error` 代码，如 `timeout` 或 `unreachable`；`last` 保留此前的一次）、`never_run`、`queued`、`running`、`unsupported`（代理尚不支持测速）、`node_offline` 或 `no_target`。`target` 表示测速点是否可用：`ok`、`no_target`（舰队中没有国家为 RU 的节点，因此不测速，也不会显示为慢）或 `target_offline`。它只读取已保存的结果，不会启动任何测速。只显示节点名称，从不显示地址。 |

每周从每个节点向舰队中国家为 RU 的节点测速一次，使用单个 TCP 连接（十次 ping，然后每个方向最多 64 MiB 或 8 秒，每次约 100 到 130 MiB），绝不会有两个节点同时测向同一个俄罗斯节点。所有者可在管理后台手动启动，同一节点每小时最多一次。不使用任何公共测速服务。

## 集成

面板所连接内容的状态：管理员和用户的 Telegram 机器人、备份、订阅主机以及节点检测的数据源。

| 工具 | 权限级别 | 返回内容 |
|---|---|---|
| `integrations_status` | 只读 | `problems_only`（可选）。面板所连接内容的状态：先列出需要关注的行（`needs_action`、`degraded`、`broken`），每行带简短的原因代码、可处理的页面、所依赖和所影响的项目；其余行只按状态给出数量。不会当场检查任何内容，返回的是面板已知的状态。只有所有者能看到的行，对较低角色的令牌显示为 `needs_owner`；Cloudflare 版不具备的功能显示为 `edition_unavailable`。不返回令牌、聊天 ID、存储桶名或地址。 |

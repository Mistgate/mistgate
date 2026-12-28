---
title: "变更工具"
description: "每个变更都是一对 `<tool>_plan` 和 `<tool>_apply`：参数，以及何处需要所有者。"
meta:
  服务器: "面板的 MCP"
  访问: "API 令牌及其权限级别"
---

*表格*

## 变更工具

每项变更都有一对方法：`<tool>_plan` 和 `<tool>_apply`。

| 工具 | 权限级别 | 参数 | 需要所有者审批 |
|---|---|---|---|
| `user_create` | 操作员 | `name`（1 到 64 个字符，不区分大小写且唯一）、`group_id`，以及可选的 `quota_bytes`、`quota_reset`（`none`、`day`、`week`、`month`（默认值）、`rolling_month`）、`term_days`（最多 3650）、`device_limit`（最多 100）、`apps`（`happ`、`amnezia`、`telegram`）、`nodes`（`all` 或 `node_ids`）、`speed_limit_bps`（每人：其所有设备在同一节点上合计）、`device_speed_limit_bps`（每台设备）、`dns_preset_id` | 否 |
| `user_update` | 操作员 | `user_id`，可选的 `subscription_name`（最多 64 个字符；为空时使用 `name`），以及需要更改的字段（同上，但使用 `expires_unix` 替代 `term_days`；计划会同时写明两种限速：每人在单个节点上的限速和每台设备的限速）。`group_id` 是主分组。`add_group_ids` 和 `remove_group_ids` 以增量方式更改附加分组（一个用户最多属于 16 个分组；不能移出主分组）；计划会写明分组，并根据面板自己的检查写明用户将获得和失去的协议配置和节点。`page_password`（`change`、`remove` 或 `restore`）更改该用户自己页面的密码：计划会写明操作，新密码由所有者在管理面板中查看，你看不到；已移除的密码在 `user_get` 和 `users_search` 中显示为 `page_open` | 否 |
| `users_nodes_set` | 操作员 | `user_ids`（1 到 50）或 `group_id`（以该分组为主分组或附加分组的所有人，最多 500 人），以及且仅以下之一：`all`（这些人使用所有节点，包括之后新增的节点；其自己的节点列表保留，之后关闭“所有节点”时会恢复）、`add_node_ids`（加入不使用所有节点的人的自己列表）或 `remove_node_ids`；节点按 id 或完整名称给出。用户在其某个分组提供该节点、且（使用所有节点或该节点在其列表中）时获得该节点：本工具修改后一半。计划按人列出扣除分组排除项后他们实际获得和失去的节点（`users`，另有按节点统计的 `nodes_gained` 和 `nodes_lost`）；其分组不提供的节点显示为“其分组不提供”（`nodes_not_given`），绝不算作获得；被跳过的人在 `users_skipped` 中附带原因（`all_nodes`：已使用所有节点；`unchanged`；`last_node`：移除会让其一个节点都不剩）。每个被更改的人都计入令牌的每小时用户更改限额，超出限额的计划会等待所有者批准（`user_change_limit`） | 仅在超出令牌每小时限额时 |
| `user_disable` | 操作员 | `user_ids`（1 到 50） | 超过 3 位用户时 |
| `user_enable` | 操作员 | `user_ids`（1 到 50） | 否 |
| `user_reset_traffic` | 操作员 | `user_ids`（1 到 50） | 超过 3 位用户时 |
| `device_revoke` | 操作员 | `user_id`、`device_id`，可选 `block`（在所有者于管理后台解除拉黑前，这个设备 ID 无法再次注册；报告其他 ID 的应用算作新设备；只有会发送设备 ID 的应用才能被拉黑） | 否 |
| `router_refresh` | 操作员 | 装有 Mistgate 的路由器的 `user_id` 和 `device_id`：路由器下次访问面板时会获取订阅。如果路由器的主人给面板的权限不够、同一命令尚未完成，或路由器上的版本不认识该命令，则会拒绝 | 否 |
| `alert_mute` | 操作员 | `alert_id`、`duration_s`（最多 604800；0 表示取消静默） | 否 |
| `alert_close` | 操作员 | `alert_id`；关闭告警且不发送通知，同一问题持续期间保持关闭 | 否 |
| `subscription_app_upsert` | 操作员 | `platform`（`ios`、`android`、`windows`、`macos`、`linux`）和 `name` 用于指定应用；更改现有应用时只传入变更字段；新应用至少要传入 `kind`：`kind`（`happ` 接收订阅链接，`amnezia` 接收 AmneziaWG 密钥）、`download_url`、`add_link_template`（占位符 `{url}`、`{url_enc}`、`{name_enc}`）、`description`（最多 80 个字符）、`recommended` | 始终 |
| `subscription_app_remove` | 操作员 | `platform`、`name` | 始终 |
| `subscription_rules_set` | 操作员 | 完整的有序 `rules` 列表，每项为 `ua_contains` 加 `format`（`base64_uris`、`user_page`、`decoy`、`mihomo_yaml`、`xray_json`、`singbox_json`）；第一个匹配项生效 | 始终 |
| `subscription_texts_set` | 操作员 | 仅需更改的字段：`title`、`announcement`、`support_url`、`update_interval_hours`、`server_name_template`、`response_headers`（自定义响应头的完整有序列表：`name`、`value`，可选 `base64`、`formats`（`base64_uris`、`mihomo_yaml`、`xray_json`、`singbox_json`；为空表示全部）和 `groups`（分组 ID；为空表示所有分组）；`[]` 表示全部移除；与保存**订阅 → 响应头**时的检查相同：被保留的名称会被拒绝，最多 20 项） | 始终 |
| `subscription_link_limits_set` | 操作员 | `mode`（`track`、`enforce`、`strict`）、`link_awg`（在链接应用中包含 AmneziaWG）、`link_auto_select`（在 Mihomo、sing-box 和 Xray JSON 中把 Auto 放在最前）、`link_auto_interval`（Auto 检测的间隔秒数：60、120、300 或 600），或任意组合。严格模式的计划会报告将被拒绝的共享链接用户；关闭 `link_awg` 会报告下次拉取时将被移除的链接密钥（Mistgate 应用的密钥不在其中） | 始终 |
| `subscription_page_set` | 操作员 | 仅需更改的字段：`show_announcement`、`show_support`、`show_qr`、`device_self_service`、`page_password`、`dns_choice`、`ru_direct_key`、`show_node_names`、`happ_ping`（`off`、`tcp`）和 `happ_ping_on_open` | 始终 |
| `subscription_mihomo_template_set` | 操作员 | `name`（1 至 60 个字符，不区分大小写且唯一）以及 `yaml`（完整文本，最多 64 KiB，只能有一个 YAML 文档；名称尚不存在时必填）、`group_ids`（获得该模板的分组的完整列表；`[]` 表示不给任何人；一个分组最多只有一个模板），或单独的 `remove: true`。检查方式与在**订阅 → Mihomo 模板**中保存完全相同；含有清洗标记（`[redacted]`、`[token]`、`[key]`、`[link]`、`[uuid]`、`[confirm]`、`[private key]`、`[config]`）的文本会被拒绝，代码为 `template_has_redaction_markers` | 始终 |
| `subscription_routing_set` | 操作员 | `name`（1 至 60 个字符，不区分大小写且唯一；也是应用显示的 `Name`）和 `profile`（所有者粘贴的内容：`happ://routing/onadd/…`、`incy://…` 或 `://routing/add/…` 链接、JSON 的 base64，或 JSON 本身；最多 128 KiB 文本，读取后最多 32 KiB；对尚不存在的名称必填）、`mode`（`add_and_turn_on` 或 `add_only`；省略时采用粘贴链接自带的模式）、`group_ids`（按主分组得到此配置的分组的完整列表；`[]` 表示无人得到）或 `all_groups: true`（二者不能同时给），或单独的 `remove: true`。读取方式与在**订阅 → 路由**中保存完全一致：只保留应用文档中列出的字段；类型错误、geo 文件或 DoH 地址不是 `https`、配置超过 32 KiB 都会被拒绝；含有清理器标记（`[redacted]` 等）的文本以 `template_has_redaction_markers` 拒绝 | 总是 |
| `dns_settings_set` | 操作员 | `default_preset_id`、有序的 `link_preset_ids` 和 `link_default_preset_id`；只需提供要更改的字段 | 始终 |
| `group_create` | 操作员 | `name`，可选 `profile_ids`、`dns_preset_id`（留空则使用实例默认值）、`color` 和 `disabled_node_ids`。分组没有备注和配额字段 | 否 |
| `group_update` | 操作员 | `group_id` 以及仅需更改的字段：`name`、`profile_ids`、`dns_preset_id`、`color`、`disabled_node_ids` | 始终 |
| `node_sharing_set` | 操作员 | 计划：`node`、`mode`（`all`、`listed` 或 `none`），`listed` 时还需 `group_ids`（来自 `groups_list`）；应用：仅 `confirm_token`。选择节点分发给哪些分组：`all` 为所有分组，包括之后新建的分组；`listed` 只给所列分组，之后新建的分组不会获得该节点；`none` 不给任何分组，直到你把它分给某个分组。计划会写明节点、将获得它的分组，以及有多少人获得和失去它（使用全部节点或选择了该节点的活跃用户）、变更后实际有多少人获得它（`people_receiving`），以及获得该节点的分组中有多少人被自己的列表挡住（`people_held_by_list`；`users_nodes_set` 可解决）；若计划之后分发状态发生变化，应用会被拒绝。用 `group_update` 为分组打开被保留的节点会被拒绝（`node_held`）：请使用本工具。 | 始终 |
| `group_delete` | 操作员 | 无人以其为主分组的分组的 `group_id`。作为某人主分组的分组会被拒绝；请先用 `user_update` 移动成员。以其为附加分组的用户只是离开该分组（计划会统计人数） | 否 |
| `dns_preset_create` | 管理员 | `name`、`description`、`servers`，可选 `split`（规则由 `suffixes`、`geo` 和 `servers` 组成；`geo` 可填 `cn`、`ru` 等国家代码，或写成 `geosite:<名称>` 的网站分类，例如 `geosite:telegram`：面板只检查名称的格式，名称不存在时由应用提示）、`ipv4_only`、`split_direct`、`preferred_transport`（`plain`、`dot`、`doh`）、`block_ads`, `block_max`, `torrent_direct` | 始终 |
| `dns_preset_update` | 管理员 | `preset_id` 以及可编辑字段：`name`、`description`、`servers`、`split`、`ipv4_only`、`split_direct`、`preferred_transport`、`block_ads`, `block_max`, `torrent_direct` | 始终 |
| `dns_preset_delete` | 管理员 | `preset_id`；内置预设和实例默认预设会被拒绝，用户和分组将回退到实例默认值 | 始终 |
| `resolver_rules_set` | 管理员 | 只给需要改动的内容：`allow_add`、`allow_remove`、`block_add`、`block_remove`，均为网站列表（域名或页面地址；单段名称、`co.uk` 这样的整个域区和 IP 地址会被拒绝）。要解除某个网站的屏蔽，把它放进 `allow_add`。每个列表最多 1000 个名称。面板、订阅和节点的域名永远不会被屏蔽，对它们上级域名的屏蔽规则也不起作用。屏蔽规则优先于广告拦截列表中的例外；开头的 `www.` 会被去掉 | 始终 |
| `announcement_upsert` | 管理员 | `tag` 和 `titles`（按语言 `en`、`ru`、`zh`、`fa`、`tr`，至少一种，每条最多 120 个字符）；可选 `texts`（最多 1000 个字符，仅限已有标题的语言）、`date`（`YYYY-MM-DD`，UTC）、`pinned`、`ends`（最后显示的一天）；传入 `id` 则替换该公告，替换后恰好是所给内容 | 始终 |
| `announcement_delete` | 管理员 | 公告的 `id` | 始终 |
| `profile_create` | 管理员 | 计划：`protocol`、`name`、可选 JSON `settings`（缺少的字段使用协议默认值）、`node_ids`、现有 `group_ids`、`port_overrides`（节点 ID 到端口）、`sni_overrides`（节点 ID 到该节点上新入站的名称，用于多个服务按 SNI 共用的 TCP 端口）、`allow_lossy_port`；执行：仅 `confirm_token`。对于标记为 `x-secret` 的敏感字段，省略该字段、使用 `"••••"` 保留原值，或使用 `"$generate"`；不得传入明文值。普通 [WireGuard](../../guide/wireguard.md) 即 `protocol` 为 `awg`、`settings` 中为 `{"version": "wg"}` | 始终 |
| `profile_update` | 管理员 | 计划：`profile_id`、可选 `name`、RFC 7386 JSON Merge Patch `settings_patch`（省略的敏感字段会保留原值；拒绝补丁中的 `null` 值）、`allow_lossy_port`；执行：仅 `confirm_token`。敏感字段遵循相同规则：省略、`"••••"` 或 `"$generate"` | 始终 |
| `profile_deploy` | 管理员 | 计划：`profile_id`、`add_node_ids`、`remove_node_ids`、现有 `add_group_ids`、`remove_group_ids`，可选 `port_overrides`、`sni_overrides` 和 `allow_lossy_port`；执行：仅 `confirm_token`。`port_overrides` 用于新添加的节点：已有该协议配置的节点，其端口由 `node_update` 更改 | 始终 |
| `node_fix` | 管理员 | `node`、诊断报告中的 `fix_id`；检查项列出参数时还需提供 `params` | 始终 |
| `node_decoy` | 管理员 | `node`、`mode`（`builtin`、`panel`、`own`）、`own` 模式下 `bundle_base64`（最多 2 MiB 的 base64 ZIP 或 TAR）与 `files`（`{path, content}` 或 `{path, content_base64}` 列表：最多 64 个文件、路径不超过 200 个字符、总计 2 MiB、根目录有 `index.html`；计划列出文件及大小和 SHA-256，不显示内容）二选一，且只能给一个 | 始终 |
| `decoy_site_ready` | 管理员 | 草稿的 `site_id`。将其标记为就绪，之后才能放到节点或面板上；其文件必须通过必需的检查。就绪的站点在分配之前不在任何地方 | 始终 |
| `decoy_site_assign` | 管理员 | `site_id`，`nodes`（id 或精确名称，最多 20 个）和/或 `panel`（面板自身的公开地址），以及 `mark_ready`（没有它草稿会被拒绝；有它则在同一计划中先将站点标记为就绪）。站点会替换各目标当前提供的内容：计划列出每个目标现在显示什么（`replaces`）、站点的警告（`shared_domains`：站点所在的节点没有共同的可注册域名，访客可能看出它们属于同一方）以及将显示的版本。计划之后站点又被保存时，apply 会拒绝（`decoy_site_changed`） | 始终 |
| `decoy_site_unassign` | 管理员 | `site_id`，`nodes`（站点所在的节点）和/或 `panel`，以及 `fallback`（默认 `builtin`，或 `panel`：改为提供什么）。站点仍留在库中 | 始终 |
| `decoy_site_version` | 操作员 | **就绪**站点的 `site_id`，以及整个站点（`files` 或 `bundle_base64`），或在当前版本之上的 `change_files` / `remove_files`。计划列出新增、更改和删除的文件及其大小（不含正文），并说明有多少节点会立即收到新文件；与当前版本相同的文件会被拒绝。计划之后站点又被保存时，apply 会拒绝（`decoy_site_changed`） | 始终 |
| `decoy_site_revert` | 管理员 | `site_id` 和 `version`（来自 `decoy_site_get` 的较早版本）。它会保存为新版本，站点所在的节点立即收到其文件；计划列出将变化的文件 | 始终 |
| `decoy_site_delete` | 管理员 | 不在任何节点也不在面板上的站点的 `site_id`（否则返回 `decoy_site_in_use`：先撤下）。连同所有版本一并永久删除 | 始终 |
| `node_update` | 管理员 | `node` 以及仅需更改的字段：`name`、`country_code`、`location`、`provider`、`notes`，各入站的 `direct_in_subscriptions` 开关，以及 `reality_target`：由 `inbound_id` 和 `target` 组成的列表（本节点在 REALITY 服务器上向陌生访问者展示的站点 `host:port`，取代协议配置的目标；留空 = 协议配置自己的目标；站点名取自 `node_neighbor_sites`）。新目标会重启服务器，用户刷新订阅后才能再次通过它连接；计划会说明陌生访问者现在和之后看到什么。目标若是你某个节点或面板的地址，或是你的某项服务持有证书的名称，会被拒绝（`reality_target_own`）。`node_resolver`（true 或 false）开关本节点的 Mistgate DNS 解析器：它的地址只发给使用“Mistgate 解析器”预设的用户，而应用发给节点的名称由它为所有人查找；开启需要带 `node-resolver/2` 的 Agent，在俄罗斯还需要 `node-resolver/3`（`agent_too_old`），关闭始终允许；节点位于俄罗斯时，计划会提醒查看节点自己的 DNS 服务器列表。`port` 是由 `inbound_id` 和 `port` 组成的列表：节点上已有协议配置的端口（0 = 协议配置自己的端口），一个计划最多 6 个服务器。服务器会重启，用户刷新订阅后才能再次通过它连接；从用户页面获取的密钥或链接需要重新获取。更改 AmneziaWG 协议配置的端口会把它在所有节点上的全部密钥标为过时。已被占用（`port_taken`）或丢失 UDP 数据包（`port_lossy`）的端口会被拒绝，有可用端口时会一并给出；`allow_lossy_port` 会仍然保存丢包的端口。UDP 检测可能在执行计划时才运行，因此端口也可能在那时被拒绝；端口最先更改，回复会说明已保存几个。已关闭的服务器会被拒绝。设有公网端口或位于 CDN 后面的服务器也会被拒绝：其端口需在面板中与转发或 CDN 设置一起更改。不接受地址和其他运行时设置 | 始终 |
| `node_ipv6` | 管理员 | 计划：`node`、`action`（`enable` 或 `disable`）；应用：仅 `confirm_token`。开启或关闭节点的 [IPv6 入口](../../guide/nodes/entries.md#ipv6-入口)：在每个人的订阅里，节点的每个服务器旁多一个服务器「<节点> · IPv6」。`enable` 会先从外部检测该地址（参见 `node_ipv6_check`），只有通过才开启入口；无法接受入口的节点在计划阶段就会被拒绝并给出原因。计划会写明节点以及哪些协议配置的服务器会得到副本，绝不显示地址；该地址就是服务器用于出站 IPv6 的那个。 | 始终 |
| `node_awg_backend` | 操作员 | 计划：`node`、`backend`（`auto`、`kernel` 或 `userspace`）；应用：仅 `confirm_token`。设置节点运行 AmneziaWG 的方式。计划会显示当前设置、现在运行的后端、节点是否处于[用户态回退](../../guide/amneziawg.md#模块无法加载时)、在线设备数、重连提示（接口会重建，设备约 20 秒内重新连接），以及节点切到用户态时的内存估算（每台设备 26 KiB）。它不会构建内核模块。Agent 太旧、无法遵循该设置的节点会在应用时被拒绝。 | 始终 |
| `path_speed` | 管理员 | 计划：`from`、`to`（节点 id 或完整名称），可选 `mb`（8 到 32，默认 16）和 `direction`（`down` 表示 `from` 从 `to` 拉取数据，默认；`up` 表示推送）；应用：仅 `confirm_token`。两个节点之间有上限的吞吐测试：`to` 为一个连接打开短时 TCP 监听（一次性令牌，最多 30 秒后关闭）并提供数据，`from` 传输并测量。应用结果给出整个传输的 Mbit/s、连接时间、首字节时间（`down`）和时长，保留 7 天。它会让大量流量经过两个节点的链路，所以总是等待所有者批准，就像面板自己的带宽测试仅限所有者一样。上限：最多 32 MB 和 30 秒，每个节点同一时间一次测试，每个节点每天 6 次、每个令牌每天 12 次。目标只能是机群节点，绝不是公共服务器；两个代理都需要 `speed/1`（否则 `agent_too_old`），且目标的测试端口必须能被发送方访问。计划和结果只显示节点名称，不显示地址。Cloudflare 版本不可用。 | 总是 |
| `channel_measure` | 管理员 | 计划：`node`（id 或完整名称；对端由面板选择，不能指定）；应用：仅 `confirm_token`。节点的通道实际有多宽：`path_speed` 的重负载模式，使用相同的一次性监听和令牌。节点用 8 条并行 TCP 流各传 10 秒，先接收再发送，对端是最多三个在线且已知通道最宽的节点（所有者填写的数值或保留的最快测试），每个方向的最好数字连同对端一起保留。计划会列出对端、最多的数据量（最多 12 GB）、时间，以及这期间这些节点上的用户会变慢、按流量计费的节点会为此付费的警告。应用会启动测量并等待（每个对端约 25 秒），然后给出接收和发送的 Mbit/s，或说明仍在运行（请读取 `path_speed_results`）。每个代理各自守住的上限：每个方向 2 GiB 和 15 秒、每个代理同一时间一次测试；每个节点同一时间一次测量，且每个节点 10 分钟内最多一次。错误：`node_offline`、`agent_too_old`、`busy`、`too_soon`、`no_partner`、`unreachable`、`timeout`。数字是当时的估算，不是主机商的保证，工具也从不修改节点的通道设置：那始终由所有者自己填写。目标只能是机群节点，绝不是公共服务器；只显示节点名称，不显示地址。Cloudflare 版本不可用。 | 总是 |
| `warp_restart` | 管理员 | `node` ID 或精确名称；计划会列出使用 WARP 出口且可能中断几秒的协议配置；执行时只接收 `confirm_token` | 否 |
| `warp_reregister` | 管理员 | `node` ID 或精确名称，以及可选的 `reason`（最多 300 个字符）；执行时只接收 `confirm_token`。计划会显示 Cloudflare 服务条款链接；所有者批准即表示代表此账户接受条款，并将其替换为新的匿名设备，从而更改 WARP 出口 IP；账户上设置的 WARP+ 密钥会绑定到新设备（密钥本身只能在管理界面设置） | 始终 |
| `relay` | 管理员 | 计划参数：`action` 及其参数；执行时只接收 `confirm_token`。`create`：`node`（入口，ID 或精确名称）、`inbound_id`（来自 `relay_candidates`），以及可选的 `port`（443 或 1024 到 65535；省略时，若出口的端口在入口上空闲则用它，否则用一个空闲端口）和 `leg`（`auto`、`ipv4` 或 `ipv6`：入口到出口这一段的地址族；用户仍按原方式连接入口；省略时为 `auto`：从 IPv4 开始，面板可通过提议（`proposals_list` 中的 `relay_leg`）把路径切到另一种地址族）。`enable`、`disable` 和 `delete`：`relay_id`。`port`：`relay_id` 和 `port`。`leg`：`relay_id` 和 `leg`。计划会不带地址地说明这项更改：入口、出口、服务器、端口、国家检测如何看待两端、最近一次检测，以及用户会看到什么；入口与出口同国家时附一条 `warning` 事实（提示，不是拒绝）；AmneziaWG 服务器另有一条 `awg_path_keys` 事实（被允许使用两个节点的人各得一个经入口的专属密钥；AmneziaVPN 密钥需要重新导入，使用订阅链接的应用在下次刷新时获得），端口在空闲时取适合协议配置样式的端口 | 始终 |
| `rollout_start` | 管理员 | 计划：`nodes`（`updates_status` 中 1 到 20 个节点 ID；也接受旧参数 `node_ids`，但不能同时提供）；执行：仅 `confirm_token`。计划显示受信任的签名版本、金丝雀顺序（在线人数较少优先，然后是入站较少）、批次大小，以及每个节点的名称、Agent 版本和在线人数；计划固定精确节点集合及发布包版本/构建号 | 始终（step-up） |
| `os_rollout_start` | 管理员 | 计划：`node_ids`（`os_updates_status` 中的 1–20 个 id）、`mode`（`security`、`all`：安装普通软件包和安全更新，或 `reboot_only`）、可选 `batch_size`（1–5，默认 1）和 `reboot`（软件包模式用 `never` 或 `if_required`；`reboot_only` 用 `if_required` 或 `always`）；应用：仅 `confirm_token`。计划固定 id、模式、重启策略和批次大小。计划显示金丝雀和顺序（先在线人数较少，再 inbound 较少），以及每个不可信节点名称、待处理/安全更新、下一个内核、是否需要重启、在线人数和重启阻塞原因；还会列出当前会被跳过的节点。会警告 unattended-upgrades 自动重启和缺失的 AmneziaWG 模块。 | 始终（step-up） |
| `os_rollout_cancel` | 管理员 | `os_updates_status` 中的 `rollout_id`。取消系统更新：立即跳过尚未开始的节点，并关闭已停止的更新（其告警随之清除）。节点上已在运行的任务不会被打断，更新会在该节点的步骤有结果后以已取消结束 | 始终（step-up） |
| `os_rollout_pause` | 管理员 | 计划：`os_updates_status` 中的 `rollout_id`；应用：仅 `confirm_token`。已在节点上运行的任务会完成并通过健康检查后再暂停；后续任务等待 | 始终（step-up） |
| `os_rollout_resume` | 管理员 | 计划：`rollout_id`，可选 `skip_failed`；应用：仅 `confirm_token`。默认将失败步骤重试一次；设置 `skip_failed` 则跳过失败步骤并继续 | 始终（step-up） |
| `node_update_schedule` | 管理员 | 计划参数：`node_id`、`local_datetime`（使用 `updates_status` 中的偏移量，格式为 `YYYY-MM-DDTHH:mm`，至少提前一分钟且最多提前一年）；计划会固定受信任的版本和偏移量 | 始终 |
| `node_update_schedule_cancel` | 管理员 | `node_id` | 始终 |
| `update_timezone` | 管理员 | `timezone_offset_minutes`（UTC 固定偏移量，范围为 -720 到 840，每次递增 15 分钟；`180` 表示 GMT+3） | 始终 |
| `update_download_timeout` | 管理员 | `timeout_seconds`（300 到 7200 秒；只影响新发送的更新，已经开始的步骤保留发送时捕获的窗口） | 始终 |
| `node_check_source` | 管理员 | `check`（`ip_region` 或 `site_reach`）、`id`（来自 `node_check_sources`）、`enabled`（`true` 或 `false`）。开启或关闭节点检测所用的一项公共服务。关闭的服务从下一次运行起不会被任何节点询问（已发给节点的运行按原样结束），但立即不再计入结论：它的行显示为 `disabled`，汇总和共识只按其余服务计算。关闭金丝雀（`cloudflare`）会让整个 IP 地区检测停止；关闭所有对照网站或所有网站会让网站访问检测停止。切换到它已有的状态会被拒绝。计划会写明检测、id 以及旧状态和新状态，由所有者批准 | 始终 |
| `log_level` | 管理员 | `level`（`debug`、`info`、`warn` 或 `error`）。设置面板的日志级别，直到下次重启，之后回到 `--log-level` / `MISTGATE_LOG_LEVEL`。不删除任何内容。 | 否 |
| `node_debug_capture` | 管理员 | `node`、`level`（`debug` 或 `info`，默认 `debug`）、`sources`（最多 8 个日志来源，如 `agent`、`hysteria2`、`xray`、`awg`、`kernel`；为空表示全部）、`duration_s`（1 至 900，默认 300）。节点必须在线，且其 Agent 声明了 `debug/1`；每个节点同一时间只有一个抓取。节点为这些来源提高日志级别，保存最多 20000 条记录（4 MiB），时间到了把清理后的记录发出，并自行恢复级别。用 `node_debug_logs` 读取结果。 来源 `xray` 在 `debug` 级别下还会保留 Xray 的连接日志：被接受的请求、连接被拒绝的原因（未知密钥、REALITY 把客户端转到伪装站点）以及连接结束的原因，每行带会话编号 `[N]`，同一连接的各行靠它关联。客户端地址、密钥、账户名、SNI 和目标主机名都会被去掉（目标显示为 `<ip>` 或 `<host>` 加端口）。`info` 级别只保留 Xray 的警告和错误。Xray 的日志级别即时切换，不重启任何监听端口，抓取之外记录的内容不比平时多。写入审计日志：谁请求的、节点、来源和时长。 `kernel` 来源会读取从抓取开始前 30 分钟到抓取结束期间的内核日志；防火墙数据包日志只计数，不保存。对于使用内核后端的 AWG 节点，选择 `awg` 会在抓取期间启用模块调试，并在摘要中列出 5 秒内未得到响应的握手发起次数。`kernel` 来源需要 `debug/2`，其他来源仍使用 `debug/1`。| 否 |
| `retention` | 管理员 | `values`：设置名称及其新值（名称、单位和范围见 `retention_status`）。更短的时间会在下一次每小时清理时永久删除更早的行。 | 总是（需 step-up） |
| `user_notify_settings_set` | 操作员 | 只填要更改的字段，在 `kinds` 里按类型给出：`kind`、`mode`、`loud`、`channels`（`telegram`、`app`）、`days`（`expiry_soon`：一到五个 1–365 的天数）、`percent`（`quota_warn`：1–99）、`device_name`（`device_removed`）、`per_day`（`device_limit` 和 `torrent`：每天 1–24 条），或用 `reset: true` 恢复默认；`drafts`（`ttl_min` 1–1440、`auto_send`）和 `incidents`（`open_after_min` 1–240、`recover_min` 0–60、`cooldown_min` 0–1440、`template` 1–3、`own` 最多 300 个字符且不含链接、`scope`：`affected`、`group` 或 `all`），会合并到当前值上；`journal_days`（日志保留已完成通知的天数，7–365）；`broadcast_gap_min`（所有者两次群发之间的最短间隔，0–1440 分钟，默认 10）；以及 `person`（`user_id` 和该用户已关闭类型的完整 `off` 列表，空列表表示清除）。超出范围的值在计划阶段就被拒绝。计划会逐项显示更改前后。 | 始终 |
| `user_broadcast` | 操作员 | 把所有者的消息发给使用面板的用户（不是管理员），通过 Telegram 和应用：`audience` 为 `all`（所有有渠道的人，但不含所有者已关闭的）、`group`（`group_ids`）或 `users`（`user_ids`，最多 50 个），`text`（1–1000 个字符，原文发送；发往 Telegram 时不得含链接），`channels`（`telegram`、`app`，默认两者），`loud`。计划会按渠道统计将触达多少人并显示文本；所有者在管理面板里批准后，apply 发送计划保存的内容。面板每个间隔只允许一次群发（默认 10 分钟，可由 `broadcast_gap_min` 更改）：间隔内的 apply 不发送任何内容并返回 `too_soon`。 | 总是 |
| `task_create` | 管理员 | 计划：`name`、`kind`（`check` 或 `assistant`）、`schedule`（`every 15m`、`every 2h`、`daily 07:30`、`weekly mon 07:30`，按面板时区；检查任务最多每 5 分钟一次，助手任务每 15 分钟一次），检查任务的 `steps`（1 到 8 步：`tool`、`args`、由 `path`、`op` 和 `value` 组成的 `conditions`、`error_is_problem`），助手任务的 `prompt`（最多 4000 个字符），`notify_telegram`、`disabled`；apply：只需 `confirm_token`。计划按面板自己的规则检查任务：检查可以调用哪些工具（操作员配置的读取和探测工具，不含计划、apply 和任务工具）、按各工具的 schema 检查参数、条件、最小间隔，以及名称、参数和提示中没有机密（`secret_in_task`）。最多 50 个任务。任务属于所有者，其运行使用操作员配置。 | 总是 |
| `task_update` | 管理员 | 计划：`task_id` 和要修改的字段（`name`、`schedule`、`steps` 替换全部旧步骤、`prompt`、`notify_telegram`、`enabled`）；类型不变。修改后的任务从干净状态开始：已打开的告警关闭。若在 apply 之前任务已在面板中被修改，apply 返回 `changed_since_plan`。 | 总是 |
| `task_delete` | 管理员 | 计划：`task_id`。删除任务及其运行记录，已打开的告警关闭；助手任务的对话仍归所有者。 | 总是 |
| `rollout_pause`, `rollout_resume`, `rollout_cancel` | 管理员 | `updates_status` 中的 `rollout_id` | 始终 |
| `node_rollback` | 管理员 | `node` | 始终 |
| `node_install` | 管理员 | 计划参数：`host`、`port`（默认 22）、`username`（root 或具有免密 sudo 权限的用户）、节点 `name`（2 到 24 个字母、数字或连字符）、`address`，以及可选的 `country_code`、`location`、`provider`；执行时只接收 `confirm_token`。计划只读取服务器的公开主机密钥。所有者在审批页面确认主机密钥，并选择面板密钥或输入 SSH 密码；密码安装默认同时添加面板密钥。面板的第一个订阅主机：`subscription_host_domain`、`site_name`（节点 443 上自有站点的另一个名称）和 `skip_dns_check`；此时节点在 SSH 会话内注册（[订阅主机](../../guide/subscription-host.md)） | 始终 |
| `node_server_password_rotate` | 管理员 | 计划参数：运行中节点的 `node` ID 或精确名称（已退役的节点会被拒绝）；执行时只接收 `confirm_token`。面板自行生成新密码，绝不返回密码；所有者可在节点的**服务器**标签页中查看 | 始终 |
| `node_server_key_add` | 管理员 | 计划参数：`node`，以及一行公开 `public_key` 或 `panel_key: true`；执行时只接收 `confirm_token`。所有者先审批密钥类型、指纹和不可信注释。绝不接受私钥。 | 始终 |
| `node_server_keys_add` | 管理员 | 计划：`nodes`（1 到 20 个节点 ID）以及一行公开 `public_key` 或 `panel_key: true`；执行：仅 `confirm_token`。所有者一次审批覆盖所有节点。计划显示密钥指纹、不可信注释，以及已存在该密钥并会跳过的节点；执行结果逐节点返回 `added`、`already_present` 或带错误代码的 `failed`。绝不接受私钥 | 始终（step-up） |
| `node_server_key_remove` | 管理员 | 计划参数：`node` 和 `key`，即 `node_server_keys_list` 返回的 `key_id`（或完整的 SHA256 指纹）；执行时只接收 `confirm_token`。只有面板确认已保存密码可用后，才能移除面板密钥。 | 始终 |
| `panel_ssh_key_rotate` | 管理员 | 在每个装有面板密钥的节点上更换面板自身的 SSH 密钥。计划除 `reason` 外没有参数；执行：仅 `confirm_token`。制定计划时不连接任何节点。执行会启动更换并立即返回；之后面板自行逐个节点进行，进度见 `panel_ssh_key_rotation_get`。如果更换正在进行或已暂停，同一工具会继续它并立即重试等待中的节点，不生成新密钥。参见[更换面板密钥](../../getting-started/ssh-install.md#更换面板密钥)。 | 始终（step-up） |
| `panel_ssh_key_rotate_finish` | 管理员 | 不等未能完成的节点，结束更换并清除旧密钥。计划除 `reason` 外没有参数；执行：仅 `confirm_token`。计划会列出面板无法再用密钥登录的节点，以及可能仍留有旧密钥的节点。在每个节点至少试过一次之前不能使用；全部完成时也不需要：面板会自行结束。 | 始终（step-up） |
| `subscription_host_set` | 管理员 | 计划参数：`node_id`、`domain`，节点 443 上没有配置提供自有站点时加 `site_name`，以及 `skip_dns_check`；执行时只接收 `confirm_token`。计划会检查这些名称是否指向该节点。主机就绪后面板地址才切换。见[订阅主机](../../guide/subscription-host.md) | 始终（step-up） |
| `subscription_host_move` | 管理员 | 计划参数：`action` 为 `start`（带 `node_id`，需要时带 `site_name`）、`finish`（带 `force` 时，即使仍有节点经由主机连接或 DNS 尚未指向下一个节点也完成）或 `cancel`；执行时只接收 `confirm_token` | 始终（step-up） |
| `subscription_host_disable` | 管理员 | 计划参数：面板要回到的 `public_url`，或不填并带 `force`；执行时只接收 `confirm_token`。用 `subscription_host_move` 的 `finish` 完成关闭 | 始终（step-up） |
| `subscription_host_caa_waive` | 管理员 | 计划参数：无（当前域名）；执行时只接收 `confirm_token`。允许主机在没有 CAA 记录时就绪；仅在主机开启或迁移中且记录未发布时可用。对此域名和面板的 ACME 账户有效。见[订阅主机](../../guide/subscription-host.md#caa-记录) | 始终（step-up） |
| `subscription_mirror_set` | 管理员 | 计划参数：`node_id`、`name`（指向该节点的 DNS 域名）、`skip_dns_check`；执行时只接收 `confirm_token`。将节点设为订阅镜像，或为镜像更换域名 | 始终（step-up） |
| `subscription_mirror_remove` | 管理员 | 计划参数：`node_id`；执行时只接收 `confirm_token`。节点与面板取得联系后会删除其保存的订阅；在此之前仍作为镜像工作 | 始终（step-up） |

对于 `create` 和 `enable`，`relay_apply` 遵循面板自己的顺序：先创建中转（关闭状态），检测链路，再开启，然后由面板从外部检测路径。检测未通过的中转保持关闭，执行失败并给出阶段（`leg` 或 `path`）及其代码；迁移已开启中转的端口会重新检测路径，失败则关闭中转。第二个服务器会在订阅下次刷新时出现或消失。请参阅[中转](../../guide/relays.md)。

`decoy_site_draft_save`（操作员）不是成对的：它立即将[伪装站点](../../guide/decoy-site.md)作为**草稿**保存到库中，无需所有者，因为草稿不在任何节点或面板上，也不会改变任何正在运行的内容。不带 `site_id` 时创建新草稿：`name`（1 到 60 个字符，不与其他站点重名）、`note`（一行，最多 200 个字符，说明站点内容）以及整个站点，形式为 `files`（`{path, content}` 列表，小图片用 `content_base64`）或 `bundle_base64`（ZIP 或 TAR）；最多 64 个文件、总计 2 MiB，根目录有 `index.html`。带草稿的 `site_id` 时保存新版本：再次提交整个站点，或在当前版本之上给出 `change_files` 和 `remove_files`。它会拒绝已就绪的站点，后者要走 `decoy_site_version_plan`；草稿用带 `mark_ready` 的 `decoy_site_assign_plan` 放到节点上。结果列出站点的 `warnings`。文件正文不会出现在计划、审计记录或日志中：计划只显示路径、大小和数量。

每个 `_plan` 还接收 `reason`：由智能体自行撰写，最多 300 个字符，并以引文形式显示给所有者。没有工具会接收或返回服务器密码：所有者在审批页面选择面板密钥或输入安装密码，轮换后的密码由面板自行生成。`user_create` 绝不会返回新用户的订阅链接；所有者需在管理后台中复制链接。

`os_rollout_start_plan` 支持 1 到 20 个节点，并须经所有者批准后才会安装或重启。金丝雀是在线人数最少、其次 inbound 最少的节点；只有上一批通过检查，才会启动下一批。`busy`、`apt_lock`、`too_soon` 和 `reboot_limit` 会等待并重试最多两小时，然后以 `try_later` 跳过；硬性阻塞会立即跳过。单节点计划遇到忙碌节点时返回 `os_blocked: reason=node_busy`；多节点计划会等待重试。真实失败会暂停运行。继续时会重试失败步骤一次，或用 `skip_failed` 跳过并继续；取消不会中断节点上正在运行的任务。节点重启时，其上的人会断线约两分钟。不能绕过节点自己的检查。面板服务器不在此功能范围内。

`rollout_start_plan` 会分阶段立即更新 1 到 20 个选定节点。每个节点都必须运行支持自更新且早于签名发布包的在线 Agent（版本过旧、更新失败或已回滚）；已有滚动更新正在运行或暂停时会拒绝启动。面板先选择在线人数最少的节点作为金丝雀，然后按入站数排序；少于 5 个节点时批次大小为 1，否则为 2。计划固定精确节点集合以及签名发布包的版本和构建号；如果选定节点或发布包在执行前发生变化，执行会失败，需要重新制定计划。所有者批准后，`node_update_schedule_plan` 会为一个节点保存未来的更新计划；制定计划时节点可以离线，新计划会替换该节点的旧计划。保存的任务会固定到相应签名发布版本和 UTC 固定偏移量。到期时如果节点离线，面板最多等待两小时让节点重新连接，之后会将任务标记为错过，绝不会自行启动任务；若签名发布包发生变化，面板会保留任务并继续显示，不会替换为其他发布版本。使用 `node_update_schedule_cancel_plan` 可取消待执行任务。更改 `update_timezone` 只影响新计划；现有任务会保留已保存的时间点和偏移量。`update_download_timeout` 只改变新发送步骤的下载窗口；支持该能力的 Agent 会在命令中收到新值，旧 Agent 继续使用内置限制，已经开始的步骤会保留发送时捕获的窗口。

`subscription_app_upsert` 和 `subscription_app_remove` 会更改每位用户都能看到的页面上的一个应用，按平台和名称（不区分大小写）查找（同一平台上有两个应用同名时会拒绝执行：请在管理后台中更改）。新应用会添加到列表末尾。字段值的验证方式与保存**订阅 → 用户页面**时完全相同：下载链接必须是 http(s)；添加链接模板必须以应用自己的协议开头（`happ://add/{url}`、`myclient://add?url={url_enc}&name={name_enc}`），或使用 http(s)，不得使用 `javascript:`、`data:` 等协议；只能使用已知占位符；应用最多 30 个。此外，智能体提供的文本不能包含不可见格式字符。计划会读取并记住完整设置的状态；如果在执行前有人保存了订阅设置，执行会失败并返回「the subscription settings changed after the plan」，不会覆盖任何内容：请重新制定计划。在 `subscription_settings_get` 和智能体收到的计划副本中，链接查询字符串和较长的路径片段会显示为 `[redacted]`，与其他结果相同；所有者审批卡片会显示完整值。

`subscription_mihomo_template_get` 和 `subscription_mihomo_template_set` 用于[订阅](../../guide/subscriptions/templates.md#mihomo-模板)中的自有 Mihomo YAML 模板。读取按窗口进行，因为模板可达 64 KiB，而一次结果只有 32 KiB；文本会像智能体看到的一切内容一样被清洗，所以读到 `lossy: true` 的智能体无法把这段文本存回去：写入会以 `template_has_redaction_markers` 被拒绝，这样的模板需在管理面板中修改。修改模板是所有者的决定：设置的保存会拒绝其他任何人（`mihomo_templates_owner_only`），所以操作员令牌可以制定计划，而应用能通过，仅因为所有者批准了这个计划；其他工具都无法修改模板（它们按读取时的样子保存模板，而保存会拒绝模板有差异的协作者）。计划会读取全部设置并记住其状态，与其他订阅设置工具相同。所有者的审批卡片显示模板名称、分组、大小和文本的短哈希、面板的警告，以及模板中 http(s) 地址的主机（用户应用将从这些地址下载规则列表和服务器），但不显示文本本身。面板不会打开这些地址。文本不会进入审计日志，也不会进入助手保存的对话（只保留大小和短哈希）。

在 `yaml` 中，条件标记从第一列开始：`# @mistgate-if ["grp_…"]` 开始条件块，`# @mistgate-end` 结束条件块。请使用 LF 或 CRLF 换行和分组 ID（而不是名称或导出文件的标题）。只有模板已分配给用户的主分组，并且该主分组同时匹配当前块与所有外层条件，用户才会收到这些行。验证覆盖公共部分和每个已分配的变体。

`subscription_routing_set` 更改[订阅](../../guide/subscriptions/templates.md#happ-和-incy-的路由)中 Happ 和 INCY 的自有路由配置。配置按管理面板保存时的方式读取，并以面板用其已知字段重新写出的 JSON 存储，所以计划中保存的是将被保存的配置，而不是粘贴的文本。计划会读取全部设置并记住其状态，与其他订阅设置工具一样；若此后设置已改变，应用会被拒绝。所有者的审批卡片显示名称、分组、模式、规则数量、大小和简短哈希、链接是放在 `routing` 标头还是作为一行正文、应用下载 geo 文件的主机以及被略去的字段，但从不显示规则本身。面板不会打开其中任何地址。配置会被其分组中每个人的应用读取，并决定什么流量不走 VPN，因此该工具始终等待所有者批准。修改配置是所有者的决定，与模板相同：设置的保存会拒绝其他任何人（`routing_profiles_owner_only`），所以操作员令牌可以制定计划，而应用能通过，仅因为所有者批准了这个计划；其他设置工具按读取时的样子保存配置。

Telegram 代理是 `user_create` 和 `user_update` 的 `apps` 中的三个开关之一。省略的字段保持用户原有的值，所以 `{"apps": {"telegram": true}}` 只更改 Telegram。开启会生成用户的 Telegram 密钥，关闭则吊销它；计划会把 Telegram 代理列在应用之中。`happ` 和 `amnezia` 中至少要保持开启一个：Telegram 是额外增加的。密钥本身没有对应的工具，也没有工具返回 `tg://proxy` 链接：重新签发或吊销密钥，以及读取链接，都由所有者在管理后台中完成（[MTProto](../../guide/mtproto.md)）。

Mistgate 应用是 `apps` 的第四个字段（`mistgate`，默认开启）。只有 `happ` 开启时它才会工作。计划会把它作为单独的事实 `app_mistgate` 列出，所需的审批与其他用户更改相同。`client_api_settings` 还会读取有多少人开启了应用、有多少设备已用密钥连接（`people`、`people_on`、`devices`）。

## 后续阅读

- [读取工具](read.md)：相邻页面
- [制定计划并执行](plan.md)：相邻页面
- [MCP 服务器](../mcp.md)：返回概览

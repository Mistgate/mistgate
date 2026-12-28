---
title: "制定计划并执行"
description: "“计划 → 执行”流程，以及需要等待所有者的变更。"
meta:
  服务器: "面板的 MCP"
  访问: "API 令牌及其权限级别"
---

*流程*

## 制定计划并执行

对于某些在任何操作开始前发生的临时拒绝，计划会保持 `planned` 或 `approved` 状态，直到原定到期时间；响应会说明 `busy`、原因代码以及何时可以使用同一个 `confirm_token` 重试。计划到期时间不会延长，成功执行的计划不能再次执行，其他失败仍会将计划标记为 `failed`。

1. 智能体使用参数调用 `<tool>_plan`。面板会验证参数、读取所需信息，并用自己的措辞描述变更。此时不会产生任何变更。返回结果：

   ```json
   {
     "plan_id": "pln_...",
     "summary": "Disable 5 users: their connections end and their devices are dropped from the nodes.",
     "facts": [{"key": "count", "value": "5"}, {"key": "users", "value": "...", "untrusted": true}],
     "needs_approval": true,
     "danger": ["bulk"],
     "expires_in_s": 600,
     "confirm_token": "cf_...",
     "next": "..."
   }
   ```

2. 智能体向服务对象展示计划并等待对方同意。若 `needs_approval` 为 true，还需等待所有者批准。
3. 智能体只使用 `confirm_token` 调用 `<tool>_apply`。面板会按照已存储的参数执行一次，并返回 `plan_id`、`status: "applied"` 和一行结果。

确认令牌：

- 只能使用一次，有效期为 10 分钟，并且只适用于制定该计划的令牌和对应工具；
- 不包含参数：从制定计划到执行计划，参数不会改变；
- 再次执行已完成的计划会返回相同结果；其他计划、工具或 API 令牌的确认令牌会返回「unknown confirm token」。

执行失败时会说明原因：「waiting for the owner to approve plan pln_…; it expires at …」、「rejected by the owner」、「expired: make a new plan」、「already running」、「failed: …. Make a new plan.」、「the token was revoked」或「timeout, outcome unknown: check before retrying」。

### 哪些计划需要等待所有者审批

符合以下任一条件时，计划需要所有者审批（`danger` 列表）：

| 代码 | 含义 | 工具 |
|---|---|---|
| `step_up` | 操作本身要求在管理后台再次确认。 | 滚动更新工具、`os_rollout_start`、`os_rollout_cancel`、`os_rollout_pause`、`os_rollout_resume`、`node_rollback`、`node_update_schedule` 及其取消工具、`node_awg_backend`、`update_timezone`、`update_download_timeout`、`retention`、`node_install`、`node_server_password_rotate`、`node_server_key_add`、`node_server_keys_add`、`node_server_key_remove`、`panel_ssh_key_rotate`、`panel_ssh_key_rotate_finish` |
| `fleet` | 会更改节点上运行的内容或移除用户访问权限。 | `node_fix`、`node_decoy`、`node_check_source`、`resolver_rules_set`、`node_ipv6`、`relay`、`group_update`、`node_sharing_set`、滚动更新工具、`os_rollout_start`、`os_rollout_cancel`、`os_rollout_pause`、`os_rollout_resume`、`node_rollback`、`node_update_schedule` 及其取消工具、`node_install`、`node_server_password_rotate`、`node_server_key_add`、`node_server_keys_add`、`node_server_key_remove`；所有协议配置创建、更新和部署计划；站点所在或将被分配到节点时的 `decoy_site_assign`、`decoy_site_unassign`、`decoy_site_version` 和 `decoy_site_revert` |
| `bulk` | 一个计划影响多个目标，或一次影响超过 3 位用户。 | 多节点 `rollout_start`、多节点 `node_server_keys_add`、`user_disable`、`user_reset_traffic`、涉及两个或更多节点的 `panel_ssh_key_rotate` |
| `user_change_limit` | 加上此计划，令牌将超出每小时用户更改限额（10 次，见[限制](../api.md#限制)），因此计划不会被拒绝，而是等待所有者批准。卡片会显示限额已用多少。 | `user_disable`、`user_reset_traffic`、`user_update`、`users_nodes_set`、`device_revoke` |
| `traffic` | 它会在节点之间发送大量测试流量。 | `path_speed` |
| `channel_traffic` | 每个方向最多有 2 GiB 经过该节点和最多三个对端节点。 | `channel_measure` |
| `user_page` | 会更改用户能看到或收到的共享订阅设置或数据。 | `subscription_app_upsert`、`subscription_app_remove`、`subscription_rules_set`、`subscription_texts_set`、`subscription_link_limits_set`、`subscription_page_set`、`subscription_mihomo_template_set`、`subscription_routing_set`、`dns_settings_set`、`dns_preset_create`、`dns_preset_update`、`dns_preset_delete`、`announcement_upsert`、`announcement_delete`、`node_update` |
| `user_notices` | 会更改面板向用户发送哪些通知。 | `user_notify_settings_set` |
| `user_broadcast` | 会向用户发送消息。 | `user_broadcast` |
| `schedule` | 会让面板自动地一次又一次运行工具或助手。 | `task_create`、`task_update`、`task_delete` |
| `panel_site` | 会更改面板自身地址上显示的站点。 | 面板是目标之一或站点已在面板上时的 `decoy_site_assign`、`decoy_site_unassign`、`decoy_site_version` 和 `decoy_site_revert` |
| `decoy_library` | 只更改伪装站点库：在站点被放到节点或面板上之前，正在运行的内容不会改变。 | `decoy_site_ready`；未涉及任何节点和面板时的其他伪装站点计划 |
| `irreversible` | 此操作无法撤销。 | `decoy_site_delete`、`panel_ssh_key_rotate_finish` |
| `ssh_key_rotate` | 面板会编辑列表中每个节点的 `authorized_keys`。 | `panel_ssh_key_rotate` |

`group_update` 使用 `fleet`，因为更改分组的协议配置或禁用节点可能改变其成员的访问权限。分组中仍有成员时，`group_delete` 会拒绝执行。`node_update` 仅限元数据、面向订阅的开关、协议配置在节点上的端口和节点的 REALITY 目标（后两者同时触发 `fleet`）；它的所有更改都需要所有者审批，因为底层的节点更新 API 还接受会改变运行状态的字段，而此工具不开放这些字段。

计划会在保存前验证设置和新增节点。每项协议配置变更都需要所有者在管理后台审批。`profile_update` 和 `profile_deploy` 使用创建计划时读取的配置版本；执行前版本如有变化，会返回 `changed_since_plan`。部署时会将分组关联与其当前状态合并；后续步骤失败时，响应会报告已完成的步骤。`profile_create` 失败时会回滚新建配置和入站；删除配置时也会一并移除分组关联。敏感值不会出现在配置读取结果、计划事实、存储的计划参数或审计记录中。

### 所有者在哪里审批

此类计划会显示在管理后台的 **AI → 等待您处理** 中，并带有角标；如果所有者已绑定 Telegram，面板还会发送一条计划等待审批的通知，其中包含指向该页面的链接（只能在管理后台中作出决定：参见[Telegram 告警](../../operations/telegram-alerts.md)）。所有者会看到面板对变更的描述、风险提示、智能体的理由（标记为「由智能体撰写，面板未做核实。」）和剩余时间，然后选择：

- **批准**：要求所有者再次使用通行密钥或身份验证器验证码。之后智能体只能执行此计划。
- **拒绝**：智能体执行计划时会失败，并返回「rejected by the owner」。

对于 `node_install`，审批卡片会显示面板读取到的 SHA-256 主机密钥指纹和密钥类型（智能体收到的计划副本会遮蔽指纹，与其他密钥类值相同）。所有者需要将它与可信副本比较、勾选确认，并选择面板如何登录：**面板密钥**（卡片会显示面板的公钥，该公钥必须已在服务器上；计划指明使用面板密钥时才会出现这个选项）或**密码**（所有者在此处输入服务器的 SSH 密码；安装时默认还会把面板密钥添加到服务器，此后面板通过密钥登录）。在主机密钥确认之前，以及使用密码时在密码输入之前，**批准**按钮会保持禁用。面板会将这一选择（以及输入的密码）密封到该计划中；智能体执行时只携带确认令牌，并且只会使用该选择和所有者确认过的主机密钥安装一次。密码绝不会经过智能体、其对话记录或模型服务商。密码轮换也有相同的所有者审批边界：面板生成新密码并且绝不返回。

令牌永远不能批准自己制定的计划。未作决定的计划会在创建 10 分钟后过期。**最近的决定**会保留审批记录和结果：已完成、出错、已过期、已取消（令牌已吊销）等。智能体轮询间隔不应短于 30 秒。

### 示例：为 Windows 和 macOS 添加 kl!ck

[kl!ck](../../guide/client-apps.md#klck) 是 Mistgate 推荐的桌面应用。要将其添加到 Windows 和 macOS 的用户页面，具有操作员权限级别的智能体可按以下步骤操作。计划会记录全部设置的状态，因此每项计划都应在上一项执行完成后再制定。

1. `subscription_settings_get`：读取当前应用列表，以了解已配置的应用以及哪些 Happ 条目已设为推荐。
2. `subscription_app_upsert_plan` for Windows:

   ```json
   {
     "platform": "windows",
     "name": "kl!ck",
     "kind": "happ",
     "download_url": "https://github.com/vbu00/klick/releases/latest",
     "add_link_template": "klick://add?url={url_enc}&name={name_enc}",
     "recommended": true,
     "reason": "kl!ck is the recommended desktop app"
   }
   ```

   计划的 `needs_approval` 为 true，风险标记为 `user_page`。向所有者展示计划，请其在 **AI → 等待您处理** 中批准，然后使用 `confirm_token` 调用 `subscription_app_upsert_apply`。
3. The same for macOS: the same arguments with `"platform": "macos"`.
4. 要让 kl!ck 排在前面，请在两个平台上分别制定一个计划，取消 Happ 的推荐标记：`{"platform": "windows", "name": "Happ", "recommended": false, "reason": "kl!ck leads on the desktop"}`，然后将平台改为 `"macos"` 再执行一次。更新现有应用时只需提供变更字段。

`kind: "happ"` 表示「通过订阅链接」接入，无论打开链接的是哪个应用。下载链接使用发布页面，因为文件名包含版本号，Windows 和 macOS 版本分别发布。一键链接仅适用于版本高于 0.4.0 的 kl!ck；较早版本需要在页面上使用**复制链接**。新应用会添加到列表末尾；无论推荐应用位于何处，都会排在该平台列表的前面。之后运行 `subscription_settings_get` 可查看结果（智能体看到的链接查询字符串会显示为 `[redacted]`）。

## 后续阅读

- [读取工具](read.md)：相邻页面
- [变更工具](write.md)：相邻页面
- [MCP 服务器](../mcp.md)：返回概览

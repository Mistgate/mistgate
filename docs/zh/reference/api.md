---
title: 管理 API
description: 管理后台使用的 Connect-RPC API、如何通过 curl 或生成的客户端调用、API 令牌及其权限级别，以及令牌可以和不可以执行的操作。
---

管理后台通过 Connect-RPC API 与面板通信。脚本也使用同一 API，并通过发送 API 令牌（而非会话 Cookie）遵循相同的角色检查、验证和审计日志规则。AI 智能体通过 [MCP 服务器](mcp.md)使用相同的令牌。

## API 的地址

每个方法都通过 POST 请求访问，地址为管理后台 URL 加上 `api/` 和方法路径：

```text
<admin URL>api/mistgate.admin.v1.<Service>/<Method>
https://panel.example.com/<prefix>/api/mistgate.admin.v1.UserService/ListUsers
```

管理后台 URL 是 `mistgate setup` 显示的地址（所有者可在**设置 → 域名**中查看）：使用私密前缀、私密主机名或单独监听器。API 只能通过该地址访问；在公共端访问相同路径时会进入伪装站点。

处理器使用 connect-go，因此 Connect 协议（JSON 或二进制 protobuf）、gRPC 和 gRPC-Web 都可使用。本页示例使用 JSON 格式的 Connect。

## 服务

API 定义位于 `proto/mistgate/admin/v1/`。生成的代码也在仓库中：Go 代码位于 `gen/mistgate/admin/v1`（包为 `adminv1` 和 `adminv1connect`），TypeScript 代码位于 `web/src/gen`。

| 服务 | 文件 | 涵盖内容 |
|---|---|---|
| `AuthService` | `auth.proto` | 登录、通行密钥、密码、会话、再次验证、审计日志、人机验证设置 |
| `InstanceService` | `instance.proto` | 品牌设置、管理后台和订阅地址 |
| `FleetService` | `fleet.proto` | 概览和事件流 |
| `NodeService` | `node.proto` | 节点：列表、详情、设置、安装命令、重启、日志、退役 |
| `ProfileService` | `profile.proto` | 协议、协议配置和节点上的协议配置 |
| `GroupService` | `group.proto` | 分组 |
| `UserService` | `user.proto` | 用户、流量、设备和订阅链接 |
| `DeviceService` | `device.proto` | AmneziaWG 设备及其密钥 |
| `RouterService` | `router.proto` | 装有 Mistgate 的路由器：最近一次报告的状态及其命令 |
| `SubscriptionService` | `subscription.proto` | 订阅设置和应用规则 |
| `DnsService` | `dns.proto` | DNS 预设、各节点在用户页面提供的预设，以及用户的选择 |
| `HealthService` | `health.proto` | 告警、客户端视角检测、诊断及其修复 |
| `UpdateService` | `update.proto` | 发布包、节点更新、定时计划和滚动更新、面板更新 |
| `ProvisioningService` | `provisioning.proto` | 通过 SSH 安装节点，以及节点已保存的 SSH 凭据 |
| `WarpService` | `warp.proto` | 节点的 WARP 账户 |
| `AwgService` | `awg.proto` | AmneziaWG 协议配置编辑器的辅助方法 |
| `BackupService` | `backup.proto` | 面板加密备份 |
| `TrustTunnelService` | `trusttunnel.proto` | 用户的 TrustTunnel 密钥和 `tt://` 链接（包 `mistgate.trusttunnel.v1`；管理员写入级别，对 API 令牌和 MCP 关闭） |
| `TelegramService` | `telegram.proto` | Telegram 机器人和各管理员的聊天（仅所有者和已登录的管理员可用；API 令牌和 MCP 无法访问） |
| `UserNotifyService` | `usernotify.proto`（包 `mistgate.usernotify.v1`） | 向用户通知其访问情况的独立 Telegram 机器人，以及每位用户的聊天：绑定码、静音、解绑、聊天上限（已登录的管理员可用；机器人及其上限仅所有者可设置，更换或清除机器人需要再次验证；API 令牌和 MCP 无法访问） |
| `FirewallService` | `firewall.proto`（包 `mistgate.firewall.v1`） | 通过 UFW 管理节点服务器的防火墙：计划、带已启动回滚的启用、确认、例外、停用、检查（仅所有者；API 令牌和 MCP 无法访问；启用、停用和更改例外需要再次验证） |
| `SubscriptionMirrorService` | `submirror.proto`（包 `mistgate.submirror.v1`） | 面板无法访问时提供订阅的节点：带状态的列表、检查节点和域名、设置、移除（仅所有者；设置和移除需要再次验证）。管理员配置的令牌可读取列表，但不含镜像地址；MCP 工具只能通过所有者批准的计划更改镜像 |
| `RouterGateService` | `routergate.proto`（包 `mistgate.routergate.v1`） | 路由器远程登录：节点和域名、CAA 记录、打开和结束登录（仅所有者；保存、关闭和打开需要再次验证）。令牌和 MCP 无法使用 |
| `ApiTokenService`, `ApprovalService` | `integrations.proto` | API 令牌和所有者审批 |
| `CheburcheckService`, `BsbordService` | `cheburcheck.proto`, `bsbord.proto` | [国家视角检测](../operations/reachability.md)的 cheburcheck 和 bsbord 来源：设置、状态和测试，bsbord 另有单元列表和价格查询（仅所有者；更改或断开来源以及价格查询需要再次验证；API 令牌和 MCP 无法访问） |

proto 文件中的注释是各字段的参考说明。约定（`common.proto`）：

- ID 是不透明的带前缀字符串：`nod_…`、`usr_…`、`prf_…`、`grp_…`、`dev_…`、`inb_…`（节点上的协议配置）。
- 字段名以 `_unix` 结尾的时间使用 Unix 秒数；0 表示未设置。字节计数器为无符号 64 位整数。
- JSON 中，字段名使用 lowerCamelCase（`pageSize`），枚举值使用其名称（`USER_FILTER_ONLINE`），64 位整数以字符串表示（输入时也接受数字）。
- 更新请求使用可选字段：未提供的字段保持不变。
- 错误由 Connect 代码和简短消息组成：`not_found`、`already_exists`、`invalid_argument`、`failed_precondition`、`aborted`（其他人已先行更改）、`permission_denied`、`unauthenticated`、`resource_exhausted`。

## API 令牌

所有者在 **AI → MCP 与令牌 → 新建令牌** 中创建令牌（需要再次验证身份）：

| 字段 | 规则 |
|---|---|
| 名称 | 1 到 64 个字符；在未吊销的令牌中不区分大小写且必须唯一。审计日志会显示此名称。 |
| 权限 | 令牌权限级别：**只读**、**操作员**或**管理员**。 |
| 有效期 | 默认 90 天，最长 365 天。令牌始终会过期；要续期，请创建新令牌并吊销旧令牌。 |
| 每分钟请求数 | 默认 120，范围为 1 到 600。 |

令牌由 `tk1_` 和其后的 43 个 URL 安全字符组成。令牌只显示一次；面板仅保存其 SHA-256 和最后四个字符（用于在列表中区分令牌）。同时最多可有 50 个未吊销的令牌。列表会显示每个令牌的上次使用时间、来源以及使用渠道（API 或 MCP）。

**吊销**会立即停用令牌：下一次请求将被拒绝，并取消该令牌通过 MCP 制定但尚未执行的变更计划。吊销令牌需要再次验证身份。

### 身份验证

使用 Bearer 方案，在一个 `Authorization` 请求头中发送令牌：

```text
Authorization: Bearer tk1_...
```

带有 Bearer 请求头的请求只根据令牌验证；不会检查 Cookie。拒绝响应：

| 状态码 | 正文中的 `code` | 消息 |
|---|---|---|
| 401 | `unauthenticated` | `not signed in`（令牌缺失、格式错误或未知）、`token revoked`、`token expired` |
| 403 | `permission_denied` | `this call is not available to API tokens`、`this token's profile cannot do this`、`this needs the owner's approval; it is not available over the API`、`this is used only while the MCP server makes a plan; it is not available over the API` |
| 429 | `resource_exhausted` | `too many requests for this token, slow down`，并带有 `Retry-After` |

## 调用 API

### 使用 curl

```sh
TOKEN=$(head -n1 ~/.config/mistgate/token)
ADMIN=https://panel.example.com/<prefix>/

curl -sS "${ADMIN}api/mistgate.admin.v1.UserService/ListUsers" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"filter": "USER_FILTER_ONLINE", "pageSize": 20}'
```

变更请求的形式相同。以下示例将两个用户的有效期延长 30 天（需要操作员权限级别或更高权限）：

```sh
curl -sS "${ADMIN}api/mistgate.admin.v1.UserService/ExtendUsers" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"userIds": ["usr_...", "usr_..."], "days": 30}'
```

发生错误时，响应会以 JSON 返回，并带有 HTTP 错误状态码：

```json
{"code": "permission_denied", "message": "this token's profile cannot do this"}
```

### 使用生成的客户端

可以从模块 `github.com/mistgate/mistgate` 导入 Go 包；由于 API 在 1.0 之前仍可能变更，请固定到某个发布标签或提交。客户端基础 URL 为管理后台 URL 加上 `api`：

```go
package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
)

// bearer 为每个请求添加 API 令牌。
type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

func main() {
	raw, err := os.ReadFile(os.Getenv("MISTGATE_TOKEN_FILE"))
	if err != nil {
		log.Fatal(err)
	}
	token := strings.TrimSpace(strings.SplitN(string(raw), "\n", 2)[0])
	hc := &http.Client{Transport: bearer{token}}

	// `mistgate setup` 显示的管理后台 URL，后接「api」。
	base := "https://panel.example.com/<prefix>/api"
	users := adminv1connect.NewUserServiceClient(hc, base)

	resp, err := users.ListUsers(context.Background(), connect.NewRequest(&adminv1.ListUsersRequest{PageSize: 10}))
	if err != nil {
		log.Fatal(connect.CodeOf(err), err)
	}
	for _, u := range resp.Msg.GetUsers() {
		fmt.Println(u.GetId(), u.GetName(), u.GetStatus())
	}
}
```

对于其他语言，可使用 `buf generate` 和相应语言的 Connect 或 gRPC 插件，从 `proto/` 生成客户端。

## Telegram 代理

[MTProto](../guide/mtproto.md) 协议配置和用户的 Telegram 密钥使用 `ProfileService` 和 `UserService` 的以下部分：

- `ProtocolInfo.experimental`（来自 `ProfileService.ListProtocols`）：对尚属新协议、还没有在实际环境中得到验证的协议为 true。MTProto 会设置它。
- `AppToggles.telegram`，位于 `CreateUser` 和 `UpdateUser` 中，是用户的 Telegram 开关。开启会生成用户的密钥，关闭则吊销它。`happ` 和 `amnezia` 中至少要保持开启一个。
- `ListUsers` 接受过滤器 `USER_FILTER_TELEGRAM`：Telegram 开关已开启的用户，不论其密钥或 MTProto 协议配置如何。列表中的每位用户带有 `access_telegram`（开关已开启且有可用的 MTProto 服务器）和 `telegram_issued`（已生成密钥）。
- `GetTelegramLinks` 读取用户的代理：`has_key`、`key_device_id`、`key_issued_unix` 以及 `tg://proxy` 链接，每个节点和协议配置一条，其中 `ipv6`、`relay` 和 `via` 标出节点的 IPv6 副本和中转的副本。它不写入任何内容。链接带有用户的密钥，所以请像对待密码一样对待返回结果。
- `IssueTelegramKey` 在用户没有密钥时生成密钥（需要开关已开启且用户未被停用；设备上限不适用），`RotateTelegramKey` 给它换一个新的密钥，使此前的所有链接失效（没有密钥时返回 `not_found` "key"），`RevokeTelegramKey` 吊销它并保持开关开启。每个调用都像 `GetTelegramLinks` 一样返回用户的代理。该密钥是用户的一台设备，类型为 `DEVICE_KIND_TELEGRAM_KEY`，`RevokeDevice` 也能移除它。

这四个调用面向所有者和协作者，并对 API 令牌关闭，与其他返回凭据的调用一样。

## 用户属于多个分组

用户有一个主分组（`User.group_id`，以及 `group_name` 和 `group_color`）和任意多个附加分组：`User.extra_group_ids`，以及与之按顺序对应的 `extra_group_names` 和 `extra_group_colors`（按名称排序）。只有主分组决定 DNS 预设、Mihomo 模板、响应头和颜色；附加分组只按[用户属于多个分组](../guide/users-and-groups.md#用户属于多个分组)中的规则增加访问权限。

- `UpdateUserRequest.add_group_ids` 和 `remove_group_ids` 以增量方式更改附加分组：同时发生的两次修改不会互相覆盖，重复执行不会有任何效果。`group_id` 仍是主分组；`group_id` = B 且 `add_group_ids` = [A] 时，用户的主分组变为 B，并保留 A 作为附加分组；不带 A 则旧的主分组被移出。拒绝情形为 `INVALID_ARGUMENT`：`group_in_both`、`main_group`（不能移出主分组）和 `too_many_groups`（最多 16 个分组，主分组计入），分组不存在时为 `NOT_FOUND`。
- `UpdateUserResponse.impact`（`dry_run` 时也有）说明新的分组组合会造成什么：用户获得和失去的协议配置，以及 `AccessImpact.gained_node_ids` 和 `lost_node_ids`——用户开始获得内容的节点和不再获得任何内容的节点。一次更改计为令牌[限制](#限制)中对该用户的一次更改。
- `ListUsersRequest.group_id` 会找到以该分组为主分组或附加分组的用户，每人只出现一次。
- `Group.user_count` 是以其为主分组的用户数，`Group.extra_user_count` 是以其为附加分组的用户数。只有仍有人以该分组为主分组时，`DeleteGroup` 才会被拒绝（`group_not_empty`）；附加成员只是离开。审计记录 `user_update` 带有 `groups_added` 和 `groups_removed`，`group_delete` 带有离开的附加成员数（`extra_left`）。
- `SetUsersNodes` 用一次调用、一个事务为 1 到 500 人选择节点：且仅 `all`（这些人使用所有节点）、`add_node_ids`（把节点加入不使用所有节点的人的自己列表）或 `remove_node_ids`（移除）之一。添加和移除不会改动使用所有节点的人，也不会写入已经满足要求的人；两类人都会连同原因（`all_nodes`、`unchanged`，移除时还有 `last_node`：会让该用户一个节点都不剩）出现在 `skipped` 中。未知的节点或用户为 `NOT_FOUND`；已退役的节点不能被添加（`FAILED_PRECONDITION` `node_retired`）。只有真正被更改的人才计入令牌的[限制](#限制)；审计记录为 `users_nodes_set`。无论在这里还是在 `UpdateUser` 中打开 `all`，都会保留用户自己的节点列表，因此再次关闭时列表会恢复。用户在其某个分组提供该节点、且（使用所有节点或该节点在其列表中）时获得该节点；`Node.sharing.people_receiving` 和 `SetNodeSharingResponse.people_receiving` 只统计这样的人，`people_held_by_list` 统计获得该节点的分组中自己列表没有它的人。
- 旧客户端仍可使用：只认识 `group_id` 的客户端像以前一样更改主分组。遍历 `ListUsers(group_id=X)` 并给所有人设置 `group_id=Y` 的脚本，现在也会移动附加成员并使 Y 成为他们的主分组：这类脚本应按 `User.group_id` 过滤。

## TrustTunnel

[TrustTunnel](../guide/trusttunnel.md) 协议配置和用户的密钥使用 `ProfileService`、`UserService` 和独立的服务 `mistgate.trusttunnel.v1.TrustTunnelService`：

- TrustTunnel 的 `ProtocolInfo.experimental` 为 true，与 MTProto 相同。
- `CreateUser` 和 `UpdateUser` 中的 `AppToggles.trust_tunnel` 是用户的 TrustTunnel 开关。用户处于活动状态时，开启会生成用户的密钥，关闭会吊销它。`happ` 和 `amnezia` 中至少要保留一个开启。
- `GetTrustTunnelLinks` 读取用户的链接：`has_key`、`key_device_id`、`key_issued_unix` 以及 `tt://` 链接，每个节点和协议配置一条，其中 `ipv6`、`relay` 和 `via` 标出副本。无法生成的链接（自签名服务器）`url` 为空并带有 `note`。它不会创建设备或密钥，也不会记录订阅更新。首次读取可能会标记节点，此后该节点始终在其解析器地址上应答。
- `IssueTrustTunnelKey` 在用户没有密钥时生成密钥（开关必须开启且用户处于活动状态；密钥占用设备上限中的一个名额，达到上限时调用会以 `device_limit` 失败），`RevokeTrustTunnelKey` 吊销密钥并保持开关开启。两者的应答与 `GetTrustTunnelLinks` 相同。

`tt://` 链接带有用户的密钥，所以这三个调用都是管理员写入级别，对 API 令牌和 MCP 关闭，与其他返回凭据的调用一样。在 Cloudflare 版本中它们返回 `unavailable_in_edition`。

## 令牌权限级别

令牌权限级别对应管理后台角色：**只读**对应只读角色，**操作员**对应协作者，**管理员**对应所有者。除角色权限外，令牌还只能调用固定允许列表中的方法（`internal/panel/auth/policy_tokens.go`）；无论权限级别如何，其他方法都会被拒绝。允许列表中的方法均不会返回凭据。

| 方法 | 只读 | 操作员 | 管理员 |
|---|---|---|---|
| `FleetService.Overview`, `FleetService.ListEvents` | 是 | 是 | 是 |
| `NodeService.ListNodes`, `NodeService.GetNode` | 是 | 是 | 是 |
| `NodeService.CheckPorts` | 否 | 是 | 是 |
| `HealthService.ListAlerts`, `GetChecks`, `GetDoctor` | 是 | 是 | 是 |
| `RouterService.GetRouter` | 是 | 是 | 是 |
| `UserService.ListUsers`, `UserService.GetUser` | 是 | 是 | 是 |
| `GroupService.ListGroups` | 是 | 是 | 是 |
| `ProfileService.ListProfiles`, `ProfileService.GetProfile`（密钥已遮蔽） | 是 | 是 | 是 |
| `ProfileService.ListProtocols`, `ProfileService.PreviewProfile` | 是 | 是 | 是 |
| `SubscriptionService.GetSubscriptionSettings`, `ListClients`, `TestUserAgent` | 是 | 是 | 是 |
| `UpdateService.GetUpdates`、`GetOsUpdates` | 是 | 是 | 是 |
| `UserService.CreateUser`, `UpdateUser`, `SetUsersEnabled`, `ExtendUsers`, `ResetUserTraffic`, `RevokeDevice` | 否 | 是 | 是 |
| `HealthService.MuteAlert`, `DismissAlert`, `RunChecksNow`, `RunDoctor` | 否 | 是 | 是 |
| `RouterService.SendRouterCommand` | 否 | 是 | 是 |
| `AuthService.ListAudit` | 否 | 否 | 是 |
| `HealthService.ApplyFix` | 否 | 否 | 仅可通过已批准的 MCP 计划执行 |
| `UpdateService.StartRollout`, `PauseRollout`, `ResumeRollout`, `CancelRollout`, `RollbackNode` | 否 | 否 | 仅可通过已批准的 MCP 计划执行 |
| `UpdateService.StartOsRollout`, `CancelOsRollout` | 否 | 否 | 仅可通过已批准的 MCP 计划执行 |
| `UpdateService.RefreshOsUpdates` | 否 | 否 | 否（所有者在管理后台点击） |
| `UpdateService.ScheduleNodeUpdate`, `CancelNodeUpdateSchedule`, `SetUpdateTimezone`, `SetUpdateDownloadTimeout` | 否 | 否 | 仅可通过已批准的 MCP 计划执行 |
| `ProvisioningService.ListNodeServerAccess`（连接元数据，不含密码） | 否 | 否 | 是 |
| `ProvisioningService.GetSSHFingerprint` | 否 | 否 | 仅在 MCP 服务器制定 `node_install` 计划时可用 |
| `ProvisioningService.StartNodeProvision`, `RotateNodeServerPassword` | 否 | 否 | 仅可通过已批准的 MCP 计划执行 |
| `ProvisioningService.GetPanelSSHKeyRotation`（状态和指纹，不含密钥） | 否 | 否 | 是 |
| `ProvisioningService.StartPanelSSHKeyRotation`, `RetryPanelSSHKeyRotation`, `FinishPanelSSHKeyRotation` | 否 | 否 | 仅可通过已批准的 MCP 计划执行 |
| `SubscriptionService.UpdateSubscriptionSettings`（共享设置：用户页面的应用、文本、自定义响应头、自有 Mihomo 模板、自有 Happ 和 INCY 路由配置；修改模板或路由配置的保存只属于所有者：协作者会收到 `PERMISSION_DENIED` `mihomo_templates_owner_only` 或 `routing_profiles_owner_only`，令牌只能经所有者批准 `subscription_mihomo_template_set` 或 `subscription_routing_set` 计划后修改） | 否 | 仅可通过已批准的 MCP 计划执行 | 仅可通过已批准的 MCP 计划执行 |
| `SubscriptionService.PreviewRoutingProfile` | 否 | 否 | 否（管理面板对粘贴配置的读取；智能体在 `subscription_settings_get` 中查看配置，并在 `subscription_preview` 中查看某人得到哪个） |
| `SubscriptionService.PreviewMihomoTemplate` | 否 | 否 | 否（管理面板的预览；智能体用 `subscription_mihomo_template_get` 读取模板，并在 `subscription_preview` 中查看某人得到哪个模板） |
| `ProfileService.CreateProfile`, `UpdateProfile`, `DeleteProfile`, `CreateInbound`, `DeleteInbound`; `GroupService.UpdateGroup` | 否 | 否 | 仅可通过已批准的 MCP 计划执行 |

以下操作对所有令牌都不可用：删除用户、获取订阅链接、Telegram 代理和 TrustTunnel 的密钥和链接、设备及其密钥、解除设备拉黑（`UserService.UnblockDevice`；令牌可以通过带 `block` 的 `RevokeDevice` 拉黑设备，但只有管理员能解除拉黑）；节点注册、设置、重启、日志和退役；准备 AmneziaWG 内核模块；一次从多个节点移除协议配置（可同时删除，`ProfileService.RemoveProfileFromNodes`）；管理员自己的 SSH 安装步骤（检查服务器、重试任务、显示或清除已保存的凭据）；创建分组、DNS 预设和订阅设置（通过已批准的计划更改用户页面的应用列表除外）；WARP、备份、面板更新和重新扫描发布包；品牌设置、令牌、审批；管理员自己的账户（通行密钥、密码、会话、再次验证）以及人机验证设置。

## 需要所有者批准的变更

令牌不能通过再次验证。需要再次验证或会更改节点运行内容的方法都不能由令牌直接调用；通过普通 API 调用时会返回 403 和消息 `this needs the owner's approval; it is not available over the API`。

这些方法只能通过持有管理员令牌的 [MCP 服务器](mcp.md)调用（用户页面的应用列表从操作员权限级别起即可调用）：智能体先制定变更计划，所有者在**AI → 等待您处理**中查看并批准计划（所有者需要自行再次验证），之后智能体会通过一次 apply 完成计划所需的调用。系统会在每次调用时检查审批；授权仅允许调用该计划列出的方法。计划会在创建 10 分钟后过期。

## 限制

- **每个令牌的每分钟请求数**：按令牌设置（1 到 600，默认 120），突发上限为 30。超出限制时返回 429 和 `Retry-After`。
- **每个令牌的用户更改次数**：从该令牌第一次此类更改起算的一小时内，令牌最多可收回或改写 10 人的访问：停用、重置流量、撤销或封禁设备、修改用户或为其选择节点、迁移分组成员，或修改分组而改变其成员所得内容。每次调用中的每个人都会计数；没有实际改动的调用不计入，创建、延期和启用用户也不计入。超出限额的调用会被整体拒绝：返回 429 和代码 `token_user_change_limit`，以及 `limit`、`used`、`asked` 和 `retry_after_seconds`（单次调用请求的人数超过整个限额时为 0，消息中还带有 `reason=over_hourly_limit`：请拆分调用或联系所有者）。所有者可以在 **AI → MCP 与令牌**中为单个令牌解除限额（令牌行中的**限额**，或创建时的开关）；需要重新验证。通过 MCP 时，超出限额的计划不会被拒绝，而是等待所有者批准。更新后，已有的令牌都受此限额约束。
- **管理后台每个客户端网络**：每秒 30 次请求，突发上限为 200；Cookie 和令牌使用相同限制。
- **请求大小**：根据服务不同，为 64 KiB 到 1 MiB。
- **有效期**：每个令牌都会过期（最长 365 天）。

## 审计

每次令牌调用都会向审计日志写入一行：调用 <procedure>、HTTP 状态码、客户端地址，以及操作者「API 令牌 <name>」（通过 MCP 调用时为「MCP 令牌 <name>」）。成功的读取操作每个方法每分钟最多记录一次；变更和拒绝响应每次都会记录。方法自身的日志（例如创建用户……）与管理员操作的记录方式相同。

## 响应中不会包含的内容

- 使用令牌调用 `CreateUser` 时，返回的用户信息不包含订阅链接和页面密码。令牌不能调用 `GetSubscriptionLink`。`UpdateUser` 接受 `page_password_action`（`CHANGE`、`REMOVE` 或 `RESTORE`）来处理用户页面密码：同一链接换新密码、页面仅凭链接即可打开、重新要求密码并使用新密码。它在令牌的每小时限额中算作对该用户的一次更改，没有实际变化的重复请求不计数，任何响应都不返回密码（所有者通过 `GetSubscriptionLink` 查看）。`User.page_open` 表示密码已被移除。
- 对所有调用者，协议配置密钥都会以遮蔽形式返回（`••••`）。
- 令牌不能访问设备密钥和配置（`DeviceService`）及 WARP 账户。
- 设备 ID（HWID）既不会被保存，也不会被返回：`Device.fingerprint` 是其哈希的前六个字符，足以区分两部相同的手机。
- 令牌创建后不会再次返回密钥，即使所有者也无法查看。
- 审计参数绝不包含密钥。





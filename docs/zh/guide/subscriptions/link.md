---
title: "链接与格式"
description: "链接的样子、响应有哪些格式，以及面板按什么规则为应用选择格式。"
meta:
  规则数量: "最多 50 条"
  由谁决定: "第一条匹配的规则"
  自动选择服务器: "默认开启"
---

- **kl!ck、FlClash。** 发送带 mihomo 或 clash 的 User-Agent，得到包含用户所有协议的 Mihomo YAML。
- **Happ、v2rayNG。** 得到链接列表（base64），每个服务器一条。
- **浏览器。** 得到用户自己的页面。

*地址*

## 链接

链接格式如下：

```ini
https://sub.example.com/<secret prefix>/<token>
```

- 面板服务器上的 `mistgate setup` 用于设置链接基础地址，包含保密前缀；**设置** → **域名**会向所有者显示**订阅链接基础地址**。未设置此地址时，系统不会发放链接。参见[安装面板](../../getting-started/install-panel.md)。
- 令牌只属于该用户，必须保密。用户卡片上的**订阅链接**会显示链接和二维码；**生成新链接**会替换旧链接，旧链接会立即失效（页面密码也会随之更改；若只想更改密码，请在密码区块的 **…** 菜单中选择**更改密码**，见[页面密码](../user-page.md#页面密码)）。
- 无人拥有的链接会像站点上的其他未知路径一样响应，因此无法通过猜测找到链接。

*六种响应*

## 格式

| 格式 | 内容 | 默认适用对象 |
|:--|:--|:--|
| **链接列表（base64）** | 每台服务器对应一个分享链接，按纯文本列表排列。Happ、v2rayNG、Hiddify 和大多数其他应用都支持。 | 没有匹配规则的应用。 |
| **网页** | 用户页面：包含说明、二维码和用户流量。参见[用户页面](../user-page.md)。 | 在浏览器中打开链接的所有人。 |
| **Mihomo YAML** | 适用于 Mihomo 和 Clash Meta 的完整配置，包含用户拥有的所有协议。 | 按 `mihomo` 和 `clash` 规则匹配的基于 mihomo 内核的应用（kl!ck、Clash Meta、FlClash、Clash Verge）。 |
| **Xray JSON** | JSON 数组，每台服务器对应一份 Xray 配置，适用于 v2rayNG、v2rayN 等基于 Xray 内核的应用。 | 无，需先为它添加规则。 |
| **sing-box JSON** | 适用于官方 sing-box 应用（SFA、SFI、SFM）的单个配置：所有服务器在同一个选择器中，并带有用户的 DNS。 | 官方 sing-box 应用，按规则 `sing-box`。 |
| **伪装 404** | 模拟链接不存在。适合按 User-Agent 屏蔽爬虫。 | 尚未设置匹配规则时，无人使用。 |

```mermaid
sequenceDiagram
  accTitle: What each app gets from the same link
  accDescr: An app on the mihomo core gets a Mihomo YAML with every protocol the person has, Happ and other apps get the link list, a browser gets the person's page.
  participant M as kl!ck, FlClash
  participant H as Happ, v2rayNG
  participant B as Browser
  participant P as Panel
  M->>P: the link, User-Agent with mihomo or clash
  P-->>M: Mihomo YAML with every protocol
  H->>P: the link
  P-->>H: link list (base64)
  B->>P: the link
  P-->>B: the person's page
```

**应用与格式**标签页会列出各协议支持的应用及其读取格式：Happ 读取链接列表（有规则指定时也读取 Xray JSON），Mihomo / Clash Meta（kl!ck 和其他基于 mihomo 内核的应用）读取 Mihomo YAML，sing-box 读取 sing-box JSON，AmneziaVPN 则不读取订阅（它从用户页面获取 `vpn://` 密钥）。

*适用于 Xray 和 sing-box 内核*

## Xray JSON 与 sing-box JSON

两者都由与链接列表相同的协议配置和相同的访问权限生成。区别在于各格式能包含哪些内容（参见[各格式支持哪些协议配置](#各格式支持哪些协议配置)），以及应用的工作方式。

- **Xray JSON** 是一个配置数组，每台服务器一份；服务器名称就是该配置的 `remarks`。开启自动选择时，最前面是包含所有服务器的 `Auto` 配置。每份配置都会在 `127.0.0.1:10808` 上开启本地 SOCKS 代理，由应用自己的 VPN 模式把流量送入其中。设备上的其他应用能看到这个端口，部分 VPN 检测会查找它。没有 HTTP 代理、API 和统计端口。DNS 预设会写入每份配置。
- **sing-box JSON** 是一个配置：包含所有服务器的选择器、TUN 接口和 DNS 预设。启用自动选择时，`Auto` 会检测服务器；关闭时默认选择第一台。它不会开启本地代理。需要 sing-box 1.12 或更高版本。

名称遵循[名称与文本](apps.md#名称与文本)中的模板。Xray JSON 沿用链接列表的 30 个字符限制，Happ 还会收到负载信息；sing-box JSON 保留完整名称，不附带负载。

*Auto 组*

## 自动选择服务器

启用**自动选择服务器**（位于**下发规则**规则列表下方的卡片，默认开启）后，Mihomo/Clash YAML 和 sing-box JSON 会带有 `Auto` 分组，Xray JSON 则把 `Auto` 配置放在最前，按所选间隔通过 `https://www.gstatic.com/generate_204` 检测每台服务器：开关下方的**检测服务器的间隔**可选 1、2、5（默认）或 10 分钟。间隔越短，越早发现失效的服务器，但检测请求更多，手机上也会多耗一点电；在 Xray JSON 中该值即 observatory 的 `probeInterval`。检测请求经由正在检测的服务器发出，因此家中网络屏蔽该网址不会影响检测结果。新安装会默认使用 `Auto`；用户在应用中手动选择的服务器仍会保持生效。只有一台服务器时不会生成 `Auto`。此设置不影响 AmneziaVPN，也不影响使用链接列表的 Happ（链接列表没有分组）。

Xray JSON 中的 `Auto` 配置包含所有服务器，并通过由 Xray observatory 提供数据的 `leastPing` 负载均衡器转发流量：每个新连接走上次检测中响应最快的服务器，首次检测完成前走第一台服务器。与 Mihomo 的 `url-test` 不同，它没有容差，因此两台服务器响应速度相近时，检测之后新连接可能在它们之间切换。

*镜像地址*

## 订阅镜像

镜像是一个节点：当面板地址被封锁或面板停止运行时，由它代替面板响应订阅请求。请提前开启：**设置 → 域名 → 订阅镜像**。镜像需要自己的域名，例如 `m1.example.net`，其 DNS 记录指向该节点。它在 TCP 443 端口上响应。最多可以有 8 个镜像。

镜像目前仅在 v0.2.4 的试用版本中提供，稳定版 v0.2.3 没有。此界面自 v0.2.4-dev.4 起提供。

面板可访问时，节点会把请求转交给面板，返回的内容始终是最新的。面板不可访问时，节点会返回同一设备最近一次收到的列表，前提是该列表不超过 14 天。新设备只有在面板恢复响应后才能获得列表。订阅页面同样需要面板正常运行。

通过链接添加的应用不会自行切换到镜像。请把第二个链接发给用户：它就在面板中该用户的页面上。掌控节点服务器的人可以读取经过该节点的订阅，以及在订阅页面上输入的密码。

*协议配置与格式*

## 各格式支持哪些协议配置

格式无法包含的服务器会直接从该格式中省略，就像链接列表现在省略 Gecko 一样。用户页面根据链接列表生成，不受影响。协议配置设置中的**应用**区块说明的是同样的内容（参见[协议配置](../profiles.md#协议配置的订阅格式)）。

| 协议配置 | 链接列表 | Mihomo YAML | Xray JSON | sing-box JSON |
|:--|:--|:--|:--|:--|
| Hysteria2，Let's Encrypt（有或没有 Salamander） | 是 | 是 | 是 | 是 |
| Hysteria2，自签名（固定指纹） | 是 | 是 | 是 | 否 |
| 使用 Gecko 的 Hysteria2 | 否 | 是 | 否 | 否 |
| 使用端口跳跃的 Hysteria2 | 单端口 | 整个范围 | 单端口 | 整个范围 |
| VLESS REALITY，XHTTP（默认） | 是 | 是 | 是 | 否 |
| VLESS REALITY，TCP（RAW + Vision） | 是 | 是 | 是 | 是 |
| VLESS TLS，XHTTP，直连或经 CDN | 是 | 是 | 是 | 否 |
| VLESS TLS，WebSocket，直连或经 CDN | 是 | 是 | 是 | 是 |
| AmneziaWG 2.0 和 3.1 | 否 | 是 | 否 | 否 |
| 以上任一项的 WARP 副本 | 同原协议配置 | 同原协议配置 | 同原协议配置 | 同原协议配置 |

- sing-box 没有 XHTTP 传输，也无法按指纹校验自签名证书。Gecko 仅 Mihomo 支持。
- AmneziaWG 只能通过 Mihomo YAML 或 AmneziaVPN 密钥送达应用。前者可以关闭：参见[订阅类应用中的 AmneziaWG](#订阅类应用中的-amneziawg)。
- 普通 WireGuard 不在任何格式中：它的文件或二维码在用户卡片中发放（[WireGuard](../wireguard.md)）。
- MTProto 不在任何格式中。`tg://proxy` 行在每个 VPN 应用里都会被当成一台损坏的服务器，所以 Telegram 链接只来自用户的页面和管理后台（[MTProto](../mtproto.md)）。
- TrustTunnel 不在任何格式中：官方应用从用户的页面获取 `tt://` 链接（[TrustTunnel](../trusttunnel.md)）。
- WARP 副本是节点的出口，客户端上没有任何变化，因此它与所复制的协议配置表现一致。
- 如果某个格式中一台服务器也没有，用户会收到一条占位记录：参见[没有适用于此应用的服务器时](apps.md#没有适用于此应用的服务器时)。

*标签页*

## 下发规则

**下发规则**标签页会按从上到下的顺序列出规则。每条规则包含一段文本和一种格式：User-Agent 中包含此文本（不区分大小写）的应用会获取对应格式。按顺序使用第一个匹配规则。没有匹配项时，使用最后一行**其他所有情况**：浏览器会获取网页，其他应用会获取链接列表。

新面板默认有三条规则：`mihomo` 和 `clash`，两者都使用 **Mihomo YAML**；最后一条 `sing-box` 使用 **sing-box JSON**。官方 sing-box 应用发送的 User-Agent 形如 `SFA (sing-box 1.14.3; language en_US)`，由最后一条规则匹配。

- 在这条规则出现之前创建的面板，会在更新时获得它一次，放在列表末尾。如果已有文本为 `sing-box` 的规则（无论格式），或列表已满，则不会添加；删除后它也不会再回来。
- Hiddify 仍使用 **Mihomo YAML**：它的 User-Agent 包含 `ClashMeta`，而规则 `clash` 排在 `sing-box` 之前。Happ 仍使用链接列表。Xray JSON 只会按你自己添加的规则提供，例如 **User-Agent 包含** `v2rayng`，**提供** **Xray JSON**。
- **添加规则**：设置 **User-Agent 包含**和**提供**。
- 拖动规则或使用箭头调整顺序。更改会立即保存。
- 删除规则后，几秒内可以通过提示消息将其恢复。
- 最多 50 条规则；两条规则不能使用相同文本。

浏览器的判定方法：User-Agent 以 `Mozilla/` 开头，包含浏览器引擎（`AppleWebKit`、`Gecko/`、`Firefox/`、`Trident/`），且未标明已知 VPN 应用（Happ、v2ray、clash、mihomo、hiddify、sing-box、streisand、shadowrocket、karing、flclash、nekobox、okhttp、cfnetwork）。如果某个不常见的应用看起来像浏览器，可以为它添加规则。

**测试 User-Agent**：粘贴应用发送的内容，或选择示例；标签页会显示匹配的规则（「规则 2 匹配 → Mihomo YAML」、「没有匹配的规则，且看起来是浏览器 → 网页」、「没有匹配的规则 → 链接列表」）。示例中包含 `sing-box` 和 `v2rayNG`。

**在单次请求中试用某个格式。** 在订阅链接末尾加上 `?format=xray-json` 或 `?format=sing-box`，即可为这一次请求指定格式，不受规则影响。它用于试用尚无对应规则的应用。它给出的权限不超过规则：无人拥有的链接仍然得到伪装 404，规则为**伪装 404** 的链接仍然是伪装 404，其他取值会被忽略。用户页面从不显示带此参数的链接。

*开关*

## 订阅类应用中的 AmneziaWG

kl!ck 和其他 Mihomo 应用会在配置中与其他服务器一起获得 AmneziaWG 服务器。Happ 以及其他读取链接列表的应用永远不会获得：它们的格式无法承载 AmneziaWG。**订阅类应用中的 AmneziaWG** 开关位于 **下发规则** 规则下方的卡片中，用于从订阅类应用中移除 AmneziaWG。它默认开启，面板更新后也保持开启。

如果用户本来就在 AmneziaVPN 中使用 AmneziaWG（它在 Mihomo 应用中往往效果更差），可以关闭它。关闭后：

- 每个 Mihomo 应用在下次刷新时获得不含 AmneziaWG 服务器的订阅；
- 在这次刷新时，该应用的 AmneziaWG 密钥会被删除，其在 AmneziaWG 网络中的地址随之释放。确认框 **从订阅类应用中移除 AmneziaWG？** 会显示应用目前持有多少密钥；如果一个也没有，开关会立即关闭；
- AmneziaVPN 密钥、用户页面和其他格式不变。Mistgate 应用在这里不算订阅类应用：它自行获得 AmneziaWG，无论此开关如何设置都会保留（它自己的开关是用户卡片中的 **Mistgate 应用**一行），它的密钥也不计入确认窗口的数量；
- 只有 AmneziaWG 服务器的用户会在 Mihomo 应用中收到占位记录：参见[没有适用于此应用的服务器时](apps.md#没有适用于此应用的服务器时)。

经[中转](../relays.md#amneziawg-经中转)时，Mihomo 应用会得到 AmneziaWG 服务器的副本（` · 经 RU`），带有自己的密钥；Mistgate 应用在下次同步时得到。链接列表中仍然没有 AmneziaWG。

重新开启后，应用会在下次刷新时获得新的密钥。开关关闭期间，**应用与格式** 中 Mihomo 卡片上的 AmneziaWG 会被划掉，并附有指向该开关的链接。

*限制*

## 链接保护

- **获取次数**。同一客户端网络（一个 IPv4 地址或一个 IPv6 /64）每小时最多请求同一链接 60 次；该链接来自所有网络的总上限是每小时 600 次。超过后会返回「请求过多」。间隔不到 10 秒的请求会获得相同响应。
- **猜测链接**。客户端网络（一个 IPv4 地址或一个 IPv6 /64）一分钟内尝试 20 个未知链接后，会被封锁 15 分钟。未知链接仍会收到伪装 404，面板最多每两秒为它们查询一次数据库（一次性最多 30 次）。该网络后面的人使用真实链接仍然正常，无论其他人发送多少未知链接：面板在内存中保存现有链接的列表，无需查询数据库即可识别真实链接，包括重启后的第一次请求和刚发放的新链接。在本面板进程之外创建的链接（其他副本、直接修改数据库）会在下一次刷新列表时被发现（至少每 5 分钟一次），或通过上述少量查询被发现。
- **分享链接**。一天内同一个链接被 8 个以上网络使用时，面板会记录事件「一个订阅链接每天在 9 个网络中使用」，并发出「疑似共享订阅」告警。面板只统计网络数，不保存地址。旧链接泄露时，生成新链接。

*下一步*

## 后续步骤

- [应用会收到什么](apps.md)：响应头、服务器名称和设备上限
- [模板与响应头](templates.md)：自己的 Mihomo 配置和自己的响应头
- [协议配置](../profiles.md#协议配置的订阅格式)：面板在哪里显示每个协议配置的格式

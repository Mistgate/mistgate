---
title: "What the apps receive"
description: "The headers and server names in the answer, the device limit, app versions and what an app shows when a subscription does not work."
meta:
  Refresh: "every 12 hours by default"
  Server name in Happ: "30 characters"
  Device limit modes: "three"
---

- **Besides the servers.** Every answer carries headers: the subscription name, traffic and term, the refresh interval, the announcement and the support link.
- **Devices.** The app sends a device ID in the `X-HWID` header. The panel counts devices by that ID.
- **A refusal without an error.** When a subscription does not work or a device is refused, the app gets one entry named after the reason that never connects.

*Panel headers*

## What the apps receive

Every answer to an app carries, besides the servers, the headers subscription apps read:

| Header | What it carries |
|:--|:--|
| `Profile-Title` | The subscription name (**Name in the app**). |
| `Subscription-Userinfo` | Uploaded and downloaded traffic of the period, the quota (0 = unlimited) and the end of the term (0 = never). |
| `Profile-Update-Interval` | How often the app refreshes the link, in hours. |
| `Profile-Web-Page-Url` | The link itself: the app's button to the person's page. |
| `Announce` | The announcement, or the reason the subscription does not work. |
| `Support-Url` | The support link. |
| `Probe-Report` | `1` while the panel takes the reports of the kl!ck server check (**Reachability → Sources**, see [kl!ck reports](../../operations/reachability.md#klck-reports)). Without it kl!ck sends nothing. |
| `Routing` | The link list for Happ and INCY only: your own [routing profile](templates.md#routing-for-happ-and-incy) for the person's group, with the DNS of the person's preset put in; without one, the person's DNS preset as a routing profile (Happ: `happ://`, INCY: `incy://`). A profile whose link is over 3000 bytes goes as a line of the body after the servers instead. See [DNS](../dns.md). The other formats carry their DNS inside, so they send no `Routing`. |
| `Ping-Type`, `Ping-Result`, `Subscription-Ping-Onopen-Enabled` | Happ only, and only when **Ping in Happ** is not **App default**: how Happ pings the servers, the delay in ms, and whether it pings when it opens. See [Names & texts](#names-texts). |

Headers of your own go after these: see [Response headers](templates.md#response-headers); the **What an app gets** preview on that tab shows the `routing` header too. The Mihomo YAML, Xray JSON and sing-box JSON carry the same headers except `Routing`. The Mihomo YAML has a `select` group and, when enabled, an `Auto` group over the servers, plus a `dns:` section; Xray JSON has one config per server; sing-box JSON has one selector and, when enabled, an `Auto` URL test. Each takes the person's DNS preset in its own form.

*Server twins*

## Extra servers: over IPv6 and through a relay

Next to a server of a node, an app can list up to two more, marked by a label after the name. They are the same server, with the same keys, names and certificates; only the address the app connects to differs, and an app picks one by its name like any other.

| Label | What it is | Added by |
|:--|:--|:--|
| ` · IPv6` (the same in every language) | The server at one of the node's IPv6 addresses, for people whose network blocks the node's IPv4 address. Apps without IPv6 skip it. In URIs the address is in brackets (`@[2001:db8::5]:443`); in the Mihomo, Xray JSON and sing-box formats it is bare, as those formats want it. | The node's [IPv6 entry](../nodes/entries.md#ipv6-entry) |
| ` · via RU` (ru ` · через RU`, zh ` · 经 RU`) | The server through a relay of an entry node, with the entry's country. | A [relay](../relays.md) |

The order is the node's server, its IPv6 server, then the servers through its relays; a relay's server is never doubled for IPv6. Both appear for every person who may use the node (and the entry node, for a relay), at the next refresh of the app. A server behind a CDN, one with a certificate for the node's IPv4 address, and the static AmneziaWG keys get no IPv6 server. The load of an IPv6 server in Happ is the node's. Names are kept within Happ's 30 characters: the label stays, the profile name is shortened first. The links of an [MTProto](../mtproto.md#relays-and-ipv6-twins) profile get the same twins, in the person's Telegram block instead of the subscription.

A server the owner keeps out of subscriptions on the node's **Ways in** tab (see [Nodes](../nodes/entries.md#direct)) is left out itself, while its IPv6 server and the servers through its relays stay.

*Tab*

## Names & texts

| Setting | What it does |
|:--|:--|
| **Name in the app** | Shown at the top of the list in Happ. Up to 100 characters. Empty means the panel's name (the brand). |
| **Announcement** | One or two lines above the servers, up to 1000 characters; the user page shows it too. The counter says how much Happ shows: 200 characters. A longer text is cut at a word with "…" for the apps. |
| **Support link** | Opens from the "Message support" button. A Telegram link (`https://t.me/…` or `tg://resolve?domain=…`) or a web link (`https://…`). |
| **Refresh every** | 1–72 hours, default 12: how often the app downloads the subscription again. |

**Server names** is a template of up to 100 characters, built from pieces:

| Piece | Becomes |
|:--|:--|
| `{flag}` | The flag emoji of the node's country. |
| `{country}` | The two-letter code of the node's country (`DE`). |
| `{node}` | The node name. |
| `{profile}` | The profile name. |

The default is `{flag} {country} · {profile}`: "🇩🇪 DE · Hysteria2". Profile names come from the panel, so protocol variants and WARP twins stay easy to tell apart. A number is added only if the full name repeats. A node without a country keeps its profile name; if the name is empty too, it falls back to the node. Happ shows a flag as the server icon only when the name starts with one.

In the link list every name is kept within 30 characters, Happ's limit for a server name (a flag counts as four): a long name first shortens the protocol at the start of the profile name (Hysteria2 to HY2, AmneziaWG to AWG, WireGuard to WG), then is cut. The Mihomo YAML keeps the full names.

In Happ, a node also ends its name with its current load: "🇩🇪 DE · Hysteria2 · 64％", its CPU use, or the higher of its receive and send rates as a share of the **Network capacity** on the node's **Server** tab when that is set and higher. Other apps and the Mihomo profile get the name without it: they remember the chosen server by its name, and a name that changes would reset the choice at every refresh.

**How it looks in the app** draws the list as Happ shows it, loads included, with the servers of the group most people are in, or with made-up servers when there is none.

**Ping in Happ** sets how Happ measures the delay to the servers. Other apps ignore it.

| Setting | What it does |
|:--|:--|
| **How to ping** | **App default** (the default) sends nothing, so Happ uses its own setting. **TCP** sends `Ping-Type: tcp` and `Ping-Result: time`: Happ opens a TCP connection to each server's port and shows the delay in ms. |
| **Ping when the app opens** | With **TCP** only: Happ checks every server each time it starts (`Subscription-Ping-Onopen-Enabled: 1`; off sends `0`). |

*Three modes*

## Device limit for apps on the link

An app that fetches the link sends, besides its User-Agent, a device ID in the `X-HWID` header (the standard of Happ, Remnawave and 3x-ui) and often its model and system. The panel counts devices by that ID: one app on one device is one device with its own place in the person's limit and its own keys. Apps that send no ID share one place. How devices appear and are managed: [Users and groups](../users-and-groups.md#devices-and-the-device-limit). Which apps send an ID: [Client apps](../client-apps.md#which-apps-send-a-device-id).

The mode is set in the card **Device limit for apps on the link**, under the rules of **Who gets what**. It has three options:

| Mode | What it does |
|:--|:--|
| **Only count** | Nobody is refused. Devices get their places and keys, the limit is counted, and the users list shows who is over it. A person can have up to twice the limit; beyond that, a new app takes the shared place instead of one of its own, so an app that sends a different ID with every request cannot fill the panel. The event "the device limit is reached" is history only. |
| **Limit** | A new device over the limit is refused. Idle devices do not fill a place. They are not deleted, but while every place is taken their keys do not work. Apps without a device ID share one place, and when the limit is full and there is no shared place yet, such an app is refused too. |
| **Strict** | As **Limit**, and an app without a device ID is refused. Switching to it removes every shared place at once. |

By default, a device becomes idle after 30 days without a connection seen by a node or a subscription fetch from that device. Set **Device idle after** to 7–365 days, or 0 to turn idling off. A device that has never connected counts from its creation. An idle device is not deleted and does not fill a place. This applies to link and Mistgate app devices and to AmneziaWG, WireGuard and TrustTunnel keys.

In **Limit** and **Strict** mode, what an idle device can do depends on the places of the person (since v0.2.4-dev.4; in the stable v0.2.3 its keys always work):

- **There is a free place:** its keys work. When it connects, it counts again.
- **Every place is taken:** the nodes do not accept its keys, and its app is told that the limit is reached (a panel on Cloudflare can stop them up to 10 minutes late). A key that was added by file or QR code just does not connect. When a place frees up, the same keys work again within a minute or so (up to 10 minutes with the panel on Cloudflare), and nothing has to be set up again. An app that was refused by the link comes back the next time it refreshes the subscription. The panel asks for that within an hour, but the app may take longer; a refresh by hand works at once.

A device in use is never cut off, even when the person is over the limit. The panel must also be sure that the device was silent. If one of the person's nodes was unreachable for less than a day, the panel waits one more day after it is back; after a longer outage it waits the whole idle period again. An AmneziaWG or WireGuard key is cut off only when the panel saw traffic on its servers throughout the period. After the update to this version, no device is cut off before a whole idle period has passed. The exception is a person whose nodes were all replaced by new ones in that time: for a new node the panel waits one day.

The default depends on the panel. A panel that already has users gets **Only count** when it is updated, so no one is cut off the day of the update. A new panel with no users gets **Limit**. The owner and helpers change the mode; the change applies at the next fetch.

- **Limit** asks for a confirmation when someone is over the limit: "Turn on the limit?" says how many people are, and that they keep their devices while a new one is refused until they free a place or you raise the limit.
- **Strict** always asks: "Switch to strict?" says how many people use apps without a device ID right now. They stop connecting, the shared places go at once, and such an app is told that it sends no device ID. Apps that send an ID are not affected.

### How to move from Only count to Limit

1. Open **Users** and press the chip **Over device limit**. These people have more devices than their limit.
2. Raise **Devices** on the card of those who need more, or ask the others to delete the devices they no longer use on their page.
3. Switch the mode to **Limit**. The confirmation shows who is still over. Move to **Strict** later, and only once you know who uses an app without a device ID.

After the switch, the alert "An app was turned away at the device limit" tells you when someone was actually refused (see [Health](../../operations/health.md)).

*Tab*

## App versions

A REALITY handshake can carry a post-quantum key share (X25519MLKEM768). Newer Xray servers can insist on it: an app that does not send the share is taken for a stranger and sent to the cover site. The tab **App versions** shows, for every device that receives a VLESS REALITY server, whether its app is known to send the share. It is knowledge for you as the owner, and today it changes nothing: no device is refused, no person is told anything, and the servers each app gets stay the same. Use it before you ever limit a profile to post-quantum handshakes.

A device is on the list when it is a subscription-link device with a VLESS key, its person is active, and their group holds a VLESS REALITY profile with a live inbound on an active node. Each device gets one state, judged against the fingerprints of the REALITY profiles that person can use (the worst one counts):

| State | Meaning |
|:--|:--|
| **OK** | The app and version are known to send the share. |
| **Below the minimum** | The app is known, the version is lower than the lowest one known to work; the row says which version is needed. |
| **Not supported** | No version of the app can do it (sing-box and the apps built on it), or the profile's fingerprint (`ios`, `edge` or `random`) builds a classical handshake in any app. Updating the app does not help; the row says which of the two. |
| **Unknown** | The table cannot tell: an app it does not know, no known good version for that platform, or an app that reported no version. Unknown is never reported as outdated. |

The cards on top count devices and people in each state and are the filter; **Need attention** (the default) is everything but OK. The table shows the person (a link to their card), the device, the app and version as it reported them, the state, what the nodes saw (see below), what is missing, and the last activity under the person. Add `?tab=clients&user=<user id>` to the address to see one person's devices.

### What the nodes saw

The **State** column is what the panel *knows* about the app, from the table of minimum versions. The column **In fact** is what the nodes *saw*: over the last 7 days every node with an up-to-date agent counts, per device, the handshakes that came in over VLESS REALITY, and the panel adds them up. A device is **New-style** when every handshake it sent carried the post-quantum key exchange, **Old-style** when none did (a strict profile would turn it away), **Mixed** when some did and some did not (an app that switches fingerprints, or two apps on one key), and **No data** when nothing readable was counted. The small numbers under the pill are the counts (new, old, and the ones that could not be read); the tooltip of the pill says the same in words.

The two columns together are the useful part. A **≠** mark sits next to the pill where they disagree: the table says OK but the nodes saw old-style handshakes (the table is wrong for that app, fix the row in the table of minimum versions), or the table says there is a problem but the nodes saw only new-style handshakes (nothing to worry about). Under the cards, the chips **New-style**, **Old-style**, **Mixed** and **No data** count the devices by what the nodes saw and filter the list; a class chosen there takes in devices of every state, so the OK device that sends old-style handshakes is on the **Old-style** list. That list is who a strict mode would turn away entirely; the mixed ones it would turn away only in part.

A device has data only when its node's agent is new enough (it lists `vless-hello-kex/1`). While some node with a REALITY server is older, a line says how many nodes do not count yet; update their agents, and until then the devices that connect through them show **No data**.

### The table of minimum versions

Below the list, **Minimum versions** holds the table behind the states: per app and platform, the lowest version that sends the share with a Chrome-like fingerprint and with a Firefox or Safari one, or "does not work". A blank version is "unknown". The built-in values come with the panel and move with its releases; they follow the release notes of the apps and of the Xray and Mihomo cores inside them:

| App | Chrome fingerprint | Firefox / Safari fingerprint |
|:--|:--|:--|
| Happ, Android | 3.1.1 | 3.20.0 |
| Happ, Windows, macOS, Linux | 0.3.6 | 2.10.0 |
| Happ, iOS | unknown | 4.8.0 |
| v2rayNG | 1.10.3 | 2.0.16 |
| v2rayN | 7.12.6 | 7.20.0 |
| Mihomo core (the version comes from the User-Agent) | 1.19.9 | never (Firefox_120 / Safari_16_0 carry no share) |
| kl!ck (its own version; it is Mihomo inside) | 0.4.0 | never (Firefox_120 / Safari_16_0 carry no share) |
| Mistgate (the Windows app; Xray inside, the same core in every release) | 0.1.0 | 0.1.0 |
| sing-box (SFA, SFI, SFM), Karing, NekoBox | does not work | does not work |
| Hiddify, Streisand, FoXray, v2RayTun, INCY, OneXray, Shadowrocket, FlClash, Clash Verge, Mihomo Party, Clash Meta for Android | unknown | unknown |

The Mihomo core sends the share only with the chrome fingerprint: the `support-x25519mlkem768` flag acts on it alone, and Mihomo builds firefox and safari from fingerprints without the share, in every version. So with a firefox or safari profile Mihomo and kl!ck are shown as unsupported by the fingerprint. Mihomo and kl!ck send the share only when the config asks for it (`support-x25519mlkem768`), and the panel's Mihomo profile does not ask today; for them the table says what the core can do, not what it does now. A device is judged by the app string it reported last, so a shared place reports whichever app fetched last.

The owner can correct any value, add an app (its name is what it writes in the User-Agent before the `/`, in lower case) and return a row to the built-in value. Saving needs a step-up and is written to the audit log as `client_compat.update`. Only the differences from the built-in table are stored, so a row you never touched follows the panel's releases. Helpers and read-only admins see the table without the fields.

Through MCP the list is the read tool [`outdated_devices`](../../reference/mcp.md); the table itself is changed only in the panel, by the owner.

*A placeholder instead of servers*

## When a subscription does not work

When a person is disabled, past their term or over their quota, the apps do not get an empty list. They get one entry, named after the reason, that never connects, and the announcement is replaced by the same reason, in the panel's default language:

| Reason | Text |
|:--|:--|
| Term ended | "Subscription ended on 29 September. Message us to renew" (without a date when unknown) |
| Over quota, with a reset | "Traffic used up, resets on 1 October" |
| Over quota, without a reset | "Traffic used up. Message us to raise the limit" |
| Disabled | "Access paused" |

In Russian: «Подписка закончилась 29 сентября. Напишите — продлим», «Трафик закончился, обнулится 1 октября», «Трафик закончился. Напишите — увеличим», «Доступ приостановлен».

In Chinese: 「订阅已于9月29日到期。联系我们即可续期」、「流量已用完，10月1日重置」、「流量已用完。联系我们提高额度」、「访问已暂停」.

In Xray JSON the entry is one config named after the reason; in sing-box JSON it is a switch with one entry of that name. Both never connect.

For such a person the refresh interval drops to 1 hour, so a fix (term extended, quota raised) reaches the app soon. The person's page explains the same in their language.

### When no server fits the app

Xray JSON and sing-box JSON never answer an active person with an empty document. When none of the person's servers can be carried in the format (all of them use XHTTP and the app reads sing-box, or the person has only AmneziaWG, or there is no server at all), the app gets one entry that never connects, named "Your servers do not work in this app. The subscription page shows which app does". The announcement carries the same text. A Mihomo app gets the same entry when AmneziaWG is taken out of the apps on the link and the person's only servers are AmneziaWG.

In Russian: «Ваши серверы не работают в этом приложении. Какое подойдёт — на странице подписки».

In Chinese: 「这些服务器无法在此应用中使用。适用的应用请在订阅页面查看」.

*Limit and block*

## What the app shows when a device is refused

An app whose device is refused does not get an error. The answer is a normal one (HTTP 200) with a single placeholder entry that never connects, named after the reason, as for [a subscription that does not work](#when-a-subscription-does-not-work). The announcement carries the same text, the refresh interval drops to 1 hour, and `Profile-Web-Page-Url` is the button to the person's page, where they free a place. The texts are in the panel's default language:

| Reason | Text |
|:--|:--|
| The limit is full | "Device limit: 5 of 5. Remove one you no longer use on the subscription page" |
| The owner blocked the device | "This device was turned off by the owner" |
| The app sends no device ID (**Strict**) | "This app does not report a device ID. Turn on HWID in the settings of Happ, or use kl!ck" |

In Russian: «Лимит устройств: 5 из 5. Удалите ненужное на странице подписки», «Это устройство отключено владельцем», «Приложение не сообщает ID устройства. Включите HWID в настройках Happ или возьмите kl!ck».

In Chinese: 「设备已达上限：5 / 5。请在订阅页面删除不再使用的设备」、「此设备已被所有者停用」、「此应用未提供设备 ID。请在 Happ 设置中开启 HWID，或改用 kl!ck」.

The answer also carries the headers that Remnawave and 3x-ui use, so the apps that read them behave the same:

| Header | Value |
|:--|:--|
| `X-Hwid-Active` | `true` on every refusal: the device check is on. |
| `X-Hwid-Max-Devices-Reached` | `true` when the limit is full. |
| `X-Hwid-Not-Supported` | `true` when the app sends no usable device ID. The panel also sets it on the answer to an app whose `X-HWID` value cannot be used (not 10 to 64 letters, digits, `=` and `-`). |
| `X-Hwid-Limit` | The person's device limit, as a number. v2RayTun reads it. |

A blocked device gets `X-Hwid-Active` and `X-Hwid-Limit` only: the limit is not why it is refused, and an app that reads the flags must not tell the person to free a place. Its announcement says what happened.

SFA and SFI send no device ID, so in **Strict** they get the refusal entry instead ("This app does not report a device ID…", in sing-box JSON) and cannot connect.

Apps differ in what they show of this: Happ shows the announcement and the name of the entry, kl!ck only the entry, since it does not read the announcement. See [Client apps](../client-apps.md#which-apps-send-a-device-id).

*Next*

## Next steps

- [Templates and headers](templates.md): your own headers and your own Mihomo profile
- [Users and groups](../users-and-groups.md#devices-and-the-device-limit): how devices appear and how to manage them
- [Client apps](../client-apps.md#which-apps-send-a-device-id): which apps report a device ID

---
title: "The link and formats"
description: "What the link looks like, which formats the answer comes in and by what rules the panel picks the format for an app."
meta:
  Rules: "up to 50"
  Decides: "the first rule that matches"
  Automatic server choice: "on by default"
---

- **kl!ck, FlClash.** They send a User-Agent with mihomo or clash and get a Mihomo YAML with every protocol the person has.
- **Happ, v2rayNG.** They get the link list (base64), one link per server.
- **A browser.** It gets the person's page.

*Address*

## The link

A link looks like this:

```ini
https://sub.example.com/<secret prefix>/<token>
```

- The base, up to and including the secret prefix, is set by `mistgate setup` on the panel server; **Settings** → **Domains** shows it (to the owner) as **Base of the subscription links**. Without it, no links are handed out. See [Install the panel](../../getting-started/install-panel.md).
- The token is the person's own secret. **Subscription link** on the user card shows the link and its QR code; **New link** replaces it, and the old link stops working at once (the page password changes with it; to change the password alone, use **Change password** in the **…** menu of the password block, see [The page password](../user-page.md#the-page-password)).
- A link nobody owns answers like any other unknown path of the site, so a link cannot be found by guessing.

*Six answers*

## Formats

| Format | What it is | Who gets it by default |
|:--|:--|:--|
| **Link list (base64)** | One share link per server in a plain list. Happ, v2rayNG, Hiddify and most other apps read it. | Any app without a rule. |
| **Web page** | The person's page: instructions, a QR code, their traffic. See [User page](../user-page.md). | Anyone who opens the link in a browser. |
| **Mihomo YAML** | A ready config for Mihomo and Clash Meta with every protocol the person has. | Apps on the mihomo core (kl!ck, Clash Meta, FlClash, Clash Verge), by the rules `mihomo` and `clash`. |
| **Xray JSON** | A JSON array with one Xray config per server, for v2rayNG, v2rayN and other apps on the Xray core. | Nobody, until you add a rule for it. |
| **sing-box JSON** | One profile for the official sing-box apps (SFA, SFI, SFM): every server in one switch, with the person's DNS. | The official sing-box apps, by the rule `sing-box`. |
| **Fake 404** | Pretends the link does not exist. Handy to shut out a scraper by its User-Agent. | Nobody, until you add a rule for it. |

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

The **Apps & formats** tab lists the apps the protocols work with and what each reads: Happ reads the link list (and Xray JSON, when a rule gives it), Mihomo / Clash Meta (kl!ck and the other apps on the mihomo core) reads the Mihomo YAML, sing-box reads the sing-box JSON, and AmneziaVPN does not read the subscription at all (it takes a `vpn://` key from the person's page).

*For the Xray and sing-box cores*

## Xray JSON and sing-box JSON

Both are built from the same profiles and the same access as the link list. They differ in what a format can carry ([What works where](#what-works-where)) and in how the app is wired.

- **Xray JSON** is an array of configs, one per server; the server's name is the `remarks` of its config. When automatic selection is on, an `Auto` config with every server comes first. Each config opens a local SOCKS proxy on `127.0.0.1:10808`, which the app's own VPN mode feeds. Other apps on the device can see that port, and some VPN checks look for it. There is no HTTP proxy, no API and no statistics port. The DNS preset is written into every config.
- **sing-box JSON** is one profile: a selector with every server, a TUN interface, and the DNS preset. When automatic selection is on, its `Auto` option tests the servers; otherwise the first server is the default. It opens no local proxy. It needs sing-box 1.12 or newer.

The names follow the template of [Names & texts](apps.md#names-texts). Xray JSON keeps the link list's 30-character limit and, for Happ, the load; sing-box JSON keeps the full names and never adds the load.

*The Auto group*

## Automatic server choice

When **Automatic server choice**, a card under the rules of **Who gets what**, is on (the default), Mihomo/Clash YAML and sing-box JSON include an `Auto` group, and Xray JSON an `Auto` config first, that tests each server at `https://www.gstatic.com/generate_204` at a chosen interval: **Check the servers every** under the switch offers 1, 2, 5 (the default) or 10 minutes. A shorter interval notices a failed server sooner but sends more test requests and uses a little more battery on phones; the Xray JSON `Auto` takes it as its observatory `probeInterval`. The check goes through the server being tested, so a site blocked on the user's home connection does not affect it. A new install starts on `Auto`; a person's manual pick in the app remains in effect. With one server, there is no `Auto`. This setting does not affect AmneziaVPN, nor Happ on the link list, which has no groups.

The Xray `Auto` config holds every server and sends traffic through a `leastPing` balancer fed by Xray's observatory: each new connection takes the server that answered fastest at the last check, the first server until the first check is in. Unlike Mihomo's `url-test`, it has no tolerance, so when two servers answer about as fast, new connections may move between them after a check.

*Mirror address*

## Subscription mirrors

A mirror is a node that answers subscription requests instead of the panel when the panel’s address is blocked or the panel is down. Turn it on in advance: **Settings → Domains → Subscription mirrors**. A mirror needs a name of its own, such as `m1.example.net`, with a DNS record that points at the node. It answers on TCP port 443. There can be up to 8 mirrors.

Mirrors are only in the trial builds of v0.2.4 so far; the stable v0.2.3 does not have them. This screen is new in v0.2.4-dev.4.

While the panel is reachable, the node passes the request on to it, and the answer is always fresh. When it is not, the node serves the last list the same device received, if it is no more than 14 days old. A new device gets a list only once the panel answers again. The subscription page needs a working panel too.

Apps added by link do not switch to a mirror by themselves. Give the person a second link: it is on their page in the panel. Whoever controls the node’s server can read the subscriptions that pass through it and the password typed on the subscription page.

*Profile and format*

## What works where

A server that a format cannot carry is left out of that format without a word, as Gecko is already left out of the link list. The person's page is built from the link list and does not change. The **Apps** block in a profile's settings says the same ([Profiles](../profiles.md#subscription-formats-of-a-profile)).

| Profile | Link list | Mihomo YAML | Xray JSON | sing-box JSON |
|:--|:--|:--|:--|:--|
| Hysteria2, Let's Encrypt (with or without Salamander) | yes | yes | yes | yes |
| Hysteria2, self-signed (pinned) | yes | yes | yes | no |
| Hysteria2 with Gecko | no | yes | no | no |
| Hysteria2 with port hopping | one port | the range | one port | the range |
| VLESS REALITY over XHTTP (the default) | yes | yes | yes | no |
| VLESS REALITY over TCP (RAW + Vision) | yes | yes | yes | yes |
| VLESS TLS over XHTTP, direct or behind a CDN | yes | yes | yes | no |
| VLESS TLS over WebSocket, direct or behind a CDN | yes | yes | yes | yes |
| AmneziaWG 2.0 and 3.1 | no | yes | no | no |
| The WARP copy of any of these | as its original | as its original | as its original | as its original |

- sing-box has no XHTTP transport and cannot check a self-signed certificate by its fingerprint. Gecko is carried by Mihomo only.
- AmneziaWG reaches an app only through Mihomo YAML or an AmneziaVPN key. The first can be turned off: [AmneziaWG in apps on the link](#amneziawg-in-apps-on-the-link).
- Plain WireGuard is in no format: its file or QR code is issued on the person's card ([WireGuard](../wireguard.md)).
- TrustTunnel is in no format: the official apps take a `tt://` link from the person's page ([TrustTunnel](../trusttunnel.md)).
- MTProto is in no format. A `tg://proxy` line would be a broken server in every VPN app, so the Telegram links come only from the person's page and the admin ([MTProto](../mtproto.md)).
- A WARP copy is the node's exit; nothing changes on the client, so it follows the profile it copies.
- A person for whom a format has no server at all gets a placeholder entry: see [When no server fits the app](apps.md#when-no-server-fits-the-app).

*Tab*

## Who gets what

The **Who gets what** tab is a list of rules, top to bottom. A rule is a piece of text and a format: an app whose User-Agent contains the text (case does not matter) gets that format. The first rule that matches decides. Whatever matches nothing lands on the last line, **Everything else**: a browser gets the page, any app gets the link list.

A fresh panel has three rules: `mihomo` and `clash`, both to **Mihomo YAML**, and `sing-box` to **sing-box JSON**, as the last rule. The official sing-box apps send a User-Agent such as `SFA (sing-box 1.14.3; language en_US)`, which the last rule takes.

- A panel that was made before this rule existed gets it once, when it is updated, at the end of its list. It is not added when a rule with the text `sing-box` is already there (whatever its format) or the list is full, and it does not come back after you delete it.
- Hiddify stays on **Mihomo YAML**: its User-Agent contains `ClashMeta`, and the rule `clash` is above `sing-box`. Happ stays on the link list. Xray JSON goes out only by a rule of yours, for example **User-Agent contains** `v2rayng`, **Serve** **Xray JSON**.
- **Add rule**: **User-Agent contains** and **Serve**.
- Drag a rule, or use the arrows, to change the order. The order is saved at once.
- A removed rule can be brought back from the message for a few seconds.
- Up to 50 rules; two rules cannot have the same text.

What counts as a browser: a User-Agent that starts with `Mozilla/`, has a browser engine (`AppleWebKit`, `Gecko/`, `Firefox/`, `Trident/`) and does not name a known VPN app (Happ, v2ray, clash, mihomo, hiddify, sing-box, streisand, shadowrocket, karing, flclash, nekobox, okhttp, cfnetwork). An unusual app that looks like a browser is steered with a rule.

**Try a User-Agent**: paste what an app sends, or pick an example, and the tab shows which rule takes it ("Rule 2 matches → Mihomo YAML", "Nothing matched, and it looks like a browser → web page", "Nothing matched → link list"). The examples include `sing-box` and `v2rayNG`.

**Trying a format on one request.** `?format=xray-json` or `?format=sing-box` at the end of a subscription link picks the format for that request, whatever the rules say. It is meant for trying an app that no rule names yet. It grants nothing more than a rule does: a link nobody owns still gets the fake 404, a link whose rule is **Fake 404** stays the fake 404, and any other value is ignored. The user page never shows a link with the parameter.

*Switch*

## AmneziaWG in apps on the link

kl!ck and the other Mihomo apps get the AmneziaWG servers in their profile along with the rest. Happ and the other apps that read the link list never get them: their formats cannot carry AmneziaWG. The switch **AmneziaWG in apps on the link**, a card under the rules of **Who gets what**, takes AmneziaWG out of the apps on the link. It is on by default, and a panel that is updated keeps it on.

Turn it off when people use AmneziaWG in AmneziaVPN anyway: in a Mihomo app it often works worse. Then:

- each Mihomo app gets the subscription without the AmneziaWG servers at its next refresh;
- at that refresh the AmneziaWG keys of that app are removed, and their addresses in the AmneziaWG network are freed. The confirmation **Take AmneziaWG out of the apps on the link?** says how many keys the apps hold now; when they hold none, the switch turns off at once;
- AmneziaVPN keys, the person's page and the other formats do not change. The Mistgate app is not one of the apps on the link here: it gets AmneziaWG on its own and keeps it whatever this switch says (its own switch is the row **Mistgate app** on the person's card), and its keys are not counted in the confirmation;
- a person whose only servers are AmneziaWG gets the placeholder entry in a Mihomo app: see [When no server fits the app](apps.md#when-no-server-fits-the-app).

Through a [relay](../relays.md#amneziawg-through-a-relay), a Mihomo app gets a twin of the AmneziaWG server (` · via RU`) with its own key, and the Mistgate app gets it at its next sync. The link lists still carry no AmneziaWG.

Turned back on, the apps get new keys at their next refresh. While it is off, **Apps & formats** strikes AmneziaWG out on the Mihomo card and links to the switch.

*Limits*

## Protection of the links

- **Fetches.** One client network (an IPv4 address or an IPv6 /64) can fetch a link at most 60 times an hour; the link's total ceiling is 600 fetches an hour across all networks. More get "too many requests". Fetches within 10 seconds of each other get the same answer.
- **Guessing.** A client network (an IPv4 address or an IPv6 /64) that tries 20 unknown links within a minute is blocked for 15 minutes. Unknown links still get the fake 404, and the panel spends at most one lookup on them per two seconds (30 at once). Real links keep working for the people behind that network, however many unknown links the others send: the panel keeps the list of existing links in memory, so it recognises a real link without a lookup, including the first request after a restart and a link you have just issued. A link created outside this panel process (another replica, a direct change in the database) is found by the next refresh of that list, at most every 5 minutes, or by the few lookups above.
- **Sharing.** When one link is used from more than 8 networks in a day, the panel writes the event "a subscription link is used from 9 networks a day" and opens the alert "A subscription looks shared". It counts networks, it never stores the addresses. Issue a new link if the old one leaked.

*Next*

## Next steps

- [What the apps receive](apps.md): headers, server names and the device limit
- [Templates and headers](templates.md): your own Mihomo profile and your own headers
- [Profiles](../profiles.md#subscription-formats-of-a-profile): where the panel shows it for each profile

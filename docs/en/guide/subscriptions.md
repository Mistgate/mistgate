---
title: Subscriptions
description: "One link per person for every app: which format each app gets and how the panel decides, how servers are named, what the apps show, and the settings of the subscription."
meta:
  Links per person: "one"
  Settings are read by: "every admin"
  Changed by: "the owner and helpers"
---

- **One link.** Every person has one subscription link. In a browser the same link opens their own page.
- **A format for each app.** An app that reads a link gets the list of servers; an app on the mihomo core gets a ready config; an app on the Xray or sing-box core gets a JSON config of its own.
- **The Subscriptions section.** It decides what each app gets and what people see.

*Where to start*

## Which app gets what

A fresh panel, before you change any rule:

| App | What it gets | Why |
|:--|:--|:--|
| Happ | **Link list (base64)** | No rule names it, so it lands on the last line, **Everything else** |
| v2rayNG, v2rayN | **Link list (base64)** | Xray JSON goes out only by a rule of yours, for example **User-Agent contains** `v2rayng` |
| kl!ck, Clash Meta, FlClash, Clash Verge | **Mihomo YAML** | The rules `mihomo` and `clash` |
| Hiddify | **Mihomo YAML** | Its User-Agent contains `ClashMeta`, and the rule `clash` is above `sing-box` |
| sing-box: SFA, SFI, SFM | **sing-box JSON** | The rule `sing-box` |
| AmneziaVPN | Nothing | It does not read the subscription at all: it takes a `vpn://` key from the person's page |
| A browser | **Web page** | The person's page: instructions, a QR code, their traffic |

The panel compresses its answer when the app accepts gzip. If an answer is still larger than about 12 KB, the panel notes it in the event feed on the Overview, at most once a day per person (event `subscription_large`): some mobile networks cut a connection to a foreign server after 16 KB, and setting up the secure connection takes a part of those. Such a person may be unable to refresh the subscription on mobile data.

*Menu section*

## Tabs of the section

Every person has one subscription link. The same link gives a subscription app its list of servers, gives an app on the mihomo core a ready config, gives an app on the Xray or sing-box core a JSON config of its own, and gives a browser the person's own page. The **Subscriptions** section decides what each app gets and what people see. Each tab is described on one of the pages in the table below.

![One link per person: a new user, their subscription link and their own page on a phone](../../images/video/link-poster-en.webp)

| Tab | Where it is described |
|:--|:--|
| **Apps & formats** | [The link and formats](subscriptions/link.md) |
| **Who gets what** | [The link and formats](subscriptions/link.md); the device limit is in [What the apps receive](subscriptions/apps.md) |
| **App versions** | [What the apps receive](subscriptions/apps.md) |
| **Names & texts** | [What the apps receive](subscriptions/apps.md) |
| **Response headers** | [Templates and headers](subscriptions/templates.md) |
| **Mihomo templates** | [Templates and headers](subscriptions/templates.md) |
| **Routing** | [Templates and headers](subscriptions/templates.md) |
| **User page** | [Below on this page](#the-user-page) |

*Where to go*

## Three pages about subscriptions

One long page, split by what you set up.

- [The link and formats](subscriptions/link.md): what the link looks like, the six formats, which profile works in which format, the rules by User-Agent and the protection of links
- [What the apps receive](subscriptions/apps.md): the headers of the panel's answer, server names, the device limit, app versions and what a person sees when refused
- [Templates and headers](subscriptions/templates.md): your own response headers, your own Mihomo profile for chosen groups and the routing for Happ and INCY

*Tab*

## The user page

The **User page** tab holds the options of the page and the apps it recommends, with a live preview. It is described in [User page](user-page.md).

### Apps on the page

The page shows one card per app on each platform, in the order of this list. Several apps may share a platform. Each app has:

| Field | What it is |
|:--|:--|
| Platform and kind | iOS, Android, Windows, macOS or Linux; **By subscription link** or **AmneziaWG key**. |
| **App name** | Shown on the card. |
| **Download link** | An `https://` link: a store page or a file. |
| **"Add" link template** | A one-tap link that opens the app with the subscription. Placeholders: `{url}` is the subscription link, `{url_enc}` the same URL-encoded, `{name_enc}` the encoded subscription name. Empty: the page offers to copy the link. Scripting schemes (`javascript:`, `data:` and the like) are refused. |
| **Description on the card** | Plain text, up to 80 characters. Empty: the card says how the app connects. |
| **Recommended** | A badge on the card; the recommended app leads its platform. |

**Add app** takes a platform and either a **Known app** (kl!ck, Happ, AmneziaVPN, Clash Verge Rev, FlClash, Clash Meta for Android, Hiddify, v2rayNG, sing-box: it fills in the name, the kind, the download link and the "add" template of that platform) or a kind (**Takes**) for a blank card. Every field stays editable. The arrows move an app among the apps of its platform. Up to 30 apps.

A fresh panel recommends kl!ck on Windows and macOS (Happ second) and Happ on iOS and Android, and offers AmneziaVPN for keys on all five platforms (from the store on phones, from the AmneziaVPN site elsewhere). Which app suits which platform, what each one receives and how the one-tap links work: [Client apps](client-apps.md).

### Options of the page

| Option | Default | What it does |
|:--|:--|:--|
| **Show announcement** | on | The text from **Names & texts**. |
| **Support button** | on | Opens the support link. |
| **QR for a second device** | on | Handy when the link is on a phone. |
| **Password on the page** | on | Every person's page asks for a password, once per device. Apps fetch the subscription without one. |
| **Devices on the page** | on | People add, re-key and remove their own AmneziaWG devices on their page, within their device limit. The switch also lets them take the file of a WireGuard key you issued, rename the key and delete it. |
| **DNS choice on the page** | off | People pick on their page one DNS for the apps on the link, from the presets listed under the switch (**DNS for the apps on the link**), and the DNS of the AmneziaWG keys of each server, from the presets the owner offers on each node. See [DNS](dns.md) and [User page](user-page.md). |
| **Show node name and address** | off | Each server on the person's page shows the node's short name and the address the keys and links connect to. See [User page](user-page.md). |

Rules are saved as soon as you add, move or remove one. On **Names & texts**, **Response headers** and **User page**, changes wait for **Save** in the bar at the bottom (**Discard** drops them). Either way they apply at the next fetch, without a restart.

*Roles*

## Who can do what

Every admin can read these settings, including the Mihomo templates, and try a User-Agent or a template preview. The owner and helpers change them, except the Mihomo templates and the routing profiles, which only the owner changes. DNS presets have a menu section of their own: see [DNS](dns.md).

*Next*

## Next steps

- [User page](user-page.md): what a person sees at their link
- [Client apps](client-apps.md): which app on which platform
- [DNS](dns.md): the presets the apps get with the subscription

---
title: User page
description: What a person sees when they open their link in a browser, how the page password works, and how the admin previews the page.
meta:
  Page languages: "five"
  Page password: "on by default"
  Devices on the page: "on by default"
---

- **What it is.** What a browser gets at a person's subscription link: a page with their status, their traffic and simple steps to connect.
- **Who it is for.** You send people to it. They need no account and no admin.
- **Where it is set.** The page's options and the apps it recommends are set on the **User page** tab of **Subscriptions**.

![A new person in the admin: their link and its QR code, then the page that opens from the link and Add a device](../../images/readme/link.webp)

The user page is what a browser gets at a person's subscription link: a page made for that person, with their status, their traffic and simple steps to connect. It is the page you send people to; they do not need an account or the admin. Its options and the apps it recommends are set on the **User page** tab of **Subscriptions** (see [Subscriptions](subscriptions.md)).

*The whole page*

## How the page looks to the person

The same page opens on a phone and on a computer. Under the status card it has tabs: **Servers**, **Telegram proxy** and **Devices**; the proxy tab is there only for a person who has it switched on. The TrustTunnel key is on the **Devices** tab; for a person who has nothing else the page opens on that tab, and the main button at the top is **Show key**. The rest of this page goes through it from top to bottom.

*Top to bottom*

## What the person sees

The greeting uses the optional **Name shown on the subscription page** from the user's settings. Leave it blank to use the account name shown in **Users**. This public name is separate from the account name and does not change the user's access or connection details.

The page speaks English, Russian, Simplified Chinese, Persian or Turkish: the first of them in the browser's language list (any Chinese counts), else the panel's default language. Persian reads right to left, with dates in the Persian calendar. A switch in the top bar changes it, and the choice is remembered on that device. The top bar carries the panel's name and logo, and the accent colour of the brand (set in **Settings** → **Interface**).

From top to bottom:

1. **The announcement**, when **Show announcement** is on. The person can close it; a new text shows again.
2. **The greeting and the status**: "Hi, Alice", the status ("Subscription active", "Subscription ended", "Traffic used up", "Subscription disabled"), the days left of the term and the traffic of the period against the quota, with the reset date.
3. **Load**: how busy each server is right now, as a level: **Low**, **Medium** or **High** (from 50% and 80%): the node's CPU use, or its channel as a share of the **Network capacity** on its **Server** tab when that is set and busier. A server whose agent sends no fresh sample shows no level. A server is named by its country and location, by default not by the node's name in the panel; a node with neither is "Server", and a repeated name gets a number. The page never shows the rates themselves: someone who shares a node with one other person must not see when that person streams. When a server is at **High**, the card suggests a calmer one ("The … server's channel is very busy. If your connection is slow, try …").
4. **The steps of connecting** (a first visit; the same flow, as a sheet, is **Add a device** later). With both ways the first step is **What to connect with**: two cards, the same as in the "Add a device" sheet. **With an app** is the recommended one and chosen at the start; **With a key (AmneziaVPN)** is the other. With one way only there is no question.
   - **Your device**: the platform, detected from the browser (iPhone, Android, Windows, Mac, Linux) and switchable.
   - **With an app** (the names come from the apps list; only link apps are listed, never a key app): the app, then install it (with the store or download button and the card's description) and **Add to Happ**, the one-tap link from the app's template. "Won't open? Copy the link" sits right under it. "All your servers (4) appear in Happ — pick any". A QR code of the link, for connecting a phone, when **QR for a second device** is on. "Connected with the subscription" says when the apps on the link last fetched it. Opening the page does not update this time, and does not add a device; only an app fetch does.
   - **With a key**: install AmneziaVPN, **Add a device** (the key form opens), paste the key. When self-service is off the step says "Ask for a key".
5. **Telegram proxy**, on a tab of its own, when the owner switched it on for the person (see [Telegram proxy and TrustTunnel](#telegram-proxy-and-trusttunnel)).
6. **My devices**, the **Devices** tab: the apps on the link, the AmneziaVPN keys, the WireGuard keys, TrustTunnel and the Telegram proxy, in groups (see [My devices](#my-devices)). Under the list, when the owner has set a bot for people, the block **Notifications in Telegram** (see [Notifications in Telegram](#notifications-in-telegram)).
7. **Support**: "Something not working?" with a button to the support link, when **Support button** is on and a link is set.

Under the tabs the page shows what the owner and the panel say to people, in the language of the page: **Announcements** (a pinned one first, then the newest; the first one is also the banner on top), **What's new** (the panel's release notes) and **Questions and answers** (a search and an accordion), with the support card under them. A block with nothing in it is not drawn. In the table of servers, **What opens** shows for each server which services open, whether it opens from Russia and the speed to Moscow; a person picks what the server is for (YouTube, Discord, ...) and the servers that do not fit are dimmed. A server with no check says "Not checked". These parts never show a node address.
8. A line at the bottom: "This link is personal — don't share it. Works while the subscription is active."

A platform with no app gets "There's no app for … — pick another device above". A person who gets nothing yet sees "The server is still being set up — message support."

*A reason instead of steps*

## When the subscription does not work

A person who is past the term, over the quota or disabled sees the reason instead of the steps, with the support button when there is a link:

| Status | What the page says |
|:--|:--|
| Term ended | "Internet via … is off right now. Message us to renew." |
| Over quota, with a reset | "The traffic for this month is used up — the VPN is off until 1 October. Need it sooner — message us." |
| Over quota, without a reset | "The traffic limit is used up. Message us to raise it." |
| Disabled | "The admin paused access. If that's a mistake — message us." |

The apps show the same reason as the subscription's only entry: see [Subscriptions](subscriptions.md).

*Getting in*

## The page password

With **Password on the page** on (the default), the page asks for a password before it shows anything, and the self-service calls need it too. The subscription itself, which apps fetch from the same address, never asks for it: apps cannot type a password.

- The password looks like `k7m2-x9pq`: eight lower-case letters and digits, without the look-alikes 0, 1, l and o. Capitals, spaces and dashes are ignored when it is typed.
- It is not stored anywhere: the panel computes it from the person's link and a small number it keeps for the person, the generation of the password (0 until you change it, so nobody's password changed when the number was added). The database holds that number and nothing else: no password, no hash of one.
- **Change password** gives the person a new password for the same link. It is in the **…** menu of the password block (in the person's row, in the link window and on the person's page) and asks first. The old password stops working at once and every browser that entered it asks again; the link and the apps are not touched.
- **Remove password**, in the same menu, opens this person's page on their link alone, with no question (it asks first as well). Everyone else keeps their password. **Bring the password back** asks again, with a new password: the old one does not come back.
- **New link** gives a new password together with the link and starts the number again. A password that was removed stays removed.
- **Password on the page** stays the main switch: with it off nobody is asked, and the block says that page passwords are switched off for everyone, with a link to the setting.
- Only the owner and helpers see the password. A token or an agent can change, remove or bring it back (`user_update`, field `page_password`) but never sees it.
- The admin sees it in the link window next to the link (**Page password**, with its own copy button). **Copy to send** copies the link and the password together as one message:

  ```ini
  Your link: https://sub.example.com/<secret prefix>/<token>
  Page password: k7m2-x9pq
  ```

- The page asks once per browser and remembers it for about 180 days (a cookie limited to the link's path).
- Five wrong tries within 10 minutes, for one link or from one network, lock the form for the rest of the 10 minutes ("Too many tries. Try again in 7 min."). The lockout is written to the audit log with the person's name, without the link or the address.
- The form helps with the usual mistakes: a Cyrillic keyboard ("The password is in Latin letters — switch the keyboard to English") and a wrong length ("The password has 8 characters, you typed 7").

Turn the option off on the **User page** tab if you send links only to people you trust with them; then anyone with the link sees the page.

*Three places*

## QR codes

- **In the admin**: **Subscription link** on the user card shows a QR code of the link. Scanned with a phone camera, it opens the page.
- **On the page**: with **QR for a second device** on, the page shows a QR code of the link for another device: beside the steps on a computer, folded under "Connect another device (QR code)" on a phone.
- **For a key**: the key window shows a QR code of the `.conf` to scan in AmneziaVPN or the AmneziaWG apps. A config with a QUIC look is too long for a QR code: "The key is too long for a QR code. Download the file or copy the key."

*Steps to connect*

## Instructions per platform

The steps come from the apps list of the **User page** tab. For the chosen platform, each link app gets a card (key apps never stand among them: the key way has its own steps):

- the recommended app leads its way, with a "recommended" badge when there are several;
- the download button names the store when it can (App Store, Google Play), else "website";
- the description of the card, when set;
- the add button from the "add" link template, or "Copy link" with where to paste it ("In Happ: add a subscription → paste the link") when there is no template.

For keys the page gives the AmneziaVPN steps: on a phone "Open AmneziaVPN", "Tap "+" and paste the key", "Tap "Continue""; on a computer "AmneziaVPN → "+" → "Connection settings file" → pick the downloaded file", with the warning to add the file, not the key. "Needs AmneziaVPN 5.0.1.5 or newer" names the oldest client for the key's protocol version.

*Separate blocks*

## Telegram proxy and TrustTunnel

When the owner has switched **Telegram proxy** on for the person (see [Users and groups](users-and-groups.md#telegram-proxy)), the page has a tab **Telegram proxy**. The proxy is for the Telegram app only and is independent of the steps above.

- Each row is one [MTProto](mtproto.md) link, named by the server's country and place, like the other servers of the page, and by default not by the node's or the profile's name in the panel. A second link at the node's IPv6 address ends with **· IPv6**, and one through a relay with **· via RU** (the entry's country code, in the language of the page).
- **Open in Telegram** opens the link in the Telegram app, which asks the person to confirm the proxy. **Copy link** copies it, to paste into a chat or into Telegram's proxy settings.
- Before the owner has made the person's key, or while no MTProto server runs for them, the tab says "The proxy is still being prepared — message support." A person with Telegram switched off has no such tab.
- The person cannot re-issue or remove the key on the page. The owner does it in the admin.

The links carry the person's key, so they are as private as the subscription link.

**TrustTunnel.** When the owner has switched **TrustTunnel** on for the person (see [Users and groups](users-and-groups.md#trusttunnel)), the **Devices** tab gets a group **TrustTunnel** with the row **TrustTunnel key**, for the official TrustTunnel apps. It is one key for all servers and takes one slot of the device limit. It is independent of the steps above.

- **Show key** in the row (**Show** on a phone) opens the window of the key: the list of [TrustTunnel](trusttunnel.md) servers when there is more than one, and for the chosen server a QR code, **Open in the app** and **Copy link** for its `tt://` link. The link is always HTTP/2. A server is named by its country and place, by default not by the node's or the profile's name in the panel.
- On a phone the chosen server is shown (**Change** unfolds the list) and the QR code is folded under **QR code for another device**.
- The person installs the TrustTunnel app (the window has the link **Where to get the app**), scans the code or opens the link, and the server appears in the app.
- A server with a self-signed certificate never has a link: the list says "no link", and "No link for this server" stands in place of the code and the buttons. It works in the Mistgate app only. When all of the person's servers are like this, the row and the window say "No TrustTunnel links".
- While no server has a link (the owner has not made the key yet, or no TrustTunnel server runs for the person), the row says "links are being prepared", and **Details** opens the window "The keys are still being prepared".
- When the subscription has ended, the row says "The key is kept and comes back after renewal"; when the owner has switched it off, "The key is kept and comes back when the subscription is turned on again". The key cannot be opened. With the quota used up the row has no button either.
- A person with TrustTunnel switched off has no such row, and a revoked key leaves no links. The person cannot issue or revoke the key on the page: the owner does it in the admin.

*Places in the limit*

## My devices

The **Devices** tab is a card of the slots with a list under it. The card says how many slots of the limit are taken ("5 of 10 slots used, 5 slots free") and has the buttons **Add a device** and **Copy link** (**Link** on a phone).

The list is grouped by the kind of key: **Apps on the link**, **AmneziaVPN keys**, **WireGuard**, **TrustTunnel**, **Telegram proxy**. The head of a group has one line about it and how many slots it takes (when the groups add up to the counter); the Telegram proxy takes no slot. With more than one group there are filters over the list: **All**, **On the link**, **AmneziaVPN**, **WireGuard**, **TrustTunnel**, **Telegram**. Under **All** a group of more than three rows folds to three with **Show N more** (**Show less** folds it back); a group picked by its filter is shown whole.

- **An app on the link that sends a device ID** (Happ, kl!ck and the others in [Client apps](client-apps.md#which-apps-send-a-device-id)): a row of its own and a slot of its own. The row has the name (the model, or the name the person or the owner gave it; else the system, such as "iPhone"), what the app reported ("iOS 18.1 · Happ 3.4.2"), and "online" or "updated 5 minutes ago". The apps that are online come first, then the most recently updated.
- **Apps without a device ID** (Hiddify, v2rayNG and other apps that send none, or Happ with HWID switched off): one row, "one slot for all", for all of them together, which also names the last app. It cannot be removed or renamed. In the **Strict** mode these apps do not connect, and the row says so: "won't connect — use Happ or kl!ck".
- **AmneziaVPN keys**: a row per key, each one slot. The keys that need a new one come first, then those online. **⋯** opens a window: **Show key**, **Rename**, **Replace key**, **Remove device**.
- **WireGuard**: a row per key that you issued, each one slot, with **Show key** or, when the device needs its file again, **Download the new file**. Renaming and deleting are in **⋯**; only the owner makes and replaces these keys (see [WireGuard](wireguard.md#what-the-person-sees)). The group is not there without keys.
- **TrustTunnel**: the row **TrustTunnel key** with **Show key** (see [Telegram proxy and TrustTunnel](#telegram-proxy-and-trusttunnel)).
- **Telegram proxy**: a row with **To links**, which opens the **Telegram proxy** tab.

When the limit is full in the **Limit** and **Strict** modes, a quiet line in the card of the slots says "All slots are used. Remove an old device, then refresh the subscription in the app." The app then connects at once. In **Only count** nobody is refused and the line is not shown.

**⋯** of an app on the link opens a window with **Rename** (up to 40 characters; the owner sees the name too) and **Remove device**. Before removing, the page shows what the app reported, so that two identical phones can be told apart. After the removal the app on that device stops connecting and its slot is free. If it refreshes the subscription again while there is a free slot, it comes back as a new device with new keys. Blocking is not offered on the page: it is for the owner, and a blocked device does not appear in the list. Without **Devices on the page**, and in the owner's preview, the **⋯** menu is not there.

A button beside **Add a device** copies the link in one tap. The person pastes it into every device: each app that sends a device ID takes a slot of its own, the others share one.

There is one **Add a device** button for both ways. With both ways it opens a sheet that asks "How will it connect?":

- **With an app** (recommended): the steps of connecting a link app: this device, the app (the link apps of the platform, from the apps list), "Add with one tap" or "Copy link", and a QR code of the page for another device when **QR for a second device** is on. The card says "Takes 1 slot" and how many are free: an app that sends a device ID takes a slot of its own.
- **With a key**: the form of a new key (see below), under the same title and key icon as its card. It takes one slot and says how many are free.

A way the person cannot use stays on the sheet as a quiet card with the reason: all slots used (and **Message** when there is a support link), the keys are issued by the owner, there is no connection option yet, or the owner's preview (which has no address for the calls). The link way keeps working in all of these. With one way only the question is skipped: a person with the link alone goes straight to its steps, one with keys alone to the key form.

*AmneziaVPN keys*

## Self-service devices

With **Devices on the page** on (the default), a person manages their own devices: the apps on the link can be renamed and removed (see [My devices](#my-devices)), and the AmneziaVPN keys as follows. All changes together are limited to 20 an hour per client network and 100 an hour per link in total; past that the page says in how many minutes to try again.

- **Add a device** asks first how the device will connect (see [My devices](#my-devices)); the **With a key** way is the form: "Connection option" (the main one is named by the countries of its nodes; a WARP profile is "Spare exit (if some site won't open)"; a 2.0 profile is "For old AmneziaVPN versions (before 5.0.1.5)"), "What kind of device", and "Name (optional)". The key opens at once.
- **⋯** in the row of a key opens a window: **Show key**, **Rename**, **Replace key** (the old one stops working at once) and **Remove device** (the VPN on it stops at once). Remove and Replace ask first, in a window of their own.
- The window of a ready key: when the key holds several servers, their list is on the left (each is a separate connection), and on the right the QR code of the chosen server ("Code for the server") and three actions: **Download config**, **Copy config**, **Copy key**. On a phone the chosen server is shown and **Change** unfolds the list. A server is named as on the **Channel utilization** card and in the person's app: by its country and location, by default not by the node's name in the panel; a node with neither is "Server", and a repeated name gets a number ("Germany 2"). The key's connection in AmneziaVPN carries the same name after the subscription title ("Mistgate · Germany 2").
- When an old key stops working (a critical change of the profile, a new port or address of a node), the device says "new key needed", and **Get a new key** walks the person through replacing it.

When the owner turns on **Key "Russian services direct"** in **Subscriptions** → **User page** (off by default), the key form has one more choice, shown as two items of one size: "Everything through the VPN" and "Russian services direct" ("Yandex, VK, banks and other Russian services go around the VPN and do not see the server's address. No QR code: a file or a link."). Under the second one the page says that the app still sees that a VPN is on, that the key has no IPv6, and that the list ages. The device row says "Russia direct". When the list changes, only these keys say "new key needed". With the switch off the choice is not offered and the endpoint refuses it (`403 ru_direct_disabled`); keys made earlier keep working. See [AmneziaWG](amneziawg.md#key-russian-services-direct).

Limits: only an active person can add a device, show a key or replace one; the device limit applies ("All slots are used. Remove a device you no longer use, or message us"); and one client network may make 20 such requests an hour, with a total ceiling of 100 per link. Showing a key counts too. With the option off, the page lists the keys and says "Keys come from the admin — message us if you need a new one."

A person whose subscription is not active still sees their AmneziaVPN keys, and can rename and remove them; adding new ones is not possible.

### Notifications in Telegram

When the owner has set the bot of the notifications for people (a bot of its own, never the one the admin uses), a person can connect their own Telegram to it from the page. The block sits on the devices tab under the list. It is not on the page when no such bot is set, when **Devices on the page** is off (the block follows that switch and its limits) or in the owner's preview.

- **Not connected**: a short warning, "Telegram will know you use this service", the button **Connect Telegram**, and an example of what the bot writes (the term is ending, the traffic is running out, the servers do not work; all of it is in [Notifications to people](notifications.md)).
- **Connect Telegram** makes a link `t.me/<bot>?start=<code>`: one-time, valid for 15 minutes, one pending link per person (a new one replaces the old). The page shows the time left and **Open Telegram**; the person presses **Start** in the chat. While the page is open it asks the panel every few seconds, so it notices the chat and changes to "Connected" by itself. **Cancel** withdraws the link. A link that ran out says "Link expired" and offers a **New link**. The panel keeps only a hash of the code, and the page has the link only in memory: after a reload a pending link is not shown, and the person asks for a new one.
- **Connected**: "Connected 2 of 3" and a row for each chat with its language, since when, the switch **Announcements** and **Disconnect**. The switch is the same as `/mute` in the chat and concerns the owner's announcements only; the notices about the term, the traffic and failures keep coming. `/stop` in the chat disconnects it. The commands are told on the page.
- **How many chats**: 3 by default for a person; the owner changes it for everybody (1 to 10) or for one person. At the limit **Connect another one** is not shown, and a link made earlier is refused by the bot with a reason. A new chat is told to the person's other chats ("another Telegram was connected, if it was not you, disconnect it").
- A change (a link, cancel, disconnect, the switch) counts against the same hourly limit as the other actions of the page (20 per client network, 100 per link); reading the block, which the page does while it waits for Telegram, does not. The page needs the page password like every call under the link.
- The page learns the bot's username, the row id of each chat, its language, the date and whether announcements are on. It never gets the Telegram chat id or the bot's token. The audit log has `user_telegram_link_begin`, `user_telegram_link_cancel`, `user_telegram_unlink` and `user_telegram_mute` with the person's id.

**Privacy.** Connecting a chat ties the person to a Telegram account: the panel keeps that link (the chat id is encrypted) and Telegram sees that this account talks to a bot of the service. The bot has a neutral name and neutral words, never sends a link and asks for nothing. Do not offer it to people for whom it matters that a Telegram account is tied to their use of the service, and do not push it: the page asks first, and the person chooses.

*The person's choice*

## DNS

When the owner turns on **DNS choice on the page** (see below), a person picks on their page:

- **one DNS for the apps on the link** (Happ, the apps on the mihomo core, Xray JSON and sing-box apps), from the presets the owner listed under the switch: a card at the top of **Servers**, named by the apps, "DNS in Happ and other apps that use the link". The apps get the new DNS with their next subscription update, within the refresh interval, and the card says so;
- **the DNS of the AmneziaWG keys of each server**, from the presets the owner offered on that node: a **Key DNS** row on the server's card, with a key icon.

The two never mix: the first does not reach the keys, the second does not reach the apps on the link. The **Key DNS** rows are shown only to a person who uses AmneziaVPN keys (the app is on for them, or they hold a key), on servers that carry keys; a person who uses both reads one line under the card that says the keys keep their own. When the owner offers nothing for the apps on the link, a person with keys reads instead that the apps on the link have one DNS for all servers, and which. The presets and the rule for which DNS applies are in [DNS](dns.md); this section covers what the page does with it.

Preset names and descriptions follow the language of the page, also when it differs from the browser's: a person who switched the page to Russian in an English browser reads the built-in presets in Russian. A preset the owner renamed or made shows its own text in every language.

### What the page knows about a server

For each of the person's servers the page gets:

- the country and location, by default never the node's name in the panel and never its address (neither the host nor the IP): a server on the page is named by its country, place and number. The links and keys carry their own addresses, and the DNS choice goes by the server's id;
- whether the node is answering (a server that is not shows "not answering");
- its load level: **Low**, **Medium** or **High**, without percentages (see **Channel utilization** above);
- the name the server has in the apps on the link. When the **Server names** template (see [Subscriptions](subscriptions.md)) contains `{node}`, that name is not sent to the page, so the node's name does not leak through it;
- only when the owner turns on **Show node name and address** in **Subscriptions** → **User page** (`show_node_names`, off by default): the node's name in the panel and the address the person's keys and links connect to; the page shows the name as a short code in place of the location (`de1` is "DE-1"), and the names in the apps then also come with `{node}`. A server reached only through a relay or over IPv6 has no address, and the page says why instead ("entry through a node in Russia", "reachable over IPv6 only");
- whether a link on the server is for the Mihomo apps only. Gecko obfuscation (see [Hysteria2](hysteria2.md)) is spoken only by kl!ck and the other apps on the Mihomo core, so Happ and the other link-list apps do not get such a connection. The page still lists the server and says "Only in kl!ck and other Mihomo apps" on its card. A person whose every server is like that gets one entry in the link-list apps that says the same, instead of an empty list.

### Choosing and applying

- The choice for the apps on the link is written to the audit log as `page_link_dns_choice`: the person's name and the preset. A choice for the keys of a server is made for one server at a time and written as `page_dns_choice`: the person's name, the node's name and the preset. Neither has the link or an address.
- It counts against the same limit as the other actions on the page: 20 changes an hour per client network, up to 100 an hour per link overall.
- Where it works differs by format:
  - **AmneziaVPN and AmneziaWG keys** (`.conf`, `vpn://`, QR code): the DNS is written inside the key, so the person has to press **Get a new key** again. The key itself does not change; the device is marked "new key needed" with the reason DNS until they do. The mark follows what the key holds against what applies to the person on that server now, whatever changed it: their pick or going back to the default, the owner changing the offered presets or the default, a preset edited or deleted. The key counts as received only when the person's own device fetches it: an admin opening the key in the panel does not clear the mark. A key made before this was tracked gets no mark until the person fetches it once.
  - **The AmneziaWG proxies of a Mihomo profile** (Clash Verge Rev, FlClash and the like): the choice applies at the next subscription update.
  - **Not per server**: Hysteria2 in Mihomo, Happ, Xray JSON and sing-box have one resolver for the whole subscription, so they use the DNS of the apps on the link: the person's own pick for them, or the usual preset. A choice per server does not reach them. Other apps on the base64 format (v2rayNG, Hiddify, Streisand, Shadowrocket) get no DNS from the panel at all.
- In the owner's preview the choice cannot be changed, like every other action on the page.

### The option

**Subscriptions** → **User page** → **DNS choice on the page** (off by default; a panel set up before the option existed counts as off). With it on, **DNS for the apps on the link** under the switch lists the presets a person may pick for them and the default; the presets each node offers for its keys are set on the node. Turning the option off does not erase the choices people already made: they keep working until you reset them in the user card (see [Users and groups](users-and-groups.md)).

*For the admin*

## The preview in the admin

**Subscriptions** → **User page** shows the page in a phone frame next to the settings. **Preview as** picks the user (from the first 50); the reload button refreshes it.

- The preview shows what is saved: save, and it reloads.
- It is the real page of that user, with their real link, served by the admin under `/preview/user-page/<user id>` behind your session. It does not ask for the page password and does not count as a fetch of the link.
- Nothing on it can write: the self-service buttons have nothing to call.
- Only admins who may see users' links can open it: the owner and helpers.

*Access*

## Who can open the page

Anyone who has the link, plus the password when the page asks for one. The page is marked for search engines not to index, cannot be shown in a frame of another site, and loads nothing from anywhere else. Treat a link like a key: if it leaks, issue a new one from the user card.

Where to go next:

- [Subscriptions](subscriptions.md): the page's options and the list of apps
- [Client apps](client-apps.md): which app for which platform
- [Users and groups](users-and-groups.md): the device limit and the person's card

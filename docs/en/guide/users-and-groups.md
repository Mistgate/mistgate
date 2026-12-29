---
title: Users and groups
description: How to create and manage users (limits, term, traffic, devices, access), what a group gives, and how to move people between groups.
meta:
  Create and edit: "the owner and helpers"
  Can view: "every admin"
  Groups per person: "up to 16"
---

- **User.** A person who gets access. They have their own limits, their own app switches and their own choice of nodes.
- **Group.** Decides which profiles a person gets, and on which nodes. One main group and any number of extra ones.
- **Device.** One place in the limit: an app with a device ID, an AmneziaVPN key, a WireGuard key or a TrustTunnel key.

A user is a person who gets access. Each user has one **main group** and can be in more groups as **extra groups**; the groups decide which profiles they get, and where. On top of that, every user has their own limits (traffic quota, term, device limit), their own app switches and their own choice of nodes.

*Menu section*

## The Users section

The section has two tabs:

```tour
Users [New user]
[People]* (1) [Groups] (2)

Alice · Everyone
```

- **People**: the header shows how many people there are and how many of them are online. The filters above the list narrow it, each with its own count.
- **Groups**: every group is a card: how many people it has, its profiles and how many nodes are open to it.

*Conditions*

## What a person gets

A person gets a server when all of this holds:

- the person is active (not disabled, not past their term, not over their quota);
- one group of the person holds the profile **and** gets the node: the same group for both (a group can leave nodes out, and a node that is held back from groups is in none), see [A person in several groups](#a-person-in-several-groups) and [Who gets a node](nodes/list.md#the-nodes-list);
- the profile is on a node the person may use (all nodes, or the ones picked for them);
- that profile on the node is switched on and running or starting;
- one of the person's app switches allows the protocol (the **Telegram proxy** switch is the one for MTProto, and **TrustTunnel** the one for the official TrustTunnel apps).

Any change to these is pushed to the nodes at once.

![An example: Alice is active, in the group Family with the profiles Hysteria2 and AmneziaWG, with the Happ switch on and AmneziaVPN off; she gets Hysteria2 on de1, not Hysteria2 on nl1, which is switched off there, and not AmneziaWG, which none of her apps reads](../diagrams/who-gets-what.svg)

*Main and extra*

## A person in several groups

A person has one **main group** and any number of **extra groups** (16 groups in all at most). The main group decides everything that is not access: the DNS preset, the Mihomo template, the response headers and the colour of the person's tag. An extra group only adds access: the person also gets what it gives.

The rule is by pairs: the profile P on the node N reaches the person when **one and the same group** of theirs holds P and gets N. A profile does not go to a node that only another group of theirs gets. Example: *family* (the main group) holds Hysteria2 and keeps the node own1 back; *alice-home* holds AmneziaWG and gets own1. Alice, in both, gets Hysteria2 on de1 and nl1, and on own1 only AmneziaWG, not Hysteria2. A person's own choice of nodes still filters what the groups give. The person's credentials stay one per inbound, however many groups hold the profile.

On the person's page, **Access and limits** → **What they get**:

- **Main group** is the select it always was. Picking a group the person is an extra member of makes it the main one and keeps the old main group as an extra one, so nothing is lost; picking any other group replaces the main group, as before.
- **Also in** lists the extra groups as chips (the chip's menu: **Make main**, **Open the group**, **Remove from the group**) and has **Add to a group**.

Every change first asks the server what it does and shows the answer: the profiles the person gains and loses (with the AmneziaVPN keys that stop working) and the nodes that come and go. Only then does **Add**, **Remove** or **Make main** change anything. In the list of people the group column shows the main group and "+2" for two extra ones (the names in the hint); the group filter finds people by the main group and by the extra ones. The new-person form has no extra groups: add them on the person's page.

*A link or a key*

## Two ways to connect

| | By subscription link | By AmneziaWG key |
|:--|:--|:--|
| Apps | The subscription apps (Happ and other apps that read share links, apps on the mihomo core) | AmneziaVPN and the AmneziaWG apps |
| Protocol | Hysteria2 (and AmneziaWG for apps on the mihomo core) | AmneziaWG |
| What the person adds | One link for every device | A key of its own on each device |
| Updates | The app refreshes the link by itself | A key is imported again by hand |
| Switch on the user | the switch named after the link apps ("Happ", or the app names set in Subscriptions) | **AmneziaVPN and WireGuard keys** |

Both are offered on the person's page side by side. At least one of the two switches stays on. A third switch, **Telegram proxy**, is separate: it adds a Telegram key and links on top of them (see [Telegram proxy](#telegram-proxy)). See [Subscriptions](subscriptions.md), [AmneziaWG](amneziawg.md), [MTProto](mtproto.md) and [User page](user-page.md).

A fourth row, **Mistgate app**, is the panel's own desktop app, for Windows, released separately in [mistgate-client](https://github.com/Mistgate/mistgate-client). It takes a key of its own on each device, and the servers (Hysteria2, VLESS, AmneziaWG, TrustTunnel, Mist and the DNS tunnel) come straight into the app, each with the profile's name so that two profiles of one protocol can be told apart, and, when the person's **Telegram** row is on, their Telegram proxy links too. Each path also says whether the exit node gives the person IPv6 (`ipv6_egress`): true only when the panel knows it does (the node's **IPv6 exit** is on and its doctor reported that IPv6 works, or, through WARP, the WARP account has an IPv6 address), so a node that has no IPv6, whose IPv6 at the hoster does not work or that has not been checked yet says false, and an AmneziaWG path of such a node carries no IPv6 address of the tunnel. For a relay it is the exit's answer. The answer also carries `devices` (`used` and `limit`): how many of the person's devices fill their device limit, the count a new device is refused by, and the limit. Numbers only, nothing of any device. It rides on the subscription link, so it works only while the link switch is on: with the link off, the row is locked and says why. The AmneziaWG in it does not follow the owner's switch **AmneziaWG in apps on the link** (see [Subscriptions](subscriptions/link.md#amneziawg-in-apps-on-the-link)): the app gets AmneziaWG as long as its own row is on. The switch is on for everybody by default, so an update changes nothing for people who already connected the app. Switched off for a person, a new device of theirs cannot connect (the app is told "turned off for you"), and the devices already connected get no servers; their keys are kept and work again when the switch goes on. The owner has one more switch for the whole panel in **Subscriptions → Who gets what → Mistgate app**: off there, the app cannot find the panel and no new device connects, whatever the person's switch says, and the person's row shows "Off for the whole panel" with a link to that setting. The same card sums up how many people have the app on and how many devices are connected with a key.

*Tab*

## The People tab

The header counts people and how many are online. Above the list:

- **Name or group**: a search by the user's name or group name;
- the chips **All**, **Online now**, **Expiring soon** (within 7 days), **Over quota** and **Over device limit**, each with its count. **Over device limit** shows only while someone is over their limit (or while it is selected): it is the list to look at before you switch the [device limit](subscriptions/apps.md#device-limit-for-apps-on-the-link) from **Only count** to **Limit**.

| Column | What it shows |
|:--|:--|
| **Name** | The name; **No access** when the person gets nothing yet (the group's profiles run on no node, or nothing fits the switched-on apps and the chosen nodes). |
| **Status** | **Active**, **Expired**, **Over quota**, **Device limit** or **Disabled**. |
| **App** | What the person actually used in the last 7 days: **Happ**, **Amnezia** or **Both**. |
| **Group** | The group. |
| **Dev.** | Devices in use and the limit: amber when the limit is full, red ("6/5") when the person is over it. |
| **Traffic** | Used traffic of the current period, with a bar against the quota. |
| **Term** | Days left, ∞ for no expiry. |
| **Last seen** | "now" while online, else how long ago. |
| **Node** | The node of the newest connection. |

**Device limit** is not a separate state: it is an active person whose devices reached the limit. A disabled person shows **Disabled** whatever else is true; then **Expired**, then **Over quota**.

The list is paged, 50 people to a page (25 or 100 on request): under the card there is "Showing 51–100 of 137", the page buttons and the rows per page. A filter or a search pages its own results; the page number is kept in the address.

### Bulk actions

The owner and the helper tick people in the list: a box in each row, one in the header for the whole page. A read-only admin sees the list without boxes. As soon as someone is ticked, a bar floats at the foot of the page (on a phone, in the place of the bottom dock). It counts the people ("37 people selected"), says how many of them are on other pages or under another filter, and holds the actions. The selection stays when you move between pages, sort or filter; **Esc** or the cross clears it. At most 5000 people can be selected at once.

**Select** in the filter row replaces the selection in one click:

- **This page** takes the rows on screen.
- **All found** takes everybody the current filter, search and group list, not only the page. The panel collects them when the menu opens (a moment for a big list, shown as "…").
- **Expired**, **Disabled**, **No access** (active, but their page would give nothing) and **Never connected** take the people in that state among the found ones.

The bar has **Extend…**, **Disable** and **More ▾**, and on a narrow screen **Disable** moves into **More**. When most of the selected are off, **Enable** takes the place of **Disable**. **More** holds **Reset traffic**, the other of Enable and Disable, and **Delete…**. A number beside an action is how many of the selected it applies to; an action nobody can take is grayed out and says why on hover.

Every action opens a window first. It names who will change ("alice, bob, carol … and 27 more") and who sits out with the reason, for example "No expiry date, nothing to extend" or "Already disabled".

- **Extend…** has three ways. **Add days** (7, 30, 90, 365 or your own number) counts from the later of today and the current end date, and people whose access had run out get it back; people without an expiry date are skipped, because extending would give them one. **Until a date** ends access at the end of the chosen day in your time zone: people without an expiry get one, and the window warns how many have a later end date that would move earlier. **No expiry** takes the end date away.
- **Disable** cuts the people off at once. Their links and keys stay as they are.
- **Enable** switches them back on. Someone whose term has run out is switched on but gets nothing until you extend them; the window says how many.
- **Reset traffic** sets the used traffic to zero for those who used some. History and the next reset date stay, and anyone stopped by their traffic limit gets access again.
- **Delete…** removes the people for good, with their links, keys and traffic history. You type the number of people to confirm, and the panel asks you to confirm your sign-in, as for any deletion.

Adding days, disable, enable, reset and delete go to the panel in parts of 200 people, one part after another. A date or "no expiry" is one change per person, four at a time. While a batch runs, the bar grows upwards into its progress: what it does and how far ("Disabling · 120 of 500"), **Stop**, a bar that fills, and, for a long batch, counters (done, running, waiting, skipped) with only the failed people listed below them, each with an **Open** link to their card. **Stop** lets the part in flight finish and starts no more. At the end the summary says "Disabled 497 of 500 people · 1 failed · 2 skipped"; **Retry** runs the failed and the not-started ones again. After a **Disable** the summary has **Enable again** for exactly the people it switched off. Leaving the People list for another page, or for the Groups tab, while a batch runs asks first; paging and sorting never do. The audit log records one row per part for adding days, disabling, enabling and deleting, and one row per person for a date, no expiry and a traffic reset.

Subscription links, page passwords and Telegram or AmneziaVPN keys are never fetched, shown or changed in bulk: a link or key is a credential, and handing out hundreds at once in a table is how they leak. They stay in the person's card, one person at a time.

The API takes many users in one call too. See [API](../reference/api.md).

*The form*

## Creating a user

**Add a person** (or **New person** on an empty list) opens the window **New person**:

| Field | Default | What it is |
|:--|:--|:--|
| **Name** | | Required, unique (case does not matter), up to 64 characters. |
| **Group** | "Everyone" if there is such a group, else the first | The **Result** panel says what a person of this group gets: the subscription and AmneziaVPN keys, on how many nodes. A red line says when they would get nothing. **Edit group** opens the group. |
| **Traffic per month** | 100 GB | Ready values 50, 100 and 300 GB, **no limit**, or **Other** with steps of 10 GB (0 is no limit). The hint under it names the period. |
| **Resets** | **Monthly** | Under **More**: **Daily**, **Weekly**, **Monthly** or **Never**. See [Quota periods](#quota-periods). |
| **Term** | 30 days | Ready values 30 days, 90 days, a year and **no expiry**, or **Other** with steps of 5 days. Access pauses afterwards. |
| **Devices** | 5 | 1–100: how many devices can connect. |
| **Apps in the subscription** | what the group gives | The link-app switch and **AmneziaVPN and WireGuard keys**. Until you touch them, they follow the group: a way the group gives nothing for starts off, with the reason under it. **Telegram proxy** is off by default and is not part of this choice: it is an addition, see [Telegram proxy](#telegram-proxy). |
| **All nodes** | on | New nodes are added by themselves. Off: tick nodes; new nodes will not be added. Switching it on keeps the nodes you ticked, so switching it off again brings them back. |
| **More** | folded | **DNS**: a preset of the user's own, inherited when empty (see [DNS](dns.md)). **Speed limits**: **Speed per person** and **Speed per device**, both without a limit by default (see [Limits](#limits)). **Resets**, see above. |

When there is no group yet, the form shows the group form inline. **Create** makes the user and shows their link in the same window, with **QR code** for the code and the rest; the link (and the page password, when pages ask for one) is copied for you to send. If the person would get nothing yet, the window says why before the link goes out.

Gigabytes are decimal: 100 GB is 100,000,000,000 bytes.

*One person*

## The user card

The header shows the name and status, the group, the term ("until October 12 · 14 d"), the devices ("3 of 5 devices") and whether the person is online, with two buttons: **Extend 30 days** (off for a user without expiry) and **Disable** (or **Enable**). Under it are the tabs **Overview**, **Devices**, **Access and limits**, **Logs** and **Settings**. The subscription link is on **Overview**. The sections below follow the tabs: **Traffic** is on **Overview**; **Devices**, **Telegram proxy** and **TrustTunnel** on **Devices**; **DNS picked on the page**, **Limits** and **Access** on **Access and limits**; **Subscription page** and **Danger zone** on **Settings**.

Above the tab, a strip says why access is stopped (or what is missing) and offers the quick fix. It shows the first case that fits, in this order:

| Case | Strip | Button |
|:--|:--|:--|
| Disabled | "Disabled by you" and under it "The link doesn’t work; devices and keys are kept. Enable it and everything works again without a new link" | **Enable** |
| Term ended | "The term ended 3 days ago" (on the day itself "The term ended today — access is paused.") and under it "Access paused. Extend it and everything works again without a new link" | **Extend 30 days** |
| Quota used up | "Quota used up" and under it "Used 100 of 100 GB, access is paused until the reset on December 1" | **Reset** (asks to confirm) and **+50 GB** |
| Never connected | "Never connected" and under it "Send the person the subscription link. They open it, pick an app and connect on their own" | **Subscription link** |
| Device limit | "All 5 places are taken" and under it "A new device cannot connect until a place is free" | **Raise the limit to 6** |

A read-only admin sees the strip without the buttons. In the **Only count** mode nothing is refused, so the device-limit strip is not shown. A person over the limit gets a quiet line under the heading of **Devices** instead: "The limit only counts for now: apps over it still connect.", with a link to **Limit mode**.

### Why it doesn’t work

A card on **Overview** for when a person writes that the VPN doesn’t work. The panel puts together what it already knows for the last 24 hours: the person’s access, their nodes and the checks of those, the connection counters, the checks from the country and the open alerts. Rules decide, no AI takes part.

While the panel sees no cause there is a line instead of the card, “Says it doesn’t work?”, with the button **Check**. When a cause is found, or an alert about the person is open, the card opens by itself. Disabled, an ended term and a used-up quota are already named by the strip on top, so there is no second card: the strip itself goes on downwards with “Because of this” and the open alerts. “All places are taken” is said by the strip too and doesn’t open the card.

- **Cause**: the panel knows for sure that the person can’t connect. For example, they have no profile at all.
- **This looks like the cause**: the signs point to it, but the panel isn’t certain. It is always so when a node is offline: the panel can’t check the VPN on it then.
- **Because of this**: what follows from the cause.
- **Also noticed**: whatever else the panel saw, and the open alerts about the person.
- **Not checked**: what the panel didn’t find out, and why. A check that was skipped doesn’t count as passed.

The button in the card opens an ordinary section of the panel; the card itself changes nothing. A read-only admin sees it without the action buttons. The card doesn’t show which sites the person opened or the address they connected from. An AI agent gets the same diagnosis in [`user_diagnose`](../reference/mcp/read.md).

### Traffic

The used traffic of the current period against the quota, the reset period ("resets every week") and when the next reset comes, in your time, a chart of the last 14 days, and the traffic per node and protocol: the five biggest rows, **Show all** for the rest.

### Devices

The heading shows the devices in use against the limit ("3 of 5"): amber when it is full, red when the person is over it. The panel counts devices, one place each; what a device is and how it appears is in [Devices and the device limit](#devices-and-the-device-limit). The card has these parts:

- **Apps on the link**: a row for every app that sends a device ID. The row shows the name (the model, or the name you gave it) and a quiet line: "online" with the servers it is connected to ("de1, nl1"), or how long ago the app fetched the link. Hover the row for the system and the app with their versions ("iOS 18.1 · Happ 3.4.2"); the **⋯** menu also shows since when, the traffic of the device over all time and its fingerprint. One device on two servers at once is a sign that its config was copied to another device; the row says so on hover.
- **Routers with Mistgate**: a card for each with its firmware, version of Mistgate, server and the time its subscription was updated. The name leads to the page of the router: whether it is online and how, what access its owner gave the panel, the load, the last check. The router tells this itself, so the data has a time. The access is chosen on the router only; with "Subscription only" it says almost nothing. The same page has "Refresh the subscription": the router does it when it next asks the panel, usually in 2–5 minutes, and a command to a router that is offline waits for up to 24 hours. What came of every command is listed next to it. The owner can also open the page of the router itself from here: [Remote sign-in to routers](router-remote-sign-in.md).
- **Apps without a device ID**: one row for every app on the link that does not send one (Hiddify, v2rayNG and the like, or Happ with HWID switched off). They share one place. In the **Strict** mode there is no such place and these apps cannot connect.
- **Telegram proxy**: the person's Telegram key, when they have one. It takes no place in the limit; removing it revokes the key, as **Revoke** does.
- **TrustTunnel**: the person's `tt://` key, when they have one. It takes a place in the limit; **Revoke key** frees it.
- **AmneziaVPN keys**: one row per device with its platform, profile and last connection; **Show key** and, in the menu, **Delete…**. **Add device** makes a new key. An **outdated** badge means the device needs its config again. See [AmneziaWG](amneziawg.md).
- **WireGuard keys**: the same for routers, NAS and TV boxes with plain WireGuard; only the owner or a helper issues them. See [WireGuard](wireguard.md).
- **Blocked (N)**: folded; see below.

The **⋯** menu of an app on the link:

- **Rename…**: a name of your own, shown here and on the person's page.
- **Delete…**: the app disconnects, its keys stop working and the place is free. If the app fetches the link again and there is a place, it comes back as a new device with new keys.
- **Block…**: as **Delete…**, and the device ID cannot register again, even when the app fetches the link again, until you unblock it. The person's other devices keep working. Only an app with a device ID can be blocked; the shared place and AmneziaVPN keys cannot. The device ID is what the app reports: an app that reports another one is a new device and takes a free place like any other. If the link was passed to someone else, block their device and issue a **New link** as well.

**Blocked (N)** lists the blocked devices. **Unblock** lets the device in again; it gets new keys at its next refresh of the subscription. The menu of the shared place has **Disconnect…**: the apps lose the connection now and connect again at their next refresh.

**Delete** on an AmneziaVPN key disconnects the device and removes its key from every node.

### Telegram proxy

The switch **Telegram proxy** gives the person the [MTProto](mtproto.md) servers of their group, for the Telegram app only.

- Turning it on makes the person's **Telegram key** at once, in the user form or on the card; turning it off revokes the key and its links. It cannot stand alone: at least one of the link apps and **AmneziaVPN and WireGuard keys** stays on.
- The key is one secret for every MTProto server of the person. It appears among the devices as **Telegram proxy**, and it does **not** count against the device limit: it never takes a place and never fails for want of room.
- The block **Telegram proxy** on the card shows the links (**Open in Telegram**, copy, a QR code) and has **Re-issue** and **Revoke**. Their effect is on [MTProto](mtproto.md#re-issue-and-revoke).
- The links are not part of the subscription. The person finds them on their page ([User page](user-page.md#telegram-proxy-and-trusttunnel)).

### TrustTunnel

The switch **TrustTunnel** gives the person the [TrustTunnel](trusttunnel.md) servers of their group, for the official TrustTunnel apps (experimental). The Mistgate app has its own switch and gets TrustTunnel servers directly.

The [DNS tunnel](dns-tunnel.md) has no switch of its own: it rides on the **Mistgate app** row, because no other app can use it.

- Turning it on makes the person's key at once when the person is active; otherwise the card has **Issue key**. Turning it off revokes the key and its links. It cannot stand alone: at least one of the link apps and **AmneziaVPN and WireGuard keys** stays on.
- The key is a device of kind key and **counts against the device limit**, like an AmneziaVPN key. At the limit **Issue key** is refused with the device-limit error; a disabled person gets no key. For a disabled or expired person the key is suspended and the links stop working until the access is back.
- The block **TrustTunnel** on the card shows the links (a QR code, **Copy**) and has **Issue key** and **Revoke key**. A server with a self-signed certificate has no link.
- The links are not part of the subscription. The person finds them on their page ([User page](user-page.md#telegram-proxy-and-trusttunnel)).

### Subscription page

**Name shown on the subscription page**: the name the user page greets the person with, up to 64 characters. Empty uses the account name; the line under the field shows the greeting ("Page greeting: …"). **Save name** saves it. Anyone with the link sees this name; it changes nothing else about the user. See [User page](user-page.md).

### DNS picked on the page

Once a person has picked a DNS on their page (see **DNS choice on the page**), this section lists their pick for the apps on the link and their choices per server (read only, for every admin). A pick that is no longer offered says what applies instead. **Reset** removes all their choices, so the usual DNS applies again (their preset, the group's, the default of the list for the apps on the link or the node's default, the instance's). The owner and helpers can reset; it is written to the audit log as `user_dns_choices_reset`. Turning the option off does not remove choices already made: they work until you reset them here. See [DNS](dns.md).

### Limits

| Setting | Steps and range |
|:--|:--|
| **Quota** | Ready values 50, 100 and 300 GB and **Unlimited**; **Other** takes any number of GB, 0–10000. |
| **Resets** | **Daily**, **Weekly**, **Monthly** or **Never**. A person given a rolling 30-day period through the API or MCP also has **Every 30 days**. |
| **Term** | The buttons **+30 days**, **+90 days** and **Never**. |
| **Devices** | A stepper by 1, from 1 to 100. |
| **Speed per person** | Ready values **Unlimited**, 20, 50 and 100 Mbit/s; **Other** takes 0–10000 (0 is unlimited). All the person's devices together, on one node. Experimental. |
| **Speed per device** | Ready values **Unlimited**, 10, 20 and 50 Mbit/s; **Other** as above. Each device on its own. Experimental. |

A change waits for **Save** at the foot of the card ("Changes not saved"); **Cancel** drops it.

The speed limits apply to Hysteria2, VLESS, TrustTunnel, Mist and the DNS tunnel. AmneziaWG, WireGuard and the Telegram proxy apply neither.

- **Speed per person** is the total of the person's devices on **one node**. A person connected to two nodes at once can get up to twice the limit, because the nodes do not coordinate. This is the former single speed limit: before devices had keys of their own, all the apps shared one credential, so it was already a limit per person.
- **Speed per device** caps each device.
- Both can be set. A byte passes both limits, so a device runs at the smaller of its own limit and what is left of the person's.
- Sharing the person's limit needs an agent that reports `user-rate-limit/1`. A node with an older agent holds each device to the smaller of the two limits, and the Agent card on the node's **Server** tab says so until the agent is updated (see [Nodes](nodes/agent.md#agent-version-and-drift)).

### Access

- **Main group** and **Also in**: picking another group first asks the server what changes and shows it: "Alice loses: "AWG 3.1" (2 AmneziaVPN keys stop working)", "Gets: …", "New nodes: …". **Change group** confirms. An AmneziaVPN key belongs to one profile, so the keys of a lost profile stop working. Adding and removing extra groups works the same way, see [A person in several groups](#a-person-in-several-groups).
- The profiles of all the person's groups, in the two ways, each a link to its page.
- **DNS**: the user's own preset, or empty for the group's or the default. The line under it says which applies and where it comes from.
- The app switches, with **Telegram proxy** and **TrustTunnel**.
- **All nodes**, or per-node checkboxes. A node where nothing fits the person is greyed out; "Hysteria2 only" marks a node with one protocol. A node's name opens its **Profiles** tab, where its own port and domain are set. A node given to a group reaches a person only when they use **All nodes** or have the node ticked: people with their own list do not get a new node by themselves. To fix many people at once use the MCP tools `users_nodes_set_plan` and `users_nodes_set_apply`, or the API call `SetUsersNodes`.

### Danger zone

- **Reset traffic** sets the used traffic of the current period to zero. The period and its end stay, the history stays, and a person stopped by the quota can connect again. The counter cannot be restored.
- **Delete user** removes the person for good: their keys are dropped from every node, their connections are cut, the link stops working and their traffic history is deleted. Type the name to confirm; the panel then asks you to confirm your sign-in (see [Security](../operations/security.md)).

*Quota*

## Quota periods

The quota starts again at 00:00 UTC: every day, every Monday or on the 1st of every month. **Never** keeps counting for the whole term; only **Reset traffic** sets it to zero. A new user resets every month unless you pick another period; the API and MCP can also set a rolling 30-day period. The card shows the period and the next reset. When the period ends, the used traffic starts again from zero and a person stopped by the quota gets access back by themselves.

*Places in the limit*

## Devices and the device limit

A device is one place in the limit.

- An app on the link that sends a device ID (HWID) is one device per ID. Which apps do: [Client apps](client-apps.md#which-apps-send-a-device-id).
- All apps on the link that send no device ID share one place, **Apps without a device ID**.
- Each AmneziaVPN or WireGuard key is one device.
- The Telegram key is listed with the devices but is **not** one: it takes no place.
- The TrustTunnel key is one device and takes a place, like an AmneziaVPN key.

### How a device appears

- A device is created by the first fetch of the subscription by an app, one per device ID. Opening the user page, the admin's preview and creating a user never create one: a new person shows "0 of 5" until an app fetches the link, and the first connection waits a few seconds until the nodes have the new keys.
- Each device has its own keys for Hysteria2, VLESS and AmneziaWG in Mihomo, its own online status and its own traffic. A config copied to another device keeps working until you delete or block that device, but it shows (one device on two servers at once), and removing it leaves the person's other devices alone.
- The device ID itself is not stored: the panel keeps a hash of it, mixed with the person, so the same phone in two subscriptions is not linked. The card shows the first six characters of the hash as a fingerprint, to tell two identical phones apart.
- On upgrade nobody has to reconnect. The first app with a device ID takes over the person's old shared device and keeps its keys. Other apps with an ID get keys of their own at their next refresh. Apps without an ID stay on a shared place.

### The limit and the mode

What happens when the limit is full depends on the mode in **Subscriptions → Who gets what → Device limit for apps on the link**: **Only count**, **Limit** or **Strict**. See [Subscriptions](subscriptions/apps.md#device-limit-for-apps-on-the-link). In short: **Only count** refuses nobody, **Limit** refuses a new device over the limit, **Strict** also refuses apps without a device ID.

- A device that is silent for 30 days does not fill a place, so a new one can be added. In **Limit** and **Strict** the keys of the silent device do not work while every place is taken, and work again when one frees up. Nothing is deleted. The period is set in **Device idle after**: [how it works](subscriptions/apps.md#device-limit-for-apps-on-the-link).
- A key cannot be made when the limit is full, by you or by the person on their page. Raise the limit or delete a device the person no longer uses.
- A device you delete is cleaned up from the database after 90 days. A blocked device is kept, so the block holds.
- The refused app is told why: see [What the app shows when a device is refused](subscriptions/apps.md#what-the-app-shows-when-a-device-is-refused).

A person can also delete and rename their own devices on their page, when **Devices on the page** is on; see [User page](user-page.md#my-devices). Blocking is for the owner and helpers.

*Tab*

## The Groups tab

A group is a set of profiles that its people get, and the nodes it leaves out. Each group is a card: its name, how many people are in it (a link to the filtered list), its profiles in the two ways with the number of nodes they run on for it, and its DNS preset when it has one. The count adds the people who have it as the main group and the ones who have it as an extra group ("12 people · 3 extra"). **Edit** and **Delete** are on the card.

With no group at all, the tab offers **Create "Everyone" with all profiles** and **New group**.

### Creating and editing a group

- **Name**, up to 64 characters.
- **Profiles in the group**: every profile is ticked for a new group; untick what the group should not give.
- **Nodes enabled for the group**: every node is on for a new group; turn one off to take it away from everyone in the group — its servers leave every subscription format and the devices' keys stop going to it. A node you hold back (see [Who gets a node](nodes/list.md#the-nodes-list): the first node of a panel goes to every group, every later one goes to nobody until you give it to groups, in the **Add node** window or from the node's page) is off for a new group, and a group page cannot switch it on: the node is shown locked, with the reason in its row, and the All nodes switch stays off while one is held back; give it from the node. Other new nodes stay on. A node is switched off at once, without a confirmation: no key stops working, those people just stop reaching that node.
- **More** → **DNS**: the group's preset; empty means the instance default.

Editing a group changes access for everyone in it ("3 users are in this group; the change applies to all of them"). Taking a profile away from a group with people first shows what they lose, with the AmneziaVPN keys that stop working, and the button turns into "Take it away from 3 people".

Profiles can also be added to a group from the profile's page (**Add to a group**).

### Adding and moving people

- One person: user card → **Access and limits** → **Main group** (move) or **Also in** (add or remove), with the preview of what they lose and get.
- Several people into a group: the group's page → **People** → **Add people here**. [Add | Move] sits at the top of the panel and **Add** is on when it opens: the group becomes an extra group of each ticked person, nothing is lost and their main group stays. **Move** makes it their main group and, before it does, says what they lose (what their extra groups give stays). The group's **People** list says who has it as an extra group ("extra"); an extra member's menu has **Make main** and **Remove from the group**.
- Everyone who has the group as the main group: **Settings** → **Move everyone to another group** (extra members stay), or delete the group and move them (below).

### Deleting a group

- A group nobody has as the main group goes at once, even with extra members: they just leave it (the window says how many) and lose what it gave them; their main groups stay. Its profiles stay, only the group is removed.
- A group that is the main group of somebody asks where they go ("3 people are in the group. Where to move them?"), with "Everyone" preselected when it exists. **Move 3 people and delete** moves them and deletes the group in one step.
- With no other group, there is nowhere to move them: make another group first.

*Roles*

## Who can do what

Every admin sees users and groups. The owner and helpers create, change and delete users and groups, issue links and keys, pick DNS presets for users and groups and reset the DNS a person picked on their page. Only the owner chooses which presets a node offers to people. See [Security](../operations/security.md).

Where to go next:

- [Subscriptions](subscriptions.md): the link, the formats and the device limit mode
- [User page](user-page.md): what a person sees and does on their own
- [Profiles](profiles.md): what a group gives its people

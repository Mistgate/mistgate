---
title: Profiles
description: What a profile is, how the editor works, how a profile is put on nodes with its port and certificate, and which changes break existing users.
meta:
  Creates and edits: "the owner"
  Adds to a group: "the owner and helpers"
  Can view: "every admin"
---

- **Profile.** The protocol and its settings: port, certificate, obfuscation, exit.
- **Profile on a node.** Where it runs. A node can change the port and the domain (SNI) of a profile for itself.
- **Group.** Who gets it. A group is a set of profiles; a user can be in several groups.

A profile is a protocol setup with a name: "Hysteria2 · 443 with Salamander and Let's Encrypt", "AmneziaWG 3.1 that looks like DNS". You make it once and put it on as many nodes as you like; each placement is a server on a node. People get a profile through their group. This page covers the **Profiles** section, the profile editor and placing profiles on nodes; the settings of each protocol are on [Hysteria2](hysteria2.md), [VLESS REALITY](vless.md), [AmneziaWG](amneziawg.md), [MTProto](mtproto.md), [TrustTunnel](trusttunnel.md) and [DNS tunnel](dns-tunnel.md).

A person gets a server when all of these hold: the profile is in their group, it is on a node they may use, that profile on the node is switched on and running or starting, the person is active, and an app that the person has switched on can use the protocol. Users and groups are on [Users and groups](users-and-groups.md).

*Menu section*

## The profile page

You make a profile once and put it on as many nodes as you like. The page of a saved profile has three tabs:

```tour
Profiles · Hysteria2
[Settings]* (1) [Servers on nodes] (2) [People] (3)

Basics · Obfuscation · Advanced | What the client sees
```

- **Settings**: the fields are grouped and the critical ones are marked; on the right, **What the client sees** shows what the app will get, and **Apps** lists who can take it.
- **Servers on nodes**: every node with the port and the state of the profile on it. This is where you put the profile on new nodes.
- **People**: who gets the profile and through which groups.

*Editor*

## Protocols are plugins

Each protocol is a plugin of the panel: today Hysteria2, VLESS, AmneziaWG, MTProto, TrustTunnel, DNS tunnel and Mist; the last four are marked as experimental. A plugin brings its settings as a schema, and the editor draws the form from it. That is why the protocols' forms look alike (AmneziaWG has cards of its own for the version and the disguise):

- fields are grouped into **Basics**, **Obfuscation** and **Advanced** (VLESS also has **TLS and CDN**); a changed field has a dot, and the folded **Advanced** button says how many are changed ("2 changed") or wrong ("1 error");
- numbers carry their unit (Mbit/s, s, bytes);
- secrets (the Hysteria2 obfuscation password, the AmneziaWG header protection key) have a **Generate** button. A secret is stored encrypted and never shown again: the field says "Saved on the server, it cannot be shown. Generate a new one to replace it.";
- some fields are marked **critical**: changing them breaks the configs people already have. The editor asks before it saves them, see below.

*The Profiles section*

## The Profiles list

Every profile is a row of a table. On the left is its name, and under it the protocol with its version and the short settings ("Hysteria2 2.14.1 · UDP 443 · Salamander · Let's Encrypt"). Then the columns:

- **Nodes and latency, ms**: each node with its latency or a word ("failed", "offline", "check failing", "starting", "off"). The ones that need a look come first; what does not fit becomes "+N".
- **Connections**: over the last day.
- **People**: how many get the profile and through which groups ("Nobody yet", "Not given to anyone").

The name opens the profile's page. A click on the rest of the row, or the arrow at its end, opens the row: a line per node (version, state, connections or the start error, relays for the owner), the panel's remarks, the settings in one line, and **Put on nodes** (for the owner) and **Open profile**.

**New profile** (for the owner) opens the wizard. With a protocol picked in the list, the wizard opens at once on that protocol's settings.

### What to fix

**What to fix** stands above the filters and is absent when there is nothing to fix. Its entries come in this order:

| What happened | What the block offers |
|:--|:--|
| The profile did not start on a node | **Open the server** |
| A node is offline (one entry per node, with the profiles that do not work there) | **Open node** |
| The check fails two rounds in a row or more | **View**: opens that place in "Where it passes" |
| The profile is on nodes but in no group | Group buttons or **Pick a group…** (for the owner and helpers) |
| The profile is on no node | **Put on nodes** (for the owner) |
| Another remark of the panel, such as "UDP is blocked on de1" | **Open profile** |

Three entries show at first, **Show N more** opens the rest. After a single failed round the block says nothing, although the node in the row already reads "check failing". Different versions on the nodes are not a remark: that is how nodes look while they are updated in turn.

### Filters, search and view

- **All protocols** and a button for each protocol that has profiles.
- **Status**: "All", "With remarks", "Not deployed", "No group", "Via WARP". Empty ones are not shown; the "Where it passes" view has no such filter.
- The search box **Name or node**.
- **View**: **List** or **Where it passes**.

Each protocol and status shows its count of profiles. What you pick is kept in the page's address, so a link and Back return the same view.

**Where it passes** is a table with a profile per row and a node per column. Under a node's name is what the check from Russia says about it. A cell holds the latency or the state; where the profile is not on the node, the owner sees a "+" that leads to the **Servers on nodes** tab. A click on a cell opens a side panel: the panel's check over the last day, the connections, "From Russia", the relays (for the owner) and links to the profile and the node. The panel checks from its own server, not from Russia.

### Versions

The node reports the version of the protocol's software. It shows under the name in the list, in the profile's head and on every server (in the opened row and on the **Servers on nodes** tab).

| Protocol | Under the profile's name | On a server of a node |
|:--|:--|:--|
| Hysteria2 | Hysteria2 2.14.1 | Hysteria 2.14.1 |
| VLESS | VLESS · Xray 26.11.9 | Xray 26.11.9 |
| Mist | Mist 1.0.0-rc.2 | Mist 1.0.0-rc.2 (the version of the Mist library; the day of the build is added only when the node was not built from a release of it) |
| AmneziaWG | AWG 3.1 (a setting of the profile, not a software version) | amneziawg-go 3.1.20261116 or "kernel module" |
| TrustTunnel, MTProto | the protocol's name only | "built into node v0.2.4" |
| DNS tunnel | the protocol's name only | "MasterDnsVPN, build b996849" |

- When the nodes of a profile run different versions of Hysteria, Xray or Mist, the line under the name reads **different versions** instead of a number. The tooltip says which is where; a press opens the row (in the profile's head it opens the **Servers on nodes** tab).
- A server that lags behind the other nodes of the profile reads **older than on the others**. The owner sees **Update node** beside it: the button only opens the updates page and starts nothing itself. While the node is being updated it reads "updating" instead.
- A node that is offline shows what it last reported, with "when last online" (not for what is built into the node). It has no "older" mark and no button.
- "not running" on AmneziaWG means the server is not running and there is nothing to say; "version unknown" means the node did not report one. With Mist such a node (before v0.2.4-dev.3) says just "Mist".

This software comes with the node and is not updated separately: you update the node as a whole.

### Profile order in subscriptions

The owner can choose **Edit order** (when there is more than one profile), drag the rows by their handle or move them with the arrows, and **Save**. The order applies within every node in a subscription; it doesn't move the nodes or decide which profiles a person gets. New profiles appear after the ones in the saved order. To restore automatic sorting, choose **Reset to default** and save; **Cancel** leaves the saved order alone.

*Where a profile works*

## Subscription formats of a profile

Not every subscription format can carry every profile: sing-box has no XHTTP, only Mihomo has Gecko and AmneziaWG. The table of profile kinds is on [Subscriptions](subscriptions/link.md#what-works-where). Where the panel shows it:

- **The wizard**, the "Settings" step, the **Apps** block (Hysteria2 and VLESS): a line of the formats that carry the profile ("Link list · Mihomo · Xray JSON · sing-box") and yellow chips for the losses.
- **The profile's page**, the "Settings" tab, the **Apps** block: each format on its own, with a tick or a cross; hover a crossed one for the reason.
- **The Profiles list**, an opened row: the losses only, in words.
- **The user card**, next to the subscription profiles: the yellow chip only.

What the marks mean:

- A yellow chip marks a real loss: "not in sing-box: XHTTP". Formats that lose the profile for the same reason share one chip: "not in Link list, Xray JSON, sing-box: Gecko". Hover or focus a chip for the full sentence.
- AmneziaWG is not a loss, it is how it works: the profile's page ticks Mihomo and **AmneziaVPN keys**, with the oldest app versions that fit under them.
- MTProto is in no subscription format and is not a loss either: its `tg://` links come from the person's page, and the preview under **What the client sees** shows the link ("Telegram · tg://proxy link"). See [MTProto](mtproto.md).
- TrustTunnel is in no subscription format either: its `tt://` links come from the person's page, and the Mistgate app gets its path directly. See [TrustTunnel](trusttunnel.md).
- The DNS tunnel is in no subscription format and on no page: only the Mistgate app gets it. See [DNS tunnel](dns-tunnel.md).
- Mist goes to the Mistgate app only as well: no subscription format and no link carries it.
- A Hysteria2 port-hopping range is not a loss either. The link list and Xray JSON write it as one port, so in the wizard their names carry a dotted underline and a tip: "The port range is written as one port."
- In the wizard and on the profile's page the marks follow your settings, and they are hidden while the draft has errors.

The reasons are stable codes. The panel's API and [MCP](../reference/mcp.md) return them as `note` on each format of a profile.

| Code | Chip | Meaning |
|:--|:--|:--|
| `xhttp` | XHTTP | sing-box has no XHTTP transport: VLESS over XHTTP, REALITY or TLS, direct or behind a CDN, and the node's own site. |
| `self_signed` | self-signed | sing-box cannot check a self-signed Hysteria2 certificate by its fingerprint. |
| `gecko` | Gecko | Only Mihomo carries Hysteria2 with Gecko. |
| `awg` | AmneziaVPN keys | The link list, Xray JSON and sing-box do not carry AmneziaWG. There is no yellow chip. |
| `unsupported` | unsupported | The format renders nothing for this profile and gives no reason of its own, for example a bad address. |
| `hop_single_port` | one port | The format carries the profile with the port-hopping range written as one port. Not a loss. |

*Step by step*

## Creating a profile

**New profile** opens a wizard of five steps: **Task**, **Settings**, **Nodes**, **People**, **Done**.

On the first step ("What is this profile for?") you pick the protocol by the task. The chosen task says what it does, which apps fit, what it needs and the version.

| Group | Task | Protocol |
|:--|:--|:--|
| For every day | **Fast, for most people** (start with this one) | Hysteria2 |
| For every day | **Mobile network or office** | VLESS · REALITY |
| For every day | **Routers and AmneziaVPN** | AmneziaWG |
| When something is blocked | **Node addresses are blocked** | VLESS · TLS behind a CDN |
| When something is blocked | **Only the allowlist is open** (experimental) | DNS tunnel |
| When something is blocked | **Telegram won’t open** (experimental) | MTProto |
| For a specific app | **The TrustTunnel app** (experimental) | TrustTunnel |
| For a specific app | **The Mistgate app** (experimental) | Mist |
| For a specific app | **A device with plain WireGuard** | [WireGuard](wireguard.md) |

1. **Next** opens the settings. They start from the plugin's defaults, with every secret already generated. The settings of the protocol are on its page, for example [MTProto](mtproto.md).
2. **Settings**. Here are the name, the port (the DNS tunnel has a domain instead) and what the task needs: the CDN host or the AmneziaWG version. **All settings** opens the full form, **Change** goes back to the tasks. On the right are **How the client sees it** and **Apps**. Until you edit the name it follows the port ("Hysteria2 · 443"; for AmneziaWG "AWG 3.1"). It is up to 64 characters and must not repeat another; it shows in the panel's lists and, through `{profile}` of the name template, in the server names people see (see [Subscriptions](subscriptions.md)).
3. **Nodes** ("Which nodes to put it on"). The panel checks each node and ticks those where the profile works as it is; entries are not ticked. If you came from a node's page, only that node is ticked. Under a node it asks for what is missing: a domain, a port, the AmneziaWG backend or an update of the node.
4. **People** ("Who gets it"). The groups that have no profile of this protocol yet are ticked (without one, their people get nothing in that app). Groups that already have one are not, because a second profile is usually a test or a spare. With no groups at all there is one row, **Everyone**: the wizard makes that group.
5. **Create and put on N nodes** (or **Create the profile** when no node is picked). The **Done** step shows the profile being made, added to the groups and started on the nodes one by one. A node that refuses gets a row of its own: the reason, a field (port or domain) and **Retry**. Once every node has been asked you can leave the page: progress is on the profile's page, which **Open profile** leads to. When a group and at least one node have the profile, below it says what is left to do. For [WireGuard](wireguard.md) that is the people of the chosen groups with **Issue key**: they cannot get such a key themselves.

**How the client sees it** shows what the app will get, with secrets hidden: the share link for Hysteria2 or the `.conf` for AmneziaWG. On the profile's page the block is called **What the client sees** and labels what it shows ("Subscription link · URI list", "AmneziaVPN · .conf").

*The profile page*

## Where it runs

The head of the profile's page says whether it works: **Running**, **Partly · 2 of 3**, **Starting**, **Not working**, **Off**, **Not on any node** or **In no group**. Under the name are the protocol with its version and settings, and the number of nodes and people. The owner has **Put on nodes…** on the right (while some node lacks the profile) and the **More** menu: **A copy through WARP** or **A copy without WARP**, **Show in "Where it passes"** and **Delete…**.

When something is in the way, a bar under the head gives the reason and, if you may fix it, a button:

| Bar | Button |
|:--|:--|
| Did not start on de1 | **Open the server** or **Change the port on de1…** |
| Not on any node | **Put on nodes…** |
| In no group | **Add to a group…** |
| All the servers are off | **To the servers** |

The **Servers on nodes** tab has a line per node: port, state, the panel's check, connections and the ways in (direct and through relays), then the version and the certificate's date. Above are **Check now**, **Put on nodes…** and **Remove from nodes…**. The "⋯" menu of a line: **Change port or domain…** (edited right in the row), **Restart** (owner and helper), **Turn off** or **Enable**, **Remove the node’s address from subscriptions**, **Route through another node…**, **Open node ›** and **Remove from node…**. A server that did not start shows the reason and a button that mends it. Below, the owner sees **Relays to these servers**.

The **People** tab says how many people get the profile (those with a fitting app switched on are counted) and which groups give it. A group has **Edit** and **Remove**; below are **Add to group…** and **Open this profile’s people ›**. With no groups at all there is **Make the group “Everyone” with this profile**.

*On nodes*

## Putting a profile on nodes

There are two ways, with the same checks:

- from the profile: **Put on nodes…**, tick the nodes (or **Tick all**), then **Put on N nodes**. The nodes come in three groups: **Can be put**, **Needs an action** and **Cannot be put**;
- from a node: **Profiles** → **Add profile**, pick the profile, then **Add**.

A profile can go on any node of the fleet, including one still waiting for install; not on a retired one. A connected node gets its new state at once and the profile starts within seconds; a node that is offline starts it when its agent is back.

On a node, a profile can have its own:

- **Port**. Empty means the profile's port.
- **Domain (SNI)** (Hysteria2; and MTProto, where it is the name in the handshake when the profile uses the node's own name). Empty means the profile's domain, and if the profile has none, the node address when it is a domain.

The first AmneziaWG profile on a node also asks which AmneziaWG backend the node uses, see [AmneziaWG](amneziawg.md).

*Port*

## Ports and the free-port suggestion

Two profiles cannot listen on the same port of one node, except VLESS, TrustTunnel and MTProto on a TCP port, which can share it by name ([One 443 for everyone](shared-port.md)). A port cannot sit inside another profile's port-hopping range either. When the port is taken, the dialog puts in a free one at once and says so ("Port 443 is taken by "Main": the free port 8443 is filled in. You can type your own."), and **Take 8443** brings it back if you typed something else. For Hysteria2 the panel tries 8443, 4443, 2053, 2083, 2087 and 2096 first, then random ports between 10000 and 60000; for AmneziaWG only random ones. Hop ranges count as taken.

A port can also be held by a program outside Mistgate. The panel cannot see that before the profile starts: the profile then fails with "Port 443 is taken by another program", the doctor names the process when it can, and **Change port** opens the dialog on a free port.

*Hysteria2*

## Certificates

AmneziaWG has no certificate, and neither has VLESS REALITY: it borrows the one of its target site. MTProto has none of its own either: with the node's own name, strangers on its port see the node's site with the node's certificate ([MTProto](mtproto.md#the-name-in-the-handshake)). A Hysteria2 profile has one of two:

| Certificate | Needs | How the app checks it |
|:--|:--|:--|
| **Let's Encrypt** | A domain whose A record points to the node, and ports 80 and 443 reachable from the internet. | The usual way: the domain and the chain of trust. |
| **Self-signed (pinned)** | Nothing: it works on an IP. | By the certificate's SHA-256 fingerprint (the pin), which the subscription carries. |

The node gets Let's Encrypt certificates by itself and renews them about a month before they expire. It answers the challenge on TCP 443 (where the Hysteria2 profile also serves its masquerade site), and on port 80 when that port is free. A VLESS profile on TCP 443 of the same node takes the first away: see [VLESS and Hysteria2 on one node](vless-and-hysteria2.md). A self-signed certificate is made on the node, valid for 10 years; the node makes a new one, with a new pin, when less than 30 days are left or when the domain (SNI) changes. A new pin reaches people with their next subscription update.

Which server name the certificate is for: the node's **Domain (SNI)**, else the profile's **Domain (SNI)**, else the node address if it is a domain. For a self-signed certificate on an IP node the IP goes into the certificate.

A Let's Encrypt profile on a node whose address is an IP, with no domain set, cannot work. The dialog says so before the click and offers two ways out:

- **Enter a domain** whose A record points to the node's IP;
- switch to a self-signed certificate: **Switch "…" to self-signed** when the profile runs nowhere yet, or **Create a self-signed profile for …** when it already runs elsewhere with Let's Encrypt (that profile stays as it is).

These two ways are in the add-profile window on a node's page. In the wizard and in the **Put on nodes** window the domain field sits right under the node; the wizard also offers **…or a self-signed certificate** next to it.

> **Note:** the panel says a self-signed certificate is verified with the official Hysteria2 client and with Mihomo, and not yet with Happ. Check it on your phone before you rely on it.

*In advance*

## The check before the click

While you fill in the add-profile dialog (and the per-node edit dialog), the panel asks the server whether the real call would pass: about 300 ms after each change it sends the same request with a "validate only" flag. The server runs every check of the real call and writes nothing. The answer is either a refusal, which the dialog words next to the field it is about and which keeps the button off, or the profile as it would be on that node (its real port and domain for the placeholders), with warnings and a free port.

| Code | When | What the dialog says or does |
|:--|:--|:--|
| `acme_needs_domain` | Let's Encrypt and no domain on an IP node | The Let's Encrypt block with **Enter a domain** and the self-signed ways. |
| `mtproto_needs_domain` | An MTProto profile with the node's own name, on a node that has only an IP address | The message asks for a domain for the profile on that node, or for the choice of **Another site**. |
| `port_taken` | Another profile of the node listens there (not a TCP service that can share the port), or the port lies in its hop range | "Port 443 on de1 is already taken by the profile "Main"." A free port is filled in; **Take N**. |
| `hop_taken` | This profile's own hop range overlaps another profile on the node | The overlap, and **Open the profile**: only changing the range helps. |
| `port_in_hop` | The port lies inside the profile's own hop range | "The port must be outside the profile's hop range (20000–30000)." |
| `sni_needs_domain` | An IP typed into **Domain (SNI)** of a Let's Encrypt profile | "Let's Encrypt needs a domain here, and "…" is not one." |
| `sni_invalid` | Neither a domain nor an IP | ""…" is neither a domain nor an IP address." |
| `already_on_node` | The profile is already on this node | "This profile is already on this node." |
| `node_retired` | The node was retired | "The node is retired from the fleet." |

The UDP delivery check runs when you save a new or changed port and can take about 8 seconds; **validate only** stays cache-only. If the selected port loses packets, saving stops and offers a port that passed the same check. You can choose **Add anyway** to save it, and Mistgate records that choice in the audit log. The picker hides ports that lost packets in the last 30 days, so they are not offered; a fresh passing result is suggested first, then unchecked ports.

A warning does not stop the button. These are the ones:

- `warp_missing`, when the profile exits through WARP and the node has no WARP account, WARP is paused there, or the node's last report says the tunnel is down. The dialog says that the profile will not pass traffic there and links to the node's WARP card.
- `hy2_decoy_paused`, when a VLESS profile on a TCP port is added next to a Hysteria2 profile whose site uses that port (TCP 443 by default), or the other way round. The dialog names both profiles and says that the Hysteria2 site is off while VLESS holds the port. See [VLESS and Hysteria2 on one node](vless-and-hysteria2.md).
- `hy2_site_taken` and `hy2_site_taken_mtproto`, when TrustTunnel or MTProto on a TCP port is added next to a Hysteria2 profile whose site uses that port, or the other way round. The Hysteria2 site gives the port up to them.
- `tcp_port_shared` and `share_two_faces`, when the profile stands on a TCP port that other services share by name, and when one of them shows another site. See [One 443 for everyone](shared-port.md).
- `share_default_lost`, when a server moves off a shared TCP port or is switched off and was the only one there with the node's own site: the services left cannot share the port, and only one of them runs.

The same codes come back from the API and the MCP server, as "code: key=value&key=value", so scripts can read them too. See [API](../reference/api.md).

*TCP*

## Two services on one TCP port

A node can run several TCP services on the same port, TCP 443 for example: VLESS REALITY, VLESS over TLS, TrustTunnel and MTProto at once. The agent tells them apart by the **name** the client asks for in the first bytes of the connection (the SNI), so every service needs a name of its own, with a DNS record, and one of them must show the node's own site: it answers everyone who names nothing or a name nobody holds. A Hysteria2 site is not one of them: it still gives its TCP port up. UDP is not shared.

When the port is taken, the dialog offers **Put beside on 443** with a name you can edit (a subdomain of the node's address), shows the DNS record to add and says who restarts; **Take 8443** is the old way out. The **TCP 443 is shared** card on the node's Profiles tab shows who shares the port, the names and the counters. Everything about it, from what a stranger sees to the limits, is on one page: [One 443 for everyone](shared-port.md).

*Editor*

## Errors the editor explains

A field the server refuses gets a sentence next to it. The editor has its own words for these; for any other field and code it shows the server's short English text.

| Field | Code | What the editor says |
|:--|:--|:--|
| Port | `out_of_range` | The port is 1 to 65535 |
| Port hopping, start | `invalid` | The port must be outside the hopping range |
| Port hopping, start | `out_of_range` | The range starts between 1024 and 65535, clear of SSH and other well-known ports |
| Port hopping, end | `too_wide` | The range holds at most 20,000 ports |
| Obfuscation password | `length` | The password is 8 to 128 characters |
| Domain (SNI) | `invalid` | This doesn't look like a domain |

AmneziaWG client networks get the server's text: a network that overlaps another AmneziaWG profile ("overlaps the network of profile …"), or one that cannot change any more ("the client network cannot change once the profile is on a node or has devices").

*Careful*

## Saving changes, and what breaks existing users

The bar at the bottom counts your changes ("Changed 3", or "Changed 3 · 1 critical"), with **Undo** and **Save…** (plain **Save** when the profile is on no node). A saved change goes to every node the profile runs on ("Saved · rolling out to 2 nodes"); the profile restarts there, and people connected through it reconnect by themselves.

Some fields are critical: the node and the app must agree on them, so the configs people already have stop working when they change. Before such a change is saved, the **Apply critical changes?** window opens and says what will happen:

| Protocol | Critical fields | What happens |
|:--|:--|:--|
| Hysteria2 | Port, port hopping, domain (SNI), certificate, obfuscation type and password | The server stops working for every user of the profile until their app updates the subscription (up to the refresh interval, 12 h by default). The window says how many people it touches; **Show names** lists them. |
| VLESS | Port, transport, REALITY target, server names, short IDs, XHTTP path, host header and padding | The server stops working for every user of the profile until their app updates the subscription, like Hysteria2. The window says the same and lists the names the same way. |
| AmneziaWG | Protocol version, port, client networks, S1–S4, H1–H4, header protection key, random trailers | Every device of the profile stops working and is marked outdated: each needs its config again. The button reads **Change and reissue keys**. |
| WireGuard | Port, client networks | Every issued key stops working until its device gets the new file; the key itself stays the same. The window says how many keys and whose, and the profile page keeps the names after the save. |

For a Hysteria2 or VLESS change the window gives the two ways around it: ask people to update the subscription by hand, or make a copy of the profile on a new port and remove the old one later.

Changing the port of an AmneziaWG or WireGuard profile on one node (in the node's **Profiles** tab) also marks that profile's devices outdated, because their configs hold the old port. So does changing a node's **Address** (on its **Server** tab), for every such profile on that node: the configs hold the old address.

If someone else saved the profile while you were editing, the page says "The profile was changed elsewhere" with **Reload**: the panel never overwrites a newer version silently.

*Twin*

## The same server with and without WARP

On the profile's page, **More** → **A copy through WARP** (or **A copy without WARP** for a profile that already exits through WARP) makes a twin of the profile with the other exit. AmneziaWG also has it on the "Settings" tab, in the "Network" card. The item is there for protocols with a choice of exit and is off while there are unsaved changes: the copy is made from the saved profile. The window lists what will be made and makes it on **Create copy**:

- the name with " · WARP" added (or removed), and a number before it when that name is taken ("Main 2 · WARP");
- a port that is free on every node of the profile (the same candidates as the free-port suggestion above);
- new passwords and keys: nothing secret is copied; an AmneziaWG twin also gets its own client network;
- no port hopping (the two ranges would overlap);
- the same nodes and the same groups. Nodes without a working WARP are listed and unticked for a WARP twin: it would carry nothing there.

People of those groups then see each node twice in the app. The server names follow the template in **Subscriptions** → **Names & texts**: by default the country, then the profile name, so the twin reads "🇩🇪 DE · Main · WARP" next to "🇩🇪 DE · Main". With a template without `{profile}` the two differ only by a number; see [Subscriptions](subscriptions.md). For AmneziaWG every person who wants the twin needs a separate device (key) for it. WARP itself is on [WARP](warp.md).

*Danger zone*

## Deleting a profile

**Delete…** in the **Danger zone** block (at the bottom of the "Settings" tab) or in the **More** menu removes the profile for good, and groups lose it. For a profile that is on nodes the window lists them with a box each, all ticked, and has the switch **Delete the profile itself too**. While all are ticked and the switch is on, you type the profile name and the red button reads **Take off all and delete**: the panel takes the profile off every node and deletes it in one step. Untick some nodes or turn the switch off, and **Take off N nodes** removes the profile only from the ticked nodes and keeps the profile. A profile on no node is deleted with **Delete**, without typing its name.

People connected through the profile on those nodes lose the connection, and relays through them go too. A deleted profile cannot be brought back; one that was only taken off nodes can be put on them again. A node that is not connected does not hold anything up: it drops the profile as soon as it connects. If the profile got another node while the window was open, nothing is changed and the window says so. A row left on a retired node does not hold up deletion: the panel removes that row with the profile. To take the profile off nodes and keep it, use **Remove from nodes…** on the **Servers on nodes** tab or **Remove** on a node's **Profiles** tab.

*Roles*

## Who can do what

Creating, changing and deleting profiles, putting them on nodes, removing them and making twins are for the owner. The owner and helpers can add a profile to a group. Every admin can read profiles. See [Security](../operations/security.md).

Where to go next:

- [Hysteria2](hysteria2.md): the protocol's settings and when to change them
- [Users and groups](users-and-groups.md): who gets a profile
- [A node's page](nodes/page.md): the Profiles tab on a node

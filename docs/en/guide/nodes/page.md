---
title: "A node's page"
description: "Seven tabs, each answering one question. This page covers five of them; Ways in and Server have pages of their own."
meta:
  Tabs: "seven"
  A retired node keeps: "Overview, History, Server"
  Logs: "only the owner reads them"
---

- **The header.** The country, the name, the status and the WARP chip, with two buttons: **Restart profiles** and **Doctor**.
- **The banner.** It explains the current state of the node and offers the action that helps.
- **Seven tabs.** Overview, Ways in, Profiles, Exit, History, Doctor and Server: each answers one question.

*At the top*

## A node's page

The header shows the country code, the name, the status, and a WARP chip when the node has a WARP account (the chip reads the Cloudflare data centre while WARP works and links to the WARP card). Under the name: the location, the provider, the address, the agent version, and **outdated agent** when there is a newer one.

Two buttons sit on the right:

- **Restart profiles** restarts every profile of the node. The dialog says how many people drop for a few seconds; they reconnect by themselves. The button is off while the agent is not connected or the node has no profiles.
- **Doctor** opens the **Doctor** tab.

Under the header a banner explains the current state with the action that helps:

| State | Banner |
|:--|:--|
| Unreachable | "The node has not answered for …", the time it was last heard from, and a command to copy. |
| No traffic | "Alive, but no traffic" with the reason from the health checks, **Restart profiles** and **Check now**. |
| Host blip | "The host blipped" with **Got it**. |
| Updating | "The agent is updating". |
| Waiting for install | "Waiting for the agent" with **New install command**. |
| Retired | "This node is retired". |
| No profiles | "No profiles on … yet — users will not get it" with **Add profile**. |
| A profile failed | The profile name, the cause in words, and **Open profiles**. |

The command of the "Unreachable" banner, to run on the node over SSH:

```sh
systemctl restart mistgate-node && journalctl -u mistgate-node -n 50 --no-pager
```

The page has seven tabs, each answering one question: **Overview** (is all well?), **Ways in** (how do people reach this node?), **Profiles** (what runs here?), **Exit** (where does people's traffic leave?), **History** (what happened?), **Doctor** (what is wrong on the host?) and **Server** (what is this machine?). The **Ways in** tab carries a red badge with the number of lanes broken on our side (a relay that is down, a port that does not answer); a block by a country does not count, that is an alert and the amber colour of the lane. The **Profiles** tab shows how many profiles failed to start, the **Doctor** tab how many items need attention. A retired node keeps **Overview**, **History** and **Server**. Links and bookmarks made for the tabs of earlier versions (**Users**, **Logs**, **Journal**, **Events**, **Settings**) open the place those moved to.

*Is all well?*

## Overview

- **CPU**, **RAM**, **DISK**, **NETWORK**: the latest readings. The CPU bar shows the softirq part (network interrupts) in a second colour, with the vCPU count and the load. Readings arrive a few seconds after the agent connects; an offline node keeps its last readings and says since when it is offline.
- **Resources**: what took the machine's CPU, split into **Mistgate** (the agent and every engine inside it: what Mistgate itself costs the server), **Kernel networking** (softirq), **Steal** (time the hypervisor gave to other virtual machines) and **Everything else**; memory with Mistgate's share and swap; the connection-tracking table and the agent's open files as meters (amber from 80%, red from 95%); sockets; and the link against the speed of the network card when its driver reports one. Each part explains itself on hover. An agent older than this panel does not report these: the card asks to update it.
- **Load history**: the node's hours over the last 24 hours or 7 days, the mean and the peak of each hour: CPU, people online, and steal and Mistgate's own CPU once an updated agent has reported them. The VPS edition only.
- **Traffic · 24 h**: hourly traffic through the node.
- **Ways in**: a one-line strip with a chip per lane; a chip opens that lane on the **Ways in** tab, and **All ways in ›** opens the tab.
- **Alerts**: the open alerts of this node, with the same buttons as on the Health page, and the last three that closed. **All alerts** opens the Health page. The card is hidden when there was nothing.
- **Client-eye checks**: one row per profile with its latency and exit IP, or why it fails. A click on a row opens its 24-hour history. **Check now** starts a round for this node.
- **On this node now**: how many people are connected, per protocol, and who they are, with the device model, the protocol and the current download speed. Six people show; **All N** opens the rest in place.
- **Top today**: the people with the most traffic through this node since 00:00 UTC, five at first; **All 10** shows the ten.

The checks, alerts and the doctor are described in [Health](../../operations/health.md).

*What runs here?*

## Profiles

Every profile on the node is a row. The name links to the profile; under it is the protocol.

For Hysteria2 the row shows:

- **Port**: the UDP port on this node;
- **Domain (SNI)**: the server name in the certificate;
- **Certificate**: the expiry date (amber with less than 14 days left, red with less than 3), **self-signed, pinned**, or **none: the profile is not running**.

For AmneziaWG the row shows **Port**, **Backend** (kernel or userspace, with its version), **Egress** (**Direct** or **WARP**) and **Devices** ("5 · 2 online"), and a status line with the last handshake.

The **Port** cell of each profile has a small dot with the last port check: works, loses packets or does not answer. It links to **Ways in** → **Direct**, where the [Ports](entries.md#ports) block and **Check ports** are.

Under each profile a **24 h** line says what the node counted of connection attempts on it: connections, **dropped at once** (accepted, then frozen or cut within seconds: what the TSPU's freeze looks like), **key refused** (the key's term ended; a removed or rotated key is unknown to the node and counts among the unknown keys), for Hysteria2 the share of started handshakes that never authenticated (the panel's own checks are left out), for AmneziaWG how many devices never completed a handshake, and unknown keys (scanners send them too). With an agent from v0.1.79, VLESS profiles count unknown keys too: requests with a UUID the node does not know, from a removed device or an old subscription. With an agent from v0.1.57, Hysteria2 profiles also say how many connections **froze** (the node kept sending and nothing came back: how a TSPU freeze looks), the average **RTT** and the **loss**; early drops are then not marked as trouble, because most are short checks of the app. An agent that counts why handshakes fail (`links/3`) says that too: **answered, no reply** (the node answered and nothing came back), **certificate refused** (apps did not trust the node's certificate: our side), **refused by the node**, for VLESS REALITY **wrong REALITY key** and **sent to the decoy**, for VLESS **froze after 16 KB** (the TSPU's freeze of a TCP stream) and **stalled**, and for AmneziaWG on the userspace backend **answers lost** (the way back to the device is cut) and **not answered by the node** (our side). Hover a fact for a short explanation. The kernel AmneziaWG backend cannot tell an initiation from an answer, so it shows neither. Counts only, never an address. A node whose agent does not count connections yet says so once above the profiles: update the agent.

On the right is the state: **Running**, **Starting**, **Failed to start** or **Off**. A profile that failed shows the cause in words and the agent's own error text under it. When the cause is clear, a button fixes it: **Change port** (the dialog opens on a free port), **Set the domain**, or **Open WARP**.

Each row has:

- **Edit**: the port and the **Domain (SNI)** for this node only, and the **Enabled** switch. A profile switched off stays on the node but leaves the subscriptions.
- **Restart**: restarts only this profile. Its connections drop for a couple of seconds.
- **Remove**: takes the profile off the node. The dialog says who notices: the users who lose the node at their next subscription update, or, for AmneziaWG, the devices that stop working. Their keys work again if you put the profile back on the same node. If relays pass the profile's servers, the dialog also says how many go with it.

**Add profile** opens the dialog that puts a profile on this node: see [Profiles](../profiles.md). When the panel has no profile at all, the dialog offers to create a Hysteria2 profile on port 443 (or the first free port) and put it on the node in one go, with **Set up by hand** as the other way.

When two services or more stand on one TCP port, a **TCP 443 is shared** card sits above the rows: who shares the port, which name leads to which service, who is the default and what the node counted. See [One 443 for everyone](../shared-port.md).

*Where does people's traffic leave?*

## Exit

Where people's traffic leaves the node. Top to bottom: the card of the node's resolver (see [the Resolver tab](../dns.md#the-resolver-tab)), the WARP card, **People's traffic** and **DNS choice on the user page** (on a wide screen it stands on the right). WARP is described in [WARP](../warp.md); the WARP chip in the node's header and every **Open WARP** in the panel lead to its card.

**People's traffic** holds three settings with one **Save**, which sends only what changed; changing the torrent setting restarts the node's Hysteria2 profiles.

**IPv6 exit** (**IPv6 for clients** in earlier versions) is on by default (the way every node worked before), and only the owner changes it. It decides whether people's traffic may leave the server over IPv6; it does not change how they connect to the node. Turn it off when the provider's IPv6 addresses are located in a different country than the node: an app picks IPv4 or IPv6 per site, so people would appear to come from two countries at random (over IPv4 the exit reads as the node's country, over IPv6 as the other one, and Google or YouTube then show the wrong region). With it off, the node answers client IPv6 that would leave through its own uplink at once instead of dropping it silently: a TCP connection gets a reset, anything else an ICMPv6 "administratively prohibited", so apps move to IPv4 instead of waiting for a timeout. A kernel without the nftables `reject` action cannot do that: the node then drops that IPv6 silently (apps may wait for a timeout; if even that rule is refused, IPv6 is not blocked at all) and writes a warning event, and the tunnels keep working. The agent retries every 10 minutes until `reject` works again, then records a recovery event.

- **AmneziaWG.** The agent adds one reject rule to its own firewall table (`mistgate_awg`) and removes it when you turn the setting back on. The `::/0` route stays in the tunnel, so a person's real IPv6 never leaves outside the VPN. Configs the panel issues from now on (the subscription, the app, the `.conf` and the `vpn://` key) carry no IPv6 address of the tunnel either whenever the node gives clients no IPv6, that is when this setting is off or the node has no working IPv6 at the hoster or has not been checked yet: with no IPv6 address of its own the device refuses IPv6 at once and the app uses IPv4. A config issued earlier keeps its address and is helped by the node's reject rule alone. The node can only answer packets that reach its firewall: with no IPv6 route at all, the kernel itself answers "no route", which some systems treat as a soft error and wait out. IPv6 addressed to the tunnel's own address is untouched. IPv6 DNS servers of a preset are rejected too, so the device moves on to the IPv4 ones.
- **Hysteria2 and VLESS.** The node's direct outbound connects over IPv4 only, and a name that has only an IPv6 address does not open. Connections that are already open keep the address family they have; new ones go over IPv4. The node's own name resolving (**DNS resolvers for this node**) works as before.
- **Exit through WARP is not touched.** Its exit is Cloudflare's, not the node's uplink, so the geolocation of the node's range does not matter there.

The setting needs an agent that reports `client-ipv6/1`. An older agent shows the switch greyed out with "Update this node agent to turn this off", and the panel never sends it the setting; turning IPv6 back on always works. Each change is written to the audit log (`node.update` with `client_ipv6` on or off).

**Block recognized BitTorrent traffic** is off by default. It blocks plaintext BitTorrent that the node's users start, on AmneziaWG in the kernel and on Hysteria2 in its engine, and writes a `torrent_attempt` event without any address. It needs an agent that supports it. See [Torrent protection](../torrent-protection.md).

**DNS resolvers for this node**: **Server's own resolver** (the default), **Yandex DNS** or **Cloudflare + Google**; a list of your own (up to 8 IP addresses, `ip:port` works too) shows as **Custom DNS** and is edited there. The node and its VPN engines resolve names with them, the names in its users' traffic included. With **Server's own resolver** the node uses whatever the server uses. For a node in Russia pick **Yandex DNS**, so Russian services such as gosuslugi.ru resolve reliably; for a node in China, use **Custom DNS** with AliDNS and DNSPod (`223.5.5.5`, `119.29.29.29`). If the Mistgate resolver is on at the node, leave **Server's own resolver**: with its own list the node asks only that. They are not the DNS presets that apps receive, and the doctor checks the server's own resolver separately: see [DNS](../dns.md).

**DNS choice on the user page** is a separate block of the node, not to be confused with the resolvers above. Here the owner ticks the DNS presets that people may pick for this server on their page (the order is the order on the page) and marks one as the default for the node. Only the owner changes it, and the change is written to the audit log (`node_dns_options`). A node with no presets offered gives no choice. It matters only when **DNS choice on the page** is on in **Subscriptions** → **User page**, and it reaches AmneziaWG keys and the AmneziaWG proxies of a Mihomo profile; see [DNS](../dns.md).

*What happened?*

## History

What happened on the node, in three parts switched at the top of the tab: **Events**, **Journal** and **Logs**. The part is kept in the address, so a link or a reload opens it again.

### Events

The history of the node, grouped by day: connected, went quiet, came back, profiles added, started, failed and restarted, settings applied, agent updates and rollbacks, certificate renewals, the AmneziaWG module build, and recognized BitTorrent attempts. Related events are joined into one line. A torrent event includes the inbound and the protocol, never an address (neither the client's nor the destination); the panel adds a user's name only when the node can identify that user reliably.

The chips **All**, **Problems**, **Profiles** and **Agent** filter the list. **Details** opens the raw events behind a line: the event code, the exact time, the source (**node agent**, **panel** or **admin action**) and the parameters. The log is paged: 50 events at a time (25 or 100 on request), newest first, **Older** goes back in time and **Newer** returns to the page you came from; the page is in the address, so a reload or a copied link keeps it. When a filter finds nothing on a page, **Search further** goes to the next, older one.

### Journal

The node's warnings and errors, saved by the panel for 7 days: what the agent and its engines (Hysteria2, VLESS, AmneziaWG, xray, WARP) wrote at the **Warn** and **Error** levels. Each row is one kind of record in one hour: the time of the latest, the level, the source, the profile when the record names one, how many times it came (**×12**), the message and its details. Client addresses are cut out on the node and again in the panel, so every admin can read the journal; the message is the template the engine logs, without the values of a single connection.

- **24 hours** or **7 days**; **Warnings and errors** or **Errors only**.
- **Search the journal** looks in the messages and the details on the panel, across all the rows of the period. At most 200 rows are shown, newest first; when there are more, the tab says so.

A node whose agent does not send the journal yet says so: update the agent. On the Cloudflare edition, where the live tail is not available, **Logs** leads here. The same journal is in MCP as `node_journal`.

### Logs

A live tail of the agent and its engines, relayed by the panel. The last 200 lines arrive first, then new lines as they are written; up to 1000 lines stay on screen.

- **All**, **Info**, **Warn**, **Errors** filter by level; **Search the log** filters by text.
- **Pause** freezes the screen while new lines keep arriving; **Resume** shows them.
- **Download** saves what was received as `<node>-agent.log`.

This part works while the agent is connected (**Healthy** or **No traffic**). If the link drops, it reconnects every 5 seconds. Only the owner can read the logs: they contain client addresses. Every admin can read the [Journal](#journal).

*What is wrong on the host?*

## Doctor

The node's own host checks, grouped into **Needs attention**, **Accepted as normal**, **All good** and **Not checked**, with the fixes the panel can apply and the manual steps for the rest. **Run again** asks the node for a fresh report. The first report comes about 30 seconds after the agent connects; an agent that is too old for the doctor gets a link to **Updates**. See [Health](../../operations/health.md).

*Next*

## Next steps

- [Ways in](entries.md): how people reach a node, and the port check
- [Server and measuring](server.md): the node's fields, measurements and retiring
- [Health](../../operations/health.md): all the host checks and the fixes

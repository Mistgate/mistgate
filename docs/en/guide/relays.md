---
title: Relays through an entry node
description: When a relay helps people whose network blocks a node abroad, what it does not solve, what the entry node can see, how to add and check one, one entry carrying several exits, the second server it adds to subscriptions, and its limits.
meta:
  Against: "a block by address or by network"
  Decrypted at the entry: "no"
  Forwarding: "kernel, nftables"
---

- **Entry and exit.** The entry passes people's bytes on to the exit, and the exit does everything else.
- **Nothing is decrypted.** The session still runs from the person's phone to the exit. The entry holds no keys of the relayed server.
- **By the kernel.** One `nftables` table with a DNAT rule per relay, so the entry costs almost no CPU or memory. A relay with an IPv6 leg is the exception: the entry carries it in userspace.

A **relay** is a port on one node, the **entry**, that passes the encrypted traffic of a server on another node, the **exit**, on to it unchanged. People whose network blocks the exit's address connect to the entry instead; the entry hands their bytes to the exit, and the exit does everything else. Nothing is decrypted on the way: the session still runs from the person's phone to the exit.

The entry node forwards with the kernel (one `nftables` table of its own, `mistgate_relay`, with a DNAT rule per relay), so it costs almost no CPU or memory. It holds no keys of the relayed server. The exception is a relay whose leg is set to IPv6 (see “Address family of the leg” below): the kernel cannot rewrite a packet from one family into the other, so the entry carries it in userspace, like the bridge.

*Honest about the limits*

## When it helps

| What blocks the person | Through a relay |
|:--|:--|
| The exit's IP address or subnet is blocked by their operator or in their region, while the rest of the country reaches it | Helps. People connect to the entry's address; the entry reaches the exit from its data centre. |
| Connections to foreign hosting freeze after a few kilobytes (mostly mobile operators) | Helps if the entry's own network is not on that list and the leg from the entry to the exit does not freeze. |
| A whitelist on mobile networks: only approved addresses open | Only if the entry's address is itself on the list. An ordinary VPS usually is not; check before you promise anything. |
| The exit's IP is blocked in the whole country, including the entry's data centre | No: the leg from the entry to the exit is blocked too. The check before switching on catches this. |
| The entry gets filtered as well (its address, its hoster's range) | No: people cannot reach the entry. The entry's own country check on **Reachability** shows it. |
| A protocol that is cut on the whole path | No: a relay passes the same protocol on, so it cuts there too. |

So a relay is a tool for a block that is **by address or by network, not by country**, and for an entry that people can reach. The dialog shows three hints before you pick: how the country check sees the exit, whether the entry reaches the exit (known when the [TSPU probe](../operations/reachability.md#tspu-probe) runs from that entry), and whether people reach the entry. "No data" means unknown, not fine.

*Privacy*

## What the entry's country sees

- **It sees:** the addresses of the people who connect (home and mobile lines are tied to a person there), the time, the amounts, and the address of the exit.
- **It does not see:** sites, contents or keys. The session is encrypted from the phone to the exit. The entry's own operator sees only what any operator sees: connections to an address.
- **A seized entry** yields the table "port → exit address" and whatever the node stores for its own servers. It holds nothing about where people go.

A relay in a country with censorship is under that country's law: its hoster may have to identify you and give access to the server. A relay sees addresses and amounts, not contents. The hoster can also close the server; a relay goes with one click, and nothing on the entry says where people go. This is not legal advice: decide for yourself whether the entry's country is acceptable for you and your users.

*The scheme*

## How it works

1. You pick a server of another node and a port on the entry (by default the exit's own port, if it is free on the entry).
2. The panel checks the **leg**: the entry node tries the exit's server (for TCP the port must answer as Mistgate's own server; for UDP the exit counts the packets it receives).
3. The relay is switched on: the entry's agent installs the forward.
4. The panel checks the **path**: a third node (never the entry or the exit; the panel itself only when no node can) reaches the exit's server **through the entry's port**.
5. Only then is the relay *Works*, and only then does the second server appear in subscriptions. A relay that fails either check is switched off again and the dialog says which stage failed.

People then have both the node's own server and the one through the entry. To give them only the one through the entry, turn the server off under **In subscriptions** in **Direct** on the exit node's **Ways in** tab (see [Nodes](nodes/entries.md#direct)): it keeps running for the relay.

Accounting stays on the exit: traffic, quotas, speed limits, devices and [torrent protection](torrent-protection.md) work per person as before. The exit sees the entry's address instead of the person's. The traffic crosses the entry twice (from people and to the exit), so the entry's own traffic limit and load count both, and the latency is the person to the entry plus the entry to the exit. MTU does not change for a kernel forward; an IPv6 leg carried in userspace re-sends each UDP datagram over the other family, so a smaller MTU on that hop shows up as loss until the client's QUIC adapts.

*Step by step*

## Add a relay

1. Update the entry node's agent if **Updates** says so: older agents cannot forward ("The agent of msk1 is too old for relays. Update it on the Updates page."). The server's firewall must allow forwarded traffic; if it drops it (`FORWARD` policy `DROP`, as UFW and Docker set by default) the relay stays down and the row says so.
2. Open the node people cannot reach: **Nodes** → that node → **Ways in**. When the node is dark from the country of the check, the button **Make reachable from Russia…** is on top of the list. **Add a way in…** under the list opens the same window, and so does the grey row **Via another node** ("a spare way, in case the node stops opening directly"). The [IPv6 entry](nodes/entries.md#ipv6-entry) has its own button, **Add IPv6 entry…**.
3. The window **Make reachable from Russia** has four steps: **Node**, **Entry**, **What people get** and **Done**. On **Node** the node you came from is already chosen, with its verdict: "there is a way, adding a spare one", "partly" or "no way". **Next** goes on.
4. On **Entry** pick the node people go through ("Through which node should people go to de1"). The nodes that **Fit** come first; each shows how the country check sees it, whether it reaches de1 (where the TSPU probe runs from it) and its load. A node that already passes servers of de1 is not offered again: add more of them with **Route more servers…** in its lane. An entry in the same country as the exit gains people nothing, because their route to it does not change: it never **Fits**, it carries the hint "Same country as the exit", and you can still pick it.
5. On **What people get** tick the servers to relay. Each line shows the profile and its port on the entry ("tcp/443 on msk1"); a server that cannot be relayed is grey with the reason. The panel picks the port: the exit's own when it is free on the entry, else a free one; **Change port…** in the server's menu changes it later. Under the list the window says who gets what ("12 people get "DE · via RU": 3 servers through msk1, beside the old ones"). [WireGuard](wireguard.md) is not counted there, it does not come to people by itself: the window says how many devices need a new file. When direct does not reach the exit but the exit reaches the entry, it says "Will go through the bridge". **Check and turn on** starts the run; **Back** returns to the choice of the entry.
6. **Done** shows the run ("Checking and turning on · 1 of 3") and a line per server ("checking msk1 → de1 and from outside", then "works"). Both checks of [How it works](#how-it-works) run for each server, and the relay is turned on only when both pass. **Stop** lets the server in flight finish and starts no more. You can close the window: the run goes on, and the result is in the **Ways in** tab ("Not finished" with **Finish it** shows relays that were made but not turned on). A server that fails stays off and nothing is given to people; if its port was taken, its line offers **Take 8444**, and **Another entry…** starts over with another node. At the end: "de1 is reachable through msk1. People get the new servers with the next subscription update." The second sentence is there only when something besides WireGuard came up.
7. The row of each server shows **Works**, **Off**, **Down**, **Turning on…** or **Checking…**. A working one says how a client sees it ("As a client: 182 ms · 3 min ago"); a down one says why ("Down since 14:20: msk1 cannot reach de1 on 443/tcp." for the leg, "443/tcp on msk1 is not reachable from outside" for the path: the entry's firewall or hoster, or `FORWARD` dropped). The **⋯** menu of the row has **Check now**, **Turn on** or **Turn off**, **Change port…**, **Method…** and **Remove…** (it asks "Really remove?"). **Turn on** needs a check that passed less than 15 minutes ago.

A server the panel has no way to prove is its own is checked as far as it can be: an [MTProto](mtproto.md) server whose Fake TLS falls back to another site has no name of this node to probe. Its row says "On. The panel cannot check it: the server has no name to check it by." instead of a failure, and it can still be turned on. An MTProto server whose Fake TLS falls back to the node's own site is checked like a VLESS one.

You can start from the entry as well: the entry node → **Ways in** → **Whom it carries** → **Carry more nodes…** opens the window **Carry more nodes through msk1**, which takes several exits at once ([One entry, several exits](#one-entry-several-exits)).

On the exit node, each relay is a lane **Through msk1** on the **Ways in** tab; on the entry node it is a row for the exit in **Whom it carries**. Removing a profile from a node, or retiring a node, also removes the relays that depend on it; the dialog says how many.

*Several exits*

## One entry, several exits

One entry can carry the servers of several exits at once. There is nothing extra to switch on: a relay is one port of the entry for one server of one exit, so an entry with servers of three exits simply has several relays. Make them one exit at a time, always with the same entry, or take several exits at once from the entry's page. A server goes through a given entry once; to give it a second way, use a second entry.

### How to set it up

- **From the exit.** **Nodes** → the exit node → **Ways in** → **Make reachable from Russia…** (or **Add a way in…**), then the steps of [Add a relay](#add-a-relay). On **Entry** pick the entry you already use for the other exits: its line shows the load and "already carries 2 nodes", and it stays on offer. Then repeat for the next exit. Only an entry that already passes servers of *this* exit is not offered again: use **Route more servers…** in its lane.
- **From the entry, several exits at once.** **Nodes** → the entry node → **Ways in** → **Whom it carries** → **Carry more nodes…** opens the window **Carry more nodes through msk1** with three steps. **Nodes** lists every other node: how the country check sees it, whether msk1 reaches it (the TSPU probe), its load and how many of its servers already go through msk1; tick several. A node whose servers all go through msk1 already is grey. **What people get** shows the servers of each ticked node with their ports on the entry; a server that asks for a port another ticked server takes is told "the panel picks a free one". The same number on TCP and on UDP is no clash. **Check and turn on** runs the exits one after another, server by server, with both checks of [Add a relay](#add-a-relay) for each; **Stop** lets the server in flight finish and starts no more. You can close the window: the run goes on, a strip over **Whom it carries** shows how far it is (a click opens the window at its end), and the result comes as a notification, "msk1: 2 of 3 nodes are on". A pair in **Whom it carries** also says what a client would wait: "as a client: 91 ms", the best answer of its servers.
- **From the Paths view.** **Nodes** → **Paths** shows a row per exit and a column per entry; the header of an entry says how many nodes it is the entry for. The button in the cell of an exit and an entry (**＋ Route through fi1…**, or **Bypass through fi1…** when the exit has no way from the country) opens the same window for that pair.

### What people get

Each server of each exit has its own path through the entry, with the entry's address and the relay's own port. It is a [twin](#the-second-server-in-subscriptions) of that exit's server, with the keys and the certificate pin of that exit. It appears after that server, and a person gets it when they may use both the exit's server and the entry node. A person with only de1's servers gets only de1's twins through the entry. Where two exits are in the same country and have a profile of the same name, the names get a number: `🇩🇪 DE · Hysteria2 · via FI` and `🇩🇪 DE · Hysteria2 · via FI 2`.

| App or format | What it does with the paths |
|:--|:--|
| Mihomo and Clash apps (kl!ck, Clash Verge Rev, FlClash) | Every twin is one more entry of the selector and of **Auto**, a `url-test` group. |
| sing-box apps | Every twin is one more outbound of the selector and of **Auto**, a `urltest` group. |
| Xray JSON apps | The **Auto** config holds an outbound for every server, twins included, and a `leastPing` balancer sends each new connection to the fastest. |
| Mistgate app | Gets the direct path and the path through each entry for every server of every exit, and chooses among them itself. |
| Link list (Happ, v2rayNG) | One link per twin, after its exit's server. There is no Auto: the person picks by hand. |
| AmneziaVPN keys | No subscription: each exit's server through the entry is a config of its own, which the person imports by hand. |

**Auto** is on by default and the owner can switch it off ([Automatic server choice](subscriptions/link.md#automatic-server-choice)). It takes the fastest of the whole list, direct servers and twins of all exits together, and it does not know which servers lead to the same exit. So a person on Auto may come out of de1 at one moment and of nl1 at another. To keep people on one exit, limit their nodes.

### Ports on the entry

- **Each server has its own port.** The panel chooses a free one. For AmneziaWG it first tries the port that suits the profile's look. Otherwise it takes the exit's own port when it is free on the entry, else any free port. You can name a port yourself: 443 or 1024-65535.
- **TCP and UDP are separate.** The same number on the two does not clash: a VLESS server (TCP) and a Hysteria2 server (UDP) of two exits can both be on 443 of the entry. A second TCP server, or a second UDP one, takes another port. A port held by a server of the entry itself is never given to a relay.
- **At most 64 forwards on one node.** The agent of the entry refuses the rest: the panel does not count them beforehand, so the extra relays turn up as failed, and the row carries the agent's error `a node takes at most 64 forwards`.

### AmneziaWG

The key of a path through an entry belongs to the person's device, the AmneziaWG profile and the entry. If several exits carry the same profile, the paths through one entry share one key and one tunnel address, and each exit's server is on its own entry port. A person on the subscription link gets this key by itself. In AmneziaVPN there is one config per exit's server, each with its own port and file name and all with the same key: import each one. The direct key stays as it was, and a key through an entry takes no place in the device limit. The keys of the path go away when the last relay of the profile through that entry is removed. Details are in [AmneziaWG through a relay](#amneziawg-through-a-relay).

### The bridge

The bridge works for a pair of an entry and one exit. The entry has one bridge site that all its exits call, and each exit dials it for its own relays. Two exits on one entry are two pairs: the method, the switches between forwarding and the bridge, and the load line of one do not touch the other, so one exit can be on the bridge while the other is forwarded. The relays of one pair share one address family of the leg; the relays of another pair may have the other. An entry serves up to 64 exits on the bridge, and an exit dials up to 64 entries. Everything else is in [Bridge](#bridge-when-the-entry-cannot-reach-the-exit).

### What there is not

- **No chains.** A relay has one hop: the person, the entry, the exit. The target of a relay is always a server of the exit itself, never the port of another relay, so there is no way to chain three or more nodes.
- **No switching of the exit by the panel.** A path belongs to its exit: its twin carries that exit's keys and leads nowhere else. When a relay stops working, its twin leaves the subscriptions at the next refresh, and the panel gives the person no other exit in its place. Moving to another server is done by the app (Auto) or by the person.

*Once it is on*

## Supervision

Every relay that is on joins the client-eye check rounds as a target of its own: the panel connects through the entry's forwarded port with the exit's profile and credentials, as an app would, and reads 64 KB through it, so a transfer that starts and then stops counts as a freeze.

- The relay row shows the last round: "As a client: 182 ms · 4 min ago", or the stage that failed ("Through the relay: the transfer stalls after the first kilobytes, 4 min ago").
- It also shows the bytes and packets that went through the forward since the entry's agent installed it, and when the agent read them. Older agents without counters show nothing.
- After two failed rounds in a row a `relay_down` alert opens on [Health](../operations/health.md): "Relay de1 via msk1 is down". It names the stage in words: `leg`, the entry does not reach the exit; `entry`, the forward on the entry is not installed; `path`, nothing comes through from outside through the entry; `freeze`, the transfer stalls after the first kilobytes. The alert's **Open the way in** button opens the exit node's **Ways in** tab on that lane.
- The alert gives way while the exit's own check alert or a `node_down` of either node is open, and closes when the relay works again. Telegram sends it too.

The panel's own checks run from the panel's server, outside the entry's country, so they catch a broken leg or a stall on the panel's path, not a freeze that the TSPU applies to people inside the country; for that, look at the bsbord and kl!ck reports on [Reachability](../operations/reachability.md).

*A fallback path*

## Bridge: when the entry cannot reach the exit

A relay that forwards (**Forwarding**, called direct below) works in one direction: the entry connects to the exit. Some filters cut connections in that direction but let through a connection the exit opens to the entry. The **bridge** uses that. The exit connects to the entry and keeps several encrypted connections open. When a person connects to the entry's port, the entry hands their session to one of those connections, and the exit answers it. The entry does not open the session, as with a direct relay.

The bridge carries TCP only.

The method is set for each relay: **Method…** in the **⋯** menu of its row, or the button **Method: auto** in the **Method** block of the pair (the entry and the exit together). Only the owner can change it, and the open connections of people drop when it changes; their apps reconnect by themselves.

| Way | What it does |
|:--|:--|
| **Auto (recommended)** | Forwarding while it works. When the entry stops reaching the exit, the panel moves to the bridge by itself, and comes back when direct works again. |
| **Forwarding only** | The entry connects to the exit. Nothing switches by itself. |
| **Bridge only** | The exit connects to the entry and keeps the line open. Nothing switches back by itself: only you can change it. |

**What works through the bridge:**

- **VLESS over TCP** (with Vision, and with XHTTP): yes.
- **MTProto**: part of the first version, but not yet proven with real traffic. In the lab, a server with its own site showed its direct path as dead and the bridge as up, yet the panel still refused to switch it to the bridge. The node's site had a self-signed certificate, and the path check needs one it can verify (the lab has no Let's Encrypt). A server whose Fake TLS falls back to another site cannot use the bridge: the panel cannot check its path and refuses cleanly. Telegram's own traffic through the bridge has not been tested.
- **Hysteria2 and AmneziaWG** (UDP): direct only. Putting UDP inside a TCP connection spoils AmneziaWG and breaks Hysteria2's own congestion control, so the panel does not offer the bridge for them.

**How Auto switches:**

- **To the bridge.** The panel checks each relay about every 10 minutes. Two failed checks in a row switch it to the bridge, when the entry does not reach the exit or the transfer freezes after the first kilobytes. The switch needs the bridge to be up and the exit to reach the entry. If the bridge does not hold, a `relay_down` alert opens with the stage `bridge`.
- **Back to direct.** Every 30 minutes the panel checks the direct path with a quick packet test. Three passes in a row, at least 30 minutes apart and at least 30 minutes after the last switch, start a flow test: the entry opens a connection to the exit, and the exit sends 8 MB back. If it passes, the relay goes back to direct. If not, the relay stays on the bridge, the count starts again, and the next flow test waits at least 6 hours. Going back takes at least an hour.
- **If direct fails again soon after.** Within 30 minutes of going back, one failed check is enough to return to the bridge.
- The pair shows the progress: "Forwarding failed at 14:20. We go back to it after 3 successful checks in a row and a speed check (now 2 of 3)".
- Each switch is logged as an event, with no Telegram message.
- A switch drops the open connections of people. Their apps reconnect by themselves.

**Load on the bridge:**

- The bridge holds a few connections, and people share them. Each connection serves about 120 people: about 240 people with two connections, about 480 with four.
- The panel starts with two. It moves to four by itself when the bridge reaches 80 % of the two-connection limit (about 190 people), or when the relay carries 10 Mbit/s or more. It goes back to two after 30 minutes with no reason to keep four, once fewer than about 100 people use it.
- The bridge line shows **Used: N of ~capacity**. From 80 % it says **almost full**. That is information only: no alert and no Telegram message.
- At four connections the bridge cannot grow. New people are turned away within a second, and their apps move to another server. The line then offers **Another entry for {exit}…**: a second entry shares the people.

**Speed check:** the **Check by speed (8 MB)** button sends 8 MB from the exit to the entry, and counts toward the daily limit of speed checks on both nodes. The test uses a separate port of the entry, not the bridge's port. It shows that the line can carry a full flow, not that the bridge itself works.

**When the exit cannot reach the panel:** its agent connects through the bridge and keeps its control session there. The encryption to the panel is end to end, so the entry sees only encrypted bytes. While on the bridge, the agent tests the direct path about every 10 minutes; two passes in a row bring it back to direct. After a restart it first tries direct for about 50 seconds.

Agent updates do not go through the bridge. An exit on the bridge updates from GitHub or Cloudflare, if the panel offers them; by default it offers GitHub. If only the `panel` source is on, such an exit cannot update while its direct path to the panel is closed.

**Limits of the first version:**

- **TCP only.** UDP servers stay direct.
- **The exit sees its own agent, not the person.** For connections through the bridge, the exit sees its agent's address, so their network (ASN) and logs are wrong. Traffic, quotas, speed limits, devices and torrent protection still work per person, because they use the key. The panel marks these connections **through the bridge**.
- **Both nodes need the new agent.** If one is older, the panel names the node to update, and the relay stays direct.
- **Tested in a lab, not on live networks.** The lab simulates a filter. It shows the logic works, not how a real filter treats the bridge. Not yet tested: a session longer than a day; real Mihomo and Telegram clients; older agent versions; VLESS on the node's own site and VLESS with TLS (both need a Let's Encrypt certificate); a second entry at four connections; an exit and an entry that reach the panel in different ways.

*For people*

## The second server in subscriptions

For each relay that works, a person gets a **twin** of the exit's server right after it in their subscription: the same keys, SNI and certificate pin, with the entry's address and the relay's port. Its name ends with the entry's country code: `🇩🇪 DE · VLESS · via RU` (in a Russian subscription `через RU`, in a Chinese one `经 RU`), cut to fit Happ's 30-character limit. It appears in every format (link list, Mihomo YAML, Xray JSON, sing-box JSON); in a Mihomo group it is one more entry of the same selector.

- **Who gets it:** everyone who may use the exit's server and may use the entry node. There is no new setting; restrict it with the person's node choice.
- **When:** at the subscription's next refresh (12 hours by default). A relay that is off or failed has no twin.
- **What people see:** a second server to pick when the first does not connect. Nothing changes for the servers they already use.
- **MTProto:** a relay passes an [MTProto](mtproto.md) server on as well. The twin is not in the subscription: it is one more link in the person's **Telegram proxy** block, marked **via RU**, with the same key and the same name in the handshake as the exit's.

- **TrustTunnel:** a relay passes a [TrustTunnel](trusttunnel.md) server on over HTTP/2 only: the twin is TCP only and goes to the Mistgate app, not into a `tt://` link.

*A separate case*

## AmneziaWG through a relay

A relay passes an [AmneziaWG](amneziawg.md) server on like any other: the entry forwards its UDP port and the exit holds the tunnel. The one difference is the key. The exit remembers one address for each key, so a key used on two paths at once would make the exit jump between them and lose packets. So everyone who is allowed both the exit's server and the entry node gets a **separate key and tunnel address for the path through the entry**; the direct server keeps its own key.

- **Apps on the subscription link** (Mihomo apps, the Mistgate app): the server through the entry, `🇩🇪 DE · AmneziaWG · via RU`, appears right after the direct one at the next refresh of the subscription. The app gets its key then; nobody has to do anything.
- **AmneziaVPN keys:** the path through the entry is a separate config. It is in the device's card (**Show key**, the **Node** list: "de1 · via RU") and on the person's subscription page. It has to be imported into AmneziaVPN as a new server; the direct config stays as it was.
- **WireGuard keys:** the same separate config, but only in the person's card: people do not see [WireGuard](wireguard.md) on their page. It is a second tunnel in the WireGuard app.
- **Devices:** a key through an entry takes no place in the device limit.
- **Port:** by default the entry first tries the port that suits the profile's look (443 for QUIC) when the entry can use it, then the exit's port, then any free one. After the port of a relay changes, download the AmneziaVPN config and the WireGuard file again.
- **Removing:** when the last relay of a server through an entry is removed, the keys of that path are revoked by themselves.
- **What the exit sees:** these people come from the entry's address.
- **History:** in a person's connection history, the rows of such a key carry the chip "via RU".

An AmneziaWG server is not in link lists (URI): that format cannot carry it.

*Limits*

## What it cannot pass on

| Server | Why | What to do |
|:--|:--|:--|
| VLESS behind a CDN | People connect to the CDN, not to the node. | Nothing: it does not need a relay. |
| A server whose Let's Encrypt certificate is issued for the node's IP address | Apps would reject that address on the entry. | Use a certificate for a name, or a self-signed one with a pin. |
| A server with a port-hopping range | A relay passes one port. | The twin uses that one port: port hopping does not work through a relay. |

*IPv4 and IPv6*

## Address family of the leg

People always reach the entry the way they do today. Only the hop from the entry to the exit can change its family: **Address family…** in the relay row's **⋯** menu (or `leg` in the `relay` MCP tool) sets it to **Auto**, **IPv4** or **IPv6**.

- **Auto** (the default) starts on IPv4, and the panel may propose moving the leg to the other family when the one in use is dead and the other one passes (see [Moving the leg by itself](#moving-the-leg-by-itself)). A relay on **IPv4** or **IPv6** is pinned: the panel never moves it.
- **IPv4** is the kernel forward described above, and it uses IPv4 on both sides. If the entry's name has an `AAAA` record and an app picks the IPv6 address, it does not connect: keep only an `A` record for that name, or give the node its address instead of the name.
- **IPv6** takes the exit's IPv6 address: its **IPv6 entry** when that is on (it passed a check from outside), else the first stable address the doctor names for its uplink. The leg check proves that this entry reaches that address and the server's own port. When the exit names no such address, the check fails with `no_ipv6_address`, nothing is installed and the relay row says why.
- The exit needs nothing: its servers already listen on every interface, so its own IPv4 still carries people to the internet. The entry needs a working IPv6 uplink. A relay that may go the direct way (the method **Auto** or **Forwarding only**, and every UDP relay) needs an entry agent that lists `relay-forward/2`; an older one is refused the IPv6 leg (update it on **Updates**). A TCP relay with the method **Bridge only** needs no agent update: the bridge's site already listens on both families.

Under the three buttons the editor shows the leg over each family, one line for IPv4 and one for IPv6: “passes”, “does not pass” with the reason, “no data” for a family that was never probed, or “no address” when the exit has no address of that family. The line of the family in use comes from the relay's last check. **Check** on the other line probes the leg over the family the relay is not on (`relay_check` with `other_leg=true` in MCP) and changes nothing in the relay. A pinned family is named in the relay row (“leg over IPv4, pinned” or “leg over IPv4 does not pass”). When the leg fails over the family in use and passes over the other, the row and the editor say so, and the editor offers **Switch to IPv6** (or IPv4). To probe one family between any two nodes, give `path_probe` a `family` of `4` or `6`: it probes the target's address of that family (for `6`, the address an IPv6 leg uses) and names the family in its answer.

### Moving the leg by itself

A relay on **Auto** is watched for one thing: its leg is dead over the family in use (the leg check failed, or the relay's monitor kept failing) while the other family passes. Then the panel makes a **proposal** of the kind `relay_leg` (in the admin panel; `proposals_list` in MCP), which names both families and shows the evidence: what the leg in use said and what the other family said.

- **What counts as proof.** The other family must have a fresh passing probe, and for IPv6 the entry's agent must list `relay-forward/2`. A relay whose both families fail gets no proposal: there is nothing better to move to. While a relay is in trouble, the panel probes the other family every 30 minutes while it passes and less often (up to every 6 hours) while it does not; it never probes a relay that works.
- **Who decides.** The default mode is **suggest**: the proposal waits for the owner, who accepts or rejects it. Mode **auto** moves the leg by itself, but only after the proposal has two passing probes at least 30 minutes apart and the step-up confirmation of the automation mode; **off** makes no proposals. The mode is set in the automation settings per panel, node or relay; a relay's own **off** keeps the panel away from that relay.
- **Limits.** For one relay, at least an hour between two moves and at most 4 moves in 24 hours; a proposal that would break this waits or is closed.
- **After a move.** The entry builds the new forward, and the relay leaves the subscriptions until its new target passes a leg check and a path check. If the entry has not reported the new forward within 15 minutes, or the checks fail, the leg goes back to the family it came from and the proposal ends as failed with the reason. An applied move can be reverted from its proposal.
- **Back to IPv4 (optional).** A relay that moved to IPv6 stays there. With `leg_return` (off by default; set in the admin API, not in MCP) the panel also proposes the way back once the leg has stayed on IPv6 for 6 hours since its last change of family, IPv4 has passed three probes at least 30 minutes apart (it is probed every 30 minutes meanwhile) and IPv6 still passes.
- **What it leaves alone.** A TCP relay served by the bridge (`active_mode` `reverse`) has no kernel or userspace leg to move, so it gets no proposal. On the Cloudflare edition nothing runs the client-side checks the proof needs, so the panel almost never proposes there.

### Limits of an IPv6 leg

The kernel cannot rewrite a packet from IPv4 to IPv6, so the entry carries an IPv6 leg in userspace: its agent listens on the port on both families, opens a connection to the exit for each connection of a person (one session per client address for UDP) and passes the bytes on unchanged. Compared with the kernel forward:

- A restart or an update of the entry's agent cuts the connections the leg carries; apps reconnect by themselves. A kernel forward survives both.
- There are ceilings. On one node the leg takes at most a quarter of the agent's memory limit (`GOMEMLIMIT`): half of it for TCP connections at about 64 KiB each and half for UDP sessions at about 16 KiB each, never more than 8192 of either and never fewer than 512. The agent writes the numbers it chose to its journal when it starts (`relay_forward_ceilings`). One relay port holds at most 4096 of each (or the node's number, when that is smaller), and one client address (an IPv6 /64) at most an eighth of the port's smaller ceiling, between 64 and 512: 512 is enough for a mobile operator's NAT with many people behind one address and leaves the port to others; on a very small node, where an eighth would be under 64, one address may take more than an eighth so that one person's app still fits. Past a ceiling a new TCP connection is closed at once. An app without multiplexing opens many connections, so a busy relay reaches the port's ceiling sooner than its number of people suggests.
- Every byte goes through the agent, which costs the entry CPU and memory that the kernel forward does not. The traffic still crosses the entry twice, so its traffic limit and load count both directions.
- A TCP connection that moves nothing either way for 10 minutes is closed; the servers behind a relay keep an idle tunnel for 5 minutes, so a live tunnel is never cut. When one side ends its sending, the other side still gets everything that is left.
- A UDP session is established once the exit answered and the client sent again (the handshake of QUIC and of AmneziaWG). Until then it lives 30 seconds after its client's last datagram and 2 minutes at most; an established one lives 2 minutes without a datagram. When the table is full, the oldest session that is not established gives way to a new client; with none, an established session that exchanged nothing for more than a minute gives way (the longest keepalive of a client is 30 seconds), else the new client waits. A forged address that the exit answers (a QUIC version negotiation) can still make a session look established: the limit per address and the table's size bound what such a stream holds. UDP replies leave from the entry address the client sent to, so an entry with several addresses works, and the listener takes both families: an app that picks the entry's `AAAA` record reaches it too.

In the **reverse** way the same setting is the family of the hop the other way round: the exit dials the entry's bridge site at its address of that family, and the reverse reach check and its speed test probe that address. The bridge is one transport for a pair of nodes, so the relays of one entry and exit that may use it share one family: a change that would mix them is refused (`leg_conflict`; Auto counts as IPv4). To move such a pair to IPv6, set the method of all its relays but one to **Forwarding only**, set each relay to IPv6, then give them their method back.

IPv6 is filtered too, and its block lists change: an IPv6 leg is not a way around every block, check it before people depend on it. The relay row shows the family in use (“leg over IPv6”), and the row's chain shows whether the hop passes.

*Automation*

## With MCP

Admin tokens read and manage relays: `relays_list`, `relay_candidates` and `relay_check` read and test, `relay_plan` / `relay_apply` make, switch, move and delete (always with the owner's approval). Nothing shows a node's address. See [MCP](../reference/mcp.md).

Where to go next:

- [Reachability](../operations/reachability.md): the country check and the TSPU probe
- [Subscriptions](subscriptions.md): extra servers through a relay
- [Nodes](nodes.md): the entries of a node and the IPv6 entry

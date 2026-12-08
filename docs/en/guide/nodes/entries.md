---
title: "Ways in"
description: "Every way people reach a node: directly, through a CDN, through another node and over IPv6."
meta:
  Sees every way in: "the owner"
  Port check: "every six hours"
  IPv6 entry: "off until you turn it on"
---

- **One line.** The people and the country of the check on top, a branch for each way in under them, the node at the bottom.
- **A ring on each way.** Green: works and every network sees it. Half amber: part of the country does not see it. Red: down or blocked. Grey and hollow: off.
- **Another way in.** When people's network does not see the node, give them a way through another node or over IPv6.

*The Ways in tab*

## Ways in

This tab shows every way people reach the node as one "metro line". On top is a chip **People · Russia** (the country of the [country check](../../operations/reachability.md)), under it a vertical line with one branch per lane, and at the bottom the node itself. The lanes:

- **Direct**: the node's own address and the number of ports, with a line under it: "From Russia: all networks", "Dark on MTS, Tele2", "Does not open from Russia" or "From Russia: no data".
- **Through a CDN**: the node's VLESS profiles behind a CDN, if it has any, and their number. People connect to the CDN, not to the node, so the line under it says the country sees the CDN, not the node.
- **Through msk1**: one lane per entry node that relays this node, with the number of servers and a line saying whether people reach the entry on the networks where this node is dark ("msk1 is seen from MTS"). Only the owner sees these lanes.
- **IPv6 entry**: an extra server for people whose network blocks the node's IPv4 address; off until the owner turns it on (see [IPv6 entry](#ipv6-entry)). The lane is shown when the server has IPv6 or the entry is on. It reads "off", the entry's address when it is on, or "not available" with the reason under it. It opens the entry's card.
- **Add a way in…**: a dashed row, for the owner only. When Direct is dark on some networks it turns amber: "Dark on MTS — add a way around". With no other ways yet it says: "If people's network does not see this node, give them another way in: through another node or over IPv6."

On an **entry** node, below the line, the group **Reached through msk1** has one row per exit ("→ DE de1 · 2 servers"), then **Relay another node…** and a footer: relayed traffic crosses the server twice, so it counts twice in the server's traffic and load.

Each lane has a ring: green, works and every network sees it; half amber, works but part of the country does not see it; red, down or blocked; grey and hollow, off. A click on a lane opens its detail on the right; on a phone the list and the detail take turns, and **‹ All ways in** goes back. The open lane is kept in the address (`?tab=ways&way=direct`, `ipv6`, `via:<entry id>` or `out:<exit id>`), so a link or a reload opens it again; without it the first lane with a problem opens, else **Direct**. The arrow keys, **Home** and **End** walk the list. The old link `?tab=profiles#ports` opens **Ways in** → **Direct**.

*The node's own address*

## Direct

"People connect to 203.0.113.7." Under it come the [Ports](#ports) block, then **Is de1 seen from Russia**: the country check row and, when the block is partial, the breakdown by network. Buttons: **Check ports** and a link **Profiles ›**. With no profiles it says "No profiles: people have nothing to open." and offers **Add profile**. While the country check has nothing on the node it says "The country check has nothing on this node yet." and, for the owner, links **Sources on Reachability**.

**In subscriptions** (for the owner) lists the node's servers on its own address, with a switch each. Off, people do not get the server at the node's address, while it keeps running: its servers through other nodes and over IPv6 stay, and relays forward to it as before. Use it when people should reach a node only through another node, say a node abroad that people reach through an entry in Russia. When turning one off would leave people no way to the server (no working relay, no IPv6 entry, or AmneziaWG, which cannot go through another node yet), the panel asks first and says why. When every server is off, the lane reads **Not in subscriptions**. The **Through a CDN** lane has the same switches for the profiles behind a CDN.

*The check*

## Ports

The **Ports** block sits in the **Direct** lane of the **Ways in** tab (it used to be on the **Profiles** tab). **Check ports** runs two checks from one connected fleet node (or the panel host when available): UDP delivery and TCP reach. Each row shows the port, the verdict, when and from where it was checked, and the profile that listens there.

**UDP.** The check sends probe packets from one connected fleet node (or the panel host when available) to this node and asks its agent how many arrived. It checks delivery from that sender's network path. A passing result does not prove that every client can reach the port, and a failure can depend on the sender, route or source-dependent filtering.

When a port loses packets, the panel sends again at once from a second node on the other side: a node outside the CIS when the first was in it (Russia, Belarus, Kazakhstan, Kyrgyzstan, Armenia, Azerbaijan, Tajikistan, Uzbekistan, Moldova, Turkmenistan), one inside when it was not, then another provider or country. The row shows both measurements, "from minsk1 118/150 · from de1 150/150", and who is at fault:

- **Lost from both sides**: the node's port loses packets. The port counts as lossy and raises `port_lossy`.
- **Lost from one side only**: the loss is on the way from that sender, not on this node. The port counts as fine; the sender gets the alert `path_lossy` and is asked last for the next 24 hours, so one weak path does not colour every check. When the ports that sender lost got nothing at all (at most 1 %) while its other ports arrived whole (often only 443), the path is **filtered** rather than lossy, typically the hoster's DDoS protection against data-centre traffic; the alert, the event and a line under the UDP rows say so. The node is fine and people on home networks usually connect, but port checks (and a relay) from that sender cannot pass.

If both senders get at least 95% of UDP 443 but at most 1% on every other tested port, Mistgate marks the node as filtered from check senders. It stops recruiting senders and confirmation runs, rechecks it at most once a day with a sender already used, and clears the mark after a clean run. A panel protocol probe through that inbound that passed after a port check, or at most 15 minutes before it, suppresses `port_lossy` for it. Such a row reads **Test blocked** in amber instead of the loss, with a line naming the protocol whose check passes, and the **Direct** lane counts the port as working. A node with the mark gets a line under the UDP rows in place of the sender's: its hoster lets only UDP 443 through from our nodes, so port checks say little there.

A port is also lossy when it delivered clearly less than the other ports of the same run (the median port), by more than 4 % of the packets and more than the usual spread on a path that loses a little everywhere.

**TCP.** The check opens a real connection to each TCP port the node should answer and asks whether it reached Mistgate itself, not another server in front of it. Port 80 is checked when the node has an ACME certificate name: the agent arms a one-time token and the sender requests it the way Let's Encrypt does. The Hysteria2 site port and each VLESS TCP port get a TLS handshake for the expected name. A VLESS profile that fronts another site's REALITY target is judged by that target's certificate.

| Verdict | Meaning |
|:--|:--|
| **Reaches Mistgate** | The connection got to Mistgate on this node. |
| **Another server answers** | Something else answered: a provider filter that replies, a proxy or a web server in front of the node. |
| **Held by another program on the node** | Port 80 only: another program on the node already listens there, so Mistgate cannot answer on it. |
| **Closed** | The connection was refused. |
| **No answer (filtered)** | The connection timed out, which usually means a firewall that drops it. |

A row with **Not checked** and a short reason could not be probed (the agent is too old, the sender has no route to the node, another check is running, or it failed). When no sender can probe at all, the last stored result stays. A sender on the node's own host proves nothing about the provider's filter, so the panel says so and saves nothing.

Under the rows, one line says whether the node's Let's Encrypt certificates renew:

- **Port 80 is open**: they renew over port 80.
- **Port 80 is closed, but TCP 443 answers Let's Encrypt**: they renew over TLS on 443. This needs a listener that answers on 443, such as the Hysteria2 site or a VLESS profile whose REALITY target is **This node's site**.
- **Port 80 is closed and TCP 443 does not answer Let's Encrypt**: the certificates will stop renewing. The line names the VLESS profile that holds 443 with another site, if there is one. Open TCP 80 at the provider, move VLESS to 8443, or make its REALITY target **This node's site**.

There is no line for a node without an ACME certificate name, or when port 80 could not be probed. The same port 80 result decides the certificate sentence in the warning you get when a VLESS profile pauses a Hysteria2 site: [VLESS and Hysteria2 on one node](../vless-and-hysteria2.md).

On VPS installations, the panel repeats the check every six hours for each online node with the `udpcheck` capability and an enabled inbound. It immediately confirms a lossy or broken result with one more check; the alert follows the latest verdict. The TCP rows are refreshed by the same scheduled run; they raise no alert of their own.

*Relay*

## Through another node

The lane **Through msk1** says: "People connect to msk1; it passes their traffic to de1 unchanged. The keys stay the same." The block **Servers** holds the relay rows: the profile, the port on the entry, where it forwards to, the state, the two checks (see [Relays](../relays.md#how-it-works)), the buttons **Turn on**, **Turn off**, **Check now** and **Remove**, and the supervision line ([Supervision](../relays.md#supervision)). Next comes **Is msk1 seen from Russia**. Buttons: **Check all**, **Add server…** and a link **Open msk1 ›**.

On the entry node the lane **→ de1** is the same: the relay rows for that exit, **Check all**, **Add server…** and **Open de1 ›**.

*A spare address*

## IPv6 entry

"An extra way in for people whose network blocks this node's IPv4 address. Not the same as the IPv6 exit for people's traffic." (see [Exit](page.md#exit)).

**What it does.** With the entry on, every person who may use the node gets one more server, "<name> · IPv6", next to each server of the node, in the list their app shows ("🇩🇪 DE · Hysteria2 · IPv6"). It connects to one of the server's own IPv6 addresses (by default the one the server uses for its outbound IPv6) and is otherwise the same server: the TLS name stays the node's domain, REALITY keeps its target and keys, a self-signed certificate keeps its pin, and the person's credentials do not change. Apps without IPv6 skip it. The main address, its DNS records and the certificates are not touched. People get the new servers at the next refresh of their subscription (every 12 hours by default, see [Subscriptions](../subscriptions.md)). The servers of a [relay](../relays.md) stay as they are and are not doubled for IPv6: the order is the node's server, its IPv6 server, then the relay's servers.

**What it does not cover.** A server that people reach through a CDN (they connect to the CDN's address), a server whose certificate is issued for the node's IPv4 address, and the static AmneziaWG keys (`.conf` file and `vpn://` key): a key keeps the address it was issued with and does not update, so changing it would break it without a word. The Mihomo proxies of AmneziaWG refresh with the subscription and do get the IPv6 server (see [AmneziaWG](../amneziawg.md#amneziawg-through-the-subscription)). AmneziaWG over IPv6 carries 20 bytes more of header per packet: a profile whose MTU is set tight for IPv4 may fragment there; the default of 1420 leaves room.

**Who gets it.** Everyone who may use the node. The panel does not know the network of a person, and an app without IPv6 simply does not choose the server, so there is nothing to choose for.

**When it is available.** The panel needs the node's [Doctor](page.md#doctor) to report a working IPv6 uplink. When it cannot be turned on, the panel says why (on the card and, in MCP, in `node_get`): `no_ipv6` (the server has no global IPv6 address), `ipv6_broken` (it has one, but outbound IPv6 does not work at the hoster, so no connection would come in either), `agent_old` (IPv6 works, but the node agent does not list the server's stable addresses: update it), `not_checked` (the doctor has not reported yet) or `main_is_ipv6` (the node's address is an IPv6 address already). The address is one of those the doctor lists for the server's uplink, by default the one it uses for outbound IPv6 when that is one of them (a temporary address never is); there is no free text, because an address the host does not hold fails the check anyway.

**Turning it on is checked first.** The panel sends the same packets as **Check ports** to the IPv6 address, from outside: UDP datagrams to each of the node's UDP servers (counted at the node) and a TLS handshake to each of its TCP servers, where the node's own certificate, pin or REALITY chain proves that it is this node that answered. Servers that get no IPv6 server (behind a CDN, or with a certificate for the IPv4 address) are left out, and so is port 80: Let's Encrypt validates the main name over IPv4. The sender is another node of the fleet whose IPv6 works (two at most, in the order of **Check ports**); the panel sends itself only when no node can and it has IPv6 of its own and is not on the node's host. Only when neither another node nor the panel can send at all, Globalping (when it is on) connects to one TLS port from two probes anywhere: that shows that the address answers a connection, not that it is this node, and the result says *verified by Globalping*. When nobody can check, the entry is not turned on (`no_ipv6_verifier`): an address nobody could test is never passed. A sender that cannot run its part fails the check too, and so does a part that nobody can check while the other one could be. A passing check that is less than 10 minutes old is used; otherwise turning the entry on runs one. A port that does not answer as the node's own fails the check and nothing changes. The check writes nothing to the **Ports** results of the main address.

**Turning it off** takes the servers out of the next subscription; people connected through one pick another server. It always works, also when the node's IPv6 has broken.

**Alerts.** While the entry is on, the IPv6 rounds of Globalping measure the entry's address, and a block over IPv6 raises an alert of its own for the node, from the rounds since the entry was turned on (see [IPv6](../../operations/reachability.md#ipv6)); without the entry IPv6 is information only.

**The card.** The lane opens the card **IPv6 entry** on the node's **Ways in** tab, with the subtitle above. It has these states:

- **Off.** "Off. Subscriptions connect to {address} only." with the button **Add IPv6 entry…**. Under it, when the country check knows, one of two lines: "IPv4 is blocked from Russia, IPv6 gets through." or "IPv4 is not blocked from Russia now: this would be a spare way in."
- **The dialog.** "IPv6 entry on de1": "People get one more server, “de1 · IPv6”, next to each of this node's servers. Apps without IPv6 skip it; nothing changes for the main address." Below it is a list of the node's uplink addresses to choose from; the one the server sends from is chosen first and marked "(the server's address)". On a node with AmneziaWG the dialog adds: "Static AmneziaWG keys (.conf, vpn://) get no IPv6 server: they keep connecting to {address}." **Only check** checks the address and changes nothing. **Check and turn on** uses a passing check that is less than 10 minutes old, or runs one first ("Checking {addr} from outside…", about 15 seconds). A failed check changes nothing.
- **A failed check.** "{addr} is not reachable from outside: tcp/443 no answer (filtered). Nothing changed.", with the verdict of every port as a small chip. When nothing could check it: "{addr} was not checked." and the reason, for example "Nothing can check this address: no other node has working IPv6, and Globalping is off or could not test it."
- **On.** "On: {addr}. Checked {ago} from {sender}. Subscriptions show “de1 · IPv6”." When only Globalping could check it, the card adds: "Only Globalping could check it: a connection to the address opened, which shows it answers, not that this node answers." **Turn off** asks first: "“de1 · IPv6” leaves the subscriptions; apps drop it at their next refresh." If the server's IPv6 stops working while the entry is on, the lane shows Down and the card asks to turn the entry off.
- **Not available.** There is no button; the card shows the reason: the server has no IPv6, IPv6 is broken at the hoster, "Update the node agent to use an IPv6 entry.", "The main address is already IPv6." or the doctor has not reported yet.

The last check, passed or failed, stays on the card, so the result of **Only check** is still there after a reload.

Only the owner can check, turn on and turn off the entry; a helper and a read-only admin see the state without buttons. The API refuses tokens. The same can be done through MCP: `node_ipv6_check` (a read), and `node_ipv6_plan` / `node_ipv6_apply`, which wait for the owner's approval ([MCP](../../reference/mcp.md)). The audit log records `node.ipv6_check` and `node.ipv6_entry` (on or off, with the address).

*The wizard*

## Add a way in

For the owner. **Add a way in…** (and **Make reachable from Russia…** when no way works) opens the wizard "Make reachable from Russia" (`?tab=ways&add=1`; `add=via:<entry>` opens it at the servers of that entry):

1. **Node.** The node is chosen already, as the wizard opens from the node's page, with what is the matter with it: "no way", "partly" or "there is a way, adding a spare one". **Back** from step 2 leads here.
2. **Entry.** "Through which node should people go to de1": each node with its flag. **Fits** marks one that people see on the networks where de1 is dark. Under it what is known: seen from Russia, whether it reaches de1 (the TSPU probe), a bridge where only that is possible, the load now and how many nodes it carries. The first is chosen. A node that already passes servers of this node is not offered again; when none is left the wizard says "All the entries are already used for de1".
3. **What people get.** The servers of de1 that go through the entry, each ticked. The ones that cannot go say why (a CDN, a UDP server over a bridge, already on). Under them: how many people get "DE · via RU", that the old ways stay, how many AmneziaVPN devices need a new config, and that the entry sees addresses and volumes, not the content. **Check and turn on** starts the run.
4. **Done.** The run server by server with a count, a bar and **Stop**; then the result for de1 ("de1 is reachable through msk1", "partly: 2 of 3" or "did not work out") and, when something did not come up, **Another entry…**; a server refused for its port has **Take 8444**. With the reveal animation on, the end of a run plays a wave across the window.

The run belongs to the page, not to the window. Close the window and it goes on: a strip over the ways shows "Turning on relays through msk1 · 2 of 5" with **Open** and **Stop**, and a toast says how it ended. A run that was cut short (the tab was closed, the panel restarted) leaves relays that were made and checked but are off, so people were given nothing; the strip then says "Not finished: 2 relays through msk1 were made but not turned on." with **Finish it**. The wizard opens at the servers with those ticked, and nothing is made twice. The entry's page has the strip too, with a link to the exit's page.

The IPv6 entry has its own card (see above) with **Add IPv6 entry…**.

The mechanism is still called a **relay** in the dialogs and in [Relays](../relays.md); "way in" is what you look for on the node's page.

*Roles*

## Who sees what

The owner sees every lane. A helper and a read-only admin see **Direct** and **IPv6 entry**, read-only: no relay lanes and no **Add a way in…**.

*Next*

## Next steps

- [Relays through an entry node](../relays.md): how a way in through another node works
- [Reachability](../../operations/reachability.md): where "is the node seen from Russia" comes from
- [A node's page](page.md): the other tabs

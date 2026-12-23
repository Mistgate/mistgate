---
title: DNS tunnel
description: "The DNS tunnel profile: an emergency channel for networks where only DNS gets out, such as a mobile network in allow-list mode. What it is and is not, what it needs (a domain of its own, port 53), the two records to add at the registrar, the check, the settings, who receives it, and what is not built yet."
meta:
  Status: "experimental"
  Port: "UDP and TCP 53, fixed"
  Apps: "the Mistgate app only"
---

- **Where only DNS gets out.** The tunnel carries a device's connections inside ordinary DNS queries. The resolvers of the person's own network deliver them to the node.
- **An emergency channel.** It is slow, and it is meant for the moments when nothing else connects, not for every day.
- **A domain of its own.** Each node answers one zone under a domain you own. You delegate the zone to the node with two records at the registrar; the panel shows them and checks them.

The DNS tunnel is for the case where a network lets nothing out but DNS: a mobile network in allow-list mode, a hotel or airport network that answers DNS before you pay. The device does not connect to the node at all. It asks DNS questions about names in the node's zone, the resolvers of its network pass those questions on to the node as the zone's name server, and the node answers. The connections ride inside those questions and answers. The node's engine is a fork of MasterDnsVPN inside the node agent. This page lists what the tunnel needs, how the zone is delegated, and the settings; how a profile is made and put on nodes is on [Profiles](profiles.md).

> **Note:** The DNS tunnel is **experimental**. It has not been measured in Russia yet, and **the Mistgate app has not been tried against a live server yet**: it supports the tunnel since version 0.1.12 for Windows. The panel marks the protocol as experimental wherever you pick it. It is not available in the Cloudflare edition.

*Honest about the limits*

## What it is, and what it is not

It is a way out for TCP connections and DNS lookups from a network where every other way is closed. What it does not do:

- **It is not fast.** Every piece of traffic is a DNS question and its answer, small and passed through other people's resolvers. Messages and light pages are what it is for; video is not.
- **It is not a replacement for your other servers.** Keep Hysteria2, VLESS and AmneziaWG as the everyday ways to connect; the app keeps the DNS tunnel out of its automatic choice and shows it apart.
- **It carries no UDP.** Only TCP connections and DNS lookups go through it. Calls and games that need UDP do not.
- **It does not hide from a careful observer.** Many long, random-looking names under one zone are easy to tell from ordinary lookups. A network that counts such queries can slow the tunnel down or cut it off.
- **It needs the person's resolvers to reach the internet.** In allow-list mode the operator's own resolvers usually still answer for any name; if they do not, the tunnel does not work either.

*Requirements*

## What it needs

- **A domain of your own, separate from the panel's.** A cheap one that is not your brand is best: the tunnel's zones sit under it, and a domain that carries a DNS tunnel may end up on lists. The panel refuses its own domain and any domain that holds it (`panel_domain`): a mistake in the records there would take the panel off the air.
- **Access to the domain's DNS records at your registrar** or DNS host, to add two records per node.
- **Port 53, UDP and TCP, free on the node.** The port is fixed: resolvers ask port 53 and nothing else. The engine listens on each public IPv4 address of the node, not on every address, so the `systemd-resolved` stub on `127.0.0.53` does not get in the way. Another DNS server listening on the node's public address does.
- **An IPv4 address on the node.** The name server record points at the node's IPv4 address. A node reached by a name with no IPv4 address has nothing to put in it.
- **An agent with the DNS tunnel engine.** The panel sends the server only to an agent that has it; on an older agent the server shows as not started until the node is updated ([Updates](../operations/updates.md)).

*Reference*

## Settings

The editor shows the domain under **Basics** and the rest under **Advanced**. The domain is critical: changing it moves every zone, and the records have to be added again.

| Setting | Default | Critical | What it does |
|:--|:--|:--|:--|
| **Domain** | empty | yes | The domain the zones go under, such as `t.example.net`. Up to 134 characters. A profile cannot be saved without it. |
| **Exit** | Direct | yes | **Direct** or **WARP**: how the node reaches the sites people open ([WARP](warp.md)). |
| **Sessions per node** | 64 | no | How many devices may be connected to one node at the same time, 1 to 255. |
| **Resolvers for the app** | `system`, `77.88.8.8`, `77.88.8.1` | no | Where the app sends its queries, best first: `system` is the resolver of the person's network, or an IPv4 address of a public resolver. Up to 24. |

The resolvers belong to the person's network, not to a node, so the app gets them once for all servers and keeps them for a day. In allow-list mode the network's own resolver (`system`) is usually the one that still works; a public resolver comes after it for the networks where it does not.

*Four steps*

## Add a profile

1. Open **Profiles** and press **New profile**. Pick the task **When only the whitelist opens · DNS tunnel** (it says it is experimental). The form opens with a warning about what the channel is.
2. Enter the **Domain**. The form checks it as you type: it must be a domain, not an address, and not the panel's own.
3. Give the profile a name, put it on nodes, and add it to a group.
4. **Create profile**. Then add the records for each node (next section).

*At the registrar*

## The records for the registrar

Each server gets a zone of its own: a random label of six characters in front of your domain, for example `k3x9ab.t.example.net`. The label is made once, when the profile is put on the node, and does not change. To make the node the answer for its zone, add two records at the registrar of your domain:

| Type | Name | Value |
|:--|:--|:--|
| `NS` | `k3x9ab.t.example.net` | `ns-k3x9ab.t.example.net` |
| `A` | `ns-k3x9ab.t.example.net` | the node's IPv4 address |

The name server sits beside the zone, not inside it, so no glue record is needed. Do not add an `AAAA` record for the name server: the node does not answer on IPv6. No `DS` record is needed either.

The panel shows these records for every server, with the exact names and the node's address and a copy button for each name and value:

- on the profile, on the **Servers** tab, a card **DNS records** for each node;
- on the node, on its **Profiles** tab, under the server.

Under the domain field of the profile, **Records for the registrar** leads to them.

*Did it work*

## Check the records

**Check** on the card looks the records up through public resolvers (1.1.1.1 and 8.8.8.8, not the panel's own) and then asks the zone a question only this node can answer, to be sure the queries really reach it. It takes a few seconds and changes nothing. What the card can say:

| The card says | What it means | What to do |
|:--|:--|:--|
| Both found, the node answers for its zone | The zone is delegated and the node answered | Nothing |
| Found 1 of 2, or 0 of 2 | A record is missing or has another value; the card shows what it found now | Fix the record and **Check again** |
| Not visible yet | The records are new | Wait: a change can take up to an hour to reach every resolver |
| This zone already leads to another server | Another server of this panel holds this zone or its name server; the card names the node | Fix the `NS` record so it points at this server's name server |
| The server name also has an AAAA record | The name server also has an IPv6 address | Remove the `AAAA` record |
| A test query did not reach this node | The records are right, but the question went elsewhere | An old answer may still be cached (up to an hour); otherwise check that port 53 is open on the node and nothing else answers on it |
| The public DNS servers did not answer | A lookup failed, nothing is known | Try again in a minute |
| The node's key has not arrived yet | The node has not reported its tunnel key | It usually comes a minute after the server starts; if not, check that the node is online and up to date. Until then the app does not get this server |
| The node has no IPv4 address | The node is reached by a name with no IPv4 address, so there is nothing for the `A` record | Reach the node by an IPv4 address |

The result is not kept: after a reload the card shows the records as not checked until you press **Check** again. The same check is in MCP as `dnstunnel_records` ([Read tools](../reference/mcp/read.md)).

*The switch*

## Who receives it

Only the **Mistgate app** receives the DNS tunnel, on Windows, since version 0.1.12. No link format has a place for it: Happ, kl!ck, AmneziaVPN, Mihomo and sing-box get nothing, and the person's page does not show it. The profile page lists this in its **Apps** card.

A person gets the tunnel when all of these hold:

- their **Mistgate app** switch is on ([Users and groups](users-and-groups.md));
- a group of theirs carries the profile on a node they may use;
- the node has reported its tunnel key.

Each device of the person gets its own key the first time its app asks for the tunnel. Turning the Mistgate switch off refuses new connections and gives the devices already connected no servers; their keys are kept.

*The rest*

## Relays, IPv6 and ports

- **No relays.** A relay cannot pass the DNS tunnel on: the queries come to the node from resolvers, through the zone's name server record, not to a port a relay could forward.
- **No IPv6.** The name server is the node's IPv4 address.
- **The port cannot be changed.** On the node, the port and domain of a DNS tunnel server are not offered for editing; the panel refuses them anyway.

*Known gaps*

## What is not built yet

- **The app.** Only the Mistgate app for Windows supports the tunnel, since version 0.1.12, and it has not been tried against a live server yet.
- **A measurement in Russia.** The channel has been tested on the bench, not on Russian mobile networks in allow-list mode.
- **A stored check.** The panel does not keep the last check, so the profile list cannot show that a node's records are missing.
- **The Cloudflare edition.** The DNS tunnel is not offered there.

Where to go next:

- [Profiles](profiles.md): how a profile is made and put on nodes
- [Client apps](client-apps.md): what each app receives
- [Reachability](../operations/reachability.md): what the panel knows about blocks in your people's networks

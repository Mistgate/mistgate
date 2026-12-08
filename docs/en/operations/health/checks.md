---
title: Client-eye checks
description: For every profile on a node the panel opens a tunnel with a built-in client and asks two pages through it.
meta:
  Interval: 5 minutes per profile
  Alert: after two failed rounds in a row
  From: the panel server
---

- **Like a real client.** The same protocol, the same obfuscation and the same certificate rules as the user's app.
- **Two pages through the tunnel.** The first proves the tunnel carries traffic, the second shows where it leaves for the internet.
- **Three numbers.** Response, connection and time from scratch. All are measured on the panel server, not on the person's device.

![The client-eye checks table: nodes against protocols with the delay through each tunnel, and a failing node opened to show why](../../../images/readme/health-dark-en.webp)

*Device*

## How a check works

For every profile on a node the panel opens a tunnel with a built-in client and, through that tunnel, requests two pages (an MTProto profile is the exception: see [MTProto](#mtproto)):

| Request | What it proves |
|---|---|
| `https://www.gstatic.com/generate_204` | The tunnel carries traffic. Must answer 204. The panel then asks for it once more over the same connection; the times are explained below. |
| `https://www.cloudflare.com/cdn-cgi/trace` | Where the traffic leaves: the exit IP and its country. |

The host names are resolved by the node, not by the panel, so a broken resolver on the node shows up as a failed check.

A result is one of:

- **OK**: both pages answered.
- **Degraded**: the tunnel works but one of the two pages did not answer. The number is shown in the warning colour. A degraded result never opens an alert by itself.
- **Failed**: the tunnel did not come up, or neither page answered.

The client depends on the protocol:

##### Hysteria2

The official Hysteria2 client, running inside the panel. It dials the node's address and the profile's own port (not the port-hopping range, so a blocked hop range is not seen). It uses the profile's obfuscation (Salamander or Gecko) and the certificate rules of a real client: a self-signed certificate is pinned to the fingerprint the node reported, any other is checked against the profile's **Domain (SNI)**.

##### AmneziaWG

amneziawg-go inside the panel process on a user-space network stack: no network interface, no root, nothing added to the panel server's routes. It uses the same configuration a real device gets. Every round is a fresh device, so every round also tests the handshake. A node does not answer an unknown peer or a packet with the wrong obfuscation, so a missing handshake and a blocked UDP port look the same: both are reported as a timeout.

##### VLESS

Each attempt runs xray-core in a short-lived helper process and uses the same resolved client parameters as the subscription link. REALITY checks server authentication; TLS verifies the certificate chain for the profile's server name. A profile with a CDN override is dialed at the CDN host and port, using that host for SNI and HTTP Host; without a CDN, the check dials the node address and inbound port. TLS verification stays enabled for the CDN certificate, so a self-signed origin certificate behind the CDN is not presented to the panel. The check covers REALITY over TCP Vision or XHTTP, and TLS over XHTTP or WebSocket. A failed CDN path is reported as a `via_cdn` check failure with the CDN host; CDN inbounds do not count toward the node's critical all-checks-failed alert. Fleet keeps the inbound pending until the connected node reports its required capability: `vless/1`, `vless-self/1` (the node's own site) or `vless-target/1` (a site chosen on the node) for REALITY, and `vless-tls/1` for TLS. No client-eye check runs while the inbound is pending.

##### MTProto

A Fake TLS client of the panel's own, which asks Telegram instead of the two pages. See [MTProto](#mtproto).

---

A protocol without a test client is shown as **not checked**.

The check uses a hidden system account on each profile of each node: it belongs to no user and no device, and it never appears in user lists, subscriptions, quotas or the MCP tools. VLESS uses an ordinary stable UUID credential for this account. On a Hysteria2 profile the node limits it to 2 Mbit/s. On an AmneziaWG profile it takes one address of the profile's client network.

> **Note:** The checks run from the panel's server. A green check proves that a client on the panel's network gets through the node. It cannot see blocking that happens only on your users' networks.

*Schedule*

## Schedule

| What | Value |
|---|---|
| Interval for each profile on a node | 5 minutes. Each profile has a fixed offset inside the interval plus up to 10 s of jitter, so the rounds are spread out. There is no setting for it in the admin. |
| A round | One attempt and, if it failed, one retry 15 s later. The outcome of the round is the last attempt. |
| Time limits | 8 s for the handshake, 10 s for each page, 25 s for the whole attempt. |
| While a profile fails | A round every 60 s, for a fast confirmation and a fast recovery. |
| Rounds at the same time | 4. |
| A new profile | Checked for the first time within 30 s. |
| **Check now** | Starts a round at once for the whole fleet (Health → Checks) or for one node (**Check this node now**). One round per profile per 30 s; a second click earlier says "Checked a moment ago". |

*Health → Checks*

## Reading the matrix

```tour
Health [Check now] (4)
[Alerts] [People] [Checks]* (1) [Doctor]

Node | Hysteria2 | VLESS | From Russia
(3) de1 | 84 ms (2) | 91 ms | ✓
nl1 | 77 ms | 102 ms | ✓
```

1. **The Checks tab.** Rows are nodes, columns are profiles. The last column is the verdict from the country.
2. **A cell.** The response time in milliseconds, median of the last hour, or a state.
3. **A node's row.** One row per node, its profiles side by side.
4. **Check now.** Starts a round at once for the whole fleet. One round per profile per 30 seconds.

**Health → Checks** is a table of nodes (rows) by profiles (columns). A cell shows the response time in milliseconds or a state:

| Cell | Meaning |
|---|---|
| `123 ms` | The last round passed. The number is the response time, median of the last hour. |
| `2.6 s` with a clock, under the number | Connecting took 2 s or more, median of the last hour. The tunnel works, so the colour stays calm. |
| ✕ fails | The profile fails the check. |
| ✕ not started | The node could not start the profile. |
| off | You switched the profile off on this node. |
| no link | The node is offline. |
| not checked | The panel has no test client for this protocol. |
| starting | The profile is starting. |
| upd. | The node is updating its agent. |
| … | No result yet: the first round comes within a few minutes. |
| — | The profile is not deployed on this node. |

Only "fails" counts as a failure. The other states are skipped rounds: they are not stored and do not touch the failure streak.

Click a cell to see the last 24 hours in half-hour bars as tall as the time from scratch (red where a round failed), the exit IP and **Failed in a row**. An alert opens after two failed rounds in a row.

When a round fails, the cell says why:

| Code | What the admin says |
|---|---|
| `timeout` | No handshake: the UDP traffic probably does not arrive |
| `auth` | The node refused the panel's check account |
| `tls` | Certificate or domain does not match |
| `refused` | Connection refused: nothing listens on the port |
| `exit_unreachable` | The tunnel works, but the node's exit to the internet does not |
| `http_status` | The test sites answer with an error |

*Numbers*

## What the numbers mean

All three numbers are measured on the panel's server, not on a person's device.

| Number | What it is |
|---|---|
| Response | The number in the cell. Right after the first answer, the panel asks for `generate_204` once more over the same connection: the time of a request while the tunnel is up, which is what a person feels. The cell shows the median of the last hour; until there is one, the last round, then the time from scratch. |
| Connect | From the start of the round until the tunnel carries its first connection: the Hysteria2 or AmneziaWG handshake, or VLESS with its TCP and REALITY or TLS. Median of the last hour. From 2 s on, the cell gets a second line with a clock. |
| From scratch | From the start of the round to the first byte of the first answer: the handshake, a fresh TLS connection to the test site through the tunnel, and the request. The 24 h bars show this number. Older panels showed it in the cell. |

Hover a cell, or move to it with Tab, to see the response and connect medians of the hour, the last round with its time, response and connect, and the passed and failed rounds of the last 24 hours. On the node page, the rows of **Client-eye checks** show the same.

*Protocol*

## MTProto

A Telegram proxy is not a general tunnel, so its check asks Telegram instead of the two pages above. Each attempt, with the profile's hidden check key:

1. connects over TCP to the profile's port on the node;
2. completes the Fake TLS handshake with the profile's name, as Telegram does, and checks the node's answer;
3. opens the obfuscated2 stream to Telegram's data centre 2 through the proxy, sends a first request (`req_pq_multi`) and checks that a valid `resPQ` answer comes back.

It proves that the node accepts a client with a valid key, reaches Telegram, and that Telegram answers through the proxy. The cell shows the time of the whole attempt; there is no exit IP. It does not prove that a network inside a country that blocks MTProto lets the traffic through. The failures use the same codes:

| Code | What it means for MTProto |
|---|---|
| `refused` | The TCP connection failed: nothing listens on the port, or a firewall is in the way |
| `timeout` | A step did not answer in time: the connection, the Fake TLS handshake or Telegram's data centre |
| `auth` | The node did not accept the check key and answered with its fallback site: the profile was just changed and the node has not applied it, or the node's clock is off |
| `tls` | The answer to the Fake TLS hello was not a valid ServerHello |
| `exit_unreachable` | The proxy accepted the client, but Telegram's data centre did not answer: the node cannot reach Telegram's addresses (a hoster filter, a route) |

*Panel network*

## When the panel's server loses UDP

Some hosters drop bursts of UDP. A Hysteria2 or AmneziaWG check from the panel's server then pays for every lost packet with a retry timer: a second or more for QUIC and for TCP inside an AmneziaWG tunnel, 5 s for a WireGuard handshake. When these checks take a second or more longer than VLESS to the same nodes, the panel's network is the cause, not the nodes.

The Hysteria2 check also counts the packets lost both ways. On the way to the node, its own QUIC client counts what it sent and declared lost in each round, the handshake included, and the same over the last hour (MCP `checks_results`: `udp_sent`, `udp_lost`, `udp_sent_hour`, `udp_lost_hour`). On the way back, the node counts what it sent to the check and lost, under the check's own key (`node_sent_hour`, `node_lost_hour`; nodes flush these every 10 minutes). A packet still in flight when QUIC drops its handshake keys is never declared lost, so a loss in the very first exchange can go uncounted.

The panel then says so above the matrix, names the nodes, and gives the share of slow UDP rounds and the Hysteria2 packets lost on the way to the nodes and on the way back. It shows the notice when, over the last hour:

- at least 20% of a node's Hysteria2 and AmneziaWG rounds (and at least 3 of them) took 600 ms or more longer than the median of the VLESS rounds to the same node, from the start of the dial to the first answer;
- under 5% of the VLESS rounds took 2 s or more to connect (otherwise the panel's whole network is slow, not only UDP);
- a node without a VLESS profile counts when its UDP rounds took 2 s or more to connect, and only together with another such node.

People are not affected: they connect to the nodes directly. The checks still pass, and no alert opens because of it. If the notice keeps coming back, ask the hoster of the panel's server about UDP filtering or rate limits, or move the panel to another server.

*Verdict*

## What green means

A green cell means that, within the last few minutes, a client from the panel's network completed the handshake with this profile on this node and reached two well-known sites through the node's exit. It does not prove that the port-hopping range works, that your users' networks let the traffic through, or that every app handles the profile.

*Next*

## Next steps

- [Node doctor](doctor.md): 23 checks of the host and one-click fixes.
- [Alerts](alerts.md): How they open, close and get muted.
- [Troubleshooting](../troubleshooting.md): What to do when a check fails.

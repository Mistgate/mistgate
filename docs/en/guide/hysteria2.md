---
title: Hysteria2
seoTitle: "Hysteria2 server panel: users, ports, certificates — Mistgate"
description: Every Hysteria2 setting in the profile editor, how the node handles the traffic, and what the apps receive and need.
meta:
  Transport: "UDP, port 443 by default"
  Apps: "Happ, Clash Verge, FlClash and others on the mihomo core"
  Formats: "link list and Mihomo YAML"
---

- **One link.** From it the app gets every Hysteria2 server of the person's group.
- **A token of their own.** Each person has a secret token; the node only knows its hash.
- **UDP must get through.** To the port, and to the hop range if there is one. If the hoster cuts UDP, the node turns **No traffic**.
- **Critical settings.** They break the servers people already have until their app updates the subscription; the editor asks before it saves them.

Hysteria2 is a QUIC-based protocol over UDP. In Mistgate it is the protocol of the subscription apps: a person adds one link and gets every Hysteria2 server of their group. Each person has a secret token of their own; the node only knows its hash. This page lists the settings of a Hysteria2 profile and what they do; how a profile is made and put on nodes is on [Profiles](profiles.md).

*Reference*

## Settings

The editor groups the settings into **Basics**, **Obfuscation** and **Advanced**. Critical settings break the servers people already have until their app updates the subscription; the editor asks before it saves them (see [Profiles](profiles.md)).

```tour
Profiles · Hysteria2 (1) [Save]* (4)

Basics
(2) Certificate [Let's Encrypt]* [Self-signed (pinned)]

Obfuscation
(3) Obfuscation [None] [Salamander]* [Gecko (experimental)]
```

1. **Open the profile.** Profiles → the profile. Its settings are grouped.
2. **Choose the certificate.** Let's Encrypt needs a domain and ports 80 and 443 reachable. A self-signed certificate works on an IP too.
3. **Change the obfuscation.** Critical fields are marked: they break the servers people already have until their app updates the subscription.
4. **Save.** The editor asks before it saves critical settings.

| Setting | Default | Critical | What it does |
|:--|:--|:--|:--|
| **Port** | 443 | yes | The UDP port the node listens on. A node can use another one for itself. |
| **Port hopping** | off (0 and 0) | yes | A UDP range the node forwards to the port. See below. |
| **Domain (SNI)** | empty | yes | The server name in the certificate, the one the app sees. Empty: the node address. |
| **Certificate** | Let's Encrypt | yes | **Let's Encrypt** or **Self-signed (pinned)**. See [Profiles](profiles.md). |
| **Obfuscation** | Salamander | yes | **None**, **Salamander** or **Gecko (experimental)**. |
| **Obfuscation password** | generated | yes | 8–128 characters, the same on the node and in the app. |
| **Masquerade** | Built-in site | no | What the node answers to anything that is not a Hysteria2 client: **Built-in site** or **Nothing (404)**. |
| **Ignore the client-declared speed (always BBR)** | on | no | See "Speed and fairness". |
| **BBR profile** | Standard | no | **Standard**, **Conservative** or **Aggressive**. |
| **Upload ceiling** | 0 (unlimited) | no | Mbit/s, up to 100000: how fast one client may send to the node. Only for apps that declare their own speed. |
| **Download ceiling** | 0 (unlimited) | no | Mbit/s, up to 100000: how fast the node may send to one client. Only for apps that declare their own speed. |
| **Relay UDP** | on | no | Off: clients can tunnel TCP only. |
| **Exit** | Direct | no | **Direct** or **WARP**. See [WARP](warp.md). |

A new profile always starts with a generated Salamander password and with the client-declared speed ignored.

*Setting*

## Obfuscation

Salamander wraps every packet so that the QUIC handshake does not look like QUIC; the node and the app share the password. Gecko is another obfuscation of the same Hysteria2 core, which fragments long handshakes; it is marked experimental. With **None** the traffic is plain QUIC. The field's hint says that Happ supports only Salamander so far.

```flow
App → Node
None: [QUIC] Plain QUIC
Salamander: [x9$k] The QUIC handshake does not look like QUIC
Gecko (experimental): [x9] [$k] [2f] A long handshake goes in fragments
```

Changing the type or the password breaks the server for everyone until their app updates the subscription. **Generate** makes a new password.

*Setting*

## Masquerade

Anything that connects without being a Hysteria2 client sees a web site. With **Built-in site** the node serves a neutral built-in site over HTTP/3 on the UDP port and over HTTPS on TCP 443 next to it, and advertises the UDP port as HTTP/3, like a real site does. With **Nothing (404)** every such request gets a plain 404. The built-in site is the same on every installation; each node can instead show the panel's site or a site of its own: see [Nodes: three options](decoy-site.md#nodes-three-options).

TCP 443 is also where the node answers Let's Encrypt, so keep it free on nodes with Let's Encrypt profiles. A VLESS profile on TCP 443 of the same node pauses the site and the answer: see [VLESS and Hysteria2 on one node](vless-and-hysteria2.md).

*Setting*

## Speed and fairness

A Hysteria2 client can declare its own speed and ask the server to send at that rate (Brutal). One client that declares a huge speed can then take the whole link of the node. With **Ignore the client-declared speed (always BBR)** on, the node ignores the declared speed and uses BBR congestion control, which shares the link fairly. **BBR profile** tunes how fast BBR ramps up.

**Upload ceiling** and **Download ceiling** work only when the switch above is off and the app has declared its own speed. While the switch is on, a ceiling with a value says "Has no effect now: BBR sets the speed". A limit that always holds is set on the user: **Speed per person** (all their devices together, on one node) and **Speed per device** on the user card (experimental; they apply to Hysteria2 and VLESS). A byte passes both. See [Users and groups](users-and-groups.md#limits).

*Setting*

## Port hopping

With a range set, the node forwards every UDP packet that arrives on a port of the range to the profile's port, so a client can change ports during a connection and a filter that blocks one port does not stop it. The node does it with a firewall redirect.

Rules:

- the range starts at 1024 or above and holds at most 20000 ports;
- the profile's port must be outside the range;
- the range must not overlap the port or the range of another profile on the node; the panel refuses that before the click;
- the node also refuses a range that would cover its SSH port or another profile's port. The profile itself listens on its port, but the range is not installed: the profile is reported with the error "port hop rejected: …", and the node's events say "a profile refused its port hopping".

> **Note:** only the Mihomo format carries the range: apps on the mihomo core get the ports and a hop interval of 30 seconds. The link list (Happ and other apps that read share links) carries the single port. A WARP twin of the profile has no hopping.

## Domain (SNI) and certificates

The domain, the certificate and how they interact with the node address are described in [Profiles](profiles.md). In short: Let's Encrypt needs a domain whose A record points to the node and ports 80 and 443 reachable; a self-signed certificate works on an IP, and the app checks its fingerprint.

**Use your own domain here, not a stranger's name.** With obfuscation (the default) the name is not visible in the packets at all, so a borrowed name gives nothing. Without obfuscation a stranger's name works only with a self-signed certificate, and then a probe sees a self-signed certificate for someone else's public name, which gives the node away more than your own domain does. Picking a neighbour's name is only for the REALITY target of a VLESS profile, see [VLESS](vless.md#finding-a-site-near-the-node).

*How it works*

## How the node handles the traffic

- **Sniffing.** The node reads the first bytes for HTTP Host or TLS SNI. Sniffing remains enabled; request attribution and torrent blocking continue to work. If the app asks for a literal IP, the node keeps that IP as the destination; a sniffed name never replaces it.
- **Per-node DNS.** When the app asks for a domain, the node resolves it with the node's **DNS resolvers for this node** setting; the default is the server's own resolver. The app's DNS answer is not used for a domain request. IPv4 is preferred; IPv6 is used for a name without an A record. A WARP exit resolves the same way. See [Nodes](nodes.md) and [DNS](dns.md).
- **Closed destinations.** A user cannot reach private networks, loopback, link-local and cloud metadata addresses, or any address of the node itself through the tunnel.
- **Users.** Adding, removing or disabling a person changes only the node's list of tokens: nobody else is disconnected. A removed or expired person is cut off at their next packet.
- **Torrents.** With the node's **Block recognized BitTorrent traffic** on, the node closes an outbound connection or drops a UDP datagram it recognizes as BitTorrent. Changing that setting restarts the node's Hysteria2 profiles. See [Torrent protection](torrent-protection.md).

*Subscription*

## What the apps receive

Two formats carry Hysteria2; which one an app gets is decided by the rules on [Subscriptions](subscriptions.md).

**Link list.** One share link per server, read by Happ and most other apps:

```ini
hysteria2://<token>@de1.example.com:443/?obfs=salamander&obfs-password=<password>&sni=de1.example.com#<server name>
```

- `obfs` and `obfs-password` are there when obfuscation is on;
- `sni` is there when the server name is a domain;
- for a self-signed certificate the link carries `insecure=1` together with `pinSHA256=<64 hex digits>`: the app accepts only the certificate with that fingerprint;
- `#<server name>` is the name from the template, URL-encoded and kept within 30 characters; Happ's names also end with the node's load. See [Subscriptions](subscriptions.md).

**Mihomo YAML.** Apps on the mihomo core (Clash Verge, FlClash and others) get one proxy per server:

```yaml
- name: "🇩🇪 DE · Hysteria2"
  type: hysteria2
  server: "de1.example.com"
  port: 443
  ports: "20000-30000"
  hop-interval: "30"
  password: "<token>"
  obfs: salamander
  obfs-password: "<password>"
  sni: "de1.example.com"
  skip-cert-verify: false
  alpn: [h3]
```

`ports` and `hop-interval` are there only with port hopping. For a self-signed certificate the proxy carries `fingerprint` with the pin instead of a domain check.

*Before you hand it out*

## What the apps need

- An app that reads Hysteria2 share links (Happ and similar) or an app on the mihomo core (Clash Verge, FlClash).
- UDP to the port (and to the hop range, if any) must reach the node. If the hoster cuts it, the client-eye checks fail with a timeout and the node turns **No traffic**; change the port. See [Health](../operations/health.md).
- For a self-signed profile, the node must have started it once: the pin is reported by the node. Until then the link carries no pin and apps refuse the certificate, and the Mihomo format leaves that server out.

> **Note:** the panel says a self-signed certificate is verified with the official Hysteria2 client and with Mihomo, and not yet with Happ. Check it on your phone first.

Where to go next:

- [Profiles](profiles.md): how a profile is made, put on nodes, and what breaks the servers already handed out
- [Subscriptions](subscriptions.md): which format each app gets
- [VLESS and Hysteria2 on one node](vless-and-hysteria2.md): what listens where and how to share the ports

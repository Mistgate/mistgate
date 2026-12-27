---
title: AmneziaWG
seoTitle: "AmneziaWG server panel: 2.0 and 3.1, a key per device — Mistgate"
description: AmneziaWG 3.1 and 2.0 profiles, their parameters and mimicry looks, the userspace and kernel backends of a node, and the per-device keys people import into AmneziaVPN.
meta:
  Default version: "3.1"
  First packets look like: "DNS"
  Default MTU: "1280"
---

- **WireGuard with obfuscation.** The same fast tunnel, with packets that do not look like WireGuard on the wire.
- **A key per device.** A person gets a key for each phone or computer and imports it into AmneziaVPN or another AmneziaWG app.
- **On this page.** The AmneziaWG profile, the node's backend and the devices. How a profile is made and put on nodes is on [Profiles](profiles.md).

AmneziaWG is WireGuard with obfuscation: the same fast tunnel, with packets that do not look like WireGuard on the wire. Unlike Hysteria2, every device holds its own key: a person gets a key per phone or computer and imports it into AmneziaVPN (or another AmneziaWG app). This page covers the AmneziaWG profile, the node's backend and the devices; how a profile is made and put on nodes is on [Profiles](profiles.md).

*How it works*

## One profile, one version, one port

- A profile is one AmneziaWG interface on one UDP port, with one protocol version.
- A device (a key) belongs to one profile and works on every node that runs it. Its config differs between those nodes only in the address and the node's public key.
- Every node has its own server key for the profile: a compromised node does not give away the others.
- A person who needs both versions, or a profile with WARP and one without, gets one device per profile.

*3.1 and 2.0*

## Protocol versions

| Version | For | What it has |
|:--|:--|:--|
| **AmneziaWG 3.1** | Current clients (the default) | Header protection, random trailers, tunable timers, everything of 2.0. |
| **AmneziaWG 2.0** | Older clients only | Junk packets, padding, header ranges, signature packets. The 3.1 protections are off. |

Older versions (1.5, 1.0) are not offered. Switching the version builds a new obfuscation block for it (the 3.1 fields are refused on 2.0), so it is a critical change.

The editor shows the **Oldest client that works** for the chosen version. An older client does not refuse a config, it drops the keys it does not know, and the handshake then fails without a word.

| Version | Oldest client |
|:--|:--|
| 3.1 | AmneziaVPN 5.0.1.5, AmneziaWG Android v3.1.20260814, AmneziaWG Windows 3.1.0, AmneziaWG Apple v3.1.3, Mihomo v1.19.30, WG Tunnel 5.6.0, FlClash 0.8.97, Throne 1.4.0, ZedSecure 3.1.8, Keenetic 5.2 alpha 11, GL.iNet (2.0 only), Hiddify (2.0 only) |
| 2.0 | AmneziaVPN 4.8.12.9, AmneziaWG 2.0.0, Mihomo v1.19.14, Keenetic stable 5.1, GL.iNet firmware 4.9, Hiddify (2.0 only) |

The same list is shown next to every config a person gets.

This list follows a community compatibility matrix dated 2026-11-05 and will age. Throne 1.3.x strips padding; ZedSecure versions before 3.1.8 do not understand the header protection key. Stable Keenetic 5.1 and GL.iNet firmware 4.9 support only 2.0; Keenetic 3.1 support starts at 5.2 alpha 11. Hiddify does not read the header protection key or content padding, so use 2.0. sing-box-extended fails when ContentPaddingAddition is above 16.

*Three cards*

## The profile editor

The settings of an AmneziaWG profile are three cards: **Basics** (the name, the protocol version as two cards, the UDP port), **Masquerade and bypass** (the look of the first packets, the domain, a signature of its own for every device, and a fold with the whole block of keys) and **Network** (the exit, the MTU, and a fold with the keepalive and the client networks). The oldest clients that understand the chosen version are under **Apps** on the right. Every setting of the schema is in one of the cards.

**Protocol version** is two cards, 3.1 and 2.0. Picking the other one builds the whole block again for it.

**Fill from .conf** (at the foot of the fold of the block): paste a config from AmneziaVPN or another AmneziaWG client, and the form takes its version, MTU and obfuscation values. This happens in the browser; the keys of the pasted config are neither used nor stored. A 1.5 or 1.0 config switches the form to 2.0; a plain WireGuard config fills nothing, and the form offers to make a [WireGuard](wireguard.md) profile instead.

**Look of the first packets** decides what a handshake looks like to an observer:

| Look | Looks like | Normal port |
|:--|:--|:--|
| **QUIC** | A QUIC Initial. A large first packet: about 2.4 KB of config, too big for a QR code. | 443 |
| **QUIC (curl)** | The curl flavour of QUIC, same size. | 443 |
| **DNS** (the default) | A DNS query. | 53 |
| **STUN** | A binding request, as in calls. | any |
| **WebRTC** | STUN with ICE attributes. | any |
| **SIP** | A SIP message. | 5060 |
| **NTP** | A 48-byte time request. | 123 |
| **RTP** | A voice stream packet. | any |
| **SSDP** | A device discovery search. | 1900 |
| **DTLS** | A DTLS hello. | any |
| **Custom** | The packets you write in I1–I5. | any |

A look on a port where that traffic is not normal stands out, and the editor says so. Picking a look changes only the signature packets I1–I5, which the client sends before a handshake and the node ignores: no issued config breaks.

- **Domain in the packets**: the host name that QUIC, DNS and SIP packets carry. Empty: every device draws its own from a built-in list (**Random**; the built-in list is offered as you type).
- **A signature of its own for every device**: each device gets different signature packets of the look, the same every time its config is shown. Off: all devices share one set. STUN, WebRTC and DTLS are the same bytes for everyone, so the switch changes nothing for them.
- **New values for the whole block** replaces junk, S, H, timers and the header protection key with fresh random values. Clients then need new parameters, so saving reissues the configs of the devices.
- **Disguise N/100**, a pill in the head of the card, rates the settings, not a censor: a high number means no known tell is left in them. A click opens the card **What the score is made of** over the form: the starting point of the version and each reason it lost or gained points, each with a way to its field.
- **Advanced: junk, S, H, I1–I5, key, timers**: the whole block of the node and the clients in cards of three, in the groups junk, sizes, headers, signature and timers. The values are dots until **Show values**, so they stay out of a screen share. A remark of the editor can bring a button: **Set 25** for a keepalive over the NAT timeout, **Port 53** for the DNS look on another port.

*Reference*

## Settings

Critical settings must match on the node and in every client; changing them makes every device of the profile outdated (see [Profiles](profiles.md)).

**Basics**

| Setting | Range and default | Critical | What it does |
|:--|:--|:--|:--|
| **UDP port** | 1–65535; a new profile gets a random one in 10000–60000 (never 51820, 51821 or 55424) | yes | The node listens here. **Random port** draws another. |
| **MTU** | 1200–1420, default 1280 | no | Tunnel MTU on the node and in the `.conf`. MTU + S4 + 80 must fit in 1500. Below 1280 the editor warns: client configs route IPv6 (`::/0`) through the tunnel, and IPv6 needs at least 1280. |
| **Exit** | **Direct** or **WARP** | no | See [WARP](warp.md). |
| **Client network (IPv4)** | a private /16–/24 network | yes | The node is .1, each device gets one address. Cannot change once the profile is on a node or has devices. |
| **Client network (IPv6)** | a /64 from fc00::/7, or empty | yes | Empty means no IPv6 inside the tunnel. Fixed like the IPv4 network. |

**Obfuscation**

| Setting | Range | Critical | What it does |
|:--|:--|:--|:--|
| **Junk packets (Jc)** | 0–128 | no | Sent by the client before each handshake; 4–12 is usual. Jc + non-empty I1–I5 packets + one handshake packet must be at most 128. |
| **Junk size, min (Jmin)** / **max (Jmax)** | 0–1280 bytes | no | Keep Jmax below the MTU. |
| **Init padding (S1)**, **Response padding (S2)** | 0–150 bytes | yes | Bytes added to the handshake messages. |
| **Cookie padding (S3)**, **Data padding (S4)** | 0–64 bytes | yes | S4 is added to every data packet: keep it small. In 2.0, avoid 16: it can make the packet length a multiple of 16 and look like plain WireGuard. |
| **Init header (H1)** … **Data header (H4)** | a number or a range lo-hi | yes | Message type values. 1, 2, 3, 4 are plain WireGuard. The four ranges must not overlap. |
| **Signature packet 1 (I1)** … **(I5)** | up to 3500 characters each | no | Tags b, r, rc, rd, t. Filled by the look; typing here makes the look **Custom**. I1 is here, I2–I5 are under **Advanced**. |

**Advanced** (the 3.1 fields are ignored on 2.0)

| Setting | Critical | What it does |
|:--|:--|:--|
| **Signature seed** | no | Not a secret. With the device id it makes the per-device packets reproducible; a new seed changes them the next time a config is shown. |
| **Header protection key** | yes | 3.1 only. The same 32 bytes on the node and in every client. Stored encrypted. |
| **Random trailers** | yes | 3.1 only. Must match on both sides. Unequal S1–S4 is a warning. Without a header protection key, use single H1–H4 values; wider ranges can lose packets. |
| **Turn off cookie replies** | no | 3.1 only, node side. On removes the protection against handshake floods. |
| **Extra padding** | no | 3.1 only. A range of random bytes added to data packets. |
| **Rekey after**, **Rekey timeout**, **Reject after**, **Keepalive timeout**, **Handshake attempts** | no | 3.1 only. Timers, a number or a range. |
| **Persistent keepalive** | no | Written into the client; keep it under 30 s, the UDP timeout of many NATs. 2.0 takes one number; Mihomo uses the first one. |

While you edit, the editor warns about legal but risky values: too many junk packets, Jmax not below the MTU, S4 that does not fit 1500 at this MTU (with the MTU that would fit), an MTU below the 1280 minimum of IPv6, S4 = 16 in 2.0, H values of plain WireGuard, a narrow H range, cookie replies turned off, a keepalive longer than a NAT timeout, a look on an unusual port.

A value that another setting makes useless stays as it is, and the line "Has no effect now" under its group says why: for example the junk sizes with zero junk packets, or I1–I5 while every device has its own signature.

*Panel slots*

## Client networks and addresses

Each AmneziaWG profile has its own client networks, and the networks of two AmneziaWG profiles must not overlap. The panel's slots are `10.66.4.0/22` with `fd66:66:0:1::/64`, then `10.66.8.0/22` with `fd66:66:0:2::/64`, and so on: `10.66.0.0/16` holds 63 of them. A profile created without naming its networks (in the editor, through the API, or as a twin) takes the first free slot. In the editor the network fields of a new profile start empty ("Leave blank to assign a free client network automatically."): left empty, the new profile gets the first free slot, which its page then shows. A network you type is kept; if another profile already has it, the field says "overlaps the network of profile …".

The node takes `.1`; every device gets the next free address of the profile. When the network is full, a new device is refused ("The profile's client network is full"); remove unused devices or use another profile. Once the profile is on a node or has a device, its networks are fixed: every issued config holds an address from them.

Through the tunnel a device reaches public internet addresses only: private, CGNAT, loopback, link-local (cloud metadata included) and multicast addresses, and the other devices, are closed to it, on either backend.

*A node's Server tab*

## The node's backend: userspace or kernel module

A node runs AmneziaWG in one of two ways, one setting for all its AmneziaWG profiles. It is the **AmneziaWG backend** card on the node's **Server** tab, and the first AmneziaWG profile put on a node asks the same question.

| Backend | What it is |
|:--|:--|
| **Auto** | The kernel module when it is already loaded, else userspace. The node installs nothing. |
| **Kernel module** | Faster. Needs the `amneziawg` module on the host. If it does not load (a kernel update left it behind), an up-to-date agent serves the profiles in userspace meanwhile; an older agent does not start them. |
| **Userspace** | `amneziawg-go` inside the agent. Works anywhere with `/dev/net/tun`, a bit slower. |

On Ubuntu with `amneziawg-dkms`, the agent repairs a missing running-kernel module at startup, and an apt hook patches known source incompatibilities before package builds and schedules a sync after package changes. Hosts using a non-DKMS build still need to run `mistgate-node awg prepare-kernel` after installing a kernel.

A change applies at once; connected devices reconnect. **Running now** shows what the node reports, for example "userspace · amneziawg-go v3.1…".

*The fallback*

## When the module does not load

An up-to-date agent does not leave a node set to **Kernel module** without AmneziaWG. When the module does not load for the running kernel, it serves the profiles in userspace, raises the event "AmneziaWG runs in userspace for now" and the doctor's **AmneziaWG backend** check shows a warning, not a failure. Devices stay connected; the node uses more memory per device (about 26 KiB each). A node with so many devices that userspace would not fit in a third of the agent's memory limit (about 8,000 on a 1 GiB server) does not fall back: the profiles stay down and the check says "too many devices for userspace on this RAM".

The node does not move back to the module by itself while people are connected. Once the module is built and loaded, press **Switch back to the module** in the doctor: the profiles are rebuilt on the module and connected devices pause for up to about 20 seconds. The next start of the agent also picks the module up. A system update that reboots the node does not insist on the module while the node serves userspace.

An agent that predates this behaviour stays strict: with the module missing its AmneziaWG profiles do not start, and the doctor card offers **Switch this node to auto** (module when it loads, else userspace). The same setting can be changed through the MCP tool `node_awg_backend`, always with the owner's approval.

*Built on the node*

## Preparing the kernel module

The module is built from source on the node, which installs packages as root. There are two ways.

**From the panel** (agents that can do it). Pick **Kernel module** and **Save**. The panel asks the node first:

- the module is already loaded: the setting just switches;
- it can be built: the window **Build the kernel module on …?** explains what happens. The node installs what the build needs (the running kernel's headers and amneziawg from the Amnezia PPA on Ubuntu; make, gcc and those headers on Debian: a few hundred MB), builds and loads the module. The build usually takes 1–5 minutes. If a system package update is already running, Mistgate waits up to 30 minutes for apt to release its lock. The whole job has a 45-minute limit. AmneziaWG keeps running as before the whole time. When the module is ready, the node switches to it and connected devices reconnect once;
- it cannot be built here: the card says why and shows the manual command.

The card follows the build: "Preparing the module… (running N min)", then **Module ready**, or **Failed** with the reason and **Retry**. A failed build changes nothing: the node keeps the backend it had. If the module does not compile for the node's kernel (a kernel newer than the module supports), the node also removes the module packages it installed, so apt on the host stays usable; the card says **the AmneziaWG module does not build for this node's kernel yet**. The build's log is on the node (`-e` shows the latest run):

```sh
journalctl -u mistgate-awg-prepare -e
```

**By hand**, on the node as root. The card shows the command with `--yes`: for an agent too old to build the module by itself, and under **Do it by hand** for the rest. Without `--yes` the command only prints its plan:

```sh
mistgate-node awg prepare-kernel          # print the plan, run nothing
mistgate-node awg prepare-kernel --yes    # run it (waits up to 30 minutes for apt; 45-minute hard limit)
mistgate-node awg prepare-kernel --verify-only   # check a module that is already there
```

The build needs Ubuntu or Debian, a kernel version the node can tell, systemd, and Secure Boot off (the kernel refuses an unsigned module). It cannot work in a container (OpenVZ, LXC, Docker and the like): pick **Userspace** there. The add-profile dialog says whether a node is ready for the module, using the doctor's kernel headers check.

Only the owner can start a module build.

*A node's Profiles tab*

## The status line of a profile on a node

In the node's **Profiles** tab, each AmneziaWG profile shows what the node last reported: the backend, the number of devices, how many are online (a handshake in the last 190 s), how many never connected, and the last handshake. Two hints point at the cause when nobody gets through:

- "Not one packet reached the port": the hoster or a firewall blocks this UDP port. Try another port.
- "Packets arrive but no handshake completes": the obfuscation parameters on the node and in the config differ, usually an outdated config.

The doctor's **AmneziaWG backend** check covers the rest: no working backend, `/dev/net/tun` hidden by an old service unit, the kernel module missing, or a host firewall (often Docker's FORWARD policy) that drops what clients send to the internet. When it reports `unit_outdated`, apply **Refresh the service** from Health → Doctor; for an agent too old to offer that fix, run `mistgate-node install` once with the current binary. See [Health](../operations/health.md).

*The user's card*

## Devices and keys

A device is made by the admin in the user card, or by the person on their page when self-service is on (see [User page](user-page.md)).

In the user card, under **Devices** → **AmneziaVPN keys**, **Add device** opens **Add a device for …**:

- **Profile**, when the group has more than one AmneziaWG profile on a node;
- **Platform**: iPhone / iPad, Android, Windows, Mac, Linux or Other;
- **Route**: **Everything through the VPN** (the usual key) or **Russian services direct** (see [below](#key-russian-services-direct));
- **Name**, up to 40 characters; empty uses the platform name.

**Create** makes a key pair and a tunnel address, and the config window opens at once. A device counts against the person's device limit. The add is refused when the limit is reached, the user is disabled, AmneziaVPN is switched off for them, the profile is not in their group or not on any node they may use, or the client network is full. It is also refused if every usable node has connected before but none reports AmneziaWG support; update an agent on one of those nodes before adding the device.

**Show key** opens the same window for an existing device:

- a QR code of the `.conf` ("In AmneziaWG or AmneziaVPN: "+" → scan the QR code"); a config too long for a QR code says so;
- **Node**, when the profile runs on several nodes: one config per node;
- **Download .conf**, **Copy vpn:// key**, **Copy .conf text**;
- **Oldest client** and any notes about this config;
- **Replace key**: a new key pair for the same device and address. The old key stops working at once, and the new one has to be added to the app again;
- **Delete**: removes the device; its key stops working on every node.

Opening a config marks the device as having the current one: an **outdated** badge (after a critical change of the profile, or a new port or address of a node) goes away once the person has imported the new config.

A device also gets a separate key for each entry that passes the server on through a [relay](relays.md#amneziawg-through-a-relay). Its config is another item of the **Node** list ("de1 · via RU"); import it into AmneziaVPN as a new server. It takes no place in the device limit. **Replace key** and **Delete** cover these keys too.

> **Warning:** a config holds the device's private key. Send it only to its owner, and never paste it into a shared chat.

*Two formats*

## vpn:// keys and .conf files

| | `.conf` file | `vpn://` key |
|:--|:--|:--|
| Imports into | AmneziaVPN and the AmneziaWG apps (also as a QR code) | AmneziaVPN |
| MTU | Kept | Desktop AmneziaVPN sets its own |
| Size | A QR code holds most looks; QUIC looks are too big | One line of text |

On a computer, import the file, not the key: with the key the MTU can be wrong and the connection may not work.

Both keep the node address they were issued with, and only that: the node's [IPv6 entry](nodes/entries.md#ipv6-entry) never changes them, because a key does not update itself and a new address would break it silently.

The config carries `AllowedIPs = 0.0.0.0/0, ::/0` (everything through the tunnel) and two DNS servers. They are the first two plain IPv4 servers of the DNS that applies to the person on that node (their per-server choice when the owner allows it, else the DNS preset); when it has none, the built-in 1.1.1.1 and 8.8.8.8 are written and the window says so. With the **Mistgate resolver** preset the key holds the node's address instead of the preset's servers, if the node is ready and the resolver is on there: see [DNS](dns.md#mistgate-resolver). AmneziaWG cannot split DNS: the main servers are used for every domain. The DNS is written into the key: after the person picks another DNS for a server on their page, the key itself stays the same, but they have to press **Get a new key** to get the new DNS (until then the device says "new key needed"). See [DNS](dns.md).

*A second kind of key*

## Key "Russian services direct"

The usual key sends all traffic through the node, so Russian services (Yandex, VK, banks, Max) see the node's address and may hand it to a blocklist. The AmneziaVPN apps have no routing by domain, but they honour `AllowedIPs`; so for them there is a second kind of key, in which `AllowedIPs` is the whole IPv4 world minus the networks of the big Russian services. Those services go around the VPN and never see the node.

- **Who it is for**: a person who wants Yandex, VK, banks and the like not to see the node's address. You turn it on in **Subscriptions** → **User page** → **Key "Russian services direct"** (off by default). Then the person's page, when they add a key, shows two items side by side: "Everything through the VPN" and "Russian services direct". In the user card, **Add a device** has a **Route** select; you can issue this key whether or not the switch is on. A device with this key carries a "RU direct" tag in the list and in its window. The route belongs to the device: **Replace key** keeps it, and the device limit counts it like any other key.
- **What is in the key**: `AllowedIPs` of 1 366 entries (about 21 KB; the `.conf` is about 22 KB, the `vpn://` line about 14 KB), made from 169 networks: Yandex (AS13238 and the ranges of its sites), VK (AS47541), Mail.ru (AS47764), the big banks, state services, mobile operators and shops. The tunnel address has no IPv6. There is no QR code, because the key does not fit one: the person and you get the file and the `vpn://` line, and the window says why. The list is built from companies' networks and not from "all of Russia" (13 000 networks, 32 000 entries) on purpose: phones start to fail at about 2 400 to 3 100 entries.
- **Limits**, which the page says too:
  - the app still sees that a VPN is on (an operating-system flag): a service no longer sees the node's address, but a bank that refuses to work with a VPN on still refuses;
  - there is no IPv6 in the tunnel;
  - a Russian service behind a foreign CDN goes through the VPN, and a foreign site inside a Yandex or VK network goes direct;
  - the list ages. When the panel gets a new list, only these keys show "new key needed" on the person's page; the key itself stays the same, the person fetches it again and imports it. Ordinary keys are not touched;
  - while `AllowedIPs` is not complete, AmneziaVPN's own split tunnelling is off for this server.
- The key was tried on an iPhone with AmneziaVPN 5.1.1.11; Android and Windows have not been checked yet.
- **The whole country, by domain**, is what AmneziaWG inside a Mihomo profile gives (see [AmneziaWG through the subscription](#amneziawg-through-the-subscription)): there the DNS preset with a country list works, which a key cannot do.

*Import*

## The AmneziaVPN app

On a phone: open AmneziaVPN, tap "+", paste the key (or scan the QR code), tap "Continue". On a computer: AmneziaVPN → "+" → "Connection settings file" → pick the downloaded `.conf`. The person's page gives these steps in their language, for their platform.

*The mihomo core*

## AmneziaWG through the subscription

Apps on the mihomo core can carry AmneziaWG too. When a person has AmneziaVPN switched on and their app gets the Mihomo format, the subscription includes their AmneziaWG servers. A Mihomo app has no device identity, so all Mihomo apps of one person share one key per profile, made at the first fetch, and they count as the one subscription device in the limit. When the node has an [IPv6 entry](nodes/entries.md#ipv6-entry), the Mihomo subscription also carries an IPv6 proxy of each AmneziaWG server, listed right after it. It has a key and a tunnel address of its own: with one key on both servers the node's record of the peer's address jumps between them, and apps that held both at once lost packets. People get the new key when their app refreshes the subscription. When a [relay](relays.md#amneziawg-through-a-relay) passes the server on, the server through the entry has a key of its own too. See [Subscriptions](subscriptions.md).

Where to go next:

- [Profiles](profiles.md): how a profile is made and put on nodes
- [User page](user-page.md): self-service for devices
- [Relays through an entry node](relays.md): AmneziaWG through a relay

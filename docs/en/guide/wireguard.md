---
title: WireGuard
seoTitle: "WireGuard server panel: a .conf file and a QR code per device — Mistgate"
description: Plain WireGuard profiles for routers, NAS and TV boxes, a .conf file or a QR code for each device, and what to do when a key needs a new file.
meta:
  For: "routers, NAS, TV boxes"
  Default MTU: "1280"
  Keepalive: "25 s"
---

- **For devices that take nothing else.** A router, a NAS or a TV box that has only WireGuard gets a `.conf` file; a phone scans a QR code.
- **Not hidden.** Anyone who watches the network sees that it is a VPN. Where VPNs are filtered, use [AmneziaWG](amneziawg.md).
- **Keys only from you.** The owner or a helper issues a key on the person's card. The person sees their keys on [their page](#what-the-person-sees), but cannot make or replace one there.

This is WireGuard as it is, with no obfuscation. It is not an [AmneziaWG](amneziawg.md) profile with a switch: the two are different profiles and cannot be turned into each other.

Plain WireGuard is only in the trial builds so far, starting with v0.2.4-dev.4; the stable v0.2.4 does not have it. An older panel does not know WireGuard profiles and cannot build their servers: delete these profiles before going back to it.

*When to take it*

## WireGuard or AmneziaWG

| | WireGuard | AmneziaWG |
|:--|:--|:--|
| Apps | The WireGuard app, `wg-quick`, routers, NAS | AmneziaVPN and the AmneziaWG apps |
| Looks like a VPN on the wire | Yes, and it is often blocked where VPNs are filtered | Its packets do not look like WireGuard on the wire |
| How a person gets it | A `.conf` file or a QR code from you | A key from you, or one they make on their page |
| In the subscription | No | In apps on the mihomo core |
| In the Mistgate app | No | Yes |

If the device can run an AmneziaWG app, take AmneziaWG.

*The wizard*

## Make a profile

1. In **Profiles** → **New profile** pick **A device with plain WireGuard**.
2. Check the name and the port. The port is any free UDP port; the panel draws a random one. **Egress** is where the traffic leaves the node: **Direct** or [WARP](warp.md).
3. Pick the nodes and the groups, then create the profile.
4. Issue a key: the last step shows the people of the groups with **Issue key** next to each name.

**Advanced** holds the rest. The defaults suit most networks.

| Setting | Default | What it does |
|:--|:--|:--|
| **MTU** | 1280 | Written into the `.conf`. Below 1280 a config with an IPv6 route may not come up. |
| **Persistent keepalive** | 25 s | One number of seconds. It keeps the connection open behind a home router. |
| **Client networks** | the first free ones | Fixed once the profile is on a node or has a key: every issued file holds an address from them. |

**Fill from .conf** takes the MTU and the keepalive from a WireGuard file you paste. The file is read in your browser: its keys are neither used nor stored.

WireGuard runs on the node with the same program as AmneziaWG, so the node's [backend setting](amneziawg.md#the-nodes-backend-userspace-or-kernel-module) applies to both.

*The person's card*

## Issue a key

Open the person's card → **Devices** → **WireGuard keys** → **Add a key**. The group is there when the person's group has a WireGuard profile.

- **Name**: up to 40 characters, for example "NAS at home".
- **Device**: a router, NAS or TV box, a computer, a phone, or other. It decides what the next window puts first, the file or the QR code.
- **Route**: everything through the VPN, or [Russian services direct](amneziawg.md#key-russian-services-direct). The second one has no QR code, because the list of networks does not fit into it, and no IPv6.

One key is for one device. On two at once they disconnect each other. A key takes a place in the person's [device limit](users-and-groups.md). The speed limits, per person and per device, do not apply to it.

> **Warning:** the file holds the device's private key. Send it only to its owner.

*The person's page*

## What the person sees

A person who has WireGuard keys sees them on their page, under **Devices** → **WireGuard**. Without keys the page has nothing about WireGuard.

- **Show key** opens the QR code, the file and three steps for the device. With several servers the person picks one: each has its own file.
- **Needs a new file** stands at a key with the same mark as on the card. **Download the new file** gives the file and removes the mark.
- In the menu the person can rename a key and delete it. A deleted key frees its place, and only you can give a new one.
- While the subscription is not active the key stays in the list, but its file is not given.

The keys are not in the subscription link: apps do not receive them. With **Devices on the page** off ([Subscriptions](subscriptions.md)), the person sees the list without the buttons.

*Router, computer, phone*

## Put it on the device

- **Phone**: in the WireGuard app tap "+" and scan the QR code.
- **Router or NAS**: download the `.conf` and import it in the device's WireGuard settings.
- **Computer**: import the file in the WireGuard app.
- **Linux**: copy the file to `/etc/wireguard/` and start it with `wg-quick`:

```sh
sudo install -m 600 mistgate-de.conf /etc/wireguard/mistgate-de.conf
sudo wg-quick up mistgate-de
```

The name of the file becomes the name of the connection, and WireGuard allows 15 characters. That is why the names are short: `mistgate-de.conf` for a node in Germany, `mistgat-de-ipv6.conf` for its IPv6 entry, `mistg-de-via-nl.conf` for the path through an entry node in the Netherlands.

If the profile runs on several nodes, each node has its own file. They work as separate connections.

*IPv6 is off*

## wg-quick stops on an IPv6 address

On a Linux host with IPv6 switched off, `wg-quick` fails while it adds the IPv6 address or route and takes the connection down again. Edit the file on that host:

1. In `Address` leave only the IPv4 address, the one that ends in `/32`.
2. In `AllowedIPs` remove `::/0` and the comma before it.

The key stays the same, and nothing changes in the panel.

*A new file*

## When a key needs a new file

A `.conf` does not update itself. What changed decides whether the device still works and whether the panel marks the key:

| What changed | Does the device still work | Mark at the key |
|:--|:--|:--|
| The server's port or the node's address | No, until it gets the new file | Yes |
| A relay's port, the address of the entry node or of the IPv6 entry | Not on that path, until it gets the new file for it | No |
| The DNS | Yes, with the old DNS | Yes |
| The list of Russian services | Yes, with the old list | Yes |
| The MTU or the keepalive | Yes, with the old values | No |

Open the key, download the file and put it on the device. The key inside is the same, so you do not need **Replace key**. The person can do the same [on their page](#what-the-person-sees). The mark goes away as soon as you or the person opens the key: the panel does not know whether the file reached the device. Before you save a profile whose change breaks issued keys, the panel says how many stop working and whose they are.

**Replace key** makes a new key pair. The old key stops working at once. Use it when the file got into the wrong hands.

WireGuard has no split DNS: if the person's [DNS preset](dns.md) sends some domains to other servers, the file holds the main servers for everything.

*A key that never connected*

## If it does not connect

- **The key has never connected.** The file may not be on the device yet, or the network blocks WireGuard. Try another network, for example a phone's mobile internet. If it works there, the first network blocks it: give the person an AmneziaWG key.
- **It worked and stopped.** The key may need a new file, sometimes with no mark on it: see [When a key needs a new file](#when-a-key-needs-a-new-file).
- **Connected, but some sites do not open.** Lower the MTU on the device to 1280 if it was changed there.
- **Two devices drop each other.** They use one key. Issue a separate key for the second one.

The owner gets an [alert](../operations/health/alerts.md) about a key that has never connected, and about one that has not connected since the profile changed.

Where to go next:

- [AmneziaWG](amneziawg.md): the same tunnel, hidden from filters
- [Users and groups](users-and-groups.md): who gets which profile
- [Relays through an entry node](relays.md): a path through another node

---
title: Overview
seoTitle: "What is Mistgate: a VPN panel for a small fleet"
description: What Mistgate is and is not, who it is for, and how its parts fit together.
meta:
  Who it is for: "yourself, family, friends, a small community"
  Sized for: "about 5000 users and 50 nodes"
  Stage: "early release"
---

- **Two programs, no Docker.** `mistgate` is the panel and `mistgate-node` is the agent on every VPN server; both are single Go binaries.
- **One admin for the whole fleet.** People, protocol setups and servers live in one SQLite database.
- **The agents dial the panel.** Your servers need no management port.
- **One link per person.** An app gets its servers in a format it reads; a browser gets the person's own page with instructions.

Mistgate is a self-hosted panel for a small VPN fleet that you run on your own servers. This page explains what it does, what it does not do, and the concepts the rest of the documentation is built on.

![A Mistgate demo: a node is added over SSH from the browser, comes online with a profile and appears at once on a person's page](../../images/video/hero-poster-en.webp)

*The essentials*

## What Mistgate is

- **Two programs, no Docker.** `mistgate` is the panel. `mistgate-node` is the agent that runs on every VPN server. Both are single Go binaries for Linux (amd64 and arm64).
- **One admin for the whole fleet.** The panel keeps people, protocol setups and servers in one SQLite database and shows them in a web admin in English, Russian, Simplified Chinese, Persian and Turkish.
- **Agents do the work on the servers.** The agent runs the protocols and keeps the host in the state the panel asks for. It dials the panel, so the panel needs no management port on your servers. The panel logs in to a server over SSH only to install a node (from the admin, or for an AI agent with your approval) and, while that SSH access stays saved, to change or check the server's password at your request.
- **Protocols.** Hysteria2 (the official core, built into the agent), VLESS REALITY over XHTTP or TCP (xray-core, built into the agent) and AmneziaWG 2.0 and 3.1 (userspace by default, the kernel module per node on request). Cloudflare WARP can be the exit for all three. Besides these three there are plain WireGuard for routers and NAS and, experimental, TrustTunnel, MTProto (for the Telegram app), Mist and a DNS tunnel.
- **One link per person.** A subscription app that opens the link gets the server list in a format it reads (a list of `hysteria2://` and `vless://` links or a Mihomo YAML profile, chosen by User-Agent rules). A browser gets the person's own page with instructions. AmneziaVPN users get a key per device.
- **Hidden by default.** A stranger who opens the panel's address sees a decoy site. The admin lives behind a secret path, a secret host name or a separate listener, and an unknown subscription link gets the same decoy.
- **Health and updates.** The panel checks every server as a real client would, each node runs a doctor of host checks with a few safe fixes, and alerts say what is wrong in plain words. Node agents and the panel update only to releases signed with the release key built into the panel: the project's key for the official GitHub releases, your own for your own builds.
- **Backups.** Encrypted backups of the panel to your Cloudflare R2 bucket, on a schedule or on demand.
- **Automation.** Scripts use the same Connect API as the admin with scoped API tokens; AI agents use the built-in MCP server, and risky changes wait for the owner's approval.

*Set your expectations*

## What it is not

- **Not a VPN service.** You bring the servers and the domain names and you run everything. Mistgate does not rent servers or sell access.
- **Not a billing system.** There are no payments, tariffs or invoices. Traffic quotas, terms and device limits are limits you set yourself.
- **Not a client app.** People connect with existing apps: a subscription app such as Happ, or an app on the mihomo core such as kl!ck (recommended on Windows and macOS), Clash Verge or FlClash, and AmneziaVPN for AmneziaWG keys. Our own app for Windows, [Mistgate](https://github.com/Mistgate/mistgate-client), is a separate project: it works with these panels and with plain subscription links.
- **Not finished.** This is an early release: the API, the stored settings and the node protocol may still change before 1.0. The data model is sized for about 5000 users and 50 nodes.
- **Not a one-click installer.** The panel installs with [one command](install-panel.md#one-line-install) on a server of your own, or by hand from the Linux binaries of a GitHub release or built from source; you bring the server and the domain and create the owner account in your browser. A node is added from the admin, either automatically over SSH or with a one-time install command you run on the server.

*Who it suits*

## Who it is for

Mistgate is for a person or a small team that runs a few VPN servers for themselves, family, friends or a small community. You should be comfortable with Linux, SSH, systemd and DNS records. Some defaults account for users in Russia and China (Yandex DNS for Russian nodes, AliDNS and DNSPod for Chinese nodes, the doctor's country-specific control domains, split-DNS presets); all of them are settings.

*The glossary*

## Concepts

| Concept | What it is |
|:--|:--|
| Panel | The `mistgate serve` process, one per installation. It holds the database, the master key that encrypts stored secrets, and the panel's own certificate authority (CA). It serves the decoy site, subscriptions and user pages on its public address, the admin on a secret address, and the endpoint the node agents connect to. |
| Node | A Linux server that carries VPN traffic. It has a name (`de1`), the address clients connect to (a domain or an IP), and optionally a country. |
| Agent | The `mistgate-node` service on a node. It holds a client certificate from the panel CA, keeps one connection to the panel, applies what the panel wants on this node and reports traffic, sessions, health and events. |
| Profile | A reusable protocol setup: a protocol plus its settings (port, certificate, obfuscation and so on). A profile does nothing until you put it on a node. |
| Server on a node | A profile put on a node. It is what really listens on the node, and what a person sees as one server in their app. Its port and Domain (SNI) can differ per node. The API calls it an inbound. |
| Group | A set of profiles. A user has a main group and, if needed, extra groups, and gets what they give. A new panel starts with an empty group named "Everyone". |
| User | A person with access: their groups, the apps they use (the subscription link, AmneziaVPN or both), the nodes they get (all or some), a traffic quota, a term and a device limit. Status: Active, Disabled, Expired or Over quota. |
| Device | A device of a user that holds credentials. For subscription apps a device appears by itself when an app fetches the link, one per device ID, and has keys of its own; apps that send no device ID share one place. For AmneziaWG a device is one key bound to one profile. The device limit counts devices. |
| Subscription link | One secret URL per user. An app that fetches it gets the user's servers; a browser gets the user page. A new link replaces the old one at once. |
| User page | What the link shows in a browser: instructions for the person's platform, a QR code, traffic and term, and, if you allow it, AmneziaWG keys the person makes for their own devices. It can ask for a page password. |

How they relate:

- A **user** gets a **server on a node** when one of the user's **groups** holds the profile and gets that node, the node is one of the user's nodes, the server is enabled, the user is Active, and one of the user's apps can use the protocol (Hysteria2 and VLESS for the subscription apps; AmneziaWG for AmneziaVPN, and for apps on the mihomo core when the user has AmneziaVPN switched on).
- Every change to any of these is pushed to the affected nodes at once. Nobody has to restart anything.

*Who talks to whom*

## How a person's app reaches a node

![How Mistgate fits together: you use the admin, a person's app fetches its link from the panel, VPN traffic goes from the app to the node and out to the internet, and the node keeps one connection to the panel](../diagrams/how-it-fits.svg)

The app talks to the panel only to fetch the link. VPN traffic goes straight from the app to the node and out to the internet; it never passes through the panel.

*Next*

## Next

- [Requirements](requirements.md): what the panel and the nodes need.
- [Install the panel](install-panel.md): then a node, over SSH or by hand, and the first users.
- [Architecture](../reference/architecture.md): how the parts talk to each other, in more detail.

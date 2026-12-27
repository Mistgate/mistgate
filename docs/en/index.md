---
title: Mistgate documentation
seoTitle: "Mistgate documentation: install, nodes, protocols, API"
description: What is in the documentation, where to find it, and the order to read it in.
---

Mistgate is a self-hosted panel for your own VPN fleet: one binary for the panel, one for the node agent, Hysteria2, VLESS REALITY and AmneziaWG in one subscription. This documentation describes what the code does today; features that are still being built are marked **Planned**.

## What is where

| Section | For |
|:--|:--|
| [Getting started](getting-started/overview.md) | The concepts, what you need, and the path from an empty server to the first user with a working subscription. |
| [Guide](guide/nodes.md) | Day-to-day work in the admin: nodes, profiles, protocols, WARP, users, subscriptions, client apps, the user page, DNS. |
| [Operations](operations/health.md) | Keeping the fleet healthy, updated and safe, and what to do when something breaks. |
| [Roadmap](roadmap/status.md) | What is done, what is being tested, what comes next, and the known limits. |
| [Reference](reference/cli.md) | Exact commands, flags, environment variables, the API, the MCP server and how the parts fit together. |

*Where to start*

## From an empty server to the first person

Four steps: the panel, a node, a profile with a user, and a link. The sections below say what to do at each step; the pages they link to have the rest. In reading order:

1. [Overview](getting-started/overview.md) and [Requirements](getting-started/requirements.md): what a panel, a node and a profile are, and what servers you need.
2. [Install the panel](getting-started/install-panel.md) from the official release, by hand or with the install prompt of the [AI agent guide](getting-started/ai-agents.md). Or, as a preview, [on Cloudflare Workers](getting-started/install-edge.md) with no server of your own.
3. [Install a node over SSH](getting-started/ssh-install.md), or [add a node](getting-started/add-node.md) with a command you run yourself.
4. [First users](getting-started/first-users.md): a profile on the node, a group, a user, a subscription link.
5. [Health](operations/health.md), [Security](operations/security.md) and [encrypted backups](operations/backups.md) before you give links to other people.
6. The Guide pages as you need them; the Reference when you script or automate.

*Before you start*

## What you need

One Linux server for the panel, one or more for the nodes, and a domain name. The full list is in [Requirements](getting-started/requirements.md).

- **The panel server.** Linux on amd64 or arm64 with systemd and root access. The domain's A record points straight at it, and TCP 80 and 443 are free. Keep the panel on a server of its own: a node on the same host would compete with it for those ports.
- **A node server.** Ubuntu 22.04 or newer, or Debian 12 or newer, on amd64 or arm64 with systemd, at least 256 MiB of memory and a public IPv4 address. The SSH installer logs in from the panel's server as root, or as a user with passwordless `sudo -n`.
- **Ports on a node.** Inbound: UDP 443 for Hysteria2, a random UDP port between 10000 and 60000 for each AmneziaWG profile, TCP 443 for VLESS and for the HTTPS site that Hysteria2 shows to everyone who is not a client, TCP 80 for Let's Encrypt when the port is free. Outbound: TCP 443 to the panel. There is no management port: the agent dials the panel.
- **The `nft` command.** Debian 13 cloud images do not have it. The SSH install adds the `nftables` package itself; for a manual install run `apt-get install -y nftables` as root.

*The scheme*

## How it fits together

The app talks to the panel only when it fetches its link. VPN traffic goes straight from the app to the node and out to the internet; it never passes through the panel.

![How Mistgate fits together: you use the admin, a person's app fetches its link from the panel, VPN traffic goes from the app to the node and out to the internet, and the node keeps one connection to the panel](diagrams/how-it-fits.svg)

- **Panel.** One per installation. It holds the people, the protocol settings and the servers, and serves the admin, the subscriptions and the user pages.
- **Node and agent.** A Linux server that carries the traffic, and the `mistgate-node` service on it.
- **Profile.** A ready set of settings of a protocol. It does nothing until it is put on a node.
- **Group.** A set of profiles. A user is in one or several groups and gets their profiles.
- **User.** A person with access: a group, a traffic quota, a term and a device limit.
- **Subscription link.** One secret link per person: an app gets its servers, a browser gets the person's page.

Every concept is explained in the [Overview](getting-started/overview.md).

*Step one*

## Install the panel

On a clean Linux server (amd64 or arm64, systemd) with the domain pointing straight at it and TCP 80 and 443 free, run this as root:

```domain
Your panel domain: panel.example.com
```

```sh
curl -fsSL https://mistgate.app/install.sh | sudo bash -s -- --public-url https://panel.example.com
```

The installer downloads the latest release, checks its signature, runs `mistgate setup` and installs the systemd service. At the end it prints a one-time link that works for 30 minutes: open it and create the owner (a passkey is recommended; or a password with an authenticator code). The first admin is the owner, and the wizard creates an empty group "Everyone" for your first users.

How the admin is reached is chosen once, at install: by default a secret path on the panel's address; a secret host and a separate local port are the other two. It cannot be changed later: starting over means a new data directory and enrolling every node again. Make a copy of the data directory (`/var/lib/mistgate`) right away: the master key is in it, and without it every node has to be enrolled again. All of it is on [Install the panel](getting-started/install-panel.md); the Cloudflare edition (a preview) has [its own page](getting-started/install-edge.md).

*Step two*

## Add a node

The usual way is the automatic install over SSH: **Nodes → Add node**, the **Over SSH** way. The panel connects to the server, checks it, installs the agent and waits until it reports in. Before you confirm the host key, compare its SHA-256 fingerprint with the one your hoster's console shows. The server needs Ubuntu 22.04 or newer, or Debian 12 or newer, at least 256 MiB of memory, an SSH login as root or as a user with `sudo -n`, and a public address. When the panel cannot reach the server over SSH, or you want to run the commands yourself, [add the node by hand](getting-started/add-node.md): a one-time command run as root. The details are on [Install a node over SSH](getting-started/ssh-install.md).

```tour
Add node
[Server]* (1) [Login] (2) [Check] (3) [Install] (4)

SSH server address {203.0.113.10} | SSH port {22}
[Check server]*
```

1. **Server.** The SSH address and port. The panel reads the server's host key; no login or password is sent yet.
2. **Login.** Compare the key's fingerprint with your hoster's console, fill in the node and choose how to log in.
3. **Check.** System, memory, nftables and the link to the panel. Nothing on the server changes before you start.
4. **Install.** The job runs phase by phase. You can close the window; the install goes on in the background.

*Step three*

## Profile, group, user

A person gets a working connection when four things exist: a connected node, a profile on it, a group that has the profile and a user in the group. The Overview shows a **First run** card with the same steps and ticks each one itself.

- **Profile.** **Profiles → New profile**. Hysteria2 is for the subscription apps (Happ, or apps on the mihomo core such as kl!ck, Clash Verge and FlClash): one link carries every server. AmneziaWG is for AmneziaVPN: every device gets a key of its own. The defaults work for a start. For Hysteria2 look at one field, the certificate: Let's Encrypt needs a domain whose A record points at the node, with TCP 80 and 443 open on it; a self-signed (pinned) certificate works with a bare IP.
- **Group.** The setup wizard created the group "Everyone". The **Right after it is created** block at the bottom of the profile form puts the profile on your node and into that group in one pass. A group without profiles gives no access.
- **User.** **Users → New user**: a name and a group. The defaults are a 100 GB quota, a monthly reset, 30 days, 5 devices and all nodes. The subscription link is copied to your clipboard at once.

The details are on [First users](getting-started/first-users.md).

```tour
Users [New user]* (1)

Name {Alice} (2) | Group {Everyone} (2)
Quota {100} (3) | Term {30} (3) | Devices {5} (3)
[Create]* (4)
```

1. **New user.** Users → New user.
2. **Name and group.** The group decides which profiles the person gets.
3. **Limits.** Quota, term and the number of devices. The defaults work for a start.
4. **Create.** The subscription link is copied to your clipboard at once.

*Step four*

## Send the link

On the user's page, the **Subscription link** button shows the link, its QR code and **Copy to send**. Send the link in a private message: it opens a page with instructions for the person's platform, the apps to install and a button that adds the subscription. A person with AmneziaVPN makes a key for the device on the same page when **Devices on the page** is on in **Subscriptions → User page**. If page passwords are on, **Copy to send** puts the link and the password into one message. **New link** replaces the old link at once: use it when a link went further than you wanted, and delete the devices you do not recognise.

You know it works when a device appears in the user's **Devices** list, the person shows online on the node's page and the Overview, and traffic starts to count. More on [User page](guide/user-page.md).

*Next*

## Before you hand out links

- [Health](operations/health.md): client-eye checks, the node doctor and alerts.
- [Security](operations/security.md): admin sign-in, roles, sessions, the decoy site and the hidden admin.
- [Encrypted backups](operations/backups.md): set up R2, keep the offline recovery key and restore a panel.

## All pages

### Getting started

**Understand**

- [Overview](getting-started/overview.md): what Mistgate is and its concepts: panel, node, profile, server on a node, user, group, device, subscription, user page.
- [Requirements](getting-started/requirements.md): what the panel and the nodes need, and what you need to build from source.

**Panel**

- [Install the panel](getting-started/install-panel.md): from a fresh Linux server to the owner account in the admin.
- [Install the Cloudflare edition](getting-started/install-edge.md): the panel on Cloudflare Workers instead of a server, with `mistgate edge deploy` (a preview).

**Nodes**

- [Add a node](getting-started/add-node.md): the two ways to add a node, the manual install command, and removing a node.
- [Install a node over SSH](getting-started/ssh-install.md): the panel installs the agent itself; install jobs and the saved SSH access.

**AI**

- [AI agent guide](getting-started/ai-agents.md): ready prompts to install the panel, run the fleet through MCP and contribute to the code.

**People**

- [First users](getting-started/first-users.md): put a profile on a node, give it to a group, create a user and send the link.

### Guide

**Nodes and profiles**

- [Nodes](guide/nodes.md): the node page, its status and what the agent does on the host.
  - [List and bulk actions](guide/nodes/list.md): the columns and filters of the list, who gets a node, actions on several nodes at once, the Load view.
  - [A node's page](guide/nodes/page.md): the header and banner, Overview, Profiles, Exit, History and Doctor.
  - [Ways in](guide/nodes/entries.md): how people reach a node, the port check, the IPv6 entry.
  - [Server and measuring](guide/nodes/server.md): the node's fields, measuring the capacity and the channel, retiring a node.
  - [Agent version and drift](guide/nodes/agent.md): an outdated agent, capabilities, state drift, the clock.
- [Profiles](guide/profiles.md): what a profile is and how it becomes a server on a node.

**Protocols**

- [Hysteria2](guide/hysteria2.md): Hysteria2 profile settings, certificates and obfuscation.
- [VLESS REALITY](guide/vless.md): VLESS profiles over TCP and XHTTP, when to choose them over Hysteria2, how to pick a REALITY target, ports and apps.
- [VLESS and Hysteria2 on one node](guide/vless-and-hysteria2.md): who listens where, what happens to the Hysteria2 site and to Let's Encrypt when VLESS takes TCP 443, and how to try VLESS with a few people.
- [One 443 for everyone](guide/shared-port.md): how VLESS, TrustTunnel and MTProto share TCP 443 of one node by name, what cannot be shared, what a stranger sees, the DNS records, setting it up in the admin and through MCP, the card of the port and its limits.
- [MTProto (Telegram proxy)](guide/mtproto.md): a proxy for the Telegram app only (experimental): the two choices of the name in the handshake, the person's key and link, relays, and its limits.
- [TrustTunnel](guide/trusttunnel.md): a VPN over ordinary HTTPS with official apps on every platform (experimental): what it needs, the settings, the person's `tt://` key, and its limits.
- [DNS tunnel](guide/dns-tunnel.md): an emergency channel inside DNS queries for networks where only DNS gets out (experimental): the domain it needs, the two records at the registrar and their check, the settings, and who receives it.
- [AmneziaWG](guide/amneziawg.md): AmneziaWG 2.0 and 3.1 profiles, userspace or the kernel module, devices and keys.
- [WireGuard](guide/wireguard.md): plain WireGuard for routers, NAS and TV boxes, a file or a QR code per device.
- [Remote sign-in to routers](guide/router-remote-sign-in.md): how the owner opens the page of a router with Mistgate from the panel: the node and domain, the CAA records, the consent at home and the one-time link.
- [WARP](guide/warp.md): sending a profile's traffic out through Cloudflare WARP.
- [Relays through an entry node](guide/relays.md): when a relay helps people whose network blocks a node, what it cannot solve, what the entry sees, and how to add one.

**People and subscriptions**

- [Users and groups](guide/users-and-groups.md): users, groups, devices, traffic limits and terms.
- [Subscriptions](guide/subscriptions.md): one link per person and which format each app gets.
  - [The link and formats](guide/subscriptions/link.md): the link, the six formats, which profile works where, the rules by User-Agent, the protection of links.
  - [What the apps receive](guide/subscriptions/apps.md): headers, server names, the device limit, app versions, what a refused device sees.
  - [Templates and headers](guide/subscriptions/templates.md): your own response headers, Mihomo templates, routing for Happ and INCY.
- [Client apps](guide/client-apps.md): which app on which platform, what each receives, one-tap add links, kl!ck, and setting the apps up in the admin and through MCP.
- [User page](guide/user-page.md): the person's own page with instructions, a QR code and traffic.
- [Notifications to people](guide/notifications.md): the people's Telegram bot, the kinds of notice and their modes, drafts the owner approves, incidents when access is down, and the settings.

**Network and protection**

- [DNS](guide/dns.md): DNS presets for users and groups, and the DNS of the nodes.
- [Torrent protection](guide/torrent-protection.md): the per-node BitTorrent blocker, what it catches and what its events show.
- [Your own decoy site](guide/decoy-site.md): replace the built-in decoy page with a small site of your own, and a ready prompt for an AI agent that invents a unique one.
- [Panel at home behind NAT (subscription host)](guide/subscription-host.md): run the panel without a public address; one node serves the subscription address and the agents' link on a subdomain over a bridge the panel opens; requirements, readiness, moving, turning off, moving a public panel home.

**Assistant**

- [Assistant](guide/assistant.md): a cloud model in the admin that answers about nodes, people and errors and prepares changes you apply; providers, where the data goes, memory and limits.

### Operations

**Monitoring**

- [Health](operations/health.md): client-eye checks, the node doctor and alerts.
  - [Client-eye checks](operations/health/checks.md): how the panel tests every profile as a real client: the matrix, the numbers, MTProto and the UDP notice.
  - [Node doctor](operations/health/doctor.md): the 26 checks of the host, the eleven one-click fixes and accepting a warning.
  - [Alerts](operations/health/alerts.md): how alerts open and close, their kinds, badges, buttons and muting.
- [Reachability](operations/reachability.md): whether the nodes open from inside a country: Globalping, the block lists, the TSPU probe, each node's week and the alert.
- [Own probes](operations/probes.md): a router or a server of yours inside a country checks the nodes from its own network; Keenetic, install, update, remove, what it does and what the provider sees.
- [Telegram alerts](operations/telegram-alerts.md): the bot, linking your chat, what is sent and to whom, and the panel watcher.
- [Panel watcher](operations/panel-watcher.md): Cloudflare checks the panel once a minute and reports outages in Telegram.

**Updates**

- [Updates](operations/updates.md): node self-update, updating a node now or on a schedule, rollbacks, and updating the panel.
  - [Trust and the bundle](operations/updates/trust.md): the release key, the signed manifests, where the node bundle comes from and the download sources.
  - [Updating nodes](operations/updates/nodes.md): a rollout with a canary, one node now or later, the safety net, pause, cancel and rollback.
  - [Updating the panel](operations/updates/panel.md): the Update panel button, the backup, the self-return, a non-root service and manual updates.
  - [Channels and old agents](operations/updates/channels.md): Stable, Testing and Development, and the agents that are updated by hand once.
  - [Server operating system](operations/updates/os.md): kernels, security updates and reboots of the servers from the panel, and the job codes.
- [Releases and signing](operations/releases.md): the release key, reproducible builds, signing and publishing, a bundle of your own.

**Protection**

- [Encrypted backups](operations/backups.md): configure R2, protect the offline recovery identity and restore a panel.
- [Security](operations/security.md): admin sign-in, roles, step-up, sessions, audit, the decoy site and the hidden admin, the data directory and backups, recovering access.

**When something breaks**

- [Troubleshooting](operations/troubleshooting.md): common problems and how to find their cause.

### Roadmap

- [Status and roadmap](roadmap/status.md): what the current release does, what comes next, and the known limits.

### Reference

**Commands and settings**

- [CLI](reference/cli.md): every `mistgate` and `mistgate-node` command and flag.
  - [Panel commands](reference/cli/panel.md): the commands of `mistgate`: serve, setup, backup, auth, admin-address, mcp, release, edge and version.
  - [Node agent commands](reference/cli/node.md): the commands of `mistgate-node` with their flags and environment variables.
- [Configuration](reference/configuration.md): every `serve` and `setup` flag, every `MISTGATE_*` environment variable, and the data directory layout.

**Automation**

- [API](reference/api.md): the Connect API, API tokens and their profiles.
- [MCP](reference/mcp.md): the MCP server, the stdio proxy, the tools, plan / apply and approvals.
  - [Read tools](reference/mcp/read.md): the tools that change nothing, what each returns and which profile sees it.
  - [Change tools](reference/mcp/write.md): the plan and apply pairs, the arguments of each tool and where the owner is needed.
  - [Plan and apply](reference/mcp/plan.md): how plan, then apply works and which changes wait for the owner.
  - [Node check tools](reference/mcp/checks.md): the tools that read the node checks and the integrations status.

**How it works**

- [Architecture](reference/architecture.md): how the panel, the agents and the clients talk to each other.
- [FAQ](reference/faq.md): short answers to common questions.

**Comparisons**

- [Comparison with other panels](reference/comparison.md): Mistgate next to 3x-ui, Marzban, PasarGuard, Remnawave, Hiddify Manager and s-ui, with sources.
- [Benchmarks](reference/benchmarks.md): memory, CPU, start time and load of Mistgate next to 3x-ui, Remnawave and PasarGuard on the same small server, with the method and the limits.
  - [Results](reference/benchmarks/results.md): what changed since October, the tables for one panel and for one server with Hysteria2.
  - [Method and profiling](reference/benchmarks/method.md): the profiling of Mistgate, the method of the measurements and the engine benchmark suite.

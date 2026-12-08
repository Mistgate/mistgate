---
title: Mistgate documentation
seoTitle: "Mistgate documentation: install, nodes, protocols, API"
description: What is in the documentation, where to find it, and the order to read it in.
---

Mistgate is a self-hosted panel for your own VPN fleet: one binary for the panel, one for the node agent, Hysteria2, VLESS REALITY and AmneziaWG in one subscription. This documentation describes what the code does today; features that are still being built are marked **Planned**.

## What is where

| Section | For |
|:--|:--|
| Getting started | The concepts, what you need, and the path from an empty server to the first user with a working subscription. |
| Guide | Day-to-day work in the admin: nodes, profiles, protocols, WARP, users, subscriptions, client apps, the user page, DNS. |
| Operations | Keeping the fleet healthy, updated and safe, and what to do when something breaks. |
| Roadmap | What is done, what is being tested, what comes next, and the known limits. |
| Reference | Exact commands, flags, environment variables, the API, the MCP server and how the parts fit together. |

## Reading order for a new admin

1. [Overview](getting-started/overview.md) and [Requirements](getting-started/requirements.md): what a panel, a node and a profile are, and what servers you need.
2. [Install the panel](getting-started/install-panel.md) from the official release, by hand or with the install prompt of the [AI agent guide](getting-started/ai-agents.md). Or, as a preview, [on Cloudflare Workers](getting-started/install-edge.md) with no server of your own.
3. [Install a node over SSH](getting-started/ssh-install.md), or [add a node](getting-started/add-node.md) with a command you run yourself.
4. [First users](getting-started/first-users.md): a profile on the node, a group, a user, a subscription link.
5. [Health](operations/health.md), [Security](operations/security.md) and [encrypted backups](operations/backups.md) before you give links to other people.
6. The Guide pages as you need them; the Reference when you script or automate.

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
- [AmneziaWG](guide/amneziawg.md): AmneziaWG 2.0 and 3.1 profiles, userspace or the kernel module, devices and keys.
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
  - [Node doctor](operations/health/doctor.md): the 23 checks of the host, the ten one-click fixes and accepting a warning.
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

**How it works**

- [Architecture](reference/architecture.md): how the panel, the agents and the clients talk to each other.
- [FAQ](reference/faq.md): short answers to common questions.

**Comparisons**

- [Comparison with other panels](reference/comparison.md): Mistgate next to 3x-ui, Marzban, PasarGuard, Remnawave, Hiddify Manager and s-ui, with sources.
- [Benchmarks](reference/benchmarks.md): memory, CPU, start time and load of Mistgate next to 3x-ui, Remnawave and PasarGuard on the same small server, with the method and the limits.
  - [Results](reference/benchmarks/results.md): what changed since October, the tables for one panel and for one server with Hysteria2.
  - [Method and profiling](reference/benchmarks/method.md): the profiling of Mistgate, the method of the measurements and the engine benchmark suite.

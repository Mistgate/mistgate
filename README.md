<div align="center">

<img src="web/public/favicon.svg" width="96" height="96" alt="Mistgate logo">

<h1>Mistgate</h1>

<p>A self-hosted panel for a small VPN: a few servers of your own and the people you share them with.</p>

<p>
<a href="#is-it-stable"><img alt="Status: beta" src="https://img.shields.io/badge/status-beta-f2c46b"></a>
<a href="https://github.com/Mistgate/mistgate/releases/latest"><img alt="Latest release" src="https://img.shields.io/github/v/release/Mistgate/mistgate?sort=semver&color=b8acf2"></a>
<a href="https://github.com/Mistgate/mistgate/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/Mistgate/mistgate/actions/workflows/ci.yml/badge.svg?branch=main"></a>
<a href="LICENSE"><img alt="Licence: AGPL-3.0" src="https://img.shields.io/github/license/Mistgate/mistgate?color=b8acf2"></a>
<a href="https://x.com/mistgateapp"><img alt="Mistgate on X" src="https://img.shields.io/badge/X-%40mistgateapp-000000?logo=x&logoColor=white"></a>
</p>

<p><a href="https://mistgate.app/docs/"><b>Docs</b></a> · <a href="#quick-start"><b>Install</b></a> · <a href="#protocols"><b>Protocols</b></a> · <a href="#what-it-does"><b>Features</b></a> · <a href="#is-it-stable"><b>Is it stable?</b></a> · <a href="#compared-with-other-panels"><b>Compare</b></a></p>

<p><a href="README.ru.md">Русский</a> · <a href="README.zh.md">简体中文</a> · <a href="README.fa.md">فارسی</a> · <a href="README.tr.md">Türkçe</a></p>

</div>

<img alt="A demo of Mistgate: a node is added over SSH from the browser, gets a profile, comes online and appears on a person's page" src="docs/images/video/hero-en.webp" width="100%">

You install the panel on one server and connect your VPN servers to it as nodes. The rest is done in the browser.

- **One link per person.** Their app takes every server they may use from it. In a browser the same link opens a page with instructions.
- **The panel sets up the servers.** It logs in over SSH, installs its agent and applies your protocol settings.
- **The panel tests them too.** Every 5 minutes it connects to each server the way an app does, and raises an alert when that fails.
- **VPN traffic does not go through the panel.** An app connects straight to a node, and nodes keep working while the panel is down.

No Docker and no database server: two Go binaries, SQLite and systemd.

## Quick start

You need:

- a server for the panel: Linux on amd64 or arm64 with systemd, TCP ports 80 and 443 free;
- a domain that points straight at that server, without a CDN (here `panel.example.com`);
- at least one more server for the VPN itself: Ubuntu 22.04 or newer, or Debian 12 or newer.

On the panel's server, run:

```sh
curl -fsSL https://mistgate.app/install.sh | sudo bash -s -- --public-url https://panel.example.com
```

The installer checks the signature of the release, starts the panel under systemd and prints a one-time setup link that works for 30 minutes. It does not change the firewall. To check the signature it needs `openssh-client` with `ssh-keygen -Y verify`, or OpenSSL 3.2 or newer. Options and manual setup: [Install the panel](docs/en/getting-started/install-panel.md).

Then:

1. Open the setup link and create the owner account, with a passkey or with a password and an authenticator code.
2. Add a VPN server in **Nodes → Add node** ([Add a node](docs/en/getting-started/add-node.md)).
3. Make a profile in **Profiles → New profile** and put it on the node. A profile is the settings of one protocol.
4. Add a person in **Users** and send them their link ([First users](docs/en/getting-started/first-users.md)).

An AI agent that can run `ssh` can do the installation with [this prompt](docs/en/getting-started/ai-agents.md#install-mistgate-with-an-ai-agent). You still create the owner account yourself.

## Protocols

| Protocol | Opens with |
|:--|:--|
| **[Hysteria2](docs/en/guide/hysteria2.md)**<br>UDP (QUIC), on the official core. Salamander obfuscation, port hopping. | Happ, apps on the Mihomo core, sing-box apps |
| **[VLESS](docs/en/guide/vless.md)**<br>TCP, on xray-core. REALITY, or TLS directly and behind a CDN. | Happ, apps on the Mihomo core, sing-box apps |
| **[AmneziaWG](docs/en/guide/amneziawg.md)**<br>UDP. Versions 3.1 and 2.0, a separate key for each device. | AmneziaVPN, apps on the Mihomo core |
| **[TrustTunnel](docs/en/guide/trusttunnel.md)** (experimental)<br>A VPN inside ordinary HTTPS with a real certificate. | The official TrustTunnel apps, the Mistgate app |
| **[MTProto](docs/en/guide/mtproto.md)** (experimental)<br>A proxy for Telegram only, not a VPN. | Telegram |
| **[Mist](docs/mist-v1.md)** (experimental)<br>Mistgate's own protocol. The connection holds when the device moves to another network. | The Mistgate app, 0.1.11 or newer |
| **[DNS tunnel](docs/en/guide/dns-tunnel.md)** (experimental)<br>TCP inside DNS queries, for networks where nothing else gets out. Slow: enough for messages and light pages. | The Mistgate app, 0.1.12 or newer |

The experimental protocols are new and not proven in the field. Try one on one or two people first.

The subscription link carries Hysteria2, VLESS and AmneziaWG, and the panel picks the format by the app that asks. Some apps cannot read every profile: see [what works where](docs/en/guide/subscriptions/link.md#what-works-where). Keys for AmneziaVPN, TrustTunnel and Telegram are on the person's page.

[Mistgate for Windows](https://github.com/Mistgate/mistgate-client) is the project's own app. It works with these panels and with ordinary subscription links.

VMess, Trojan, Shadowsocks, TUIC and plain WireGuard are not supported. To add a protocol, see [the protocol plugin contract](docs/en/reference/architecture.md#the-protocol-plugin-contract).

## What it does

<img alt="How Mistgate fits together: you use the admin, an app takes its link from the panel, VPN traffic goes from the app to the node, the node keeps a connection to the panel" src="docs/en/diagrams/how-it-fits.svg" width="720">

The clips below show the real admin with invented data.

<table>
<tr>
<td width="50%">
<h3>Add a server from the browser</h3>
<p>Type the server's address and compare its SSH key with the one your hoster shows. The panel logs in with its own key or a password, opens the ports in an active UFW or firewalld and installs the signed agent. Or run a one-time command on the server yourself and give the panel no SSH access.</p>
<p><a href="docs/en/getting-started/add-node.md">Docs →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/addnode-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/addnode-light-en.webp"><img alt="The New node window: the server's address, the login, the checks and the install steps, until the node is connected" src="docs/images/readme/addnode-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>One link and a page for each person</h3>
<p>The page, in five languages, has instructions for the person's phone or computer, the days and traffic left, and their devices. You limit the traffic, the term and the number of devices; groups decide which servers a person gets.</p>
<p><a href="docs/en/guide/users-and-groups.md">Groups</a> · <a href="docs/en/guide/user-page.md">Docs →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/link-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/link-light-en.webp"><img alt="A person's card in the admin: traffic, the subscription link and the window with its QR code" src="docs/images/readme/link-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>Checks from the client's side</h3>
<p>A server can be online and still not let people through. So every 5 minutes the panel opens a real tunnel to each profile on each node. After two failures in a row you get an alert. Each node also runs 23 checks of its own server.</p>
<p><a href="docs/en/operations/health.md">Docs →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/health-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/health-light-en.webp"><img alt="The table of checks: nodes against protocols with the response time, and a failing node opened to show the reason" src="docs/images/readme/health-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>Several protocols on one TCP 443</h3>
<p>Many networks let through only TCP 443. On that port one node can serve VLESS, TrustTunnel and MTProto together. The agent reads the name the client asks for and passes the connection on without decrypting it.</p>
<p><a href="docs/en/guide/shared-port.md">Docs →</a></p>
</td>
<td width="50%"><img alt="One TCP 443, several services: the agent hands each connection to a service by the name in it" src="docs/en/diagrams/shared-443.svg" width="100%"></td>
</tr>
<tr>
<td width="50%">
<h3>Updates with a way back</h3>
<p>Nodes do not update without you. One node goes first and has up to 5 minutes to pass its checks, then the others follow. A node that fails gets its previous version back, and the update pauses. The panel, too, goes back if its new version does not stay up.</p>
<p><a href="docs/en/operations/updates.md">Docs →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/updates-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/updates-light-en.webp"><img alt="The Updates page: the first node is updated and checked, then the rollout moves on" src="docs/images/readme/updates-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>AI prepares changes, you approve them</h3>
<p>The assistant runs on a cloud model with your own API key, and what it reads goes to that provider. Nothing changes until you press <b>Apply</b>. An outside agent connects through MCP: its changes to nodes, profiles and shared settings wait for your approval. It can change a few people without it, by default up to 10 an hour.</p>
<p><a href="docs/en/reference/mcp.md">MCP</a> · <a href="docs/en/guide/assistant.md">Docs →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/assistant-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/assistant-light-en.webp"><img alt="The assistant: a question, the answer with proposed changes, Approve and apply, and the line that it was applied" src="docs/images/readme/assistant-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>Decoy sites from a template</h3>
<p>A stranger who opens a node or the panel sees an ordinary website. Pick a country and one of ten kinds, and the panel builds a site in that country's language. You can also use your own. The admin is behind a secret path or host name.</p>
<p><a href="docs/en/guide/decoy-site.md#a-site-from-a-template">Docs →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/decoys-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/decoys-light-en.webp"><img alt="The Site from a template window: a country, a kind, the preview of the new site and the Another variant button" src="docs/images/readme/decoys-dark-en.webp" width="100%"></picture><br><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/decoys-sites-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/decoys-sites-light-en.webp"><img alt="Five sites of five kinds made by the generator, passing by" src="docs/images/readme/decoys-sites-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>Encrypted backups</h3>
<p>Copies go to your Cloudflare R2 bucket or to a file, encrypted before they leave the panel. A restore shows what is in the copy before it changes anything, and the data from before is kept.</p>
<p><a href="docs/en/operations/backups.md">Docs →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/backups-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/backups-light-en.webp"><img alt="The Restore from a backup window: the file is checked, the panel restores its data and comes back" src="docs/images/readme/backups-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>Updates of the servers' systems</h3>
<p>See which servers wait for security updates or a reboot, without logging in to each one. Update one server, or tick several and run them in turn. The first real failure stops the run.</p>
<p><a href="docs/en/operations/updates/os.md">Docs →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/os-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/os-light-en.webp"><img alt="The Server systems tab: servers with their kernels and waiting updates, one is installing them, done" src="docs/images/readme/os-dark-en.webp" width="100%"></picture></td>
</tr>
<tr>
<td width="50%">
<h3>Exit through WARP</h3>
<p>A profile can send its traffic out through Cloudflare WARP, with one account per node. The panel checks that the tunnel works and which sites block it. When WARP is down, the traffic does not leave from the node's own address.</p>
<p><a href="docs/en/guide/warp.md">Docs →</a></p>
</td>
<td width="50%"><picture><source media="(prefers-color-scheme: dark)" srcset="docs/images/readme/warp-dark-en.webp"><source media="(prefers-color-scheme: light)" srcset="docs/images/readme/warp-light-en.webp"><img alt="The WARP card of a node: the tunnel is up and the egress check passes, then a card where the tunnel is down" src="docs/images/readme/warp-dark-en.webp" width="100%"></picture></td>
</tr>
</table>

### And also

- **Ways around blocks.** A [relay](docs/en/guide/relays.md) takes people to a server through another of your nodes. [Reachability](docs/en/operations/reachability.md) checks whether your servers open from inside a country; it is off by default, and most of its sources cover only Russia.
- **DNS for the apps.** [Presets](docs/en/guide/dns.md) choose the DNS servers, block ads and send a country's sites past the VPN. Give one to a group or to one person.
- **Telegram.** One bot sends [alerts to the admin](docs/en/operations/telegram-alerts.md). Another [writes to people](docs/en/guide/notifications.md) when their term or traffic runs out or their servers are down. Both are off until you set them up.
- **Care of the servers.** See the reputation of a node's address and which sites open from it (since [v0.2.3](https://github.com/Mistgate/mistgate/releases/tag/v0.2.3)), [close the server with UFW](docs/en/guide/nodes/server.md#server), [block BitTorrent](docs/en/guide/torrent-protection.md).
- **No public server for the panel.** It can run [at home behind NAT](docs/en/guide/subscription-host.md), or [on Cloudflare Workers](docs/en/getting-started/install-edge.md) as a preview. Neither has been proven in the field yet.

Some defaults are chosen for people in Russia. All of them can be changed in the settings.

## Is it stable?

It is a beta, and it is young: v0.1.0 came out on 3 October 2026. Until 1.0 the API, the stored settings and the node protocol may change. Upgrades from older versions are not tested automatically yet. What is left before 1.0: [Status and roadmap](docs/en/roadmap/status.md).

I run it on my own six servers for family and friends.

- **Connections.** A node works on its last settings while the panel is down, and a change to a person does not restart the server. In the [benchmark](docs/en/reference/benchmarks.md), adding and removing users and restarting the panel dropped no connection.
- **Tests.** [CI](.github/workflows/ci.yml) runs on every push: tests of the panel, the agent and the admin, a race detector, `govulncheck`, the installer on Debian and Ubuntu. [An end-to-end run](scripts/e2e-wsl.sh) with real clients (Hysteria2, AmneziaWG, Xray, mihomo, sing-box) is started by hand before every release.
- **Signed releases.** GitHub Actions builds each tag as a draft. I rebuild it from the tag on a machine with the offline release key and sign only binaries that match byte for byte. The panel and the nodes install only signed builds. [Releases and signing](docs/en/operations/releases.md)

Mistgate is written with AI coding agents. I review what they write and decide what is merged and released; the checks above are the same for their code as for anyone's. Commits made with an agent carry a `Co-Authored-By` line, and the rules for agents are in [AGENTS.md](AGENTS.md).

## Compared with other panels

**Others are ahead** in the number of protocols, the size of the community, admin roles and Telegram bots. Take one of them if you need VMess, Trojan, Shadowsocks, TUIC or plain WireGuard, several admins, or a panel you run from Telegram.

**Mistgate is different** in how it looks after the servers: it adds them over SSH, tests them through a real tunnel and installs only signed updates. AmneziaWG has a separate key for each device.

**Memory.** The idle panel takes 39-44 MiB against 73-76 for 3x-ui. With the VPN on the same server it is the other way round: 92 MiB against 81.

<details>
<summary>Table: Mistgate, 3x-ui, Remnawave, Hiddify, PasarGuard, s-ui</summary>

| | Mistgate | 3x-ui | Remnawave | Hiddify | PasarGuard | s-ui |
|:--|:--|:--|:--|:--|:--|:--|
| Runs without Docker | ✅ | ✅ | ❌ | ✅ | 🟡 partial | ✅ |
| Database | SQLite | SQLite or PostgreSQL | PostgreSQL + Redis | MySQL + Redis | SQLite, MySQL, MariaDB or PostgreSQL | SQLite |
| Panel RAM, idle | 39-44 MiB¹ | 73-76 MiB¹ | 436-464 MiB¹ | not measured | 273-277 MiB¹ | not measured |
| Add a node from the panel (SSH) | ✅ | ❌ | ❌ | ❌ | ❌ | ? |
| Hysteria2 | ✅ native | ✅ | 🟡 partial | ✅ | ✅ | ✅ |
| VLESS REALITY | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ |
| AmneziaWG | ✅ native, 2.0 and 3.1 | ✅ 3.1 | ❌ | ❌ | ❌ | ❌ |
| TrustTunnel | ✅ experimental | ❌ | ❌ | ❌ | ❌ | ❌ |
| Telegram proxy (MTProto) | ✅ experimental | ✅ | ❌ | ✅ | ✅ in the source | ❌ |
| WireGuard | ❌ | ✅ | 🟡 core config only | ✅ | ✅ | ✅ |
| TUIC | ❌ | ✅ | ❌ | ✅ | 🟡 sing-box core, only in the source | ✅ |
| VMess, Trojan, Shadowsocks | ❌ | ✅ | 🟡 partial | ✅ | ✅ | ✅ |
| Xray JSON or sing-box subscriptions | ✅ both | Xray JSON | ✅ both | ✅ both | ✅ both | sing-box |
| Relay through an entry node | ✅ | 🟡 outbound chaining | 🟡 bridge by hand | ✅ relay domains | ? | ? |
| Decoy site | ✅ | 🟡 Hysteria2 only | ? | ✅ | ? | ? |
| Device limit | ✅ | ✅ | ✅ | ? | ✅ | ? |
| Several admins with roles | ❌ one admin | ? | ❌ | ✅ | ✅ | ? |
| Health checks and alerts | ✅ client-eye checks, node doctor, reachability from a country | ✅ tunnel monitor (opt-in) | ✅ status, Prometheus | 🟡 partial | 🟡 partial | 🟡 status only |
| Telegram bot | 🟡 alerts for admins, notices to people | ✅ | 🟡 partial | ✅ | ✅ | 🟡 third-party bot |
| Built-in MCP server for AI agents | ✅ | ❌ | ❌ | ? | ? | ? |

¹ Private memory of the whole panel group, idle, 0 to 200 users, no node attached, on a 1 vCPU / 1 GB test server (3x-ui includes its Xray core and fail2ban). Method, versions and limits: [Benchmarks](docs/en/reference/benchmarks.md). "?" means the project's own README and docs do not say. "❌" for another project means it says so itself, or its source code does not mention the feature (a code search on 2026-11-24). "native" means the protocol's own core runs on the node, not a reimplementation inside Xray or sing-box.

</details>

All the sources, checked on 9 October 2026 and in part on 24 November: [Comparison with other panels](docs/en/reference/comparison.md).

## Documentation

Everything is on [mistgate.app](https://mistgate.app/docs/) and in [`docs/`](docs/README.md).

- To start: [Overview](docs/en/getting-started/overview.md), [Requirements](docs/en/getting-started/requirements.md), [First users](docs/en/getting-started/first-users.md)
- To run it: [Health](docs/en/operations/health.md), [Updates](docs/en/operations/updates.md), [Backups](docs/en/operations/backups.md), [Troubleshooting](docs/en/operations/troubleshooting.md)
- To automate: [CLI](docs/en/reference/cli.md), [API](docs/en/reference/api.md), [MCP](docs/en/reference/mcp.md), [Architecture](docs/en/reference/architecture.md)

## Contributing

Bug reports, fixes and documentation are welcome. [CONTRIBUTING.md](CONTRIBUTING.md) has the build, the code map and the checks. For a coding agent there is [AGENTS.md](AGENTS.md) and [a ready prompt](docs/en/getting-started/ai-agents.md#contribute-with-a-coding-agent).

CI runs on [Blacksmith](https://www.blacksmith.sh/) runners, thanks to their startup program.

## Security

Report vulnerabilities privately: see [SECURITY.md](SECURITY.md). Back up the panel's data directory, `/var/lib/mistgate`: it holds the database, the master key and the CA your nodes trust.

## Licence

[GNU Affero General Public License v3.0 only](LICENSE). If you run a modified panel for others, the "Source code" link in its admin (`serve --source-url`) should point to your source.

## Star History

<a href="https://www.star-history.com/?repos=mistgate%2Fmistgate&type=date&legend=top-left">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/chart?repos=mistgate/mistgate&type=date&theme=dark&legend=top-left" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/chart?repos=mistgate/mistgate&type=date&legend=top-left" />
   <img alt="Star History Chart" src="https://api.star-history.com/chart?repos=mistgate/mistgate&type=date&legend=top-left" />
 </picture>
</a>

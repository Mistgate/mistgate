---
title: Status and roadmap
description: What Mistgate releases already do, what is being tested now, what comes next and what 1.0 needs, and the known limits of the current release.
meta:
  Stage: beta
  Current release: v0.2.4
  Before 1.0: the API and the node protocol may change
---

Mistgate is in **beta**; the current release is `v0.2.4`. It runs in production, but the API, the stored settings and the node protocol may still change before 1.0. The rest of these docs describe only what the code does today; the plans are on this page. The plans have no dates: "Next" and "Later" give the order, not a schedule.

```roadmap
- status: released
  title: Released
  meta: v0.1.0 – v0.2.4
  lead: Everything below is in a release and in the docs. First what the current release brought, then the rest by admin section.
  cards:
    - title: New in the current release
      icon: tag
      release: v0.2.4
      tag: 0.2.x
      current: true
      points:
        - "**Fix in v0.2.4.** Certain requests to a VLESS server over XHTTP no longer stop the node's agent. Update the nodes that have such a profile; updating only the panel is not enough."
        - "**New in v0.2.3: node checks.** Every node has a **Checks** tab: the country and reputation of its address and what people get from it, which sites open and the step where a site stops, whether Russia sees the node's ports, a latency map and packet loss, and a weekly speed check to your own node in Russia; **Nodes → Checks** compares the whole fleet. Once a day each node contacts about twenty outside services. See [Node check tools](../reference/mcp/checks.md)."
        - "**Mist and the DNS tunnel (both experimental).** Mist is Mistgate's own protocol: open downloads carry on when the network or the relay changes; its profile is made in the ordinary wizard, and only the Mistgate app connects with it. The DNS tunnel is an emergency channel inside DNS queries, now set up in the admin, with a check of its records. See [Profiles](../guide/profiles.md) and [DNS tunnel](../guide/dns-tunnel.md)."
        - "**A new subscription page.** Announcements, \"What's new\", an FAQ in five languages, for each server what opens on it and how it works from Russia, and a server picker for YouTube, Discord and others; the page no longer shows node addresses. See [User page](../guide/user-page.md)."
        - "**A firewall from the panel, and integrations.** The **Protection** card on the **Server** tab closes the server's extra ports with UFW; if SSH stops answering, the change rolls back. Integrations are one list with one status and a **Needs attention** block, with five new alerts. See [Server](../guide/nodes/server.md#server)."
        - "**Notifications, and changes for many people at once.** A person is told when the server of their AmneziaWG key is down and when it is back (by default you approve each such message first); the nodes of many people are changed in one step through the API, the assistant and MCP; OpenCode Go is a built-in assistant provider. See [Notifications to people](../guide/notifications.md)."
        - "**Updating from v0.2.2.** Make a backup, update the panel first, then the nodes. Database migrations 00173 to 00179 apply when the panel starts; migration 00173 removes the inbounds left by retired nodes and cannot be undone. Subscription links and device keys do not change. The firewall from the panel, node checks, Mist, the DNS tunnel and the speed check need the new agent; redeploy the watcher Worker from this release."
        - "**Fixes in v0.2.3.** Happ on iOS no longer stops on the tunnel memory limit; a profile left on a retired node can be deleted; the announcement switch hides the announcement again; the fleet table shows the speed to Russia; the node wizard recognises a server that already runs a node."
        - "**New in v0.2.2: notifications to people.** The panel writes to people through its own Telegram bot and in the Mistgate app: the term or the traffic running out, a new link, a removed device; one message when every server of a person is down, and broadcasts from **Users → Broadcast**. See [Notifications](../guide/notifications.md)."
        - "**A panel at home behind NAT.** One node can be the subscription host: it serves the subscription address and the agents' link on a subdomain. See [Subscription host](../guide/subscription-host.md)."
        - "**Relays over IPv6 and your order of servers.** The leg between a relay's entry and its exit can go over IPv6, and an Auto relay moves between IPv4 and IPv6 by itself; **Order** on **Nodes** and **Profiles → Edit order** set the order in every subscription format. See [Relays](../guide/relays.md)."
        - "**Updating from v0.2.1.** Remove `--admin-listen` and `MISTGATE_ADMIN_LISTEN` from the panel service before you update; the three built-in Russian DNS presets start blocking the Max messenger; an IPv6 relay leg, the subscription host and the DNS tunnel need the new agent."
        - "**The whole interface redrawn.** Every screen, the windows, the phone layout and the person's own page; in **Users → People**, **QR and send** opens one window with the link, the QR code and the page password. See [Client apps](../guide/client-apps.md)."
        - "**Decoy sites: a library and sites from a template.** A library of sites with drafts and versions, put on nodes or on the panel's address; **From a template** builds a site of one of ten kinds for one of seventeen countries, in that country's language; with your own free Pexels or Pixabay key it gets real photographs, served from the node. See [A site from a template](../guide/decoy-site.md#a-site-from-a-template)."
        - "**One TCP 443 for several services.** VLESS (REALITY and TLS), TrustTunnel and MTProto can share one TCP port of a node, told apart by the name the client asks for; when a port is taken, the profile window offers **Put beside on 443**, with a name and the DNS record to add. See [One 443 for everyone](../guide/shared-port.md)."
        - "**TrustTunnel and a bridge for relays (both experimental).** TrustTunnel is a VPN inside ordinary HTTPS with a real certificate, for the official TrustTunnel apps, switched on per person. When a relay's entry cannot reach its exit, the bridge lets the exit connect to the entry; a relay's **Method** is **Auto (recommended)**, **Forwarding only** or **Bridge only**. See [TrustTunnel](../guide/trusttunnel.md) and [Relays](../guide/relays.md)."
        - "**Groups and subscriptions.** A person can be in several groups: the main one decides DNS, the Mihomo template, response headers and the colour, the extra ones add profiles and nodes. The **New node** window asks **Who gets this node**: **Everyone**, **Some groups** or **Nobody yet**. Your own Mihomo templates, response headers and routing for Happ and INCY are set in **Subscriptions**; a DNS preset sends Russian sites direct by a community list. See [Users and groups](../guide/users-and-groups.md) and [DNS](../guide/dns.md)."
        - "**New on nodes.** **Find sites nearby** on the **Profiles** tab scans the node's /24 for a REALITY target of the node's own; **Measure the channel** on the **Server** tab fills the link with 8 streams for 10 seconds each way against your own nodes, only on your command; every 15 minutes each node fetches a list of sites through its WARP, and a WARP+ key is set on the **Exit** tab; a router or a server of yours inside a country can check your nodes from its own network as an own probe (experimental). See [Nodes](../guide/nodes.md), [WARP](../guide/warp.md) and [Own probes](../operations/probes.md)."
        - "**Updating from v0.1.89.** After a backup, update the panel first, then every node. A node with an old agent keeps working, but TrustTunnel, a shared TCP 443, the relay bridge, measuring the channel and the decoy-site library need the new agent. Cancelling a rollout while a step runs works the same for node and system updates, and an update no longer rolls a node back for a profile that was already failing. Do not put the v0.1.89 binary back by hand on upgraded data: restore the backup made before the update. See [Updates](../operations/updates.md)."
        - "**Fixes in v0.2.1.** A relay through a bridge no longer cuts off the end of a transfer; two libraries that had vulnerability warnings are updated; a downloaded config keeps its `.conf` name in Firefox on Android."
    - title: Profiles
      section: profiles
      points:
        - "[Hysteria2](../guide/hysteria2.md) on the official core with Salamander."
        - "[AmneziaWG](../guide/amneziawg.md) 2.0 and 3.1 in userspace or as a kernel module, several profiles per node."
        - "[VLESS](../guide/vless.md) on xray-core: REALITY over XHTTP or TCP (RAW + Vision), with the node's own site or another site as the target; TLS over XHTTP or WebSocket, direct or behind a CDN."
        - "[VLESS and Hysteria2 on one node](../guide/vless-and-hysteria2.md), TCP 443 included."
        - "[MTProto](../guide/mtproto.md), experimental: a proxy for the Telegram app with Fake TLS, one key per person."
        - "[TrustTunnel](../guide/trusttunnel.md), experimental: a VPN inside ordinary HTTPS with a real certificate, switched on per person."
        - "Mist, experimental: Mistgate's own protocol, for the Mistgate app. See [Profiles](../guide/profiles.md)."
        - "[DNS tunnel](../guide/dns-tunnel.md), experimental: an emergency channel for networks where only DNS gets out."
    - title: Nodes
      section: nodes
      points:
        - "[SSH installation](../getting-started/ssh-install.md) from the admin, and through MCP with the owner's approval: a pinned host key, checks before any change, jobs that can be cancelled, retried and resumed after an interruption."
        - "[Enrolling a node by command](../operations/troubleshooting.md#enrollment-fails): `mistgate-node enroll` explains a refused TLS handshake (a CDN or a reverse proxy in front of the panel) and names the flags that fix it."
        - "Saved SSH access, encrypted, with a verified password change; the panel's own SSH key, the server's `authorized_keys` from the node card, and access for nodes installed by command."
        - "[WARP egress](../guide/warp.md) that fails closed when the WARP link drops, and [torrent protection](../guide/torrent-protection.md) on every node."
        - "[Check ports](../guide/nodes/entries.md#ports): UDP delivery and a TCP connection to every port of the node from another node of the fleet."
        - "[Measuring the network capacity](../guide/nodes/server.md#measuring-the-network-capacity) of a node's link."
        - "[A decoy site per node](../guide/decoy-site.md#nodes-three-options): the built-in one, the panel's site or an archive of its own."
        - "[Relays through an entry node](../guide/relays.md): checked before they are switched on, watched every 5 minutes, a copy of the server in subscriptions; AmneziaWG servers too, with a key of their own for the path through the entry."
        - "[IPv6 entry](../guide/nodes/entries.md#ipv6-entry): the node's servers at one of its IPv6 addresses, checked from outside before they are turned on."
        - "[Resources and load](../guide/nodes/list.md#load): what a node and Mistgate itself cost the server, a **Load** view with the room left for more people, a [debug capture](../operations/troubleshooting.md#debug-capture-of-one-node) of one node, a map of the fleet and the ways in as a graph."
        - "[Node checks](../reference/mcp/checks.md) (the **Checks** tab and the fleet view) and closing a server's extra ports with a firewall from the panel (v0.2.3)."
    - title: Users
      section: users
      points:
        - "[Users and groups](../guide/users-and-groups.md): traffic quotas with periods, terms, [devices by device ID](../guide/users-and-groups.md#devices-and-the-device-limit) with a limit in three modes, speed per person and per device; a group also decides which nodes its people reach."
        - "The People tab sorted by any column, with device counts, and bulk actions on several users at once."
        - "A device that has not connected for 30 days frees its place in the limit (v0.1.88). The period is set in **Subscriptions**, from 7 to 365 days, or switched off; the device is not deleted and its keys stay valid (in the trial v0.2.4-dev.4, in **Limit** and **Strict** they do not work while every place is taken)."
    - title: Subscriptions
      section: subscriptions
      points:
        - "One [subscription link](../guide/subscriptions.md) per person: a link list for Happ and similar apps, Mihomo YAML for apps on the mihomo core, [Xray JSON and sing-box JSON](../guide/subscriptions/link.md#xray-json-and-sing-box-json) for apps on those cores."
        - "The [device limit for apps on the link](../guide/subscriptions/apps.md#device-limit-for-apps-on-the-link) in the modes **Only count**, **Limit** and **Strict**."
        - "The [user page](../guide/user-page.md): per-platform instructions, announcements, \"What's new\" and an FAQ, QR codes, `vpn://` keys for AmneziaVPN, and the person's own devices, which they can [rename and remove](../guide/user-page.md#self-service-devices), with a button to copy the link."
        - "[DNS presets](../guide/dns.md), with country lists for \"direct\" (China: Chinese sites direct) and [ads blocked in the apps](../guide/dns.md#ads-and-trackers); on the user page, a DNS choice for the link apps and one per server for the keys."
        - "[Automatic server choice](../guide/subscriptions/link.md#automatic-server-choice): an **Auto** group in the Mihomo and sing-box profiles, and an `Auto` config in Xray JSON, that moves the app to a working server by itself."
    - title: Health
      section: health
      points:
        - "[Client-eye checks](../operations/health/checks.md): every 5 minutes the panel connects to the servers the way an app does, VLESS included (REALITY and TLS, directly or through the CDN)."
        - "[Connection counters](../guide/nodes/page.md#profiles) from the nodes: connections, drops right after connecting, refused keys, handshakes that never complete, time online and unknown keys, per device on a person's page when attribution is available and per profile on the node. Hysteria2 and AmneziaWG event counters, plus VLESS session time and, with an agent from v0.1.79, unknown keys; for Hysteria2 also how connections end (a **frozen** path, a **quiet** client, a close), RTT and loss; counts only, kept 7 days (168 hours)."
        - "The [node journal](../guide/nodes/page.md#journal): the warnings and errors of each node's agent and engines for 7 days, without client addresses, for every admin and in MCP."
        - "The [node doctor](../operations/health/doctor.md): host checks and safe fixes, among them [**Refresh the service**](../operations/health/doctor.md#fixes), which rewrites the agent's systemd unit from the admin, a warning when the server's automatic security updates are off, and the fix **Turn on security updates** on Debian and Ubuntu."
        - "[Reachability](../operations/reachability.md), a section of its own with each node's week: probes inside Russia through Globalping, cheburcheck's volunteer probes and bsbord's mobile SIM probes (Crimea included, with a monthly cap), the antifilter block lists, a TSPU probe from your own node in Russia and the reports of kl!ck users from their own networks, each switched on separately and off by default, with an alert when a node is unreachable from the country; each node is also measured over its IPv6 address when its IPv6 works."
        - "[Response time through an open tunnel and connect time apart from it](../operations/health/checks.md#what-the-numbers-mean), and a [notice when the panel's host loses UDP](../operations/health/checks.md#when-the-panels-server-loses-udp)."
        - "[Alerts](../operations/health/alerts.md) in the admin and in Telegram."
        - "The [panel watcher](../operations/panel-watcher.md): a Cloudflare Worker checks the panel every minute and writes to Telegram when it does not answer."
        - "[Closing an alert](../operations/health/alerts.md#closing) until its problem goes away, and the doctor's [25 checks](../operations/health/doctor.md#the-checks) (26 in the trial v0.2.4-dev.4), among them CPU steal, connection tracking and the agent's open files."
    - title: Updates
      section: updates
      points:
        - "[What's new](../operations/updates.md#whats-new): the release notes between your version and the available one, in the interface language."
        - "[Signed node agent updates](../operations/updates.md), one node at a time, now or on a schedule, with a health gate and automatic rollback."
        - "[System updates of the servers](../operations/updates/os.md#server-operating-system): security updates and a reboot of one node from the panel, which waits for the node to come back and checks its kernel and profiles before it says done, while the node refuses a reboot that is not safe and says why (v0.1.86); or one run for the whole fleet (v0.1.88): the quietest node goes first as a canary, the rest follow one at a time or in batches, a node that says \"try later\" is retried, and a real failure stops the run with the choices Retry, Skip and continue, Close. Ordinary packages can be installed as well as security updates."
        - "Panel self-update from signed GitHub releases, with a rollback when the new panel does not stay up."
        - "[Release channels](../operations/updates/channels.md#release-channels) (stable, testing, development) for the panel and its nodes, and a backup offered before the panel updates itself."
        - "[A one-line panel install](../getting-started/install-panel.md#one-line-install) that verifies the release signature."
        - "[Reproducible releases](../operations/releases.md) signed offline from the tag."
        - "[A download window for slow links](../operations/updates/nodes.md#one-nodes-update), 30 minutes by default, and each node's download progress in the rollout."
    - title: Integrations
      section: integrations
      points:
        - "[API tokens](../reference/api.md) with the readonly, operator and admin profiles."
        - "The [MCP server](../reference/mcp.md) with plan / apply and owner approvals, now with day-to-day changes, one-call reads, probes between your nodes, diagnosis and scheduled tasks; ready prompts in the [AI agent guide](../getting-started/ai-agents.md)."
        - "[Telegram alerts](../operations/telegram-alerts.md) to the admins who link their chat: health, releases, failed backups, plans waiting for approval, sign-in security."
        - "The [assistant](../guide/assistant.md): a chat with a cloud model that prepares changes as cards, with [follow-ups](../guide/assistant.md#follow-ups) and [scheduled tasks](../guide/assistant.md#scheduled-tasks)."
        - "[Notifications to people](../guide/notifications.md) in Telegram and in the Mistgate app, and the owner's broadcasts (v0.2.2)."
        - "All integrations in one list with one status and a **Needs attention** block (v0.2.3)."
    - title: Settings
      section: settings
      points:
        - "The admin, the user page, the node install page, Telegram messages and these docs in English, Russian and Simplified Chinese, the admin and the user page also in Persian and Turkish; sign-in with a passkey or a password with an authenticator code, optional Cloudflare Turnstile, an audit log. See [Security](../operations/security.md)."
        - "A code audit (v0.1.84) went over sign-in, subscriptions, the node link, MCP and the assistant; the gaps it found are closed. See [Security](../operations/security.md)."
        - "**Security fixes.** Fixes from a review of the panel and the node link (v0.1.88 and v0.1.89): update the panel first, then every node. The panel's own update channel is read from a file that root owns, `/etc/mistgate/panel-update-channel`; without it the channel is stable."
        - "A [decoy site](../guide/decoy-site.md) at the panel's address hides the admin from strangers."
        - "[Encrypted backups](../operations/backups.md) to Cloudflare R2 on a schedule, with retention, or to a file on the owner's computer; restore in the panel or on a new server with the installer."
        - "[Panel logs, retention, export and metrics](../operations/troubleshooting.md#panel-logs-retention-export-and-metrics) for the owner, and the reveal animation (on by default, switched off per device in **Settings → Interface**)."
- status: now
  title: Now
  meta: v0.1.34 – v0.2.4-dev.4
  lead: "Released, and still being proven: first the trial release of the panel (not for production panels) and the trial versions of the Windows app, then what is new in v0.2.3, the experimental parts of v0.2.0 and the Windows app (a separate project), then what earlier releases added."
  cards:
    - title: Trial release of the panel
      section: updates
      release: v0.2.4-dev.4
      tag: Trial release
      text: "Not for a production panel. Update the panel first, then the nodes, and make a backup before: the database migrations only go forward, and an older panel may not work with the new database. This is what the trial release has on top of v0.2.3. Before you update, read the notes of [v0.2.4-dev.2](https://github.com/Mistgate/mistgate/releases/tag/v0.2.4-dev.2): they name a file to check on the panel's server."
      points:
        - "**Plain WireGuard** for routers, NAS and TV boxes: a profile of its own, a `.conf` file or a QR code per device; only the owner and helpers issue the keys. Not yet tried on a live panel or on real devices. See [WireGuard](../guide/wireguard.md)."
        - "**Subscription mirrors** are switched on in **Settings → Domains**, and the person's card has a second link. The panel refuses a change to a node that would stop the mirror on it. See [Subscription mirrors](../guide/subscriptions/link.md#subscription-mirrors)."
        - "**A person's link and QR code** are in one window; the page password is changed and removed from the menu of its block."
        - "**Inactive devices.** In **Limit** and **Strict**, the keys of a long silent device do not work while every place of the person is taken; an open connection and traffic from the device count as use. See [Device limit](../guide/subscriptions/apps.md#device-limit-for-apps-on-the-link)."
        - "**Updates and restore.** A refusal says its reason in the language of the admin; an OS update with a job still on a node holds other updates also after a pause or a cancel; an interrupted restore from a backup says how it ended; where a restore cannot be done safely, the panel refuses in advance. See [Backups](../operations/backups.md)."
        - "**Profiles.** The list shows which version of Hysteria, Xray or Mist a profile's nodes run; a **What to fix** block gathers what needs attention; the new-profile wizard asks what the profile is for. See [Profiles](../guide/profiles.md)."
        - "**Several exits through one entry.** The entry node's page makes the relays in one step (**Carry more nodes…**): you pick the exits, and the app's Auto group still chooses the fastest path. Requested in [#47](https://github.com/Mistgate/mistgate/issues/47). See [Relays](../guide/relays.md)."
        - "**Forged DNS answers.** A node asks again over TCP when told there is no such site, and Mihomo and sing-box subscriptions look up the node's own address over TCP or through the preset's DoH."
        - "**The node's own DNS resolver.** Off on every node by default. When on, it also looks up the site names that apps send; the addresses for manual setup are shown in the panel. In Russia it is switched on only on a node with an agent of v0.2.4-dev.4 or newer. It is now being tried on one live node, so do not give it to people yet. See [DNS](../guide/dns.md#mistgate-resolver)."
        - "**The person's page and the subscription.** Devices are grouped by kind of key, a TrustTunnel key has its own window, the owner can show a node's name and address (off by default); the link list is compressed for apps that accept it. See [User page](../guide/user-page.md)."
        - "**The AmneziaWG key \"Russian services direct\"** keeps to the DNS you chose. People who already have such a key should download it and import it again."
        - "**API tokens do not see node addresses** until the owner allows it; the assistant has a switch of its own. The outside sources of node checks can be switched off one by one. See [API](../reference/api.md)."
        - "**Nodes and reliability.** Fixes on the nodes; alerts wait out a Telegram outage; backups work for databases over 2 GiB; Mist holds up to 256 connections per device when the app asks for them (the Windows app since 0.1.14)."
        - "**A subscription host** gets its certificate with port 80 closed too. See [Subscription host](../guide/subscription-host.md)."
        - "**A Keenetic router** has a card of its own among a person's devices. The client for Keenetic is still in trial and is not published."
    - title: Trial versions of the Windows app
      section: settings
      release: "0.1.15"
      tag: Trial release
      text: "Versions 0.1.13, 0.1.14 and 0.1.15 of the Mistgate app are published as trial releases; the stable version is 0.1.12."
      points:
        - "**0.1.13: against DNS spoofing.** **Bypass** ignores a forged \"no such site\"; when the system DNS cannot find the subscription or server address, the app asks over DoH and DNS over TCP; the network check shows spoofing and firewall rules that did not take. Not checked on a network that really spoofs DNS yet."
        - "**0.1.14.** The app refreshes the subscription before connecting; a Mist session holds up to 64 connections instead of 16 with a v0.2.4-dev.2 node and up to 256 with a v0.2.4-dev.3 node; with a stable v0.2.4 node it stays at 16; **Bypass** works better with Discord and QUIC; disconnecting from a silent Hysteria2 server no longer hangs."
        - "**0.1.15: the VPN comes back by itself.** After the subscription is renewed the app connects on its own, unless you had disconnected; the renew button and the plan cards open the subscription page; the admin can ask for diagnostics, and nothing goes out until you press **Send**."
        - "**0.1.15: reliability.** Fast downloads no longer break off or get damaged; the service no longer crashes under a heavy UDP stream; when the kill switch has closed the network, the app says so, and one button brings the internet back."
        - "**Known in 0.1.15.** If a download takes the whole processor, new connections can open more slowly than in 0.1.14; Discord voice is not fixed in **Bypass**; a real restart of the PC, and **Bypass** on a network that blocks these services, are not tested. The full list is in the [release notes](https://github.com/Mistgate/mistgate-client/releases/tag/v0.1.15)."
    - title: Mist in production
      section: profiles
      text: "New in v0.2.3 and experimental. Only the Mistgate app connects with it: give it to one or two people first and check that it works from their networks. See [Profiles](../guide/profiles.md)."
    - title: The DNS tunnel in production
      section: profiles
      text: "Experimental, in the admin since v0.2.3. It needs a domain of your own, two DNS records for every node and a free port 53. It has not been measured in Russia, and the app has not been tried against a live server. See [DNS tunnel](../guide/dns-tunnel.md)."
    - title: Node checks in production
      section: health
      text: "New in v0.2.3. Read the results for one or two nodes and compare them with what people see before you draw conclusions from them. See [Node check tools](../reference/mcp/checks.md)."
    - title: The firewall from the panel in production
      section: nodes
      text: "New in v0.2.3. Close the extra ports on one node first, check that people still connect, and only then do the others. See [Server](../guide/nodes/server.md#server)."
    - title: TrustTunnel in production
      section: profiles
      text: "New in v0.2.0 and experimental. Give a key to one or two people first and check that the official app connects from their networks before you hand it out widely. See [TrustTunnel](../guide/trusttunnel.md)."
    - title: The relay bridge in production
      section: nodes
      text: "New in v0.2.0, experimental, TCP only. Existing relays got the method **Auto (recommended)**, so a relay can move to the bridge by itself after two failed checks: after the first switch, read the relay's events and check that people reconnect. See [Relays](../guide/relays.md)."
    - title: Own probes in production
      section: reachability
      text: "New in v0.2.0 and experimental. A router (Keenetic with Entware) or a server of yours inside a country checks your nodes from its own network: start with one probe and compare its answer with the other sources in the *From Russia* column before you rely on it. See [Own probes](../operations/probes.md)."
    - title: Sites from a template in production
      section: settings
      text: "New in v0.2.0. Look at the preview, and open the saved site in a browser, before you put it on a node. Photographs come from Pexels or Pixabay, and when one source refuses, the panel does not switch to the other. See [A site from a template](../guide/decoy-site.md#a-site-from-a-template)."
    - title: "The Mistgate app for Windows"
      section: settings
      text: "A separate project, [mistgate-client](https://github.com/Mistgate/mistgate-client), stable version 0.1.12: Hysteria2, AmneziaWG, VLESS and TrustTunnel in one app, and experimentally Mist and a fallback path through the DNS tunnel; routing by site and by program, a **Bypass** mode, a kill switch. In 0.1.12 the app warns when another VPN is on, its network check measures the largest packet that reaches the server, and it says why Auto changed the path. It works with these panels, through the owner's switch in **Subscriptions → Who gets what**, and with plain subscription links. A macOS version is in the works."
    - title: VLESS in production
      section: profiles
      text: "REALITY since v0.1.34, the node's own site as the target since v0.1.35, TLS and a CDN since v0.1.36. VLESS has not been tried behind a real CDN yet: in the end-to-end test the node itself stands in for the CDN. See [VLESS behind a CDN](../guide/vless.md#vless-behind-a-cdn)."
    - title: Devices by device ID in production
      section: subscriptions
      text: "Existing panels run in **Only count**, so you see who is over the limit before you switch to **Limit**. See [How to move from Only count to Limit](../guide/subscriptions/apps.md#how-to-move-from-only-count-to-limit)."
    - title: Xray JSON and sing-box JSON in production
      section: subscriptions
      text: "No rule hands out Xray JSON by default: add one for the apps you want, or try an app first with `?format=xray-json` on its link. See [Who gets what](../guide/subscriptions/link.md#who-gets-what)."
    - title: A decoy site on every node
      section: nodes
      text: "The built-in site, the panel's site or an archive of its own for each node. Nodes created before v0.1.36 stay on the built-in page until you pick another option. See [Your own decoy site](../guide/decoy-site.md#nodes-three-options)."
    - title: The country check in production
      section: health
      text: "Every source is off by default. Switch one on and watch the *From Russia* column before you rely on its alert: the Globalping probes are not the panel's own, and `listed` is a registry mark, not a measurement. See [Reachability](../operations/reachability.md)."
    - title: Relays in production
      section: nodes
      text: "New in v0.1.65. The panel checks a relay from outside the country, so a freeze that only people inside see shows up in kl!ck reports and bsbord, not in the panel's own check. See [Relays](../guide/relays.md)."
    - title: IPv6 entry in production
      section: nodes
      text: "New in v0.1.66, with its card in the admin since v0.1.67. Only on a node whose IPv6 works at the hoster. Whether people inside a country actually get through over it shows first in kl!ck reports. See [IPv6 entry](../guide/nodes/entries.md#ipv6-entry)."
    - title: Ads blocked on the device in production
      section: subscriptions
      text: "New in v0.1.67. Happ takes the list from its own geo files, by default Loyalsoldier's, which adds about 195,000 domains, so it blocks more there and more often by mistake. Since v0.2.3 the panel does not put this list into Happ on iPhone and iPad: it does not fit the VPN's memory. See [Ads and trackers](../guide/dns.md#ads-and-trackers)."
    - title: The security updates fix in production
      section: health
      text: "New in v0.1.67. It installs a package on the server: try it on one node first and read the doctor's result there before you run it on the others. See [Fixes](../operations/health/doctor.md#fixes)."
    - title: Nodes per group in production
      section: users
      text: "New in v0.1.68. Turning a node off for a group takes it away from everyone in it at once, even from a person who has that node ticked on their own card: a profile on it stops reaching them. See [Users and groups](../guide/users-and-groups.md#the-groups-tab)."
    - title: MTProto in production
      section: profiles
      text: "New in v0.1.69 and experimental. It has not been tried against real blocking yet: give the link to one or two people first and check that Telegram connects from their networks before you hand it out widely. See [MTProto](../guide/mtproto.md)."
    - title: The assistant in production
      section: integrations
      text: "New in v0.1.81. It sends the conversation and what its tools read to the provider you choose, so read where each provider's data goes before you connect one, and set a monthly budget. Start with **Only me** under **Who may use it**, and read a plan card's wording before you press **Apply**. See [Providers and where your data goes](../guide/assistant.md#providers-and-where-your-data-goes)."
    - title: Blocking diagnosis in production
      section: health
      text: "New in v0.1.81. `block_diagnosis` and `access_report` apply fixed rules to the nodes' counters and the country checks; where two causes look alike they say so, with low confidence. A lab of staged blocking checks seven of the classes before each release that touches them (an address, a port, UDP, a TCP freeze, a whitelist, one operator, a broken node); protocol fingerprinting and regional are tested on constructed counters only. The handshake counters need the agent v0.1.81. Read the evidence they list before you move people. See [Assistant](../guide/assistant.md#work-out-what-does-not-open)."
    - title: A panel at home behind NAT
      section: settings
      text: "New in v0.2.2 and not yet tried in production: one node is the subscription host and carries the subscription address and the agents' link on a subdomain, over a bridge the panel opens to the node's own site, so the panel needs no public address. VPS edition only; every agent needs `ws-link/1` and `panel-link/1`, and `link-fetch/1` to update from such a panel. Try it with a spare node first. See [Panel at home behind NAT](../guide/subscription-host.md)."
    - title: Notifications to people
      section: integrations
      text: "New in v0.2.2 and not yet tried in production; the message about the server of an AmneziaWG key being down since v0.2.3. A Telegram bot of its own tells people about their term, traffic, changes to their access and failures; the owner approves drafts in the admin bot, and when all of a person's servers are down they get one message that is later edited to \"restored\". The admin has screens for the bot and the kinds, a person's notifications and the owner's broadcast; the Mistgate app gets the notices too. Try it with a few people first. See [Notifications to people](../guide/notifications.md)."
- status: next
  title: Next
  lead: The next items in the queue.
  cards:
    - title: Update from another node
      section: updates
      text: "A node with a poor link to the panel gets the update file from a neighbouring node of the fleet that already has it. For now there is one fallback source, GitHub. See [Download sources](../operations/updates/trust.md#download-sources)."
    - title: Which operator a connection comes from
      section: reachability
      text: "The network (ASN) of each connection, counted per hour, never the address: an aggregate per operator, on by default, and a mode per person, off by default, both kept 7 days. It lets the diagnosis tell operators apart. Today the panel learns operators only from the country check's probes and the reports of kl!ck users. See [Assistant](../guide/assistant.md#work-out-what-does-not-open)."
    - title: A new IPv6 address in one click
      section: nodes
      text: "The IPv6 entry and the reachability checks over IPv6 are in the releases since v0.1.65. The node agent already keeps an extra address on the server's uplink; the panel's half is missing: replacing the entry's address with a new one from the server's own /64 in one click. See [IPv6 entry](../guide/nodes/entries.md#ipv6-entry)."
    - title: Where your people are
      section: settings
      text: "A region in the first-run setup and in Settings: DNS presets, \"direct\" lists, recommended apps and reachability checks follow the countries you choose. China's pieces are already in (Chinese sites direct since v0.1.64; AliDNS, DNSPod and a Baidu check in the node doctor since v0.1.78); the setting itself is not."
    - title: The Cloudflare edition on par with the VPS
      icon: layers
      text: "Bring to the six-Worker edition what it does not have yet:"
      points:
        - "encrypted backups and restore;"
        - "MCP, the assistant, scheduled tasks and new API tokens;"
        - "probes, the debug capture, panel logs and the Load view;"
        - "client-eye tunnel checks;"
        - "updating the panel from the admin;"
        - "live node logs and an Own site decoy for a node."
    - title: Install from cloud-init
      section: settings
      text: "An unattended install of the panel and of a node from a cloud server's user-data, with ready examples for common clouds."
- status: later
  title: Later
  lead: Planned, but not next in the queue.
  cards:
    - title: Community routing lists
      section: subscriptions
      text: "Ready rule sets maintained by the community, updated by themselves. The first, for Russia's sites \"direct\", is in v0.2.0 as a DNS preset; the full list of local sites and a mode for mobile whitelists are still to come."
    - title: A choice of the protocol core per node
      section: updates
      text: "The protocol cores (Xray, Hysteria2) are built into the node agent, so today a node runs the core its agent was built with. If a core ever changes in a way old client apps cannot follow and that cannot be bridged on the server, the panel will offer two agent builds, one with the older core and one with the newer, and let you pick one per node, with the same signed rollout and rollback. Until then a new core ships with the compatibility old clients need."
    - title: More protocols
      section: profiles
      text: "Candidates: TUIC, NaiveProxy and MASQUE. Each plugs into the same subscription link through the protocol contract."
    - title: A Telegram bot beyond alerts
      section: integrations
      text: "Today the admin bot sends alerts, links an admin's chat and shows the owner the cards of drafts of notices to people, with buttons; a separate bot for people exists (see [Notifications to people](../guide/notifications.md)). Later: running the fleet from Telegram. See [Telegram alerts](../operations/telegram-alerts.md)."
    - title: A shared map of blocks
      section: reachability
      text: "Panels whose owners opt in send short anonymous reports of what fails (country, big operator, kind of protocol, what failed), and the project publishes weekly open summaries anyone can mirror. No addresses, names, ports or people ever leave the panel; reports show failures only and are labelled as unverified. Off by default. Not being built yet: first a local preview of what would be sent."
    - title: Moving between the VPS and the Cloudflare edition
      icon: refresh
      text: "Moving users, nodes and subscription links either way, with the links still working. Today a fleet is set up again for the other edition. See [Moving](../getting-started/install-edge.md#moving-between-a-vps-panel-and-the-edge)."
    - title: The Cloudflare edition on a real account
      icon: globe
      tag: Preview
      text: "The first run of `mistgate edge deploy` on a real Cloudflare account: the six Workers, the router with the domain, and `--rollback`. So far the command and the panel have been tested against a simulated Cloudflare only. See [Install the Cloudflare edition](../getting-started/install-edge.md)."
- status: goal
  title: Road to 1.0
  lead: The conditions for 1.0. Until then, breaking changes are possible.
  cards:
    - title: The node protocol and the stored settings are fixed
      text: "A panel and agents of different 1.x versions understand each other, and the panel's data moves from version to version without manual steps."
    - title: Upgrades from older versions are tested
      text: "Every release passes an automated upgrade test from earlier versions: a panel with its data and the nodes connected to it."
    - title: A stable API
      text: "The API, API tokens and MCP tools without breaking changes within 1.x. See [API](../reference/api.md) and [MCP](../reference/mcp.md)."
```

## Known limits

- Mist and the DNS tunnel are experimental; only the Mistgate app for Windows connects with them (Mist since version 0.1.11, the DNS tunnel since 0.1.12). The DNS tunnel has not been measured in Russia, and the app has not been tried against a live server.
- The Mistgate app exists for Windows only so far; a macOS version is in the works.
- Client-eye checks skip VLESS when the node agent does not report the required capability. Agents before v0.1.34 have no VLESS engine; TLS profiles also require `vless-tls/1` (v0.1.36 or later).
- **Check ports** looks from one vantage point: another node of the fleet or the panel host. On VLESS ports it runs a TLS handshake with the expected name, not a REALITY handshake.
- The SSH installation logs in with the panel's own key, a password, or once with the owner's own private key, and the node card manages `authorized_keys`. Closing password login in sshd and rotating the panel's key are not there yet. See [Install a node over SSH](../getting-started/ssh-install.md).
- Backups go to Cloudflare R2 or to a file on the owner's computer. Restore is in the VPS edition (the panel and the installer); the Cloudflare edition keeps its data in D1 and has no restore yet.
- The panel does not create a Cloudflare account, a bucket or a token: you supply a bucket-scoped token with read, write and delete access.
- The Cloudflare edition is a preview, not yet tried on a real Cloudflare account: some features are not available in it yet (see [the list](../getting-started/install-edge.md#not-available-in-this-edition-yet)), and a fleet cannot be moved between it and a VPS panel.
- A device ID is what the app reports. Blocking refuses that ID; an app that reports another ID is a new device and takes a free place. To cut off a link that was passed on, issue a new link as well.
- **Speed per person** is per node, so a person on two nodes at once can get up to twice the limit. Node agents before v0.1.39 hold each device to the smaller of the two limits.
- In the Cloudflare edition the digest of what was sent to a node must fit one D1 row (2 MB), about 38,000 credentials per node. See [the limits of this edition](../getting-started/install-edge.md#not-available-in-this-edition-yet).
- sing-box JSON has no XHTTP and cannot pin a self-signed Hysteria2 certificate; Gecko and AmneziaWG go out only in Mihomo YAML. A server a format cannot carry is left out of that format. See [What works where](../guide/subscriptions/link.md#what-works-where).
- The country check looks from a few probes, not from every network, and the block lists cover Russia only. `listed` means the address is in a registry, not that its traffic is cut.
- Some defaults are country-specific (Yandex DNS for Russia, AliDNS and DNSPod for China, the doctor's control domains, split-DNS presets); all of them are settings.
- The assistant sends the conversation, its instructions, your notes and what its tools read to the cloud provider you connect, so that provider's data policy applies. Prices you enter are estimates, and the monthly budget is measured from them. See [Providers and where your data goes](../guide/assistant.md#providers-and-where-your-data-goes).
- The assistant, MCP, scheduled tasks, probes, the speed test, the debug capture, panel logs, panel resources and the Load view are in the VPS edition only, and so are node checks, TrustTunnel, Mist, the DNS tunnel, the subscription host, system updates of the servers, own probes and the search for sites nearby. See [the list](../getting-started/install-edge.md#not-available-in-this-edition-yet).
- The diagnosis is only as good as the counters. VLESS keeps no attempt counter, and the kernel AmneziaWG backend cannot tell a handshake initiation from an answer; where two causes look alike, `block_diagnosis` says so with low confidence. Agents before v0.1.81 do not count why handshakes fail or what a node's machine is short of: the panel says "not known".
- Scheduled tasks follow the panel's fixed UTC offset and do not follow daylight-saving time: set the offset again when local time changes.

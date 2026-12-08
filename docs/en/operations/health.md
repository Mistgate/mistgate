---
title: Health
description: How the panel checks every profile as a real client, what the node doctor looks at and can fix, and how alerts open, close and stay quiet.
---

![The client-eye checks table: nodes against protocols with the delay through each tunnel, and a failing node opened to show why](../../images/readme/health-dark-en.webp)

Mistgate watches the fleet from two sides. The panel connects to every profile on every node the way a client app does (client-eye checks), and the agent on every node checks its own host (the node doctor). Alerts are derived from both and from the state of the nodes. Everything is on the **Health** page, in the tabs **Alerts**, **Checks** and **Doctor**; the node page has its own **Doctor** tab and shows the checks of that node on its **Overview** tab.

![Health: the folded alerts, the doctor's one-click fix and the check turning green](../../images/video/health-poster-en.webp)

## Client-eye checks

### How a check works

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

- **Hysteria2.** The official Hysteria2 client, running inside the panel. It dials the node's address and the profile's own port (not the port-hopping range, so a blocked hop range is not seen). It uses the profile's obfuscation (Salamander or Gecko) and the certificate rules of a real client: a self-signed certificate is pinned to the fingerprint the node reported, any other is checked against the profile's **Domain (SNI)**.
- **AmneziaWG.** amneziawg-go inside the panel process on a user-space network stack: no network interface, no root, nothing added to the panel server's routes. It uses the same configuration a real device gets. Every round is a fresh device, so every round also tests the handshake. A node does not answer an unknown peer or a packet with the wrong obfuscation, so a missing handshake and a blocked UDP port look the same: both are reported as a timeout.
- **VLESS.** Each attempt runs xray-core in a short-lived helper process and uses the same resolved client parameters as the subscription link. REALITY checks server authentication; TLS verifies the certificate chain for the profile's server name. A profile with a CDN override is dialed at the CDN host and port, using that host for SNI and HTTP Host; without a CDN, the check dials the node address and inbound port. TLS verification stays enabled for the CDN certificate, so a self-signed origin certificate behind the CDN is not presented to the panel. The check covers REALITY over TCP Vision or XHTTP, and TLS over XHTTP or WebSocket. A failed CDN path is reported as a `via_cdn` check failure with the CDN host; CDN inbounds do not count toward the node's critical all-checks-failed alert. Fleet keeps the inbound pending until the connected node reports its required capability: `vless/1`, `vless-self/1` (the node's own site) or `vless-target/1` (a site chosen on the node) for REALITY, and `vless-tls/1` for TLS. No client-eye check runs while the inbound is pending.

- **MTProto.** A Fake TLS client of the panel's own, which asks Telegram instead of the two pages. See [MTProto](#mtproto).

A protocol without a test client is shown as **not checked**.

The check uses a hidden system account on each profile of each node: it belongs to no user and no device, and it never appears in user lists, subscriptions, quotas or the MCP tools. VLESS uses an ordinary stable UUID credential for this account. On a Hysteria2 profile the node limits it to 2 Mbit/s. On an AmneziaWG profile it takes one address of the profile's client network.

> **Note:** The checks run from the panel's server. A green check proves that a client on the panel's network gets through the node. It cannot see blocking that happens only on your users' networks.

### Schedule

| What | Value |
|---|---|
| Interval for each profile on a node | 5 minutes. Each profile has a fixed offset inside the interval plus up to 10 s of jitter, so the rounds are spread out. There is no setting for it in the admin. |
| A round | One attempt and, if it failed, one retry 15 s later. The outcome of the round is the last attempt. |
| Time limits | 8 s for the handshake, 10 s for each page, 25 s for the whole attempt. |
| While a profile fails | A round every 60 s, for a fast confirmation and a fast recovery. |
| Rounds at the same time | 4. |
| A new profile | Checked for the first time within 30 s. |
| **Check now** | Starts a round at once for the whole fleet (Health → Checks) or for one node (**Check this node now**). One round per profile per 30 s; a second click earlier says "Checked a moment ago". |

### Reading the matrix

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

### What the numbers mean

All three numbers are measured on the panel's server, not on a person's device.

| Number | What it is |
|---|---|
| Response | The number in the cell. Right after the first answer, the panel asks for `generate_204` once more over the same connection: the time of a request while the tunnel is up, which is what a person feels. The cell shows the median of the last hour; until there is one, the last round, then the time from scratch. |
| Connect | From the start of the round until the tunnel carries its first connection: the Hysteria2 or AmneziaWG handshake, or VLESS with its TCP and REALITY or TLS. Median of the last hour. From 2 s on, the cell gets a second line with a clock. |
| From scratch | From the start of the round to the first byte of the first answer: the handshake, a fresh TLS connection to the test site through the tunnel, and the request. The 24 h bars show this number. Older panels showed it in the cell. |

Hover a cell, or move to it with Tab, to see the response and connect medians of the hour, the last round with its time, response and connect, and the passed and failed rounds of the last 24 hours. On the node page, the rows of **Client-eye checks** show the same.

### MTProto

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

### When the panel's server loses UDP

Some hosters drop bursts of UDP. A Hysteria2 or AmneziaWG check from the panel's server then pays for every lost packet with a retry timer: a second or more for QUIC and for TCP inside an AmneziaWG tunnel, 5 s for a WireGuard handshake. When these checks take a second or more longer than VLESS to the same nodes, the panel's network is the cause, not the nodes.

The Hysteria2 check also counts the packets lost both ways. On the way to the node, its own QUIC client counts what it sent and declared lost in each round, the handshake included, and the same over the last hour (MCP `checks_results`: `udp_sent`, `udp_lost`, `udp_sent_hour`, `udp_lost_hour`). On the way back, the node counts what it sent to the check and lost, under the check's own key (`node_sent_hour`, `node_lost_hour`; nodes flush these every 10 minutes). A packet still in flight when QUIC drops its handshake keys is never declared lost, so a loss in the very first exchange can go uncounted.

The panel then says so above the matrix, names the nodes, and gives the share of slow UDP rounds and the Hysteria2 packets lost on the way to the nodes and on the way back. It shows the notice when, over the last hour:

- at least 20% of a node's Hysteria2 and AmneziaWG rounds (and at least 3 of them) took 600 ms or more longer than the median of the VLESS rounds to the same node, from the start of the dial to the first answer;
- under 5% of the VLESS rounds took 2 s or more to connect (otherwise the panel's whole network is slow, not only UDP);
- a node without a VLESS profile counts when its UDP rounds took 2 s or more to connect, and only together with another such node.

People are not affected: they connect to the nodes directly. The checks still pass, and no alert opens because of it. If the notice keeps coming back, ask the hoster of the panel's server about UDP filtering or rate limits, or move the panel to another server.

### What green means

A green cell means that, within the last few minutes, a client from the panel's network completed the handshake with this profile on this node and reached two well-known sites through the node's exit. It does not prove that the port-hopping range works, that your users' networks let the traffic through, or that every app handles the profile.

## Country check

Whether the nodes open from inside a country (Russia by default) is checked by Globalping, the block lists, the TSPU probe, cheburcheck and bsbord, and has a section of its own in the admin, **Reachability**: see [Reachability](reachability.md). Here, **Health → Checks** shows the verdict as its last column, *From Russia*, and the node page as a row.

![Two points of view on a node](../diagrams/two-views.svg)

## Node doctor

Every node agent runs 23 checks of its own host. They only read: files under `/proc` and `/sys`, a few configuration files and read-only commands (`systemctl list-*`, `nft list`, `timedatectl show`, `dmesg`, `journalctl -k`). Changing anything is a separate, confirmed step (see "Fixes" below).

### When it runs

- About 30 seconds after the agent connects, then every 10 minutes (with up to a minute of jitter).
- **Run again** on Health → Doctor or on the node's **Doctor** tab asks the node now and waits up to 30 seconds for the report.
- Every check has 10 seconds, the whole run 30 seconds. A check that hangs, or that cannot run on this host (a container, no systemd, not root), is **Skipped** with the reason. It is never reported as OK.
- A report older than 25 minutes is stale: the admin greys it out and says how old it is. An offline node shows its last report, and fixes are not available until it is back.
- An agent that predates the doctor is shown as "too old for the doctor". Update it on the [Updates](updates.md) page.

Each item has one of four states: **OK**, **Attention** (a warning), **Problem** (a failure) and **Skipped**.

### The checks

| Check | What it looks at | Attention | Problem | Fix |
|---|---|---|---|---|
| Disk space (`disk_space`) | Used space and inodes on `/` and on the volume of the agent's state directory, counted like `df`. | 80% used or less than 1 GB free | 92% used, less than 300 MB free, or 95% of inodes used | Trim the journal, when the journal is at least 300 MB |
| System journal size (`journald_size`) | Size of the systemd journal on disk. The baseline caps it at 200 MB. | Over 300 MB (the cap does not work) | Over 1 GB | Trim the journal |
| Hung processes (`dstate_tasks`) | Processes stuck in uninterruptible sleep in three samples 2 s apart, QXL/TTM errors in the kernel log, and a load equal to the CPU count while the CPU idles for 10 minutes. | A stuck process | Stuck at two runs in a row, a QXL/TTM hang, or the idle-load pattern | None: reboot the server from the hoster's panel |
| Clock (`time_sync`) | Offset against the panel's clock and whether NTP is synchronised. | More than 2 s off, or NTP not synchronised | More than 30 s off | None: turn NTP on (`timedatectl set-ntp true`) |
| Server resolver (`resolver`) | Whether the host's own resolver answers for `www.cloudflare.com`, `www.gstatic.com` and `www.google.com`, plus `gosuslugi.ru` on nodes in Russia or `www.baidu.com` on nodes in China. 3 s per name, one retry. | One name fails, or the median answer takes over 500 ms | Two or more names fail, or the country-specific domain fails | Fix the resolver, only when the recommended resolvers answered in the same run |
| IPv6 (`ipv6`) | A global IPv6 address, and an outbound IPv6 connection to two public resolvers on port 443. | An IPv6 address that cannot connect out (clients that get AAAA answers stall) | None | None |
| Leftovers of other VPNs (`foreign_vpn`) | systemd units of x-ui, Xray, remnanode, hysteria-server and `wg-quick@`, Docker containers of VPN images, `wg*` and `awg*` interfaces that are not Mistgate's, running `xray`, `x-ui` and `sing-box` processes. | Any of them found | One of them holds a port of a profile | None: removing them is your decision |
| Foreign firewall rules (`foreign_nft`) | nftables tables that are not Mistgate's. Legacy iptables rules are not visible to this check. | A foreign table has a nat hook | A foreign rule redirects, rewrites or drops a port or hop range of a profile | None |
| Ports in use (`port_conflicts`) | Listening sockets on the profiles' ports, their hop ranges and the TCP port of the HTTPS decoy and ACME of a Hysteria2 profile. | A foreign listener inside a hop range, a foreign process on the TCP port, or a profile that failed to bind while the port is free now | A foreign process holds a profile's port | Restart profile, only for the profile that failed to bind |
| Base network settings (`net_baseline`) | `fq` as the default qdisc, BBR congestion control, UDP buffer maxima (`net.core.rmem_max` and `net.core.wmem_max`) of at least 16 MiB, Mistgate's sysctl file and its journald drop-in. New UDP relay sockets inherit at least 1 MiB from `net.core.rmem_default` and `net.core.wmem_default`; `net.ipv4.udp_mem` still caps total UDP memory. The conntrack table has at least 65,536 entries and 16,384 buckets, preserving higher live values. | Something differs (a full conntrack table is `conntrack_fill`'s) | None | Restore baseline settings when they differ |
| Certificates (`cert_expiry`) | The certificate each TLS profile actually serves, whether it matches the domain, and the agent's own certificate for the panel connection. | A profile certificate has less than 14 days; the agent certificate less than 5 days | Less than 3 days, expired or not matching the domain; the agent certificate less than 1 day | Restart profile, for a self-signed certificate only |
| Memory (`memory_pressure`) | Available memory, swap, memory pressure (PSI) and OOM kills in the kernel log of the last 24 hours. | Less than 12% available, swap over 50% under pressure, or an OOM kill | Less than 5% available, heavy pressure, or the OOM killer hit the agent or a VPN engine | None |
| CPU softirq (`cpu_softirq`) | Mean softirq share and total CPU over 10 minutes. Skipped until 30 samples are collected. | Softirq 50% or more | Softirq 90% or more, or CPU 97% or more | None |
| CPU steal (`cpu_steal`) | Mean share of CPU time the hypervisor gave to other virtual machines on the same host, over the same 10 minutes. Skipped until 30 samples are collected. | 10% or more | 25% or more | None: ask the provider to move the server, or move the node |
| Connection tracking (`conntrack_fill`) | Entries of the kernel's connection-tracking table against `nf_conntrack_max`, and the drops when the kernel counts them. A full table drops every new connection. Skipped where conntrack is not loaded. | 80% full | 95% full | None: raise `net.netfilter.nf_conntrack_max`, or move people |
| Agent's open files (`agent_fds`) | The agent's open file descriptors (every connection is one) against its soft limit; the service allows 65,536. | 80% of the limit | 95% of the limit | None: run the agent as the service, or move people |
| REALITY target (`reality_target`) | Every enabled VLESS REALITY profile that shows another site: the target answers, speaks TLS 1.3 and chooses the post-quantum key exchange `X25519MLKEM768` (new clients offer it and the handshake with a target that lacks it breaks), and its certificate is issued for the name, trusted and valid. A failed handshake is retried once. Skipped when no profile shows another site. | The certificate is not for the name, is not trusted, has expired or has less than 7 days left | The target does not answer, does not speak TLS 1.3, or lacks `X25519MLKEM768` | None: pick another target in the profile |
| Server firewall (`host_firewall`) | The firewall on the server: UFW (whether it is on, its incoming policy, how many rules are Mistgate's and how many someone else's, and whether every port and hop range of an enabled profile is open to anyone), or whether firewalld runs. It only reads: Mistgate opens its own ports in UFW and never edits other rules or firewalld. Neither on is fine for the profiles: the check just says so. | Another UFW rule denies a profile port, or the incoming policy drops and no rule opens it | — | None: remove or change that rule, or allow the port by hand |
| SSH guard (`ssh_guard`) | The agent's SSH guard: the nftables chain that limits how often one address may open new SSH connections, and the SSH ports it covers. Open sessions are never touched. | The guard is not set up, or the `nft` command is missing | — | Restore the base settings (sets the guard up again); without `nft`, install nftables |
| Kernel headers (`kernel_headers`) | Headers, `dkms`, `make` and `gcc` for the AmneziaWG kernel module. Skipped without an AmneziaWG profile; only a fact while AmneziaWG runs in userspace. | Kernel mode is requested and the module does not run while tools are missing | None | None: see [AmneziaWG](../guide/amneziawg.md) |
| AmneziaWG backend (`awg_backend`) | Which backend runs AmneziaWG: the kernel module or userspace. Skipped without an AmneziaWG profile. | The host firewall drops forwarded traffic (often Docker); kernel mode runs on the userspace fallback because the module does not load | No working backend: no `/dev/net/tun`, an outdated service file, or no module in kernel mode | Refresh the service when `unit_outdated` is reported and the agent offers the fix; Switch back to the module on the fallback |
| WARP exit (`warp_path`) | The node's WARP tunnel and its routes. Skipped when the node has no WARP account and no profile exits through WARP. | WARP is paused while profiles exit through it, or the tunnel is up but its latest check failed | Profiles exit through WARP but the node has no account, the host clashes with WARP's routing table, rule priority or interface name, no WireGuard backend, or WARP is down | Check WARP / reconnect if down, when the tunnel is down or its latest check failed |
| Unit generation (`unit_generation`) | Whether the systemd unit running the agent matches this build. Skipped when the agent was started by hand. | The unit is older than this build | None | Refresh the service; the agent restarts and connections can drop for a few seconds |
| Security updates (`security_updates`) | On Debian and Ubuntu, checks whether unattended-upgrades is installed, whether the effective APT::Periodic settings enable package-list updates and unattended upgrades, and whether both apt-daily timers are enabled and running. It only reads; it never runs an upgrade. On Debian, the package's default origin pattern can include stable point releases too. | The package is missing or a setting/timer is off | None | Turn on security updates, with owner confirmation (offered when the agent runs as root under systemd; otherwise the Doctor shows a manual command) |
| nftables (`nftables`) | Whether the `nft` command is installed. A cloud image of Debian 13 ships without the nftables package, and then the SSH guard, port hopping, the WARP masquerade and the UDP delivery check cannot work: the node runs, but half of it does not. The agent also says so once, as the node event `nft_missing`, instead of one log line at every sweep, and `nft_restored` when it works again. | `nft` is missing, or the last install failed | None | Install nftables, with owner confirmation (offered when the agent runs as root under systemd on Debian or Ubuntu; otherwise the Doctor shows the manual command `apt-get install -y nftables`) |

A node without IPv6 that runs WARP is fine: WARP uses its IPv4 endpoint, and the admin shows the IPv6 item as OK.

A warning or problem opens an alert (see "Kinds of alerts" below). The certificate check is the exception: it opens a "Certificate is about to expire" alert instead of a doctor alert.

### Fixes

There are exactly ten fixes. They are compiled into the agent: the panel sends only the fix id, and the agent checks the parameters (a profile must be one the node runs). `enable_security_updates` and `install_nftables` are the only fixes that can install a package, and both require owner confirmation. No fix deletes data.

| Button | What it does | Offered by |
|---|---|---|
| Trim the journal | `journalctl --vacuum-size=200M --vacuum-time=7d` | System journal size, Disk space |
| Restore the base settings | Writes Mistgate's sysctl file (`/etc/sysctl.d/90-mistgate.conf`: fq, BBR and UDP buffer maxima of at least 16 MiB) and journald drop-in (`/etc/systemd/journald.conf.d/90-mistgate.conf`: the 200 MB cap) again, and the SSH guard (a per-address rate limit on new SSH connections). | Base network settings |
| Restart profile | Restarts one profile on the node, or every profile that failed to start. Connections through it drop for a couple of seconds and come back by themselves. | Ports in use, Certificates (self-signed) |
| Fix the resolver | Points the host resolver at the node's **DNS resolvers for this node** (the node's **Exit** tab) or, when that is the server's own resolver, at the default for the node's country: Yandex DNS (`77.88.8.8`, `77.88.8.1`) in Russia, AliDNS and DNSPod (`223.5.5.5`, `119.29.29.29`) in China, and `1.1.1.1` and `8.8.8.8` elsewhere. With systemd-resolved it writes a drop-in (`/etc/systemd/resolved.conf.d/90-mistgate.conf`); otherwise it rewrites `/etc/resolv.conf` and keeps the original as `/etc/resolv.conf.mistgate.bak`. | Server resolver |
| Check WARP / reconnect if down | Runs the WARP checks again at once. Only when the tunnel is down, or this check takes it to its failure threshold, it rebuilds the configured tunnel and its routes with the same account; otherwise nothing changes. During a reconnect, profiles using WARP may briefly lose traffic. If the tunnel recovered before Apply, nothing is changed. | WARP exit |
| Refresh the service | Runs the installed binary from a fixed transient systemd unit to write its compiled unit template, reload systemd and restart the agent. The node identity and state stay in place; connections can drop for a few seconds. | Unit generation; AmneziaWG backend when it reports `unit_outdated` |
| Allow Mistgate forwarding | Adds tagged accepts at the start of each host `FORWARD` chain with policy `DROP`. They match only traffic that enters through a `mgawg*` tunnel (new connections from clients, except towards container bridges `docker*` and `br-*`), what leaves through `mgawg*` as part of a connection the client began (never a new connection towards a client; WARP-routed client traffic is covered the same way), and the DNAT flows to current Mistgate relay targets, both directions. Other traffic stays under the host firewall. The agent reasserts the rules during its sweep after firewall reloads and removes them on node retirement. | AmneziaWG backend when forwarded traffic is dropped |
| Turn on security updates | Runs the compiled `host enable-security-updates` helper in a separate transient root systemd unit. It installs unattended-upgrades from the node's existing apt sources if missing, writes only disabled APT::Periodic settings to `/etc/apt/apt.conf.d/99mistgate-security-updates`, and unmasks, enables and starts the apt-daily timers on their usual schedule (a daily run missed while they were off does not start at once). It never runs `apt-get upgrade` or `unattended-upgrade`, reboots, changes `Automatic-Reboot` or edits `50unattended-upgrades`. It can take up to 20 minutes while another apt process holds the lock. | Security updates |
| Install nftables | Runs the compiled `host install-nftables` helper in a separate transient root systemd unit (`mistgate-install-nftables`). It waits for another package manager to finish (up to 20 minutes), runs `apt-get install nftables` (once more after `apt-get update` if the first try fails) and installs nothing else. The agent is not restarted: it finds `nft` by itself at its next sweep, within a minute, and sets up the SSH guard, port hopping and WARP routing. If it fails, the check shows why and offers the fix again. | nftables |
| Switch back to the module | Asks the node again whether the AmneziaWG module for the running kernel is loaded. If it is, the AmneziaWG profiles are rebuilt on the module and connected devices pause for up to about 20 seconds; if it is not, nothing changes and the node says to build it first. It builds and installs nothing. | AmneziaWG backend, on the userspace fallback |

To undo this fix by hand, remove `/etc/apt/apt.conf.d/99mistgate-security-updates`. For each timer that was disabled before the fix, run `systemctl disable --now <timer>` (`apt-daily.timer` or `apt-daily-upgrade.timer`). If this fix installed unattended-upgrades, remove it with `apt-get remove unattended-upgrades`. The task's journal (`journalctl -u mistgate-security-updates`) records what it did.

The job runs on after Apply: the re-check shows **Turning automatic security updates on…** while it works, and the result comes with the next scheduled doctor run (within 10 minutes) or with **Run again**. If the job fails, the item says why and offers the fix again.

An `apt-get install` that has started is never stopped by the job's 20-minute limit; only the unit's own limit of 30 minutes or a reboot can stop it in the middle. If that happens, apt reports "dpkg was interrupted": run `dpkg --configure -a` as root, then **Run again**.

A fix always takes two steps:

1. Click the fix button on the doctor item or on its alert. The panel asks the node what it would do ("Asking the node what it would do…"); the node answers with a dry run that changes nothing.
2. The dialog shows the plan: for example, the journal size before and after, or the profiles to restart and how many connections drop. **Apply** performs exactly that plan.

The plan is valid for 10 minutes, works once and is bound to the node, the fix and its parameters. One fix runs at a time on a node. Both steps go to the audit log. After a successful fix the node runs the affected checks again, and alerts that the fix cleared close as "fixed". For a unit refresh, the apply result reaches the panel before the restart; the agent reports again after it reconnects. Applying a fix needs the owner.

When a fix fails, the dialog says why:

| Error | Meaning |
|---|---|
| `unknown_fix` | This node's agent does not know that fix |
| `bad_params` | The node refused the parameters |
| `not_applicable` | The problem is already gone or the host cannot do it |
| `unsupported_host` | This kind of host does not support it |
| `busy` | The node is busy with another fix |

For checks without a fix, the item opens a **Manual** block with the commands to run on the node: turning on time sync, finding what holds a port, reading the firewall rules, or a note to reboot from the hoster's panel.

### "This is normal for this node"

Some warnings are facts you accept: Docker's own nftables tables, a host without working IPv6. **This is normal for this node** on a doctor item or its alert stops it from raising an alert and from counting in the badges. The item moves to **Accepted as normal** and shows who accepted it and when.

- Only a warning (Attention) can be accepted. A problem cannot, and a certificate warning never can.
- The acceptance is for the exact fact the node reported (its detail code). It ends by itself when the node reports a different fact for that check or the check turns into a problem. An agent too old to send detail codes cannot have its warnings accepted.
- **Count it again** takes the acceptance back.
- The alert of an accepted warning closes as "accepted as normal".

## Alerts

### How alerts open and close

Alerts are a function of the current state. Every 10 seconds, and after every check round and doctor report, the panel works out which conditions hold now: a condition without an alert opens one, an alert whose condition is gone is resolved. There is one active alert per kind, node and subject (a profile, a doctor check). Because nothing depends on remembered events, alerts survive a panel restart.

When the panel cannot judge a condition, the alert stays as it is instead of closing: an offline node keeps its other alerts (only "Node is unreachable" is decided for it), a stale doctor report keeps the doctor alerts, and a check result from before the node went away keeps the check alerts.

An alert that fires again within an hour of closing reopens with its original id and start time. During the first 90 seconds after the panel starts, no "Node is unreachable" opens: the agents are still reconnecting.

![The life of an alert: it opens while its condition holds, Mute hides it for up to 7 days, it closes when the condition is gone, reopens if the condition returns within an hour, and is kept 90 days](../diagrams/alert-lifecycle.svg)

### Kinds of alerts

| Title in the admin | Kind | Severity | Opens when |
|---|---|---|---|
| Node is unreachable | `node_down` | Critical | The agent has had no connection for 10 minutes. A shorter outage is an event, not an alert. The alert and the `node_down` event carry `traffic_24h_bytes` and `traffic_7d_bytes`, the node's traffic over the last 24 hours and 7 days as it was when the node went silent (the `country_blocked` alert carries the same two numbers from the moment it opened). The Cloudflare edition leaves them out. |
| Host blip | `host_blip` | Info | History only: written when the link came back within 10 minutes without a reboot. It is never active. If the panel itself heard no node at all for longer than about 35 seconds (its own network dropped, or its server froze), the nodes that come back after that are not blamed: no record and no blip count per node, one `panel_link_gap` event is written instead. |
| The panel lost contact with most nodes | `node_down` (fleet-wide) | Critical | At once, at least 80% of active nodes at three or more values of **Hoster** have had no connection for 10 minutes. That points at the panel's own connection: the per-node "Node is unreachable" alerts are held, and one alert stands for all. |
| The node keeps dropping | `host_blip` (flapping) | Warning | In the last hour the agent's link dropped briefly, or the agent restarted soon after its previous start, three times or more. Each break is shorter than a "Node is unreachable", but connections on the node drop every time. |
| "<profile>" did not start on the node | `check_failed` | Warning; Critical when it is the node's only profile of that protocol | The node reported that the profile failed to start, so it serves no one (and is left out of subscriptions). The reason is on the node page. A profile with the WARP exit is left to the WARP alert while WARP is down. |
| Alive, but no traffic | `no_traffic` | Critical | The agent is connected and the profiles run, but every checked profile of the node failed two rounds in a row. The node's status turns to "no traffic". |
| "<profile>" fails the client-eye check | `check_failed` | Warning; Critical when it is the node's only profile of that protocol | Some, not all, profiles of an online node failed two rounds in a row. |
| UDP packet loss on a profile port | `port_lossy` | Warning | The latest check finds loss on the current port of an enabled inbound, from both senders when a second one confirmed it (see [Ports](../guide/nodes/entries.md#ports)). Closes after a clean re-check, or when the inbound changes port, is disabled or removed, or the node is retired. Suppressed when the panel's protocol probe for that inbound passed after the UDP check or at most 15 minutes before it. |
| UDP from <node> to <target> loses packets | `path_lossy` | Warning | On the sender: a port check of another node lost packets from this node, while a second sender on the other side (CIS or not) got them through. The loss is on the way out of this node, not on the target. Names the target, the ports, both senders and their regions. It stays 30 hours from that check, or until a later check of the target clears it. When the lost ports got nothing at all and other ports arrived whole, it is worded as a filter on the way (often the target hoster's DDoS protection, which admits only UDP 443 from data centres): the target is fine, but port checks from this node cannot pass. |
| The node agent keeps crashing | `agent_crash_loop` | Warning | The agent restarted after an unclean end (killed, crashed, out of memory) three or more times in 30 minutes. The `agent_started` events carry `prev_exit`, `crash`, `crash_loop` and, when systemd or the journal say so, `exit_code`, `exit_signal`, `exit_result`, `oom` and `systemd_restarts`. Restarts after a host boot or an update do not count. It closes by itself when fewer than three crash restarts are left in the window. |
| Scheduled check found a problem | `scheduled_check` | Warning | A run of one of the owner's [scheduled tasks](../guide/assistant.md#scheduled-tasks) found a problem: a condition of a check held, or the assistant's verdict said so. It names the task and a short summary. It closes by itself when a later run is clean, or when the task is switched off or deleted. Goes to Telegram only when the task asks for it. VPS edition. |
| Scheduled task keeps failing | `scheduled_task_failing` | Warning | A scheduled task failed three runs in a row (a tool did not answer, the provider failed, no verdict), with the last reason. It closes with the next run that works, or when the task is switched off or deleted. Goes to Telegram only when the task asks for it. VPS edition. |
| A node is unreachable from the country | `country_blocked` | Warning | The [country check](reachability.md) saw `blocked` or `tcp_blocked` twice in a row: two measurements (a Globalping round, a run of the [TSPU probe](reachability.md#tspu-probe), a [cheburcheck](reachability.md#cheburcheck) or [bsbord](reachability.md#bsbord) row) that say so themselves and still do when combined with the fresh rows of the other sources. Only Globalping, public cheburcheck and the TSPU probe, which look across the whole country, can open it; your own cheburcheck probe and bsbord see part of it and raise only the partial alert. Closes after two measurements with `ok` or `partial`; `unknown` rows change nothing. The same kind with the subject `partial` (*unreachable from some networks*, warning) opens when one network, unit or probe was dark for the node in its two newest observations while it reached another of your nodes, and closes when it reaches this one again; a full block supersedes it ([details](reachability.md#the-alert)). When every server of the node that people are given has a healthy [relay](../guide/relays.md) in front of it, the full alert is **Info** with the reason *People reach this node through relays* (parameter `why=reached_through_relays`) and is not sent to Telegram. Muting works as for any other alert. |
| Port "<profile>" is silent | `silent_port` | Warning | People stopped reaching the server's port while the node is online: at least 3 devices that used to come here left for other servers, and they belong to at least 2 people; for two hours in a row almost nobody is on the server, and the devices still on it are at most a quarter of those that left. The data is hourly, so the alert comes about 2–3 hours after the block starts. |
| Relay <exit> via <entry> is down | `relay_down` | Warning | Every relay that is on joins the client-eye rounds through the entry's forwarded port. Two failed rounds in a row open it, with the stage: `leg` (the entry does not reach the exit), `entry` (the forward on the entry is not installed), `path` (nothing comes through from outside) or `freeze` (the transfer stalls after the first kilobytes). It waits while the exit's own check alert or a `node_down` of either node is open, and closes when the relay works again. **Open the way in** opens the exit node's **Ways in** tab on that lane ([Relays](../guide/relays.md#supervision)). |
| The panel cannot reach many nodes | `check_failed` (fleet-wide) | Warning | The last round failed for at least 80% of the checked profiles, on nodes of at least three different **Provider** values. The panel's own connection is the suspect: per-node check alerts are paused until a round passes. Fresh failures (streaks 1–3) on nodes from at least two providers also open one fleet-wide warning; they do not open per-node alerts, existing alerts stay unchanged, and failures that reach streak 4 (about 20 minutes) are judged per node. |
| The doctor item's title | `doctor_warn` / `doctor_fail` | Warning / Critical | A doctor check reports Attention / Problem. A kernel headers warning on a node without an AmneziaWG profile is Info. |
| The node's state differs from the panel's | `state_drift` | Warning | The configuration the node applied differs from the panel's even after an automatic full resend. |
| Certificate is about to expire | `cert_expiry` | Warning; Critical under 3 days, expired or not matching the domain | From the doctor's certificate check. For an agent without the doctor, from the panel's own view of the profile certificates (under 14 days). |
| The node update stopped | `update_failed` | Warning | A rollout paused because a node rejected the update, failed the check after updating, or the panel lost track of a step after a restart. Closes when the rollout is resumed, cancelled or replaced. See [Updates](updates.md). |
| The OS update of a node stopped | `os_update_failed` | Warning, Critical when the node did not come back | An OS update started from the panel ([Update one server's system](updates.md#update-one-servers-system)) stopped: the node refused the job, the job failed, the node would not reboot, it did not return within 15 minutes after the reboot, or it failed the check after it. The alert carries the reason and the node's code. Packages cannot be rolled back, so the update waits for you; it closes when you press **Close** on the node's row. |
| A site blocks the WARP exit of a node | `warp_reach` | Warning | A site of the [WARP reach list](../guide/warp.md#sites-that-refuse-warp) showed a block page through the node's WARP in two runs, with no `ok` between them. One alert per node and site, with the Cloudflare colo of the latest run (`colo`), its HTTP status and the count of blocked runs (`streak`). Restarting WARP may give another exit. Closes when a run says `ok` for the site (a timeout or an error does not close it), the site leaves the list, the check is switched off, or no run renews the result for 3 hours. |
| A user keeps trying after access ended | `access_ended` | Warning | A user with an expired subscription or exhausted quota fetched a subscription in the last six hours. |
| A user may have a connection problem | `user_connection` | Info | An AWG device has never connected or has a stale key, or an active user keeps fetching a subscription despite having no recent traffic. |
| An app was turned away at the device limit | `device_limit` | Warning | Someone was actually refused at the device limit in the last 24 hours: a new app in the **Limit** or **Strict** mode, or a key that could not be made. One alert per person. It closes after 24 hours without a refusal. In the **Only count** mode nobody is refused: the events "the device limit is reached" are history only and open no alert. Telegram tells it once when it opens, with no message when it closes. See [Subscriptions](../guide/subscriptions/apps.md#device-limit-for-apps-on-the-link). |
| A user tries torrents | `torrent` | Warning | A user has at least one blocked `torrent_attempt` event with an `evidence` in the last 24 hours. One alert per person, over all nodes. It closes after 24 hours without an attempt. Telegram tells it once when it opens (no message when it closes), so at most once a day per person. Attempts the node cannot attribute to a user raise nothing, and neither do the events of an older agent, which carry no evidence. See [Torrent protection](../guide/torrent-protection.md). |
| Connections dropped for some users | `users_impacted` | Warning | After 20 minutes in the hour, the peak is at most a quarter of the seven-day median for that hour, with a baseline of at least three users. |

These alerts are derived from user, device and hourly peak data the panel already stores. The alerts about a person (`access_ended`, `user_connection`, `device_limit`, `torrent`) are listed on the **People** tab of Health and in the **Connection** block of the user's page, not among the node alerts, and they do not count in the alert badge; `users_impacted` is about a node and stays with the node alerts.

The **Connection** block, at the bottom of a person's page, also shows what the nodes counted of their connections in the last 24 hours, per device and profile, six rows a page: connections, drops right after connecting, refused keys, handshakes that did not complete and time online. A device that appears nowhere did not reach any node. Nodes whose agent does not count connections yet are named under it. Counts only, never an address; kept 7 days (168 hours). The same is in MCP as `user_connection` and `node_connections`.

The reason under a traffic alert names the likely cause:

| Diagnosis | When |
|---|---|
| UDP port blocked | A profile times out while another profile of the node answers on another port, or the whole node times out on one port: the hoster seems to cut that UDP port. |
| All UDP blocked | Every profile times out, on port 443 or on two and more ports: the hoster seems to cut incoming UDP. |
| Panel's UDP path | A UDP profile times out, but a clean UDP delivery check from another node reached its port after the failures began: the port is open and works for people, and the loss is on the path from the panel's server. Warning at most; there is no need to change the port. |
| WARP exit dead | A profile with WARP egress fails while a direct profile of the same protocol on the node works. |
| auth, tls, refused, exit unreachable, test sites answer errors | The error code of the check, explained in plain words. |
| Mixed | Every profile fails, each in its own way. |

Two more kinds exist in the API, but the panel does not raise them as alerts: a user who reached the quota (the user's status shows it) and a subscription that looks shared (written as an event, "a subscription link is used from N networks a day").

### Silent port

The alert `Port "<profile>" is silent` (`silent_port`) means people stopped reaching the server's port while the node is online: devices that used to come to this server now connect through other servers, and the usual cause is a provider or a censor filtering that port or protocol. The panel only shows the finding: the alert appears on Health and in Telegram, the event in the feed, and the panel changes nothing and sends no traffic to test. It does not judge a server with fewer than 5 steady devices, in the first 24 hours after the server is created, after a port change or a change of how the node is shared, when the agent reconnected or sent no statistics, when the agent is too old, or when the server is behind a CDN or not served directly; if a profile was removed from a group on all nodes at once, there is no alert either, because that is not a block. If all the ports of a node (at least two) are silent while the agent is online, one alert, "The node takes no connections on any port", comes instead of the per-port alerts; it says whether the node's IPv6 entry is on and whether relays lead to it through other entry nodes. For a second source the panel reads results already stored (port checks between nodes, your own probes, checks from the country, app reports) and says whether they confirm or refute the finding; only the owner starts new checks, for example with **Check ▾** on the **Ports** row. The alert also says whether at least one connection attempt reaches the server, or whether attempts arrive but the handshake does not finish. It closes by itself when people are back (the feed says "The port answers again."), when the port is changed or the server is switched off, or when another alert explains the cause more exactly: the client-eye check of this profile fails (`check_failed`), "Alive, but no traffic" (`no_traffic`), or "A node is unreachable from the country" (`country_blocked`). Node addresses never reach the alert, the events or MCP; on the Cloudflare edition some evidence is missing (the client-eye check, your own probes and `path_probe` exist only in the VPS edition).

### Severity and badges

Alerts are **Critical**, **Warning** or **Info**. The badge in the header and on the Overview counts active alerts that are not muted and not Info. The active list shows Critical first, then the newest.

### How an alert ended

The **History · 7 days** list says how each alert closed:

| In the admin | Resolution | When |
|---|---|---|
| cleared by itself | `cleared` | The condition went away. |
| fixed | `fix_applied` | It closed within 5 minutes after a doctor fix that the alert offered. |
| node retired | `node_retired` | The node was retired. |
| recovered by itself | `node_returned` | The unreachable node came back. |
| replaced by a bigger alert | `superseded` | A bigger alert says the same: "Alive, but no traffic" replaces the per-profile ones, a doctor problem replaces the warning of the same check, the doctor's WARP problem replaces the failing WARP profile, the fleet-wide alert replaces the per-node check alerts. |
| accepted as normal | `accepted` | The owner accepted the doctor warning as normal for the node. |

Closed alerts are kept for 90 days. The API returns up to 30 days of history, at most 200 alerts. The list shows one row per event: alerts of one kind that opened within the same minute on several nodes or ports are one row with the node names, and a click shows each of them. Rows are grouped by day, how each one closed is an icon with its words in a tooltip, and the newest 20 rows are shown with **Show more** for the rest.

### Buttons on an alert

An alert folds to one line: its severity, the node, what is wrong, the key number (the worst loss, the number of networks) and how long it has lasted; a click opens it. Critical alerts start open. The UDP-loss and client-check alerts of one node share one card, with a table of their ports, profiles and losses and one **Mute** for all of them. A long list of networks reads as a short line, with every network, grouped by operator, behind **Show all**.

A card has at most one primary button, and only when it is the fix. Depending on what the alert says, its card offers:

- the doctor's fix (only while the doctor still offers it and the node is connected);
- **Restart profile** or **Restart the profiles**, with the number of connections that drop;
- **Open the node's profiles**, where a port or a domain is changed;
- the node's WARP card;
- **Open node**;
- **This is normal for this node**, for a doctor warning;
- **Mute**;
- **Close**.

### Muting

**Mute** offers: For 1 hour, Until morning (08:00), For a day, For 7 days. The longest mute is 7 days; **Unmute** ends it.

- Muted alerts fold into their own **Muted** section after the live ones, each with "until …". They are still evaluated and still close by themselves.
- It is not counted in the badges.
- If its severity rises, the mute ends and the alert counts again.
- Muting is written to the audit log.

### Closing

**Mute** keeps the alert on the list and only quiets it for a while; **Close** takes it off the list. A closed alert is resolved at once, shows in the history as "Closed by an admin", sends no message and is written to the audit log. It stays closed for as long as the same problem continues: the panel keeps seeing the condition and does not open the alert again. It opens again only if the problem stops for more than an hour and then returns, or if it gets worse (its severity rises). A toast after Close offers **Undo**, and **Close all shown** closes every alert of the list at once after a confirmation that names the count; it is useful for the "never connected" notices on the People tab. Closing has the same permissions as muting.

> **Note:** Alerts are seen in the admin (the header badge, the Overview, the Health page) and through the [API](../reference/api.md) and [MCP](../reference/mcp.md). The panel can also send them to Telegram when they open and when they resolve: see [Telegram alerts](telegram-alerts.md). A muted alert stays quiet there too.

### Events on the node page

The node's **History → Events** and the Overview's event feed keep a timeline that answers "what happened last night":

| Event | Written when |
|---|---|
| stopped answering (since …) | The node has been silent for 10 minutes. |
| the link dropped for … and came back by itself | The node came back after 1 to 10 minutes of silence. |
| the server rebooted (… without a link) | It came back with a different boot time. |
| back online after … | It came back after "stopped answering". |
| traffic stopped: X of Y profiles fail the check | "Alive, but no traffic" opened. |
| traffic flows again (…) | It closed as cleared or fixed, with how long it lasted. |
| "<profile>" fails the client-eye check | A per-profile check alert opened. |
| "<profile>" passes the check again (…) | It closed as cleared or fixed. |
| Possible BitTorrent attempt by … | The node's torrent protection blocked a flow that a client started and that it recognised as BitTorrent. A uTP SYN alone is not reported: it takes at least five of them to three destination ports from the same user and profile within 10 minutes; the other matches are reported at once. The line under it names the protocol, what the node matched and the destination port. The user is named only when the client's tunnel address belongs to exactly one account, otherwise it says "an unknown user". Neither the client's address nor the destination address is stored, only the port. See [Torrent protection](../guide/torrent-protection.md). |
| updated to … / update failed / update rolled back | A rollout step ended. |
| nft is not installed on the server … / nft is installed now … | The server has no `nft` command (written once, when the agent finds out), and the command is there again and the firewall steps went through. |

A few warnings of the agent have no sentence of their own yet and are shown by their code, with the error text under it:

| Code | Written when |
|---|---|
| `torrent_guard_degraded` | Torrent protection is on, but the node could not set up the packet queue that inspects AmneziaWG traffic (for example a build without it). AmneziaWG traffic is then not inspected; Hysteria2 is checked inside its engine and is not affected. |
| `host_firewall_sync_failed` | The agent could not bring the UFW rules for the servers' UDP ports in line, a UFW rule of yours denies one of these ports, or an active firewalld does not open them. The event lists the UDP ports and hop ranges the server's firewall has to let in. `host_firewall_sync_recovered` follows when it works again. See "The hoster blocks UDP" in [Troubleshooting](troubleshooting.md). |

Events of severity info are kept for 90 days, warnings and errors for 400 days. Raw check rounds are kept for 25 hours after the day is summarised; the daily summaries for 90 days.

## Who can do what

| Action | Owner | Helper | Read-only |
|---|---|---|---|
| See alerts, checks and doctor reports | yes | yes | yes |
| Mute or close an alert, Check now, Run again | yes | yes | no |
| This is normal for this node, Count it again | yes | yes | no |
| Apply a doctor fix | yes | no | no |

An API token with the operator profile can mute and close alerts, start checks and run the doctor. A doctor fix through a token is possible only via MCP, as a plan the owner approves (see [MCP](../reference/mcp.md)).

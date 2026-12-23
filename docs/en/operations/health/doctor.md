---
title: Node doctor
description: The agent of every node runs 26 checks of its own host (25 in v0.2.3, without the node resolver). They only read; any change is a separate confirmed step.
meta:
  Runs: every 10 minutes
  Fixes: eleven (ten in v0.2.3)
  Applied by: the owner only
---

- **Reads only.** Files under `/proc` and `/sys`, a few configuration files and commands that change nothing.
- **No false "OK".** A check that hangs or cannot run on this host gets the status Skipped, with the reason.
- **A fix in two steps.** The node first answers with a dry run and shows the plan; Apply then performs exactly that plan.

Every node agent runs 26 checks of its own host (25 in v0.2.3, without the node resolver). They only read: files under `/proc` and `/sys`, a few configuration files and read-only commands (`systemctl list-*`, `nft list`, `timedatectl show`, `dmesg`, `journalctl -k`). Changing anything is a separate, confirmed step (see "Fixes" below).

*Schedule*

## When it runs

- About 30 seconds after the agent connects, then every 10 minutes (with up to a minute of jitter).
- **Run again** on Health → Doctor or on the node's **Doctor** tab asks the node now and waits up to 30 seconds for the report.
- Every check has 10 seconds, the whole run 30 seconds. A check that hangs, or that cannot run on this host (a container, no systemd, not root), is **Skipped** with the reason. It is never reported as OK.
- A report older than 25 minutes is stale: the admin greys it out and says how old it is. An offline node shows its last report, and fixes are not available until it is back.
- An agent that predates the doctor is shown as "too old for the doctor". Update it on the [Updates](../updates.md) page.

Each item has one of four states: **OK**, **Attention** (a warning), **Problem** (a failure) and **Skipped**.

*Reference*

## The checks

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
| Mistgate resolver (`node_resolver`) | The node's own DNS resolver, by its last self check: whether it answers, how fast, by itself or through servers. Skipped while it is off and its address was offered to nobody, and until the first check is done. An agent that is too old has no such check: a line on the node's **Doctor** tab says so, with a link to the updates for the owner. | It cannot find addresses itself and asks the backup servers | It does not answer, or does not answer in some of the AmneziaWG tunnels | Restart the resolver; the VPN keeps running |
| Kernel headers (`kernel_headers`) | Headers, `dkms`, `make` and `gcc` for the AmneziaWG kernel module. Skipped without an AmneziaWG profile; only a fact while AmneziaWG runs in userspace. | Kernel mode is requested and the module does not run while tools are missing | None | None: see [AmneziaWG](../../guide/amneziawg.md) |
| AmneziaWG backend (`awg_backend`) | Which backend runs AmneziaWG: the kernel module or userspace. Skipped without an AmneziaWG profile. | The host firewall drops forwarded traffic (often Docker); kernel mode runs on the userspace fallback because the module does not load | No working backend: no `/dev/net/tun`, an outdated service file, or no module in kernel mode | Refresh the service when `unit_outdated` is reported and the agent offers the fix; Switch back to the module on the fallback |
| WARP exit (`warp_path`) | The node's WARP tunnel and its routes. Skipped when the node has no WARP account and no profile exits through WARP. | WARP is paused while profiles exit through it, or the tunnel is up but its latest check failed | Profiles exit through WARP but the node has no account, the host clashes with WARP's routing table, rule priority or interface name, no WireGuard backend, or WARP is down | Check WARP / reconnect if down, when the tunnel is down or its latest check failed |
| Unit generation (`unit_generation`) | Whether the systemd unit running the agent matches this build. Skipped when the agent was started by hand. | The unit is older than this build | None | Refresh the service; the agent restarts and connections can drop for a few seconds |
| Security updates (`security_updates`) | On Debian and Ubuntu, checks whether unattended-upgrades is installed, whether the effective APT::Periodic settings enable package-list updates and unattended upgrades, and whether both apt-daily timers are enabled and running. It only reads; it never runs an upgrade. On Debian, the package's default origin pattern can include stable point releases too. | The package is missing or a setting/timer is off | None | Turn on security updates, with owner confirmation (offered when the agent runs as root under systemd; otherwise the Doctor shows a manual command) |
| nftables (`nftables`) | Whether the `nft` command is installed. A cloud image of Debian 13 ships without the nftables package, and then the SSH guard, port hopping, the WARP masquerade and the UDP delivery check cannot work: the node runs, but half of it does not. The agent also says so once, as the node event `nft_missing`, instead of one log line at every sweep, and `nft_restored` when it works again. | `nft` is missing, or the last install failed | None | Install nftables, with owner confirmation (offered when the agent runs as root under systemd on Debian or Ubuntu; otherwise the Doctor shows the manual command `apt-get install -y nftables`) |

A node without IPv6 that runs WARP is fine: WARP uses its IPv4 endpoint, and the admin shows the IPv6 item as OK.

A warning or problem opens an alert (see [Kinds of alerts](alerts.md#kinds-of-alerts)). The certificate check is the exception: it opens a "Certificate is about to expire" alert instead of a doctor alert.

*Fixes*

## Fixes

There are eleven fixes (ten in v0.2.3, without the resolver restart). They are compiled into the agent: the panel sends only the fix id, and the agent checks the parameters (a profile must be one the node runs). `enable_security_updates` and `install_nftables` are the only fixes that can install a package, and both require owner confirmation. No fix deletes data.

```tour
Health
[Alerts] [People] [Checks] [Doctor]* (1)

de1 [Run again] (2)
OK · Clock
Attention · System journal size [Trim the journal] (3)

journalctl --vacuum-size=200M --vacuum-time=7d
[Apply]* (4)
```

1. **The Doctor tab.** The reports of every node. Each item has one of four states.
2. **Run again.** Asks the node to run the checks now and waits up to 30 seconds for the report.
3. **The fix button.** The node answers with a dry run that changes nothing; the dialog shows the plan.
4. **Apply.** Performs exactly that plan. Only the owner can apply a fix.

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
| Restart the resolver | Starts the node's own DNS resolver again with its sockets and the rules of the AmneziaWG tunnels, then checks it. The VPN keeps running and the switch stays as it is. It does not help while another program holds the port. An agent that cannot do it does not offer the button: then restart the agent on the server with `systemctl restart mistgate-node`, the VPN on the node breaks off for a few seconds. | Mistgate resolver |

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

*Accepting*

## "This is normal for this node"

Some warnings are facts you accept: Docker's own nftables tables, a host without working IPv6. **This is normal for this node** on a doctor item or its alert stops it from raising an alert and from counting in the badges. The item moves to **Accepted as normal** and shows who accepted it and when.

- Only a warning (Attention) can be accepted. A problem cannot, and a certificate warning never can.
- The acceptance is for the exact fact the node reported (its detail code). It ends by itself when the node reports a different fact for that check or the check turns into a problem. An agent too old to send detail codes cannot have its warnings accepted.
- **Count it again** takes the acceptance back.
- The alert of an accepted warning closes as "accepted as normal".

*Next*

## Next steps

- [Alerts](alerts.md): How they open, close and get muted.
- [Client-eye checks](checks.md): The panel connects to every profile as a real client.
- [Who can do what](../health.md#who-can-do-what): Roles and API tokens on the Health page.

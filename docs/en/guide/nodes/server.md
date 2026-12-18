---
title: "Server and measuring"
description: "What this machine is: the node's fields, measuring the capacity and the channel, renaming and retiring from the fleet."
meta:
  Measures: "the owner"
  Speed test: "about 30 seconds"
  Retiring: "for good"
---

- **One form.** The node, its capacity and the agent link, with one **Save** that sends only what changed.
- **Two measurements.** **Measure** asks a public speed server. **Measure the channel** fills the channel with streams between your own nodes.
- **Danger zone.** **Retire from fleet** removes the node for good. There is no other way to delete a node.

*The Server tab*

## Server

What this machine is. On a wide screen, two columns: on the left one form (**Node**, **Capacity** and **Agent link**) with one **Save** at its end, and the **Agent** card under it; on the right **SSH access** (a node installed over SSH), **Decoy site**, **AmneziaWG backend** and **Host**. The **Danger zone** comes last. On a narrow screen it is one column in the same order.

- **Agent**: the version, **outdated agent** with a link to [Updates](../../operations/updates.md) when it is behind, what an older agent cannot do (see [Agent version and drift](agent.md#agent-version-and-drift)), and **New install command** (the owner only) for a lost certificate or a reinstalled server: see [Add a node](../../getting-started/add-node.md).
- **SSH access** shows the saved SSH server and login, and **Reveal password** shows the password after a fresh sign-in confirmation; how the password is kept and changed is in [Install a node over SSH](../../getting-started/ssh-install.md).
- **Protection**: what keeps the server safe, from the doctor's `host_firewall` and `ssh_guard` checks: the firewall (UFW with its incoming policy, Mistgate's and other rules and the profile ports, firewalld with the command that opens the profile ports in it, or none) and the SSH guard with the ports it limits. When UFW keeps people from a profile port, or the guard does not work, the section's menu item shows **!** and the card says why; the owner gets the fix that sets the guard up again. The card only reads; see [Node doctor](../../operations/health/doctor.md).
- **Closing the server from the panel**: the owner can close incoming ports with UFW from the Protection card (a plan first, then a rollback timer that puts the old state back unless SSH is confirmed). A closed UFW drops forwarded traffic, so when the node forwards for others (AmneziaWG clients, relays, WARP) the plan says so, and enabling also adds the narrow `FORWARD` rules of the doctor fix `allow_forwarding`: only Mistgate's tunnel interface and the current relay flows, nothing wider. The agent puts them back after a firewall reload. Turning management off, a rollback and retiring the node return UFW as it was and remove those rules.
- **Decoy site**: what the node shows to anyone who is not a client; see [Your own decoy site](../decoy-site.md).
- **AmneziaWG backend**: how the node runs AmneziaWG; see [AmneziaWG](../amneziawg.md).
- **Host**: hostname, OS, kernel, architecture, CPUs, RAM, disk, virtualization, IPv6, boot time and the engine versions, as the agent reported them.

| Field | What it does |
|:--|:--|
| **Name** | a–z, 0–9 and dash, 2–24 characters, unique. |
| **Address** | The domain or IP clients connect to, without `https://` or a port. Changing it changes the address in every subscription. |
| **Country** | Two-letter country, or **Not set**. Server names in the apps use it ({flag} {country}); on nodes in Russia the doctor checks gosuslugi.ru and offers Yandex DNS, and on nodes in China it checks www.baidu.com and offers AliDNS and DNSPod. |
| **Location** | Free text next to the name ("Frankfurt"). Empty shows the country name. |
| **Public label** | Optional text, up to 40 characters, that people see next to this server in the Mistgate app ("Fast", "Home route"). The node's name is never shown to them; with no label they see the country and city alone. |
| **Provider** | The hoster, for you. |
| **Network capacity** | Mbps, optional: the provider's symmetric limit. The node's load is its CPU use, or the busier direction of its link as a share of this capacity when that is higher; without it the load is the CPU alone (on a one-core VPS the CPU usually runs out first). The server names in Happ end with the load (" · 64％"), and the user page shows a level: low, medium or high (from 50% and 80%). Never the rates themselves, and nothing in other apps, whose names must stay stable. 0 means unknown. **Measure** can fill it in: see below. |
| **Notes** | Free text, up to 500 characters. The first two lines show in the Nodes list; user pages and subscriptions never show them. |
| **Drop the agent connection after** | 30–600 s, default 90. If the agent stays silent longer, the panel closes the connection. The node turns grey (**Host blip**) first; **Unreachable** comes after 10 minutes without contact. |
| **Wait for a command result** | 10–900 s, default 120: how long the panel waits before a command counts as unanswered. |
| **Agent dial timeout** | 5–120 s, default 15: how long the agent waits when it connects to the panel. |

**Save** sends only what changed, and the form on **Exit** saves its own fields, so neither overwrites the other. Most settings take effect without a reconnect.

> **Note:** AmneziaVPN keys hold the node address they were issued with. After you change **Address**, the devices of the node's AmneziaWG profiles are marked outdated, and the people who connect with keys must import their key again (from their page or from the user card). Subscription apps get the new address at their next update. The [IPv6 entry](entries.md#ipv6-entry) never touches these keys.

*The Measure button*

## Measuring the network capacity

Providers often do not state the real channel, and a virtual server's network card does not report the plan's limit, so the node can measure how fast it reaches the internet. Next to **Network capacity** the owner presses **Measure**. One measurement is **three runs** back to back, a second apart, and the best run counts, per direction. In a run the agent on the node downloads for about 5 seconds over 6 parallel connections from a public speed server that needs no account, leaves out the first second (TCP is still speeding up), and then uploads for about 2 seconds over 4 connections to the same server. The agent picks the server in this order:

1. **The nearest Ookla (Speedtest.net) servers.** The node asks the public Speedtest.net server list, which is geolocated by the node's own address, so it returns servers near the node (often inside its provider's network). The agent sends a short HTTPS request to each of them, and uses the one with the lowest latency, and the second-lowest if the first cannot serve. The test is `GET /download?size=N` and `POST /upload` on that server. These servers are nearly always closer, faster and less restricted than Cloudflare, which some countries throttle.
2. **`speed.cloudflare.com`**, when the list or those servers do not answer. Cloudflare limits how often one address may ask (HTTP 429), so the runs on it are 3 seconds apart, a 429 is waited out (for `Retry-After`, at most 2 seconds) instead of ending the run, and every request asks for the most it allows, 50 MB.
3. **A file on `proof.ovh.net`, then on `cachefly.net`**, when Cloudflare is not reachable either (download only).

The whole measurement takes about 30 seconds, moves at most 1.5 GB (per run up to 400 MB down and 100 MB up), and ends within 45 seconds whatever the servers do. Only one measurement runs on a node at a time.

The panel shows "Measured: 940 Mbps ↓ · 870 ↑" and, next to it, **Use 870**. It puts the **slower** direction, rounded (to 5 below 100, to 10 below 1000, to 50 above), into the field: a VPN node relays every byte both ways, and providers often leave the inbound free while they cap the outbound (a node can measure 5000 down and 1000 up on a 1 Gbit/s plan); without an upload figure, the download. The first measurement of a new node stores the same value; nothing is saved until you press **Save**, and the measurement never overwrites a value you typed by itself. Uploads are measured against Ookla and Cloudflare: if the node fell back to OVH or CacheFly, the upload is not measured.

**The panel says how the runs went.** Under the figures it names the server ("Through Ookla · MTS, Moscow", the sponsor and city of the Ookla server) and how many runs worked: "the best of 3 runs" when all did. When some did not, it says so and gives the reason: "1 of 3 runs worked: the others — the server limited the requests". The reasons are: the server limited the requests (HTTP 429), it did not answer in time, it did not answer at all, it answered with an error code, or there was no time left to start the run. Fewer successful runs make the figure less reliable, since the best of fewer tests is likely lower: press **Measure** again.

**The people already on the node count.** During the counted part of every run the agent also reads the byte counters of the node's main network interface (the same ones the node's load figures come from). The estimate of a direction in a run is the larger of what the test alone moved and what the whole interface carried in that window, so what the people using the node carry during the test is part of the capacity, not lost from it. When the interface carried more than the test did (allowing for the test's own protocol overhead), the panel adds "Including people's traffic: 35 Mbps ↓". That part is already inside the figures, not on top of them. If the counters cannot be read, only the test counts.

Take the number as an estimate, not as the provider's limit:

- It is three short tests. It depends on the route from the node to that test server, which can be slower or faster than the route to your users.
- It measures what the node can use **now**, and the users feel the test: their speed may dip for those 30 seconds.
- A very fast link (above a few Gbit/s) hits the 400 MB limit of a run's download within a second or two and the result is a lower bound.
- The result says which server answered and how many runs worked. If your provider states the limit, keep their figure.

Only the owner can measure (the API refuses tokens and MCP), and each measurement is written to the audit log (`node.bandwidth_measure`). It needs a node with the agent from this release or newer: for an older agent the panel says "agent too old" and sends nothing, and the node must be connected. The node needs outbound HTTPS to the test servers: `www.speedtest.net` (the list) and the Ookla servers it names (port 8080), or the fallbacks.

A **new node** is measured once automatically: about 45 seconds after its agent connects for the first time after the installation, if **Network capacity** is still 0. That is the only value the panel writes by itself, and only when the field is 0; the result is in the node's events ("Network capacity measured at the first start") and in the audit log (`node.bandwidth_auto`). The panel stores the slower of the two directions, and only if the test measured the upload as well: if only the download answered (the test servers refused the upload), nothing is written and the node gets a warning event ("The first measurement got ... no upload figure"), because on a link that is faster down than up the download alone would overstate the capacity. Press **Measure** and type the number yourself. A node whose agent is too old, or whose test fails, is skipped without a message: press **Measure** yourself or type the number.

*The Measure the channel button*

## Measuring the channel against your own nodes

**Measure** asks a public speed server and shows what the node reaches the internet at. **Measure the channel** next to it asks something else: how much the node carries when its link is full, measured against **your own nodes**, with no public server in it. One stream shows only the lower bound of a link (a node written down as 250 Mbps can show 308 in a single 32 MB stream, taking 0.9 seconds), so this mode fills the link with 8 parallel TCP streams for 10 seconds, first **receiving** and then **sending**.

It is the owner's own action, from the button only: no schedule, check or job ever starts it. The window that opens first says what it will do: which nodes it measures against, how much data (up to 12 GB with three partners), how long the channel stays busy (about 24 seconds per partner), that people on those nodes are slower meanwhile and that a node with paid traffic is charged for it. Nothing runs until you press **Measure**.

- **Partners.** Up to three other nodes, the ones with the widest channel that is known: the number written in their settings or their fastest kept speed test, whichever is larger (a node with none known comes last). The node itself, retired nodes, nodes that are not connected and nodes whose agent is too old for it (**update the node**) are left out. With no partner left the window says so and starts nothing.
- **Steps.** A partner at a time, receiving then sending. The window shows the step that runs, which of how many, the time in, and what each finished step gave. **Stop** closes the streams on both ends at once; closing the window does not stop the run.
- **Result.** The best figure per direction with the partner that gave it. It is an estimate at that moment: other traffic on the links counts against it, a partner's own channel can be the narrower one, and a figure marked *at least* was cut short by the volume cap. It is not what the host guarantees.
- **The number.** The window offers "You wrote 250, measured 640. Set 600?": the slower direction rounded **down** to the step of a plan (under 10 as it is, under 100 to 5, under 1000 to 10, above to 50). You can type your own number. It is written only when you press **Set**, with the same call as **Save**; the measure itself never changes the field. When only one direction worked no number is offered.
- **What is kept.** Every step is a speed test kept 7 days (the one the load page and MCP `path_speed_results` read), and the last measure of the node stays: the card shows "Measured 3 h ago: receiving 812 Mbps, sending 455 Mbps, against nl1, se1", and the **Load** page shows it in the opened row of the node. A speed test or a measure that went faster than the number in the settings makes **Load** judge the link as **Busy** at most and advise checking the number (`bandwidth_limit_low`). The hours of the measure are left out of the load of **both** nodes, as people's traffic.

**How it stays bounded.** It is the same mechanism as the speed test between nodes: the partner opens a listener on a free port that lets in only streams that show a one-time token and an index 0 to 7, each index once (a repeated token, a ninth stream or a stranger is closed), and closes after the eighth stream, after 20 seconds or on a stop. Each end holds its limits alone, whatever the other asks or does: 2 GiB for all streams together and 15 seconds per direction, one test per agent at a time, and at most 12 steps in 10 minutes. When the panel link is lost or the run is stopped, every stream closes. The panel adds one measure per node at a time and **not more than one in 10 minutes per node** (a failed one counts).

Only the owner can start it (the API refuses helpers; an MCP token only through an approved plan, see `channel_measure`). It needs agents from this release on both ends; a node with an older agent gets "update the node" and nothing is sent. Not on the Cloudflare edition. The audit log has `node.channel_measure`.

*Name*

## Renaming a node

Change **Name** and save. The name shows in the panel, in the file names of AmneziaWG configs, and in app server names only when the template uses `{node}`. The default uses the country and profile name. See [Subscriptions](../subscriptions.md).

*Danger zone*

## Danger zone: retiring a node

**Retire from fleet** removes a node for good. The dialog lists what happens:

- users stop getting the node in their subscription; their links stay the same;
- the node's certificate is revoked and its agent is told to stop; the files on the server stay;
- the node's record stays in the audit log, with its traffic history.

To confirm, type the node name. After that the node disappears from the list; its page, if you open it, says "This node is retired". A retired agent cannot connect again. Only the owner can retire a node.

A node installed over SSH keeps its **SSH access** card after retiring: the panel no longer changes that server, but you can still reveal the saved password, and **Forget saved access** (asked twice, with a step-up) deletes it for good. When the panel generated the saved password itself, the retire dialog warns you first, since only the panel knows it.

If the node was offline, its agent never got the order and keeps serving the users it had. The panel then stays on the node's page and says "{name} did not get the order", with the commands that clean the server by hand: the same as in "Remove a node" in [Add a node](../../getting-started/add-node.md).

There is no other way to delete a node: retiring is the removal. To clean the server afterwards, as root:

```sh
systemctl disable --now mistgate-node
rm /etc/systemd/system/mistgate-node.service /usr/local/bin/mistgate-node
rm -r /var/lib/mistgate-node
```

The paths are the defaults of `mistgate-node install`; if you installed with other `--bin` or `--state-dir` values, use those.

*Next*

## Next steps

- [Install a node over SSH](../../getting-started/ssh-install.md): how the SSH password is kept and changed
- [List and bulk actions](list.md): the Load view reads the same measurements
- [Agent version and drift](agent.md): what an old agent cannot do

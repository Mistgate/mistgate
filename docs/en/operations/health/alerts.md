---
title: Alerts
description: "An alert is a function of the current state: it opens for a new condition and closes when the condition is gone."
meta:
  Evaluated: every 10 seconds
  Mute: up to 7 days
  History: closed alerts are kept for 90 days
---

- **Computed from the state.** Every 10 seconds, and after every round of checks and every doctor report, the panel works out which conditions hold now.
- **One per subject.** One active alert for each kind, node and subject (a profile, a doctor check).
- **They survive a restart.** Nothing depends on remembered events, so alerts survive a panel restart.

*The life of an alert*

## How alerts open and close

Alerts are a function of the current state. Every 10 seconds, and after every check round and doctor report, the panel works out which conditions hold now: a condition without an alert opens one, an alert whose condition is gone is resolved. There is one active alert per kind, node and subject (a profile, a doctor check). Because nothing depends on remembered events, alerts survive a panel restart.

When the panel cannot judge a condition, the alert stays as it is instead of closing: an offline node keeps its other alerts (only "Node is unreachable" is decided for it), a stale doctor report keeps the doctor alerts, and a check result from before the node went away keeps the check alerts.

An alert that fires again within an hour of closing reopens with its original id and start time. During the first 90 seconds after the panel starts, no "Node is unreachable" opens: the agents are still reconnecting.

![The life of an alert: it opens while its condition holds, Mute hides it for up to 7 days, it closes when the condition is gone, reopens if the condition returns within an hour, and is kept 90 days](../../diagrams/alert-lifecycle.svg)

*Reference*

## Kinds of alerts

| Title in the admin | Kind | Severity | Opens when |
|---|---|---|---|
| Node is unreachable | `node_down` | Critical | The agent has had no connection for 10 minutes. A shorter outage is an event, not an alert. The alert and the `node_down` event carry `traffic_24h_bytes` and `traffic_7d_bytes`, the node's traffic over the last 24 hours and 7 days as it was when the node went silent (the `country_blocked` alert carries the same two numbers from the moment it opened). The Cloudflare edition leaves them out. |
| Host blip | `host_blip` | Info | History only: written when the link came back within 10 minutes without a reboot. It is never active. If the panel itself heard no node at all for longer than about 35 seconds (its own network dropped, or its server froze), the nodes that come back after that are not blamed: no record and no blip count per node, one `panel_link_gap` event is written instead. |
| The panel lost contact with most nodes | `node_down` (fleet-wide) | Critical | At once, at least 80% of active nodes at three or more values of **Hoster** have had no connection for 10 minutes. That points at the panel's own connection: the per-node "Node is unreachable" alerts are held, and one alert stands for all. |
| The node keeps dropping | `host_blip` (flapping) | Warning | In the last hour the agent's link dropped briefly, or the agent restarted soon after its previous start, three times or more. Each break is shorter than a "Node is unreachable", but connections on the node drop every time. |
| "<profile>" did not start on the node | `check_failed` | Warning; Critical when it is the node's only profile of that protocol | The node reported that the profile failed to start, so it serves no one (and is left out of subscriptions). The reason is on the node page. A profile with the WARP exit is left to the WARP alert while WARP is down. |
| Alive, but no traffic | `no_traffic` | Critical | The agent is connected and the profiles run, but every checked profile of the node failed two rounds in a row. The node's status turns to "no traffic". |
| "<profile>" fails the client-eye check | `check_failed` | Warning; Critical when it is the node's only profile of that protocol | Some, not all, profiles of an online node failed two rounds in a row. |
| UDP packet loss on a profile port | `port_lossy` | Warning | The latest check finds loss on the current port of an enabled inbound, from both senders when a second one confirmed it (see [Ports](../../guide/nodes/entries.md#ports)). Closes after a clean re-check, or when the inbound changes port, is disabled or removed, or the node is retired. Suppressed when the panel's protocol probe for that inbound passed after the UDP check or at most 15 minutes before it. |
| UDP from <node> to <target> loses packets | `path_lossy` | Warning | On the sender: a port check of another node lost packets from this node, while a second sender on the other side (CIS or not) got them through. The loss is on the way out of this node, not on the target. Names the target, the ports, both senders and their regions. It stays 30 hours from that check, or until a later check of the target clears it. When the lost ports got nothing at all and other ports arrived whole, it is worded as a filter on the way (often the target hoster's DDoS protection, which admits only UDP 443 from data centres): the target is fine, but port checks from this node cannot pass. |
| The node agent keeps crashing | `agent_crash_loop` | Warning | The agent restarted after an unclean end (killed, crashed, out of memory) three or more times in 30 minutes. The `agent_started` events carry `prev_exit`, `crash`, `crash_loop` and, when systemd or the journal say so, `exit_code`, `exit_signal`, `exit_result`, `oom` and `systemd_restarts`. Restarts after a host boot or an update do not count. It closes by itself when fewer than three crash restarts are left in the window. |
| Scheduled check found a problem | `scheduled_check` | Warning | A run of one of the owner's [scheduled tasks](../../guide/assistant.md#scheduled-tasks) found a problem: a condition of a check held, or the assistant's verdict said so. It names the task and a short summary. It closes by itself when a later run is clean, or when the task is switched off or deleted. Goes to Telegram only when the task asks for it. VPS edition. |
| Scheduled task keeps failing | `scheduled_task_failing` | Warning | A scheduled task failed three runs in a row (a tool did not answer, the provider failed, no verdict), with the last reason. It closes with the next run that works, or when the task is switched off or deleted. Goes to Telegram only when the task asks for it. VPS edition. |
| A node is unreachable from the country | `country_blocked` | Warning | The [country check](../reachability.md) saw `blocked` or `tcp_blocked` twice in a row: two measurements (a Globalping round, a run of the [TSPU probe](../reachability.md#tspu-probe), a [cheburcheck](../reachability.md#cheburcheck) or [bsbord](../reachability.md#bsbord) row) that say so themselves and still do when combined with the fresh rows of the other sources. Only Globalping, public cheburcheck and the TSPU probe, which look across the whole country, can open it; your own cheburcheck probe and bsbord see part of it and raise only the partial alert. Closes after two measurements with `ok` or `partial`; `unknown` rows change nothing. The same kind with the subject `partial` (*unreachable from some networks*, warning) opens when one network, unit or probe was dark for the node in its two newest observations while it reached another of your nodes, and closes when it reaches this one again; a full block supersedes it ([details](../reachability.md#the-alert)). When every server of the node that people are given has a healthy [relay](../../guide/relays.md) in front of it, the full alert is **Info** with the reason *People reach this node through relays* (parameter `why=reached_through_relays`) and is not sent to Telegram. Muting works as for any other alert. |
| Port "<profile>" is silent | `silent_port` | Warning | People stopped reaching the server's port while the node is online: at least 3 devices that used to come here left for other servers, and they belong to at least 2 people; for two hours in a row almost nobody is on the server, and the devices still on it are at most a quarter of those that left. The data is hourly, so the alert comes about 2–3 hours after the block starts. |
| Relay <exit> via <entry> is down | `relay_down` | Warning | Every relay that is on joins the client-eye rounds through the entry's forwarded port. Two failed rounds in a row open it, with the stage: `leg` (the entry does not reach the exit), `entry` (the forward on the entry is not installed), `path` (nothing comes through from outside) or `freeze` (the transfer stalls after the first kilobytes). It waits while the exit's own check alert or a `node_down` of either node is open, and closes when the relay works again. **Open the way in** opens the exit node's **Ways in** tab on that lane ([Relays](../../guide/relays.md#supervision)). |
| The panel cannot reach many nodes | `check_failed` (fleet-wide) | Warning | The last round failed for at least 80% of the checked profiles, on nodes of at least three different **Provider** values. The panel's own connection is the suspect: per-node check alerts are paused until a round passes. Fresh failures (streaks 1–3) on nodes from at least two providers also open one fleet-wide warning; they do not open per-node alerts, existing alerts stay unchanged, and failures that reach streak 4 (about 20 minutes) are judged per node. |
| The doctor item's title | `doctor_warn` / `doctor_fail` | Warning / Critical | A doctor check reports Attention / Problem. A kernel headers warning on a node without an AmneziaWG profile is Info, and so is the Mistgate resolver answering through the backup servers. |
| The node's state differs from the panel's | `state_drift` | Warning | The configuration the node applied differs from the panel's even after an automatic full resend. |
| Certificate is about to expire | `cert_expiry` | Warning; Critical under 3 days, expired or not matching the domain | From the doctor's certificate check. For an agent without the doctor, from the panel's own view of the profile certificates (under 14 days). |
| The node update stopped | `update_failed` | Warning | A rollout paused because a node rejected the update, failed the check after updating, or the panel lost track of a step after a restart. Closes when the rollout is resumed, cancelled or replaced. See [Updates](../updates.md). |
| The OS update of a node stopped | `os_update_failed` | Warning, Critical when the node did not come back | An OS update started from the panel ([Update one server's system](../updates/os.md#update-one-servers-system)) stopped: the node refused the job, the job failed, the node would not reboot, it did not return within 15 minutes after the reboot, or it failed the check after it. The alert carries the reason and the node's code. Packages cannot be rolled back, so the update waits for you; it closes when you press **Close** on the node's row. |
| A site blocks the WARP exit of a node | `warp_reach` | Warning | A site of the [WARP reach list](../../guide/warp.md#sites-that-refuse-warp) showed a block page through the node's WARP in two runs, with no `ok` between them. One alert per node and site, with the Cloudflare colo of the latest run (`colo`), its HTTP status and the count of blocked runs (`streak`). Restarting WARP may give another exit. Closes when a run says `ok` for the site (a timeout or an error does not close it), the site leaves the list, the check is switched off, or no run renews the result for 3 hours. |
| The node's IP address looks like another country | `ip_country_mismatch` | Warning | The consensus of the geolocation databases of the [IP region check](../../reference/mcp/checks.md#ip-region) (IPv4 and IPv6 are judged apart: subject `v4` or `v6`) is a country other than the one set for the node. Params: `family`, `seen`, `declared`, `votes`, `answered`. Closes when the databases agree with the node again. VPS edition. |
| A service stopped working from the node's IP address | `ip_service_flag_lost` | Warning | A service flag of the IP region check (for example YouTube Premium or ChatGPT) was good in the previous run and is not now. Subject `<flag>/<family>`, params `flag` and `family`. Closes when the flag is good again. VPS edition. |
| The backup failed | `backup_failed` | Warning | The last backup ended with an error (param `error_code`). Closes after the next backup that succeeds. |
| The admin Telegram bot is not working | `admin_bot_down` | Warning | The panel's admin bot cannot work. Param `reason`: `revoked` (Telegram rejected the token), `unreachable` (the panel cannot reach the Telegram API) or `conflict` (another program reads the updates of the same bot). Closes when the bot works again. |
| The Telegram bot for users is not working | `people_bot_down` | Warning | The same for the bot that serves the users (subject `people_bot`). |
| The subscription host is not working | `sub_host_down` | Warning | The [subscription host](../../guide/subscription-host.md) cannot serve. Param `reason`: `bridge_down` (the bridge to the node is down), `caa_lost` (the CAA record that limits the subdomain's certificates to this panel is gone) or `cert` (the subdomain's certificate is missing or invalid). Closes when the host is back. |
| A source of node checks stopped working | `reach_source_down` | Info | A data source of the node checks (an IP database, a service or a probe network) keeps failing. One alert per source; params `source` and `reason` (`parser_broken`, `no_answer`, `limited`, `needs_key`). Closes when the source answers again. |
| A user keeps trying after access ended | `access_ended` | Warning | A user with an expired subscription or exhausted quota fetched a subscription in the last six hours. |
| A user may have a connection problem | `user_connection` | Info | An AmneziaWG or WireGuard device has never connected or has a stale key, or an active user keeps fetching a subscription despite having no recent traffic. |
| An app was turned away at the device limit | `device_limit` | Warning | Someone was actually refused at the device limit in the last 24 hours: a new app in the **Limit** or **Strict** mode, or a key that could not be made. One alert per person. It closes after 24 hours without a refusal. In the **Only count** mode nobody is refused: the events "the device limit is reached" are history only and open no alert. Telegram tells it once when it opens, with no message when it closes. See [Subscriptions](../../guide/subscriptions/apps.md#device-limit-for-apps-on-the-link). |
| A user tries torrents | `torrent` | Warning | A user has at least one blocked `torrent_attempt` event with an `evidence` in the last 24 hours. One alert per person, over all nodes. It closes after 24 hours without an attempt. Telegram tells it once when it opens (no message when it closes), so at most once a day per person. Attempts the node cannot attribute to a user raise nothing, and neither do the events of an older agent, which carry no evidence. See [Torrent protection](../../guide/torrent-protection.md). |
| Connections dropped for some users | `users_impacted` | Warning | After 20 minutes in the hour, the peak is at most a quarter of the seven-day median for that hour, with a baseline of at least three users. |

These alerts are derived from user, device and hourly peak data the panel already stores. The alerts about a person (`access_ended`, `user_connection`, `device_limit`, `torrent`) are listed on the **People** tab of Health and in the card [Why it doesn’t work](../../guide/users-and-groups.md#why-it-doesnt-work) on the user's page, not among the node alerts, and they do not count in the alert badge; `users_impacted` is about a node and stays with the node alerts.

**What the nodes saw, last 24 hours**, on the **Devices** tab of a person's page, shows what the nodes counted of their connections in the last 24 hours, per device and profile, six rows a page: connections, drops right after connecting, refused keys, handshakes that did not complete and time online. A device that appears nowhere did not reach any node. Nodes whose agent does not count connections yet are named under it. Counts only, never an address; kept 7 days (168 hours). The same is in MCP as `user_connection` and `node_connections`.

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

## Silent port

The alert `Port "<profile>" is silent` (`silent_port`) means people stopped reaching the server's port while the node is online: devices that used to come to this server now connect through other servers, and the usual cause is a provider or a censor filtering that port or protocol. The panel only shows the finding: the alert appears on Health and in Telegram, the event in the feed, and the panel changes nothing and sends no traffic to test. It does not judge a server with fewer than 5 steady devices, in the first 24 hours after the server is created, after a port change or a change of how the node is shared, when the agent reconnected or sent no statistics, when the agent is too old, or when the server is behind a CDN or not served directly; if a profile was removed from a group on all nodes at once, there is no alert either, because that is not a block. If all the ports of a node (at least two) are silent while the agent is online, one alert, "The node takes no connections on any port", comes instead of the per-port alerts; it says whether the node's IPv6 entry is on and whether relays lead to it through other entry nodes. For a second source the panel reads results already stored (port checks between nodes, your own probes, checks from the country, app reports) and says whether they confirm or refute the finding; only the owner starts new checks, for example with **Check ▾** on the **Ports** row. The alert also says whether at least one connection attempt reaches the server, or whether attempts arrive but the handshake does not finish. It closes by itself when people are back (the feed says "The port answers again."), when the port is changed or the server is switched off, or when another alert explains the cause more exactly: the client-eye check of this profile fails (`check_failed`), "Alive, but no traffic" (`no_traffic`), or "A node is unreachable from the country" (`country_blocked`). Node addresses never reach the alert, the events or MCP; on the Cloudflare edition some evidence is missing (the client-eye check, your own probes and `path_probe` exist only in the VPS edition).

*Badges*

## Severity and badges

Alerts are **Critical**, **Warning** or **Info**. The badge in the header and on the Overview counts active alerts that are not muted and not Info. The active list shows Critical first, then the newest.

*History · 7 days*

## How an alert ended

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

*The card*

## Buttons on an alert

An alert folds to one line: its severity, the node, what is wrong, the key number (the worst loss, the number of networks) and how long it has lasted; a click opens it. Critical alerts start open. The UDP-loss and client-check alerts of one node share one card, with a table of their ports, profiles and losses and one **Mute** for all of them. A long list of networks reads as a short line, with every network, grouped by operator, behind **Show all**.

```tour
Health
[Alerts]* [People] [Checks] [Doctor]

(1) ● de1 · Node is unreachable
[Mute] (2) [Close] (3)

History · 7 days (4)
```

1. **Alert row.** Severity, node, what is wrong, the key number and how long it has lasted. A click opens it.
2. **Mute.** The alert stays in the list and is quiet for a while. The longest mute is 7 days.
3. **Close.** Takes the alert out of the list. It stays closed while the same problem lasts.
4. **History · 7 days.** Shows how each alert ended.

A card has at most one primary button, and only when it is the fix. Depending on what the alert says, its card offers:

- the doctor's fix (only while the doctor still offers it and the node is connected);
- **Restart profile** or **Restart the profiles**, with the number of connections that drop;
- **Open the node's profiles**, where a port or a domain is changed;
- the node's WARP card;
- **Open node**;
- **This is normal for this node**, for a doctor warning;
- **Mute**;
- **Close**.

*Silence*

## Muting

**Mute** offers: For 1 hour, Until morning (08:00), For a day, For 7 days. The longest mute is 7 days; **Unmute** ends it.

- Muted alerts fold into their own **Muted** section after the live ones, each with "until …". They are still evaluated and still close by themselves.
- It is not counted in the badges.
- If its severity rises, the mute ends and the alert counts again.
- Muting is written to the audit log.

## Closing

**Mute** keeps the alert on the list and only quiets it for a while; **Close** takes it off the list. A closed alert is resolved at once, shows in the history as "Closed by an admin", sends no message and is written to the audit log. It stays closed for as long as the same problem continues: the panel keeps seeing the condition and does not open the alert again. It opens again only if the problem stops for more than an hour and then returns, or if it gets worse (its severity rises). A toast after Close offers **Undo**, and **Close all shown** closes every alert of the list at once after a confirmation that names the count; it is useful for the "never connected" notices on the People tab. Closing has the same permissions as muting.

> **Note:** Alerts are seen in the admin (the header badge, the Overview, the Health page) and through the [API](../../reference/api.md) and [MCP](../../reference/mcp.md). The panel can also send them to Telegram when they open and when they resolve: see [Telegram alerts](../telegram-alerts.md). A muted alert stays quiet there too.

*Timeline*

## Events on the node page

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
| Possible BitTorrent attempt by … | The node's torrent protection blocked a flow that a client started and that it recognised as BitTorrent. A uTP SYN alone is not reported: it takes at least five of them to three destination ports from the same user and profile within 10 minutes; the other matches are reported at once. The line under it names the protocol, what the node matched and the destination port. The user is named only when the client's tunnel address belongs to exactly one account, otherwise it says "an unknown user". Neither the client's address nor the destination address is stored, only the port. See [Torrent protection](../../guide/torrent-protection.md). |
| updated to … / update failed / update rolled back | A rollout step ended. |
| nft is not installed on the server … / nft is installed now … | The server has no `nft` command (written once, when the agent finds out), and the command is there again and the firewall steps went through. |

A few warnings of the agent have no sentence of their own yet and are shown by their code, with the error text under it:

| Code | Written when |
|---|---|
| `torrent_guard_degraded` | Torrent protection is on, but the node could not set up the packet queue that inspects AmneziaWG traffic (for example a build without it). AmneziaWG traffic is then not inspected; Hysteria2 is checked inside its engine and is not affected. |
| `host_firewall_sync_failed` | The agent could not bring the UFW rules for the servers' UDP ports in line, a UFW rule of yours denies one of these ports, or an active firewalld does not open them. The event lists the UDP ports and hop ranges the server's firewall has to let in. `host_firewall_sync_recovered` follows when it works again. See "The hoster blocks UDP" in [Troubleshooting](../troubleshooting.md). |

Events of severity info are kept for 90 days, warnings and errors for 400 days. Raw check rounds are kept for 25 hours after the day is summarised; the daily summaries for 90 days.

*Next*

## Next steps

- [Telegram alerts](../telegram-alerts.md): Messages when an alert opens and when it is resolved.
- [Node doctor](doctor.md): 26 checks of the host and eleven fixes.
- [Troubleshooting](../troubleshooting.md): Find the cause by the symptom: what you see and what to do.

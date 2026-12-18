---
title: "Node check tools"
description: "The read tools of the node checks and of the integrations status: IP region, sites, reach from Russia."
meta:
  Server: "the panel's MCP"
  Access: "API token and its profile"
---

*Table*

## Node check tools

These tools read the results of the node checks and the status of the integrations. They follow the rules of the [read tools](read.md): arguments are ids and plain words, never a URL, and a node is given by its id or its exact name. No answer carries the address of a node, in full or masked: the panel judges the address in memory and keeps only a tag that shows when it changes. Starting a check by hand is for the owner in the admin and is not an MCP tool. The node checks are a VPS edition feature.

The tools of each section are added together with the check they read, in the table of that section: `| Tool | Profile | What it returns |`.

## IP region

The country of the node's address by the offline databases and by the services, the availability flags of the services and the reputation of the address, for IPv4 and IPv6 apart.

| Tool | Profile | What it returns |
|---|---|---|
| `node_ip_region` | Read only | The country the node's address is seen in, for IPv4 and IPv6 apart: the consensus of the GeoIP sources (the panel's own offline data and the node's answers from public services), how many answered and agreed, the match with the country set for the node and for how many runs in a row it has not matched (the alert opens at two), the sources that disagree or did not answer, the services that show the country, the flags of services that work or not from the address (search without a captcha, YouTube Premium and Music, ChatGPT, Reddit for guests, Netflix), the changes of the last 30 days and whether IPv4 and IPv6 differ. It reads what is stored and starts nothing. |
| `node_ip_reputation` | Read only | The type of the address (hosting, mobile), its AS number and organization, whether it is a known anonymizer, the public lists that hold it (Tor exits, Spamhaus DROP) and whether the Russian block lists hold it. It reads what is stored and starts nothing. |
| `node_check_sources` | Read only | `check` (`ip_region` or `site_reach`, empty for both). The switches of the public services the node checks ask: for the IP region check every source, for the site access check every site and control, each with its `host`, `group` and whether it is on (`enabled`), and how many are `off`. A source that is off is not asked from the next run on (a run already sent to a node ends as it was sent), and it does not count in a verdict at once. `opt_in` marks a source that stays off in a run until it is switched on; `canary` marks the one the IP region check cannot run without. The same id can be a source of one check and a site of the other, so a switch is named by `check` and `id`. It reads what is stored and starts nothing. |

The stored result of a node is the owner's to refresh: an IP region check runs once a day at a time of its own for each node, when the node's address changes, and on the owner's button in the admin. A check older than 36 hours is shown as `stale`.

### Switching a service off

The owner can switch off each public service the checks ask (`node_check_sources` lists them, `node_check_source_plan` changes one). From the next run the panel leaves it out of the list it sends to the nodes, so no node asks it (a run already sent to a node ends as it was sent and still asks it once), but its vote and its part in the verdict are gone at once. The page a person sees of their node (what opens from it, the country) uses the same switches. A switched-off source is shown as `disabled`: it is not counted among the sources that did not answer, it does not make a run `partial`, and it does not vote, so the consensus, the "k of n" figures, the IPv4 and IPv6 split and the alerts follow at once, without a new run. A flag whose source is off is not judged and its alert closes. The canary (`cloudflare`) is the one source the IP region check cannot run without: with it off, the state of the check is `sources_off` and nothing runs. The site access check likewise needs one control and one site on. An agent too old to know the list asks every source, so the panel never sends it an empty list.

### Data and attribution

The panel votes with its own offline data, so the node's address is not sent to any third party by the panel: the IPtoASN table the panel already keeps, and the DB-IP Lite Country database, which the panel downloads once a month into its data directory. The Tor Project's exit list and Spamhaus DROP are downloaded once a day as whole lists. The node itself asks public "what is my address" services and the services it is checked against, from its own address, as any client of that address would.

IP Geolocation by DB-IP (<https://db-ip.com>). The DB-IP Lite Country database is licensed under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/).

## Sites

Which sites of the owner's lists the node reaches: the sites that refuse some countries, and the sites blocked in Russia.

| Tool | Profile | What it returns |
|---|---|---|
| `node_site_access` | Read only | `node`, `family` (4 or 6, empty for both). Which sites open from the node's own address, for IPv4 and IPv6 apart, in two groups: `geo_restricted` (sites that refuse some countries) and `blocked_in_ru`. Per group: how many opened (`available` of `answered`, `total`), how many are `geo_blocked` (the site's own refusal page, or a 451) and how many are `blocked_network` (DNS, connection or TLS cut), and the sites that did not open with the verdict and the layer that stopped them (`dns_fail`, `dns_stub`, `tcp_refused`, `tcp_timeout`, `tls_reset`, `tls_cert`, `body_marker`, `redirect_region`, `http_status`); the sites that opened are only counted. A site that asked for a person (`challenge`) or gave no clear answer (`unknown`) is not counted in `answered`. A redirect or a Cloudflare 403 is not a block. If the control sites do not open the state is `error` with `control_failed` and the earlier data stay. It reads what is stored and starts nothing. |

The site check asks each site from the node's own address: the name is resolved with the node's resolver, the connection goes to port 443 with the certificate checked, and one request is made with at most one redirect and 64 KB of the page. It runs once a day at a time of its own for each node, when the node's address changes, and on the owner's button in the admin (not more than once in 30 minutes for a node). A check older than 36 hours is shown as `stale`. The list of sites is in the panel; the phrases that mark a site's refusal page are the weakest part of the check, so a page that nothing recognises stays `unknown` and is never counted as blocked. The base of the list comes from [censorcheck](https://github.com/vernette/censorcheck) (MIT, © 2025 Nikita Skryabin).

## Reach from Russia

How the node's ports look from inside Russia, the DPI cut on the way to the node, the latency map and the checks of the whole fleet in one table.

| Tool | Profile | What it returns |
|---|---|---|
| `node_tspu_matrix` | Read only | `node`, `family` (4 or 6, default 4). How the node's ports look from the country the panel looks from, from the newest round of each source (Globalping, the TSPU probe, the own probes, cheburcheck): per port and protocol how many sites see it (`open` of `answered`, `pct`), the sites cut after the handshake (`dpi_cut`), the refused and the silent ones, a verdict (`ok` from 80 %, `partial` from 50 %, `bad`, `unknown`) and its confidence (`eyeball`, `dc_only`, `uncertain`); at most 30 sites with their network, kind and a state per port; the sources with `address_shared` (Globalping and cheburcheck get the node's address) and their state. UDP ports are always `unknown`. For a node in that country also `outbound`: what its own TSPU probe sees of the other nodes. Nothing is measured by the call. Node names only. |
| `node_latency_map` | Read only | `node`, `hours` (1 to 720, default 24). The round trip time and the loss to the node by group (`ru`, `neighbors`, `europe`, `world`): points, minimum, average and maximum, `loss_pct`, the points that lose or are slow (`lossy_points`) and the worst one. A group with `no_points` was not measured. Built from Globalping, the own probes and the other nodes of the fleet. Node names only. |
| `fleet_checks_summary` | Read only | No arguments. One row per active node: the declared country and the country of the databases, the service flags, the sites it reaches, how many sites see its main port from Russia (`tspu_open` of `tspu_answered`, `dpi_cuts`), the worst loss group of the last 24 hours and the state of every check. A check that never ran says `never_run`. The last good speed run to the fleet's node in Russia: `speed_down_mbit_s`, `speed_up_mbit_s`, `speed_ping_ms`, `speed_at_unix`, `speed_target` (a node name). Node names only. |
| `node_speed` | Read only | `node`, `weeks` (1 to 26, default 12). The weekly speed of the node to the fleet's own node in Russia, as the panel stored it: `down_mbit_s` and `up_mbit_s` of one TCP connection, `ping_ms` (the median) and `jitter_ms`, the time (`at_unix`), the node it was measured against (`target_name`, a name), the volume in MB, and the weeks before it in `history`, newest first. `state` is `done`, `stale` (older than 10 days), `error` (with a short `error` code such as `timeout` or `unreachable`; `last` keeps the run before it), `never_run`, `queued`, `running`, `unsupported` (an agent that cannot measure yet), `node_offline` or `no_target`. `target` says whether the measuring point is there: `ok`, `no_target` (the fleet has no node whose country is RU, so the speed is not measured and not shown as slow) or `target_offline`. It reads what is stored and starts nothing. Node names only, never addresses. |

The speed is measured once a week from each node to a node of the fleet whose country is RU, over one TCP connection (ten pings, then at most 64 MiB or 8 seconds each way, so about 100 to 130 MiB a run), never two nodes at once to the same node in Russia. The owner can start a run from the admin, not more than once an hour for a node. No public speed-test service is used.

## Integrations

The state of what the panel is connected to: the admin and the people's Telegram bots, the backup, the subscription host and the sources of the node checks.

| Tool | Profile | What it returns |
|---|---|---|
| `integrations_status` | Read only | `problems_only` (optional). The state of what the panel is connected to: the rows that need attention first (`needs_action`, `degraded`, `broken`), each with a short reason code, the page that fixes it, what it depends on and what it affects, and every other row only as a count per state. Nothing is checked on the spot: it is what the panel already knows. A row only the owner may see is `needs_owner` for a token of a lower role, and a feature the Cloudflare edition lacks is `edition_unavailable`. No token, chat id, bucket or address is returned. |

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
| `node_ip_region` | readonly | The country the node's address is seen in, for IPv4 and IPv6 apart: the consensus of the GeoIP sources (the panel's own offline data and the node's answers from public services), how many answered and agreed, the match with the country set for the node and for how many runs in a row it has not matched (the alert opens at two), the sources that disagree or did not answer, the services that show the country, the flags of services that work or not from the address (search without a captcha, YouTube Premium and Music, ChatGPT, Reddit for guests, Netflix), the changes of the last 30 days and whether IPv4 and IPv6 differ. It reads what is stored and starts nothing. |
| `node_ip_reputation` | readonly | The type of the address (hosting, mobile), its AS number and organization, whether it is a known anonymizer, the public lists that hold it (Tor exits, Spamhaus DROP) and whether the Russian block lists hold it. It reads what is stored and starts nothing. |

The stored result of a node is the owner's to refresh: an IP region check runs once a day at a time of its own for each node, when the node's address changes, and on the owner's button in the admin. A check older than 36 hours is shown as `stale`.

### Data and attribution

The panel votes with its own offline data, so the node's address is not sent to any third party by the panel: the IPtoASN table the panel already keeps, and the DB-IP Lite Country database, which the panel downloads once a month into its data directory. The Tor Project's exit list and Spamhaus DROP are downloaded once a day as whole lists. The node itself asks public "what is my address" services and the services it is checked against, from its own address, as any client of that address would.

IP Geolocation by DB-IP (<https://db-ip.com>). The DB-IP Lite Country database is licensed under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/).

## Sites

Which sites of the owner's lists the node reaches: the sites that refuse some countries, and the sites blocked in Russia.

## Reach from Russia

How the node's ports look from inside Russia, the DPI cut on the way to the node, the latency map and the checks of the whole fleet in one table.

## Integrations

The state of what the panel is connected to: the admin and the people's Telegram bots, the backup, the subscription host and the sources of the node checks.

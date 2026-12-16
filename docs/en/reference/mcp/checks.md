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

## Sites

Which sites of the owner's lists the node reaches: the sites that refuse some countries, and the sites blocked in Russia.

## Reach from Russia

How the node's ports look from inside Russia, the DPI cut on the way to the node, the latency map and the checks of the whole fleet in one table.

| Tool | Profile | What it returns |
|---|---|---|
| `node_tspu_matrix` | Read only | `node`, `family` (4 or 6, default 4). How the node's ports look from the country the panel looks from, from the newest round of each source (Globalping, the TSPU probe, the own probes, cheburcheck): per port and protocol how many sites see it (`open` of `answered`, `pct`), the sites cut after the handshake (`dpi_cut`), the refused and the silent ones, a verdict (`ok` from 80 %, `partial` from 50 %, `bad`, `unknown`) and its confidence (`eyeball`, `dc_only`, `uncertain`); at most 30 sites with their network, kind and a state per port; the sources with `address_shared` (Globalping and cheburcheck get the node's address) and their state. UDP ports are always `unknown`. For a node in that country also `outbound`: what its own TSPU probe sees of the other nodes. Nothing is measured by the call. Node names only. |
| `node_latency_map` | Read only | `node`, `hours` (1 to 720, default 24). The round trip time and the loss to the node by group (`ru`, `neighbors`, `europe`, `world`): points, minimum, average and maximum, `loss_pct`, the points that lose or are slow (`lossy_points`) and the worst one. A group with `no_points` was not measured. Built from Globalping, the own probes and the other nodes of the fleet. Node names only. |
| `fleet_checks_summary` | Read only | No arguments. One row per active node: the declared country and the country of the databases, the service flags, the sites it reaches, how many sites see its main port from Russia (`tspu_open` of `tspu_answered`, `dpi_cuts`), the worst loss group of the last 24 hours and the state of every check. A check that never ran says `never_run`. No speed column. Node names only. |

## Integrations

The state of what the panel is connected to: the admin and the people's Telegram bots, the backup, the subscription host and the sources of the node checks.

| Tool | Profile | What it returns |
|---|---|---|
| `integrations_status` | Read only | `problems_only` (optional). The state of what the panel is connected to: the rows that need attention first (`needs_action`, `degraded`, `broken`), each with a short reason code, the page that fixes it, what it depends on and what it affects, and every other row only as a count per state. Nothing is checked on the spot: it is what the panel already knows. A row only the owner may see is `needs_owner` for a token of a lower role, and a feature the Cloudflare edition lacks is `edition_unavailable`. No token, chat id, bucket or address is returned. |

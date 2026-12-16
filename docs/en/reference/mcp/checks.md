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

## Integrations

The state of what the panel is connected to: the admin and the people's Telegram bots, the backup, the subscription host and the sources of the node checks.

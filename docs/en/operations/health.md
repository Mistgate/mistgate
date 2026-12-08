---
title: Health
description: The panel checks every profile as a real client, the agent of each node checks its own host, and alerts are built from both and from the state of the nodes.
meta:
  Where: "the Health page: tabs Alerts, Checks and Doctor"
  On the node page: the Doctor tab, and the checks on Overview
---

![Health: the folded alerts, the doctor's one-click fix and the check turning green](../../images/video/health-poster-en.webp)

- [Client-eye checks](health/checks.md): The panel opens a tunnel to every profile on every node with a built-in client and asks two pages through it. Every 5 minutes, from the panel server.
- [Node doctor](health/doctor.md): The agent of each node runs 23 checks of its own host. They only read; any change is a separate confirmed step. 30 seconds after connecting, then every 10 minutes.
- [Alerts](health/alerts.md): An alert is a function of the current state: it opens for a new condition and closes when the condition is gone. Evaluated every 10 seconds.

*From the country*

## Country check

Whether the nodes open from inside a country (Russia by default) is checked by Globalping, the block lists, the TSPU probe, cheburcheck and bsbord, and has a section of its own in the admin, **Reachability**: see [Reachability](reachability.md). Here, **Health → Checks** shows the verdict as its last column, *From Russia*, and the node page as a row.

![Two points of view on a node](../diagrams/two-views.svg)

*Roles*

## Who can do what

| Action | Owner | Helper | Read-only |
|---|---|---|---|
| See alerts, checks and doctor reports | yes | yes | yes |
| Mute or close an alert, Check now, Run again | yes | yes | no |
| This is normal for this node, Count it again | yes | yes | no |
| Apply a doctor fix | yes | no | no |

An API token with the operator profile can mute and close alerts, start checks and run the doctor. A doctor fix through a token is possible only via MCP, as a plan the owner approves (see [MCP](../reference/mcp.md)).

*Next*

## Next steps

- [Troubleshooting](troubleshooting.md): Find the cause by the symptom: what you see and what to do.
- [Reachability](reachability.md): How the nodes look from inside a person's country.
- [Telegram alerts](telegram-alerts.md): Messages about new alerts in a chat.

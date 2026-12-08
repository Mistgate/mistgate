---
title: Nodes
description: What the Nodes list and a node's page show, what each status means, and how to change, restart or retire a node.
meta:
  Who sees it: "every admin"
  The list refreshes: "every 10 seconds"
  A node's page: "seven tabs"
---

- **What a node is.** A server that runs the Mistgate agent, `mistgate-node`. The panel tells the agent which profiles to run.
- **What the agent reports.** Its state, its traffic and what it sees on the host. The node's status and its page are built from that.
- **Who gets a node.** A node is handed out to groups: to every group, to the groups you pick, or to none. The first node of a panel goes to every group; each later node goes to nobody until you give it to a group.

*Menu section*

## The Nodes section

A node is a server that runs the Mistgate agent, `mistgate-node`. The panel tells the agent which profiles to run, and the agent reports back its state, its traffic and what it sees on the host. The pages below walk through the **Nodes** section and a node's page tab by tab. To connect a new server, see [Add a node](../getting-started/add-node.md).

```tour
Nodes [Add node]
[All]* (1) [With issues] (1) [Healthy] (1)
[List]* [Map] (2) [Load] (3)

de1 · Healthy
nl1 · Healthy
```

1. **Filters.** All, With issues and Healthy, each with its count.
2. **Map.** The same nodes on a map.
3. **Load.** How loaded each node was, what runs out first and how many more people it can take. The browser remembers the last view.

*Statuses*

## Node statuses

| Status | What it means | What to do |
|:--|:--|:--|
| **Waiting for install** | The install command was made, the agent has not connected yet. The line says how long the command still works, or that it has expired. | Run the command on the server, or make a new one (**New install command** on the node's page). |
| **Healthy** | The agent is connected and nothing is wrong. | Nothing. |
| **Needs attention** | The agent is connected, but: there is no enabled profile on the node (users do not get it), the node's state differs from the panel's, or the server clock differs from the panel's. | Read the line under the name. Add a profile, restart the profiles, or fix the clock. |
| **Partly working** | Some profiles failed to start, others run. | Open **Profiles** on the node and read the error under each failed profile. |
| **Broken** | Every enabled profile failed to start, or a host check of the doctor failed. | Open **Profiles** or **Doctor**. |
| **Unreachable** | No link to the agent, and the host did not come back within 10 minutes. | Check the server at the hoster, then restart the agent over SSH (the banner gives the command). |
| **Host blip** | The link dropped less than 10 minutes ago, or came back with the same boot time. It is not counted as a problem. | Usually nothing: short drops are the hoster. |
| **No traffic** | The agent is connected, but the client-eye checks fail: clients do not get through. | The banner says why when it knows (a blocked UDP port, a certificate, the exit). Restart the profiles or change the port. |
| **Updating** | The agent is being updated. | Wait. If the check after the update fails, it rolls back by itself. |
| **Retired** | The node was retired from the fleet. | Nothing. |

Problems are the red statuses and **Needs attention**, except the clock warning: that one is shown but not counted. These counts appear in the header of the list, on the Overview and in the menu.

*Where to go*

## Five pages about nodes

One long page, split by what you do.

- [List and bulk actions](nodes/list.md): the columns and filters of the list, who gets a node, actions on several nodes at once and the Load view
- [A node's page](nodes/page.md): the header and banner, and the Overview, Profiles, Exit, History and Doctor tabs
- [Ways in](nodes/entries.md): how people reach a node: directly, through a CDN, through another node and over IPv6; the port check
- [Server and measuring](nodes/server.md): the node's fields, measuring the capacity and the channel, renaming, retiring from the fleet
- [Agent version and drift](nodes/agent.md): an outdated agent, what an agent can do, state drift and the clock

*Roles*

## Who can do what

Every admin sees the nodes. The owner and helpers can change a node's settings (except its address) and restart its profiles. Moving a node to another address, installing nodes over SSH, making install commands, revealing and forgetting saved SSH access, retiring nodes, reading logs, putting profiles on nodes, turning **IPv6 exit** off or on, checking and changing the **IPv6 entry** and building the AmneziaWG kernel module are for the owner only; so are relays and **Add a way in…** (see [Ways in](nodes/entries.md#ways-in)). See [Security](../operations/security.md).

*Next*

## Next steps

- [Add a node](../getting-started/add-node.md): connect a new server over SSH or with a command
- [Profiles](profiles.md): what runs on a node
- [Health](../operations/health.md): checks, alerts and the doctor

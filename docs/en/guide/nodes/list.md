---
title: "List and bulk actions"
description: "What the Nodes list shows, how to act on several nodes at once and how to read the Load view."
meta:
  At a time: "up to 50 nodes"
  Who selects: "the owner"
  Load: "VPS edition only"
---

- **The list.** The status dot, the address, the protocols, people online, traffic today, CPU and uptime of each node.
- **Bulk actions.** Tick nodes and a bar appears at the foot of the page: check ports, run the doctor, update the agent, change SSH passwords.
- **Load.** How loaded each node was, what runs out first and how many more people it can take.

*The Nodes section*

## The Nodes list

The header says how many nodes there are, how many people are online and how many nodes have problems ("3 nodes · 12 online · 1 with problems"). **Add node** opens the dialog that installs a node over SSH or makes a manual install command: see [Add a node](../../getting-started/add-node.md).

Above the table:

- the status chips **All**, **Problems** and **Healthy**, each with its count;
- **All protocols**: shows only the nodes that run a profile of one protocol;
- **All countries**: shows only the nodes of one country.

| Column | What it shows |
|:--|:--|
| **Node** | The status dot, the name, the location (or country) and the provider. Under it, the reason of the status, or the status word, and the first two lines of the node's notes (the full text on hover). |
| **Address** | The domain or IP clients connect to. |
| **Protocols** | The protocols of the profiles on the node. |
| **Online** | People connected now. |
| **Today** | Traffic since 00:00 UTC. |
| **CPU** | The latest CPU reading. |
| **Uptime** | Host uptime as the agent reports it. |

On a phone the table becomes one card per node with the same facts. The list refreshes every 10 seconds. Retired nodes are not listed.

**List**, **Map** and **Load** above the table switch the view, and the browser remembers the last one. A phone has no map; the Cloudflare edition has no load (see [Load](#load)).

A healthy node whose agent is older than the version this panel ships reads **Healthy · outdated agent** with its version; the line is a link to **Updates**. See [Updates](../../operations/updates.md).

**Order** lets the owner reorder the full list, including offline nodes. Drag rows or use the up/down buttons, then save. Filters and column sorts do not change the saved order. Newly added nodes follow the saved ones. All subscriptions and the Mistgate app use this order; access to servers, automatic selection, and entries you wrote in a Mihomo template do not change. Reset and save to restore the default order.

*Groups*

## Who gets a node

A node is handed out to groups: to every group, to the groups you pick, or to none. The first node of a panel goes to every group, so a new panel works at once. Each later node goes to nobody until you give it to a group, and a group made later does not receive it either: adding a node never changes what people already get. You can choose when you add the node, and change it later from the node's side (the API call `SetNodeSharing`, the MCP tools `node_sharing_set_plan` and `node_sharing_set_apply`); the answer says how many people will gain and lose the node before anything is written. Handing a node to a group is only half of it: a person gets the node when a group of theirs receives it and they use all nodes or have the node in their own list. The node's sharing.people_receiving counts the people who really get it, and sharing.people_held_by_list the people in receiving groups whose own list lacks it; the MCP tools users_nodes_set_plan and users_nodes_set_apply (the API call SetUsersNodes) put the node into their lists. A group's own page can still switch a node off for that group, but not switch a held node on. A node that is running and that nobody has received for more than a day is marked in the list (`sharing.idle`); it is a label, not an alert, because handing a node to nobody is a state you may want.

*Several nodes at once*

## Bulk actions

The owner can tick nodes in the list (on a phone, on each card) and act on all of them at once. The box in the table's header ticks every shown node; **Select ▾** next to the status chips replaces the selection with **All shown**, **With problems**, **Password only** or **Outdated agent**, or clears it. At most 50 nodes are selected at once, and a retired node cannot be.

While nodes are selected, a bar floats at the foot of the page (on a phone it takes the place of the menu dock): how many are selected and how many of them the filter hides, then the actions. **Esc** clears the selection.

| Action | Where | What it does |
|:--|:--|:--|
| **Ports** | **Check ▾** | Runs the port check on each node, one node at a time (a check takes about 10 seconds). Starts at once. |
| **Doctor** | **Check ▾** | Asks each node for a fresh doctor report, four at a time. Starts at once. |
| **Update agent** | the bar | Opens the rollout window of **Updates** with the selected nodes whose agent is outdated; the rollout then runs on **Updates**. Off while another rollout runs. |
| **Change SSH password** | the bar | Asks first. The panel then generates a password of its own for each node, changes it on the server and checks that it logs in. The passwords are not listed: reveal each one in its node's **Server → SSH access** card. The old passwords stop working. |
| **Panel key** | **More ▾** | Puts the panel key on the nodes that log in with a password only, as the offer above the list does. Starts at once. |
| **Bind own key…** | **More ▾** | Adds one public key line to `~/.ssh/authorized_keys` of each node. The window shows the key's type, comment and fingerprint before anything is sent; a private key or several lines are refused in the browser. |
| **Unbind a key…** | **More ▾** | Removes a key by its public line or its `SHA256:` fingerprint. The panel key is not unbound this way: do it in a node's card. A node that did not have the key reads **Was not there**. |
| **Decoy site…** | **More ▾** | Sets one decoy site option on all of them in one change. See [Decoy site](../decoy-site.md). |

Not every selected node takes part in every action, and the window and the progress say which ones sit out and why: an offline node gets no check, a node that logs in by key only has no password to change, a node with no saved SSH access gets no SSH action. The SSH actions read the nodes' saved access fresh before they start, ask you to confirm your sign-in once, and go one node at a time: the panel logs in to each server several times.

A running action grows the bar upwards into a row per node: **Waiting**, **Running…**, **Done** (a check says what it found, with **Open** to the node's page), **Failed** with the reason, or **Skipped** with the reason. **Stop** lets the node in progress finish and starts no more; the rest read **Not started**. At the end a summary says how many went through: **Retry for N** runs the failed and the not started ones again, **Close** puts the rows away and keeps the selection. One action runs at a time, and leaving the page while it runs asks first. If the servers stop answering after several retries, wait a minute: each server limits how often the panel logs in.

*The Load view*

## Load

**Load** reads each node's hours of host load over the last 24 hours, 7 days (the default) or 30 days, and says how loaded the node was, what runs out first and how many more people it can take. It never contacts a node. The VPS edition only: the Cloudflare edition does not keep these hours.

Above the table: the nodes by status, the room left across the fleet ("room for about 80 more people") and the node with the most room.

| Column | What it shows |
|:--|:--|
| **People at peak** | The most people online at once in the period. |
| **Busy-hour CPU** | The CPU mean of the busiest hour: the hour the node has to get through every day. |
| **Runs out first** | The resource closest to its limit once it is halfway there: CPU, CPU steal, bandwidth, memory, connection tracking or disk; **Nothing close** otherwise. |
| **Room for** | How many more people the node can take before its busy hour reaches 80% CPU (and, with a known bandwidth, before its busier direction reaches 90% of it). **No room** on an overloaded node. A dash when the data cannot tell, with the reason on hover: under a day of readings, a number of people online that barely changed, or a CPU that does not follow the people. Never more than 5 times the people the node has carried at once: a fit is not followed far beyond its data. |
| **Status** | **OK**, **Busy** (worth a look), **Overloaded** (people already feel it) or **No data** (also a node that has reported for under a day: its first hours are the install, so it is not read and gives no advice about people until a day has passed). |

A node is **Busy** from a 60% busy hour, typical CPU peaks of 85% (the 75th percentile of the hourly peaks: a few moments at 100% in a day, such as the server's own updates, do not count), 10% steal, 70% of its bandwidth (typical hourly peaks, or 60% in the busiest hour on average), 85% memory, 80% connection tracking or an 80% full disk, and **Overloaded** from an 80% busy hour, 25% steal, 90%, 95%, 95% and 92% (CPU peaks alone never make a node overloaded); the steal, connection tracking and disk thresholds are the doctor's. The bandwidth is the one set in the node's settings, else the link speed its network card reports. The link is read like the CPU: by the typical hourly peak and the busiest hour's mean, so one burst in a week (a download, a speed measurement) changes nothing; the row shows both, "usually N, highest M". Hours with too few readings (an install, a reconnect, the hour still running) and the node's first hour are left out of every number. When a stored speed test or a peak went faster than the number set in the settings, the link is judged **Busy** at most and the advice is to check that number.

The arrow at the end of a row opens what to do and the numbers behind it. The recommendations name the node with the most room to move people to, say when the provider oversells the host (high steal), when connection tracking, memory or the disk fills, when the server swaps, and when the agent's memory grows day after day while the people do not (a likely leak). The cost per person, "CPU per 100 people" and "traffic per person", comes from a least-squares fit of the hourly CPU and traffic on the hourly mean of people online. An agent older than this panel does not report steal, swap, connection tracking or its own cost: those say "not known", never zero, and the node asks for an update. The [assistant](../assistant.md) and MCP (`capacity_report`) read the same report.

*Next*

## Next steps

- [A node's page](page.md): tab by tab
- [Updates](../../operations/updates.md): where "Update agent" leads
- [Your own decoy site](../decoy-site.md): one option for all the selected nodes at once

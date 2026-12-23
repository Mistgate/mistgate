---
title: Updates
description: Node agents update themselves, but only to a build signed with the release key. The panel carries the bundle; you decide when.
meta:
  Updates: the owner, with a fresh step-up
  Can view: everyone
  Layers: the panel, node agents, server systems
---

![The Updates page: a rollout installs the canary and checks it; the node fails, gets its previous version back, and the rollout pauses](../../images/readme/updates.webp)

- **Only the signed.** Before replacing itself, each agent checks the signature with the key stamped into its own binary. The panel is only a courier.
- **You decide when.** The panel never updates a node on its own: you press **Update N nodes** or **Update** in a node's row, or schedule the update for a quiet hour.
- **Checked, with a rollback.** The canary goes first, the rest in batches. A node that fails the check gets its previous version back, and the rollout pauses.

This page is for running a fleet. Making the release key, signing releases and publishing them is in [Releases and signing](releases.md).

*Menu section*

## The Updates page

Everyone can view the page. Updating, scheduling, pausing, resuming and cancelling, rolling a node back and **Read the folder again** need the owner and a fresh step-up (see [Security](security.md)).

The page has three tabs under its title: **This panel**, **Node agents** and **Server systems**. A tab carries a number when something in it wants a hand (a new panel release, nodes to update or to look at, servers waiting for security updates or a reboot). The page opens on **This panel** when a panel update is out or its release needs a look, because the panel is updated before the nodes, and otherwise on **Node agents**; the address remembers the tab (`?tab=`). The Cloudflare edition has the first two.

What the tabs hold (the fleet card, the rollout and the nodes are under **Node agents**; **Server systems** is described in [Server operating system](updates/os.md#server-operating-system)):

```tour
Updates
[This panel] (1) [Node agents]* [Server systems]

(2) 2 of 4 nodes on v0.1.24 [Update 2 nodes]*
(3) Canary · nl1

(4) de1 · v0.1.24 · Up to date
nl1 · v0.1.23 · Update available
```

- **This panel**: one line with its version, build date, state and **Check GitHub**. When a signed release is out, the card stands out and carries **Update panel**. The release key fingerprint, the SHA-256 and the explanation are behind **Details**; a panel that cannot update itself opens its steps on its own.
- **The fleet card**: where the fleet stands ("2 of 4 nodes on v0.1.24"), a bar with one segment per node, the count of each state under it, and the one main button. With something to update that is **Update N nodes** (see [Updating nodes](updates/nodes.md)); while a rollout runs, **Pause** / **Resume** / **Cancel rollout**. Its last line is the **Release bundle**: the bundle in `<data-dir>/dist`, the verdict of the signature check, its version and dates, **Read the folder again**, and the folded details (files, the reason for a refusal, the steps to make a bundle yourself).
- **The rollout**: a running one sits right under the fleet card, by stage (the canary, the batches) with the nodes of each; while a compatible agent downloads its file, its phase, progress, downloaded size and recent transfer speed are shown; the last finished one comes after the node list, folded to one line (**Show stages**) when it ended well.
- **Nodes**: every node with its agent version and build date, its state and its last update on one line. The owner gets one main button per row, **Update** (or **Schedule** when an update is already scheduled), and a **⋯** menu beside it with **Schedule…** and **Roll back…**. A node that belongs to the running rollout says so in its row ("Queued · batch 2", "Updating…") and has no update or schedule of its own; **Roll back…** stays where it was allowed.

| Node state | Meaning |
|---|---|
| Up to date | Its build is at least as new as the trusted bundle's (without a trusted bundle, as the panel's own build). |
| Update available | It can update itself and runs an older build. |
| Updating… | An update of this node is in progress. |
| Rolled back | Its last update ended in a rollback; it runs the previous build. |
| Update failed | Its last update failed on the node. |
| Update by hand | Its agent cannot update itself (see [Old agents](updates/channels.md#old-agents-update-by-hand-once)). |
| Offline | The node is not connected; the last known build is shown. |

"No guard against repeated crashes" under a node means its service file has no crash-loop guard: only the agent's own 5-minute self-rollback protects an update there. If Health → Doctor offers **Refresh the service**, apply it there; the agent restarts and connections can drop for a few seconds. For an agent too old to offer the fix, run `mistgate-node install` with a current binary once.

### What's new

Under the fleet card and in the panel's line the page lists what the update brings, so you can tell whether to do it now or later: the notes of every stable release newer than your oldest node agent, up to the bundle on the panel (and, for the panel, every release between this one and the one it can install). The newest version is shown in full, with **Show all** when it is long; the earlier ones are folded behind "and N earlier versions". The notes appear in the language of the interface (English when the release has none in it).

The text is the description of the release on GitHub, read by the panel over HTTPS from the official repository on the same schedule as the release check. It is informational and **not signed**: only the manifests are. Nothing is decided from it except one badge. A release whose notes have a **Security** section (a heading "Security", "Безопасность" or "安全") is marked **Security fixes**, and the card then says that the update includes security fixes and is worth doing soon. Without such a section the page says nothing about urgency. Without a trusted bundle, or when the panel has not read the notes yet (on the [Cloudflare edition](../getting-started/install-edge.md) that happens when you press **Check GitHub**), the block is simply absent.

*Where to go*

## Five pages about updates

The long page is split: each layer, and the trust behind them, has a page of its own.

- [Trust and the bundle](updates/trust.md): The release key, signed manifests, where the node bundle comes from and what the Release bundle line means. Why a hacked panel cannot slip in code.
- [Updating nodes](updates/nodes.md): A rollout with a canary, updating one node, the schedule, the check after an update, pause and rollback. The Node agents layer.
- [Updating the panel](updates/panel.md): The Update panel button, the backup before an update, the self-return and the manual update. The This panel layer.
- [Channels and old agents](updates/channels.md): Stable, Testing and Development; nodes that must be updated by hand once. What comes, and from where.
- [Server operating system](updates/os.md): Kernel, security updates and reboots of the servers from the panel, the refusal codes. The Server systems layer.

*Not from the admin*

## Updates through the API and MCP

Every API token profile can read the Updates page (`GetUpdates`). Risky actions are refused over the plain API; an MCP agent with the admin profile can only plan them, and the owner approves each plan in the admin. An MCP `rollout_start` updates 1–20 selected nodes in staged canary order. OS rollout plans (`os_rollout_start`) pin the node ids, mode, reboot policy and batch size, and show the canary/order plus per-node package, kernel, reboot, online-user and blocker facts. Pause, resume and cancel are available as owner-approved plans; refreshing package lists (`RefreshOsUpdates`) remains the owner's action in the admin. See [API](../reference/api.md) and [MCP](../reference/mcp.md).

*Next*

## Next steps

- [Releases and signing](releases.md): How to make a release key, sign and publish a release.
- [Health](health.md): The checks that decide whether a node passed an update.
- [Encrypted panel backups](backups.md): A copy before a panel update.

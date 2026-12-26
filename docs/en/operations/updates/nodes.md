---
title: Updating nodes
description: A rollout with a canary, one node now or on a schedule, a check after the update and a rollback.
meta:
  Canary: checked for 5 minutes
  Batches: one or two nodes at a time
  On refusal: the previous version and a pause
---

- **One rollout.** **Update N nodes** opens a window with every node that can be updated. Nothing happens until you press **Start rollout**.
- **One node.** **Update** in a node's row: now, into the running rollout, or at a date and time you pick.
- **A double safety net.** The panel rolls back a node that fails the check, and the agent itself puts the previous binary back if the new build did not take hold.

*Rollout*

## Everything that can be updated, in one rollout

**Update N nodes** in the fleet card opens a window with every node that can be updated: each has a tick (all ticked by default) and the canary is named, the node with the fewest people online. The window says that the canary is checked for 5 minutes, that the rest go in batches (one at a time while fewer than five nodes are to be updated, else two), and that a node that fails its checks gets its previous version back and the rollout pauses. Nothing happens until you press **Start rollout**. The call is pinned to the bundle the page showed, like the update of one node, and asks for a fresh step-up. The button is absent while a rollout runs, without a trusted bundle, and for anyone but the owner; a node to be updated at a set time is scheduled one by one (below).

```mermaid
sequenceDiagram
  accTitle: A staged node update
  accDescr: The canary node updates first and must pass the gate; then the other nodes go in batches. A node that fails the gate gets its previous build back and the rollout pauses.
  participant Y as You
  participant P as Panel
  participant C as Canary node
  participant N as Other nodes
  Y->>P: Start rollout
  P->>C: signed manifest
  C->>C: check, download, restart
  C-->>P: back on the new build
  Note over P,C: the gate, up to 5 minutes
  alt the gate passes
    P->>N: next batch, one or two nodes
    N-->>P: each passes its own gate
  else the gate fails
    P->>C: roll back to the previous build
    P-->>Y: rollout paused, alert
  end
```

*One node*

## Now, with the running rollout, or later

**Update** in a node's row opens a dialog with two choices:

- **Update now** starts the update of this node at once. While another update runs with the same release, the choice reads **Add to current rollout**: the node becomes the next stage and starts after the current one passes its checks. A paused rollout, or one with another release, has to be resumed, finished or cancelled first.
- **Choose a date and time** saves a schedule. The time is entered in the fixed UTC offset of **Settings → System → Time zone for new schedules**; UTC is the default (installations made before this default keep UTC+03:00, which was the default then). Changing the setting does not move existing schedules: each keeps the exact instant and offset shown when it was saved. The earliest time is a minute from now, the latest a year ahead; **Cancel schedule** removes it.

Each update is pinned to a release:

- An update now is pinned to the bundle version the page showed (an MCP plan to the version of the plan): if the trusted bundle was replaced in between, the panel refuses and asks you to review the new version.
- A schedule is pinned to the signed version selected when it was saved and cannot be later than that bundle's expiry. If it cannot start at the chosen time (the node is offline, another update is running), the panel keeps trying for two hours; after that the row says the schedule was missed, and it never starts by itself, so an update meant for a quiet hour does not run whenever the node returns. Schedule it again or cancel it. If the bundle is replaced before then, the panel does not substitute the new version: review it and schedule again.

*What happens*

## One node's update

1. The panel sends the signed manifest. The agent checks it, downloads its file, keeps its current binary as `<binary>.prev`, puts the new one in its place and restarts itself in place (systemd sees nothing). The node is offline for a few seconds; the admin shows it as updating, not as an outage.
2. The panel gives agents with `update-timeout/1` the configured download window (30 minutes by default, changed in **Settings → System → Maximum download time**); the window is captured when the command is sent, and a transfer that sends nothing for 90 seconds is resumed where it stopped, up to three times, within the window. The panel sends its bundle first and, when enabled and verified for this release, GitHub second to agents with `update-sources/1`. Changing a setting affects later steps. Older agents keep their built-in 10-minute limit. After the agent answers, the panel allows up to 3 minutes for the node to come back with the new build.
3. The **gate** runs for up to 5 minutes after the node is back. It passes when all of this holds:
   - the new build has committed: it connected and applied its configuration without a failed profile;
   - the configuration the node applied is the panel's;
   - no profile that worked before the update has failed (a profile that stays failed for 30 seconds fails the gate at once);
   - every profile the panel can check has passed a [client-eye check](../health.md) since the node came back (the panel starts a round at once). A profile whose check was already failing in the 15 minutes before the step was sent is left out: it was not working before the update, so the update is not blamed for it. If that leaves nothing to check, the step passes and says which profiles it skipped. The [Cloudflare edition](#on-the-cloudflare-edition) leaves this one out.
   - on a node with an enabled profile that exits through WARP, the WARP tunnel has been up since the node came back.
4. When the gate passes, the step is done. A failed gate names the condition that did not hold: the new build did not confirm the update, the node did not apply its configuration, the panel could not read the node's profiles, a profile failed, or WARP did not come up. When the client-eye check failed, it also names the profile (or profiles) and the error of the last check round of each, such as "no answer" or "connection refused"; the same words are on the pause, in the node's History and in `updates_status`. When it fails, the panel sends the node a rollback (the previous binary comes back), the step ends as "rolled back" and the rollout pauses.

**When only the panel's own path loses packets.** Right after a reboot or an update the path from the panel to a node can lose packets while the node is fine and other nodes reach it. The client-eye checks then time out, and the gate would fail a healthy node. For agent updates and OS updates alike, the gate has a second way to pass, and only when the client-eye check is the one condition that did not hold: every failed round was a timeout (a refused connection, an authentication error and a TLS error are not) and the failures have lasted at least a minute; the node reports itself well (the job is done or the new build committed, every enabled profile is running, and the node's own resolver check passed after it came back); and a port check started after the node came back, from another node (never the panel, never the node itself), saw every UDP port delivering and every TCP and TLS port answered by this node. The step then passes with the note "The panel's own path to the node is losing packets", and the node's History has the info event `panel_path_lossy`. If the other node does not see the ports either, or no other node can look, the gate fails as before and the note says which. This is a proof of reachability, and of the TLS listeners, together with the node's own report; it is not a full client connection through the tunnel. The panel's [synthetic alerts](../health.md) stay as they are and may stay red until the panel's path recovers.

*Without the panel*

## The agent's own safety net

The agent does not rely on the panel to undo a bad update:

- A new build that has not connected and applied its configuration within 5 minutes of starting puts the previous binary back and restarts (`not_committed`).
- A new build whose own build time differs from the manifest rolls back at once (`built_mismatch`).
- The service file counts the starts while an update is pending; at the third start in a row it restores the previous binary before the agent runs (`crash_loop`).
- The previous build reports the outcome when it connects again.

*Control*

## Pause, resume, cancel

A running update shows its progress at the top of the page, with **Pause**, **Resume** and **Cancel rollout** for the owner.

- **Pause**: no new step starts. A step already in progress finishes and goes through its gate. Nodes already updated stay updated.
- **Resume**: the remaining waiting steps go on. Failed and rolled-back steps stay as they are; update those nodes again after fixing the cause. If the bundle on disk changed, resume is refused: cancel and start again.
- **Cancel rollout**: waiting nodes are skipped at once; updated nodes stay on the new version. A node being updated is not interrupted: the rollout reads "Being cancelled: it ends as soon as the node that is updating now is decided", the node finishes and is checked, and then the rollout ends as **Cancelled**. Resume is refused meanwhile. With no node being updated, the rollout is cancelled at once.

A rollout also pauses by itself:

| Pause reason | What happened |
|---|---|
| a node did not take the update | It rejected the update (the reason is shown). |
| a node did not pass the check after updating | It failed the gate or did not come back; where possible it was put back on the previous version. |
| the release bundle changed | The bundle in `<data-dir>/dist` is now another release. Cancel and start again. |
| the panel restarted during a step | The panel does not know how the step ended. Check the node, then resume or cancel. |

The first, second and fourth also raise the alert "The node update stopped" until you resume, cancel or start a new update.

A finished rollout is **Done**, **Cancelled** or **Finished with problems** (at least one node failed or was rolled back). The page shows the active rollout, or the last one. Finished rollouts are kept: always the last 20, older ones for 90 days.

Common step errors:

| Error | Meaning |
|---|---|
| The node rejected the signature | The node's agent trusts another release key. |
| This node's agent was built without a release key | Update it by hand. |
| The release is older than what the node already runs | A newer signed build is needed. |
| The bundle has no file for this node's system and architecture | The bundle lacks the binary for its architecture (for example `arm64`). |
| The node could not download the file from the panel | Look at the node's link to the panel. |
| The node could not download the file from any offered source | The failed step shows `sources_failed`, for example `panel:stalled,github:http_404`; check the node's panel connection and its access to GitHub. |
| The node cannot write next to its program file | Check the disk of the node; apply **Refresh the service** in Health → Doctor when offered, or run `mistgate-node install` once with a current binary. |
| The node did not answer the update command within its download window (30 minutes by default; 10 minutes for older agents) | Look at the node and its download progress. |
| The node did not come back within 3 minutes | Look at the node and its logs. |
| The client-eye check failed after the update | See [Health](../health.md); the node is back on the previous version. |

*Back*

## Roll back by hand

**Roll back…** in the **⋯** menu of a node's row (it still asks first, naming the version the node returns to) puts the node's previous binary (`<binary>.prev`) back and restarts the agent. It works outside a rollout too. A node that was never updated has no previous version and refuses. If the node is part of an active rollout, its step is marked "rolled back" and the rollout pauses.

The **Last update** column says who rolled a node back: "Rolled back by you", "The panel put the previous version back: …" (the gate), or "The previous version came back on a command of the panel".

*Another edition*

## On the Cloudflare edition

A panel on the [Cloudflare edition](../../getting-started/install-edge.md) updates its nodes from the same Updates page, and the canary, batches, gate, pause, resume, cancel, manual rollback and scheduled updates work as described above. These things differ:

- **The release is the panel's own.** The panel offers the signed node release of the version it was deployed from, checked against the key compiled into it, and never looks for a newer one. To move the nodes to a newer release, deploy it to the panel first, then press **Update** here. A panel that is not a release build, or that cannot fetch its release from GitHub, says why in the fleet card (it tries again within a minute) and starts no rollout. Deploying another version while a rollout runs pauses the rollout if nodes are still waiting ("the release bundle changed"). There is no `dist` folder, so the **Release bundle** line and **Read the folder again** are not shown.
- **The node downloads through the panel.** The update command carries a token that is good for one step. The agent asks `<link address>/update/<node id>/<file>` with that token, and the panel's Worker streams the file from the GitHub release, so the node never contacts GitHub and only has to reach the panel. An interrupted download resumes where it stopped. Before it swaps, the agent checks the size and the SHA-256 against the signed manifest. The token works for that node only, while its step waits for the answer, and only for files of the manifest the rollout started with.
- **The gate has no client-eye check.** The panel does not run [client-eye checks](../health.md) on this edition yet, so the gate leaves that condition out, and the rollout window and card say so. It still requires that the new build committed, that the node applied the panel's configuration, that no profile that worked before has failed and, for a profile that exits through WARP, that WARP is up. A build that keeps its profiles running but breaks their tunnels passes this gate; the canary and the batches limit the damage.
- **Steps move on the minute.** The edition's scheduled job advances a rollout once a minute, so a decision can come up to a minute later than on a VPS panel. The waiting limits are the same.
- **The panel itself** is updated from your computer, not from the Updates page: `mistgate edge deploy --host panel.example.com --version vX.Y.Z`, and `--rollback` returns the previous version (see [Update](../../getting-started/install-edge.md#update) and [Roll back](../../getting-started/install-edge.md#roll-back)). The panel's row shows this instead of **Update panel**. After the deploy, the nodes show **Update available**.

An agent of v0.1.49 or older cannot download over the link yet, so its row says **Update by hand**. **How to update** gives two commands to run on the node, once, as root; the page fills in the version, the file for the node's architecture and its SHA-256 from the signed manifest:

```sh
curl -fL -o /root/mistgate-node.new https://github.com/Mistgate/mistgate/releases/download/vX.Y.Z/mistgate-node-linux-amd64 && echo "<sha256>  /root/mistgate-node.new" | sha256sum -c -
chmod +x /root/mistgate-node.new && mv /root/mistgate-node.new /root/mistgate-node && /root/mistgate-node install
```

Run the second command when the first printed `OK`. This is the one time a node needs GitHub; if it cannot reach it, copy the file to `/root/mistgate-node.new` yourself and run the check and the second command. `install` keeps the node's identity and its link to the panel, writes the current service file and restarts the agent. After that the node updates from the Updates page. A node that has not reported its architecture gets the amd64 file; on an ARM server take the arm64 file and its SHA-256 from the release's `manifest.json`.

*Next*

## Next steps

- [Channels and old agents](channels.md): Nodes that must be updated by hand once.
- [Server operating system](os.md): Kernel, security updates and reboot.
- [Client-eye checks](../health/checks.md): What the panel checks after a node is back.

---
title: Channels and old agents
description: Which releases the panel sees, and what to do with a node that cannot update itself.
meta:
  By default: Stable
  Changed by: the owner
  Old agent: once, by hand
---

- **Three channels.** Stable, Testing and Development. The tag of a release says which one it is on.
- **One channel per panel.** It decides both the panel's own update and the node bundle. Nodes still update only when you roll the bundle out.
- **Old agents.** A node marked **Update by hand** is updated with two commands, and from then on from the Updates page.

*Channels*

## Release channels

Every release belongs to one channel, and its tag says which: `vX.Y.Z` is **Stable**, `vX.Y.Z-testing.N` is **Testing** and `vX.Y.Z-dev.N` is **Development**. A panel follows one channel and is offered the newest release of that channel and of every more stable one: Stable sees stable releases, Testing sees testing and stable ones, Development sees all three. The panel's own update and the node bundle both follow the channel; nodes still update only when you roll the bundle out.

| Channel | For |
|:--|:--|
| **Stable** (the default) | Checked releases, for every panel. |
| **Testing** | The next release before everyone else. It can have bugs: tell us about them. |
| **Development** | Builds from the work in progress: the newest of everything, and it may break. For a test panel of your own. |

The owner changes the channel on the Updates page: the chip next to the panel's version opens **Release channel**. The change needs a fresh step-up, is written to the audit log and is used by the next check at once. Moving to an earlier channel offers its newest release at once. Moving to a more stable one never installs anything older: the panel and its nodes stay on what they run until the channel has something newer, and the panel's bar says so. **What's new** marks testing and development releases. A panel installed with `--channel testing` or `--channel dev` (see [Install the panel](../../getting-started/install-panel.md)) starts on that channel. The MCP tool `updates_status` shows the channel; it cannot change it.

*Update by hand*

## Old agents: update by hand once

A node shows **Update by hand** when its agent cannot update itself: it predates self-update, it was built without a release key, or it runs under the first version of the service file (whose program directory is read-only). **How to update** in its row gives two commands, for example:

```sh
scp /var/lib/mistgate/dist/mistgate-node-linux-amd64 root@de1.example.com:/root/mistgate-node
ssh root@de1.example.com 'chmod +x /root/mistgate-node && /root/mistgate-node install'
```

`install` copies the binary to `/usr/local/bin/mistgate-node`, writes the current hardened service file (with the crash-loop guard) and restarts the agent. After that the node updates from the Updates page. Without a bundle on the panel, take `mistgate-node` of the same release as the panel. On the Cloudflare edition the two commands are different: see [On the Cloudflare edition](nodes.md#on-the-cloudflare-edition).

Older agents keep working with a newer panel: changes to the agent protocol are additive. A feature an old agent lacks is reported as "agent too old" where it is needed.

*Next*

## Next steps

- [Updating nodes](nodes.md): A rollout and the update of one node.
- [Updating the panel](panel.md): What the channel means for the panel itself.
- [Install the panel](../../getting-started/install-panel.md): The `--channel` flag at install.

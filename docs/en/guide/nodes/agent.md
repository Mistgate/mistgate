---
title: "Agent version and drift"
description: "When a node is marked outdated agent or Needs attention because it differs from the panel."
meta:
  Updates the agent: "the owner"
  State drift: "an alert"
  Clock: "a warning"
---

*Four cases*

## Agent version and drift

- **Outdated agent.** The panel knows the newest agent version it ships. A node that runs an older one is marked **outdated agent** in the list and in its header. Some features need a newer agent: the doctor, WARP, the automatic AmneziaWG module build. Update it from [Updates](../../operations/updates.md).
- **Capabilities.** An agent lists what it can do, and the panel sends a feature only to an agent that listed it. `user-rate-limit/1` means the agent can share one speed limit among a person's devices on the node (Hysteria2 and VLESS). A node whose agent lacks it holds each device to the smaller of the person's and the device's limits, and the **Agent** card on the node's **Server** tab says so: "The agent on this node cannot share a speed limit between a person's devices…". Update the agent to get the per-person limit. See [Users and groups](../users-and-groups.md#limits).
- **State drift.** The panel sends every node its full desired state and compares a hash of it with what the node applied. When they differ, the panel sends the state again (event "state drifted from the panel, resent"). If the node still applies a different state, it reads **Needs attention** with "the node's state differs from the panel's", and an alert opens. Restart the profiles; if it comes back, read the node's log.
- **Clock skew.** When the server clock differs from the panel's, the node says so. A wrong clock breaks certificates and handshakes; turn on time sync on the server (`timedatectl set-ntp true`).

*Next*

## Next steps

- [Updates](../../operations/updates.md): rollouts, updating one node, and an agent updated by hand
- [Nodes](../nodes.md): back to the node statuses

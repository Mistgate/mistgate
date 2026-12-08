---
title: "Node agent commands"
description: "Every command of mistgate-node with its flags, environment variables and defaults."
meta:
  Binary: "mistgate-node"
  Help: "<command> -h"
---

*Commands*

## mistgate-node

| Command | What it does |
|---|---|
| `enroll` | Exchanges a one-time token for a node certificate, or enrolls the first subscription host offline. |
| `set-panel` | Saves a new panel link address for the agent to switch to. |
| `install` | Writes the hardened systemd unit, enables and starts it. |
| `run` | Runs the agent in the foreground. |
| `cleanup-net` | Removes the agent's tunnel interfaces, WARP routes and nftables tables. |
| `awg prepare-kernel` | Installs the AmneziaWG kernel module. |
| `awg fix-source` | Repairs a module source that does not build on some kernels. |
| `host enable-security-updates` | Turns on automatic security updates (Debian and Ubuntu). |
| `version` | Prints the version, the build time and the release key fingerprint. |

`enroll` and `run` take `--state-dir`; give them the same directory. Exit codes: 0 success, 1 an error, 2 bad usage, 78 from `run` when the node is not enrolled (systemd does not restart the agent then).

The panel shows the whole install command when you add a node:

```sh
chmod +x /root/mistgate-node && /root/mistgate-node enroll --panel panel.example.com:443 --sni <secret name> \
  --ca-sha256 <fingerprint> --token <one-time token> && /root/mistgate-node install
```

*Command*

## mistgate-node enroll

| Flag | Environment | Default | Meaning |
|---|---|---|---|
| `--panel` | `MISTGATE_PANEL` | none | Panel address, `host:port`. |
| `--sni` | `MISTGATE_AGENT_SNI` | none | The secret TLS name of the panel's agent endpoint. |
| `--ca-sha256` | `MISTGATE_CA_SHA256` | none | SHA-256 fingerprint of the panel's CA certificate (64 hex digits). The agent trusts the panel only by it. |
| `--token` | `MISTGATE_ENROLL_TOKEN` | none | The one-time enrollment token. The variable keeps it out of the process list. |
| `--token-stdin` | none | off | Read the token from stdin instead (one line, at most 256 bytes): it stays out of the process list and the shell history. Cannot be combined with `--token` or `MISTGATE_ENROLL_TOKEN`. |
| `--state-dir` | `MISTGATE_NODE_STATE_DIR` | `/var/lib/mistgate-node` | State directory. |
| `--force` | none | off | Replace an existing identity. |
| `--resume-key` | none | off | Keep the new private key in `enroll-pending.pem` in the state directory until enrollment succeeds and use it again on the next try, so an interrupted enrollment can be retried: the panel answers a repeat with the same token and key within 10 minutes with the same certificate. With `--force` a new key is made. |
| `--offline-csr` | none | off | Offline enrollment, step 1: keep a new key in `enroll-pending.pem` (or reuse the one there) and print its certificate request as one line, `csr=<base64 DER>`. |
| `--offline-finish` | none | off | Offline enrollment, step 2: read from stdin one JSON line with the link address and the subscription host role (`{"link_url":…,"sub_host":{"names":[…],"path":…,"site_name":…}}`, kept out of the command line), then the node certificate and the panel's CA certificate (PEM), and store them with the pending key. Prints `pin=<sha256>` of the site certificate when the role has a site name. |
| `--node-id` | none | none | With `--offline-finish`: the node id the panel gave. |

`--panel`, `--sni`, `--ca-sha256` and a token (`--token`, `MISTGATE_ENROLL_TOKEN` or `--token-stdin`) are required; without them `enroll` exits with 2. A token works once, within the time the panel showed (an hour by default). The panel's [SSH install](../../getting-started/ssh-install.md) runs the same `enroll` and `install` over SSH, with the token on stdin and `--token-stdin --resume-key`. On success it prints the node id and the next step:

```text
enrolled as nod_… with panel.example.com:443; state in /var/lib/mistgate-node
next: mistgate-node install   (or, in the foreground: mistgate-node run)
```

The offline form enrolls the panel's first subscription host, which cannot reach a panel behind NAT yet. The panel's SSH install runs both steps itself: it reads the request of `--offline-csr`, issues the certificate, and passes the role line and the certificates to `--offline-finish` on stdin; it reads back only the `pin=` line. The node is then a link-only agent with the subscription host role. `--offline-csr` and `--offline-finish` exclude each other and `--token`, `--token-stdin`, `--panel`, `--sni` and `--link-url`; `--offline-finish` needs `--node-id` and `--ca-sha256`. The CA must have the `--ca-sha256` fingerprint and the certificate must belong to the pending key. With `--force` both replace an existing identity. See [Subscription host](../../guide/subscription-host.md).

*Command*

## mistgate-node set-panel

| Flag | Environment | Default | Meaning |
|---|---|---|---|
| `--link-url` | none | none | The panel's new link address, `wss://host/<secret-prefix>/`. Required. |
| `--state-dir` | `MISTGATE_NODE_STATE_DIR` | `/var/lib/mistgate-node` | State directory. |

Saves the address in `agent.json` as the one to try next; the node must be enrolled. After a restart the agent tries the new address and its current one in turn, and keeps the new one once a session over it succeeds. A link session ending within 2 minutes of HelloAck triggers fallback. The first healthy session 7 or more days after the switch makes the agent forget the previous address.

Only link-enrolled nodes receive a new WebSocket address from the panel. Nodes using mTLS can follow a subscription host while retaining mTLS. Use `set-panel` locally only to try a WebSocket link manually; if it fails, the node can return to mTLS and regain its configured `--link-url`.

*Command*

## mistgate-node install

Linux only, as root, after `enroll`.

| Flag | Environment | Default | Meaning |
|---|---|---|---|
| `--state-dir` | `MISTGATE_NODE_STATE_DIR` | `/var/lib/mistgate-node` | State directory; must be the one `enroll` used. |
| `--bin` | none | `/usr/local/bin/mistgate-node` | Where the binary lives. The running binary is copied there if it is elsewhere. |
| `--no-start` | none | off | Write and enable the unit, but do not start it. |

It writes `/etc/systemd/system/mistgate-node.service`, then runs `systemctl daemon-reload`, `enable` and `restart`. The unit:

- runs the agent as root with only two capabilities (network administration and binding low ports) and a read-only system, except the state directory, the binary's directory (for self-update), `/etc/sysctl.d` and `/etc/systemd/journald.conf.d`;
- sizes its memory limits from the server's RAM;
- restarts the agent 5 seconds after a failure, but not after exit code 78;
- before every start, puts the previous binary back after a crash loop of a fresh update; after every stop, runs `cleanup-net`.

Running `install` again with a new binary is how a node is updated by hand (see [Updates](../../operations/updates.md)). Paths may contain only letters, digits and `_ . / -`.

*Command*

## mistgate-node run

Runs the agent in the foreground: what the unit does, and a way to try the agent without systemd.

| Flag | Environment | Default | Meaning |
|---|---|---|---|
| `--state-dir` | `MISTGATE_NODE_STATE_DIR` | `/var/lib/mistgate-node` | State directory. |
| `--log-level` | `MISTGATE_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. |
| `--log-format` | `MISTGATE_LOG_FORMAT` | `text` | `text` or `json`. Logs go to stderr. |

It exits with 78 when the state directory holds no identity, and with 0 when the panel retired the node.

*Command*

## mistgate-node cleanup-net

Removes the tunnel interfaces of the agent, its tunnel nftables table and, when present, the WARP device, routes, rules and table. It needs no state and no panel. The unit runs it after every stop; the agent creates everything again when it starts.

The IPv6 addresses the agent holds for the [IPv6 entry](../../guide/nodes/entries.md#ipv6-entry) stay through a stop, a restart and an update. `--ipv6-addresses` also removes them, only those the agent added (named in `ipv6-owned.json` in the state directory, `--state-dir`), never the host's own; use it for a hand clean of the server.

*Command*

## mistgate-node awg prepare-kernel

Puts the AmneziaWG kernel module on the node. Linux only, as root. The default userspace backend needs no module.

```sh
mistgate-node awg prepare-kernel          # prints the plan, runs nothing
mistgate-node awg prepare-kernel --yes    # runs it
```

| Flag | Default | Meaning |
|---|---|---|
| `--yes` | off | Run the commands. Without it the plan is only printed. |
| `--verify-only` | off | Only check a module that is already installed (loaded, the right interface version, loaded at boot). |
| `--status-file` | none | Write progress and the result to this file (used by the agent when the panel asks it to prepare the module). |
| `--timeout` | `45m` | Hard limit of the run. |

It installs packages with apt (non-interactive, waiting up to 30 minutes for another package manager's lock). Supported: Debian and Ubuntu, not a container, without Secure Boot, with systemd. See [AmneziaWG](../../guide/amneziawg.md).

*Command*

## mistgate-node awg fix-source

Repairs the AmneziaWG module's source when it is a file known to break the build on some kernels. Linux only, as root.

```sh
mistgate-node awg fix-source --check    # reports, changes nothing
mistgate-node awg fix-source            # repairs
```

It looks at `/usr/src/amneziawg-*/compat/compat.h`. A known-bad file is replaced (through a temporary file and a rename) only when the result is exactly the expected file; a good file is reported as `ok`; any other file is left as it is and reported with the first 12 characters of its sha256. The exit code is 1 when a file still needs the repair or is not known, else 0. The update job and `awg prepare-kernel` do this themselves; see [a kernel update fails in the module build](../../operations/troubleshooting.md#a-kernel-update-fails-in-the-amneziawg-module-build).

*Command*

## mistgate-node host enable-security-updates

Turns on automatic security updates. Linux only, as root. It installs `unattended-upgrades` if needed and enables the APT periodic settings and the apt-daily timers; it installs no upgrades and does not reboot. Without `--yes` it only describes the changes. `--status-file` writes progress to a file (the agent uses it when the doctor's fix **Turn on security updates** runs the command) and `--timeout` limits the run (default `20m`). See [Fixes](../../operations/health/doctor.md#fixes).

*Command*

## mistgate-node version

Prints `mistgate-node <version>`, `built <unix time>`, and `release key <fingerprint>` or `release key none (unsigned build: update by hand)`.

## Next

- [Panel commands](panel.md): the commands of `mistgate`
- [Configuration](../configuration.md): the flags of the node agent and the state directory
- [Command line](../cli.md): back to the overview

---
title: "Results"
description: "The tables of the measurements: one panel on 1 vCPU and 1 GB, and one server with the panel, the VPN core and Hysteria2 traffic."
meta:
  Measured: "24 November 2026"
  Mistgate: "v0.2.1"
  Numbers: "medians of three repetitions"
---

*Dynamics*

## What changed since the October run

- **Versions.** All four panels are newer (table above). Mistgate went from v0.1.32 / v0.1.33 to v0.2.1; the supplementary builds with the limits switched off, the profiling pass and the cold-cache pass were built on v0.1.32 and were **not** repeated. Their sections below are the October ones and say so.
- **The machine was quiet.** Before the October series other work on the same computer disturbed the tunnel runs, and their throughput rows were withdrawn. This time nothing else ran (the whole machine was 22 to 33 % busy in the tunnel runs, which is the group, the clients and nothing else), so the tunnel rows are published, with their spread.
- **Pinned run.** The open work of the October page is done: phase B and the tunnel part of phase D with the group on two dedicated physical cores (as far as WSL shows them, see [What the numbers do not tell you](../benchmarks.md#what-the-numbers-do-not-tell-you)), the clients and the sink on the other cores, three repetitions, a probe every 97 ms.
- **Harness.** Three changes were forced by the new versions: 3x-ui no longer has `admin/admin` (a new database gets a random first user that is printed once to the log, and the harness reads it from there); the Mistgate harness waits until the node has the last user before it measures (the subscription shows the server line a few seconds before the node accepts every user), and refreshes the owner's step-up, which deleting users now needs every 5 minutes. The method of measuring did not change.
- **What moved, in one table** (medians; October on the left of each pair):

| | Mistgate | 3x-ui | PasarGuard | Remnawave |
|:--|--:|--:|--:|--:|
| Panel only, idle, 0 / 200 users, private memory (MiB) | 16 / 20 → **39 / 44** | 68 / 74 → 73 / 76 | 262 / 265 → 273 / 277 | 426 / 454 → 436 / 464 |
| One server, idle, private memory (MiB) | 57 → **92** | 74 → 81 | 297 → 312 | 761 → 815 |
| Panel binary or images on disk (MB) | 62 → **112** | 462 → 456 | 462 → 487 | 1551 → 1537 |
| Cold start, empty data (s) | 0.33 → **0.66** | 2.12 → 2.27 | 11.6 → 11.4 | 14.2 → 13.9 |

  **Mistgate's panel got bigger, in memory and on disk.** Alone it is still the smallest (39-44 MiB against 73-76 for 3x-ui), but the lead over 3x-ui shrank from 3.7 times to 1.8 times, and on one server 3x-ui is now 11 MiB below it. The memory did not grow because of the Xray core or the SDK of the AI assistant: builds without them differ from the full one by 1-2 MiB, which is within the noise of that test. More than half of the growth is the tool schemas of the panel's MCP servers, which the panel built at start (716 tool registrations); the rest is spread over the Go heap, the runtime and SQLite. The binary grew from 62 to 112 MB, and there the cause is code: 23 MB of the 50 come from a single import in the HTTP outbound of the Xray-core fork, the AI assistant's SDK, the larger web interface and the embedded site templates add the rest. The other three panels moved by 3 to 7 %. The breakdown with the figures is in [Where the growth between v0.1.32 and v0.2.1 comes from](#where-the-growth-between-v0132-and-v021-comes-from).

*Breakdown*

## Where the growth between v0.1.32 and v0.2.1 comes from

A separate analysis of 24 November 2026, on the same machine and with the same protocol as the tables of this page: the panel alone in a slice of 1 vCPU / 1 GB, 300 s of idle, a window of 60 s, 3 repetitions, medians with the minimum and maximum in brackets. v0.1.32 and v0.2.1 were measured side by side. The tables of this page are not changed by it: they are the measurements of the released v0.2.1.

### Panel memory

| Private memory, panel only (MiB) | 0 users | 200 users |
|:--|--:|--:|
| v0.1.32 | 16.3 (16.1-16.6) | 20.5 (20.1-20.8) |
| v0.2.1 | 36.9 (36.0-37.1) | 41.5 (40.7-41.7) |
| v0.2.1 with the MCP servers built on first use (test build) | 25.3 (25.2-25.4) | 30.1 (30.0-30.2) |

The same v0.2.1 binary showed 39 / 44 MiB in the main series above, 2.5 MiB more than here: that is the spread between two series, not a difference between builds. The growth is 20.6 MiB with no users and 21.0 with 200. Where the 21.0 MiB at 200 users goes:

| Part | Growth (MiB) |
|:--|--:|
| Live heap (what the Go program really holds) | +11.2 |
| Heap above the live part (garbage until the next collection, fragmentation) | +6.9 |
| Free pages of the heap | -0.3 |
| Stacks and runtime bookkeeping | +1.4 |
| Outside the Go heap (SQLite, libc) | +2.2 |

The rows add up to 21.4 against 21.0 measured: the estimates carry an error of about 1 MiB. The live heap, +11.2 MiB, by owner:

| Owner of the live heap | Growth (MiB) |
|:--|--:|
| MCP servers (tool schemas) | +5.6 |
| `init` of all other packages | +1.8 |
| Protobuf descriptions and connect handlers | +2.0 |
| Log ring | +0.62 |
| Release list | +0.46 |
| Template of the subscription page | +0.28 |
| Everything else | +0.4 |

**The main cause is the MCP servers.** At start the panel built two sets of them, one for the HTTP endpoint and one for the built-in assistant, three profiles each: 716 tool registrations, every one with its schema, whether or not anyone ever called it. Building them on first use, in the same protocol, takes 11.6 MiB off with no users and 11.4 MiB with 200 (the last row of the first table).

**The Xray core and the assistant's SDK are not the cause of the memory growth.** Builds without them, measured at the 100th second on an empty database, 3 repetitions: without the Xray core -1.0 MiB, without the SDK -2.1 MiB, without both -1.0 MiB, with a noise of about 2 MiB. They matter for the binary, not for memory.

With 1000 users another 5 MiB or so of the panel were held by the gzip writers of the stream from the panel to the node.

### One server, by process

Panel and node on one server, 1000 users, the node started natively (not in a container as in the one-server tests above). The older build here is v0.1.33; 3 repetitions, medians.

| Private memory (MiB) | v0.1.33 | v0.2.1 |
|:--|--:|--:|
| Slice, no traffic | 49.7 | 78.5 |
| Panel, no traffic | 37.0 | 67.0 |
| Node, no traffic | 10.9 (10.0-11.2) | 10.7 (10.0-11.0) |
| Slice, after 5 s of traffic | 56.0 | 84.6 |
| Panel, after 5 s of traffic | 36.0 | 62.2 |
| Node, after 5 s of traffic | 16.9 | 19.4 |

The growth is in the panel (+30 MiB at rest); the node did not grow at rest. The panel's share includes the gzip writers mentioned above.

### Binary size

61.94 MB in v0.1.32, 111.66 MB in v0.2.1 (+49.7 MB).

| Part | Size (MB) |
|:--|--:|
| One `text/template` import in the HTTP outbound of the Xray-core fork: with it the linker keeps every exported method of every type of the program | 23.4 |
| The AI assistant's SDK | 5.4-9.2 |
| The Xray code itself | about 4 |
| Embedded web interface | +5.8 |
| Embedded site templates | +1.9 |
| Mistgate's own code (the text of the binary, MiB) | +6.1 |

### Cold start

Setup and serve until the panel is ready, 9 repetitions.

| Cold start, empty data (s) | v0.1.32 | v0.2.1 |
|:--|--:|--:|
| Started directly, no `systemd-run` | 0.134 | 0.417 |
| Through `systemd-run` | 0.229 | 0.516 |
| In the table above (3 repetitions, `systemd-run`) | 0.33 | 0.66 |

The absolute figures differ between the three rows, the ratio is the same, about 2.2 times. Of the 0.28 s of growth:

| Part | Cost |
|:--|:--|
| Applying migrations to an empty database: 145 against 47 | 266 ms against 62 ms (+0.20 s) |
| Building the panel (mostly the MCP servers) | +64 ms |
| `init` of the packages | +9 ms |

### What did not add up

- 2.5 MiB between the series: this analysis gives 36.9 / 41.5 MiB for v0.2.1, the main series above 39 / 44, same binary.
- 6.4 MiB on one server: the one-server pair of the page (57 to 92) grew by about 6.4 MiB more than the pair above (the page's figures are rounded). The set-ups differ (there the node ran in a container, here natively), and the difference was not explained.
- Counted by cause (MCP servers, garbage between collections, SQLite, the runtime), about 0.9 MiB of the memory growth is not attributed; the estimates have an error of about 1 MiB.

### Fixed after v0.2.1

These changes are in the main branch, were **not** in the v0.2.1 release, and the tables of this page do not include them. The summary table will be measured again on the next release.

- The MCP servers are built on first use, one set for the endpoint and the assistant together. The panel on an empty database at the 100th second: 42.5 to 29.4 MiB (3 repetitions: 42.6 / 42.5 / 42.0 before, 30.5 / 29.4 / 29.0 after); readiness 0.15 to 0.09 s.
- Messages from the panel to the node shorter than 16 KiB are not compressed. The effect at 1000 users in this form was not measured.
- The Xray-core fork no longer imports `text/template`: the panel binary without the embedded interface is 80.0 MB instead of 103.4 MB.

*1 vCPU, 1 GB*

## Results: panel only (1 vCPU, 1 GB)

Measured on 24 November 2026. Private memory (anon) is the headline for memory. `memory.current` is shown next to it because it is what `docker stats` and `systemctl status` show, but it includes page cache, and the cache is charged unevenly (see the notes).

| | Mistgate | 3x-ui | PasarGuard | Remnawave |
|:--|--:|--:|--:|--:|
| Disk: image or binary (MB) | 112 | 456 | 487 | 1537 |
| Disk: data after 200 users (MB) | 5.7 | 4.8 | 4.6 | 61 |
| Idle, 0 users: anon (MiB) | 39 (38-39) | 73 (73-73) | 273 (273-274) | 436 (435-436) |
| Idle, 0 users: memory.current (MiB) | 321 (224-321) | 193 (192-198) | 309 (309-316) | 621 (611-755) |
| Idle, 200 users: anon (MiB) | 44 (42-44) | 76 (75-78) | 277 (277-278) | 464 (462-466) |
| Idle, 200 users: memory.current (MiB) | 58 (56-58) | 154 (154-157) | 318 (318-325) | 659 (637-674) |
| Idle, 200 users: CPU (% of one vCPU) | 0.05 | 0.35 | 0.11 | 2.70 |
| Processes / containers | 1 / 0 | 3 / 1 | 1 / 1 | 23 / 3 |
| 200 users created through the API (s) | 0.3 | 1.8 | 2.1 (2.1-3.0) | 1.1 (1.1-1.3) |
| Cold start, empty data (s) | 0.66 (0.62-0.73) | 2.27 (2.17-2.97) | 11.4 (11.2-11.9) | 13.9 (13.5-14.4) |
| Cold start, 200 users on disk (s) | 0.18 (0.18-0.19) | 1.66 (1.61-2.07) | 6.6 (6.6-6.6) | 11.9 (11.8-12.7) |
| Subscription load: anon during the run (MiB) | 61 (60-61) | 88 (88-88) | 292 (292-293) | 884 (874-898) |
| Subscription load: peak memory.current (MiB) | 82 (81-82) | 179 (178-180) | 343 (342-349) | 1024 (the limit) |

Notes on the table:

- Cold start is the time from the start command to the first HTTP 200 on the panel's main port. For 3x-ui the subscription listener (port 2096) comes up a little later than the main port; the harness waits for it before the post-restart memory sample, and all three repetitions have it.
- Remnawave reaches the 1 GB limit during the load: the cgroup counted 169,000 to 228,000 `max` events (allocations that had to reclaim) in the three repetitions, and no OOM kill in any of them. Its private memory during the load, about 880 MiB, is real, not cache. Postgres, Valkey and three Node.js processes make up the group (about 130-146 MiB each for `rw-api`, `rw-processor` and `rw-scheduler` at idle).
- 3x-ui carries its Xray core (anon about 9 MiB) and fail2ban (about 12 MiB) in the measured group. Subtract them if you compare only the panel process: x-ui itself is about 42 MiB, which is the size of Mistgate's panel (43 MiB in the same measurement).
- PasarGuard and Remnawave had no VPN core running in the measured group (no node attached), and Mistgate had no node connected (the agent that was needed once to make the subscription non-empty is removed before the measurement; the node record stays).
- Mistgate's `memory.current` at 0 users is page cache, not private memory: 224 to 321 MiB in the first window against 56-58 MiB in the 200-user window five minutes later. The kernel charges the group for the file reads of the setup (the binary is now 112 MB); it is reclaimable and does not count in anon. October's 17-29 MiB for the same cell came with a 62 MB binary. The cold-cache pass of October (drop the page cache before every start) was not repeated.
- The 429 count of the Mistgate subscription load below depends on the 60-per-hour link cap and is described there. Remnawave's p99 under that load was 4.1 to 11.7 s in this series (1.1 to 3.0 s in October); its requests per second ran from 132 to 243 between repetitions.

### Subscription load

50 concurrent clients, 60 s, the same User-Agent (`v2rayN/7.5.0`), 200 links, keep-alive on. Every panel returns one link per user, base64 in a text body of 152 to 360 bytes. Formats differ in what the link is (Mistgate Hysteria2, 3x-ui VLESS Reality, Remnawave and PasarGuard Shadowsocks), see the notes at the end.

| | Mistgate (as shipped) | 3x-ui | PasarGuard | Remnawave |
|:--|--:|--:|--:|--:|
| Requests per second, status 200 | 197 (limiter, see below) | 163 (159-165) | 306 (303-309) | 135 (132-243) |
| p50 / p95 / p99 latency (ms) | 4.7 / 6.6 / 7.9 | 273 / 470 / 1218 | 151 / 270 / 378 | 90 / 151 / 9478 |
| Non-200 responses | 99.5 % | 0 | 0 | 0 (0.01 % in one repetition) |
| Mean CPU (% of one vCPU) | 98 | 34 | 98 | 97 |

**Mistgate as shipped does not serve this load, by design.** Each subscription link may be fetched 60 times an hour; the 61st and later answer 429. In every repetition exactly 11,799 requests got 200 (60 per link and hour, minus one warm-up fetch per link and one sanity-check fetch before the load) and 2.5 to 2.6 million got 429. The 429 path is cheap (42,600 to 43,600 answers per second on one vCPU, 27,000 to 34,000 in October), so the "requests per second" of the first row is the speed of refusing, not of serving. It is not a result. The per-client-address bucket of the public listener (10 requests per second, burst 60) did not decide this run: each link had its own client address through `X-Forwarded-For` behind `--trusted-proxy`.

3x-ui uses 34 % of one vCPU at 163 requests per second: its limit is something other than CPU (in October it closed the connection after every response; not checked again).

### Supplementary: Mistgate with the limits switched off (modified builds, October, v0.1.32)

**Not repeated in November**: the two builds need a patched v0.1.32 source (the diff is in the repository), and nothing in v0.2.1 was changed to make them comparable (diff: [`mistgate-bench-variants.diff`](https://github.com/Mistgate/mistgate/blob/main/tools/bench/mistgate-bench-variants.diff)). The figures below are the October ones and say nothing about v0.2.1. They are not the shipped build; never quote them as Mistgate's result.

| | limits off, render cache on (`nolimit`) | limits off, render cache off (`nolimit-nocache`) |
|:--|--:|--:|
| What changed | per-link cap and per-address bucket off | the same, and the 10 s render cache of a link off |
| Requests per second, status 200 | 19,580 (19,331-19,614) | 1,630 (1,612-1,633) |
| p50 / p95 / p99 (ms) | 2.4 / 5.4 / 7.2 | 4.2 / 6.6 / 1,702 |
| Non-200 | 0 | 0 |
| Mean CPU | 100 % | 100 % |

With the cache off every request reads the database (several statements, each parsed again by SQLite); with the cache on, a link is read at most every 10 s. The profile of the uncached path is in [Profiling](method.md#profiling-mistgate-only). The 1.7 s p99 of the uncached path is a starvation of a small share of the requests (about 25 per second, constant over the run), not a pause: it is gone with `GOMAXPROCS=4` (p99 86 ms, same throughput).

*2 vCPU, 2 GB*

## Results: one server (2 vCPU, 2 GB, no swap), Hysteria2, 1000 users

What runs inside the 2 vCPU / 2 GB group for each panel:

| Panel | In the group |
|:--|:--|
| Mistgate | panel (native process) and `mistgate-node` (container) |
| 3x-ui | one container: x-ui, the Xray core, fail2ban |
| Remnawave | backend, Postgres, Valkey and `remnawave/node` (Xray core inside) |
| PasarGuard | panel container and `pasarguard/node` (Xray core inside) |

Every server has a self-signed certificate; the client does not verify it (identical for all). Congestion control is BBR on both sides, no bandwidth declared, no obfuscation. The clients are `hyload`, a small program built on the Hysteria 2 client library (`core/v2` v2.12.3); it runs outside the group, with no CPU limit, in a separate cgroup, and its CPU was 140-340 % of one vCPU of the 16 available, while the group was held at 200 % by its quota. Every core container (Mistgate's node, the Xray cores of the other three) runs with `GOMAXPROCS` equal to the group's vCPUs, which is what the Go runtime picks on a real server with that many vCPUs; without it a container sizes `GOMAXPROCS` by the host's 16 CPUs (see [After the fixes](method.md#after-the-fixes)).

Phases: A idle with 1000 users (60 s settle, 120 s window); B one tunnel with 1, 16 and 64 parallel downloads (30 s each) with a small request through the same tunnel every 100 ms; C 400 clients connected at once with a small request every 2 s (60 s); D "bad day" for 120 s (64 streams, a subscription storm of 300 requests per second over 1000 source addresses, and one user added and one removed per second through the admin API); E the panel (not the core) restarted 20 s into a 60 s run with 64 streams.

Measured on 24 November 2026: the first series with a quota only, phases A to E (A, C and E and the control-plane rows of D below), the second with the group pinned to two physical cores, phases B and D, a probe every 97 ms. Medians of 3 repetitions, brackets are minimum-maximum. "Private memory" is anon plus kernel memory of the whole group.

| | Mistgate | 3x-ui | Remnawave | PasarGuard |
|:--|--:|--:|--:|--:|
| **A** private memory, whole group (MiB) | 92 (90-93) | 81 (78-81) | 815 (700-864) | 312 (311-313) |
| A: memory.current (MiB) | 99 (97-100) | 89 (86-89) | 896 (781-946) | 329 (328-329) |
| A: CPU (% of one vCPU, of 200) | 0.21 | 0.55 | 3.53 | 0.29 |
| A: processes / containers | 2 / 1 | 3 / 1 | 36 / 4 | 3 / 2 |
| 1000 users created through the API (s) | 38 (38-50) | 18 (18-18) | 26 (25-29) | 40 (40-41) |
| **C** 400 clients: connected / handshake failures | 400 / 0 | 400 / 0 | 400 / 0 | 400 / 0 |
| C: handshake p95 (ms) / request p95 (ms) | 3 / 1.1 | 2 / 1.0 | 2 / 1.2 | 3 / 1.1 |
| C: CPU of the group (% of one vCPU) / private memory (MiB) | 15 / 149 | 14 / 142 | 18 / 685 | 15 / 378 |
| **D** streams dropped / tunnel reconnects | 0 / 0 | 512 (512-512) / 7 (5-7) | 0 / 0 | 0 / 0 |
| D: subscription storm served (requests/s of 300 offered), 200 only | 300 | 129 (126-129) | 299 | 78 (77-79) |
| D: subscription p95 (ms) | 1 | 575 (569-586) | 193 (192-196) | 1302 (1287-1331) |
| D: admin add user p95 / remove user p95 (ms) | 3 / 2 | 653 / 743 | 75 / 75 | 1750 / 1532 |
| D: admin list call p95 (ms) | 13 | 339 | 71 | 1207 |
| D: private memory (MiB) | 123 | 118 | 1159 (1147-1160) | 374 |
| **E** panel restart: admin answers again after (s) | 0.3 | 1.6 | 9.7 (9.6-10.8) | 7.1 (6.9-7.1) |
| E: seconds without tunnel traffic (of 60) / streams dropped | 0 / 0 | 2 / 128 | 0 / 0 | 5 / 128 |
| Core restarts when users change | no | yes | no | no |

Reading the table:

- Memory (A): 92 MiB for Mistgate's panel and node (panel 75 MiB, node agent 13 MiB) against 81, 312 and 815 MiB. In October Mistgate was 57 and 3x-ui 74; **3x-ui now holds 11 MiB less than Mistgate on one server** (x-ui 58 MiB, its Xray core 10, fail2ban 12). Remnawave is 36 processes in 4 containers (backend with three Node.js workers, Postgres, Valkey, the node); its idle memory ranged from 700 to 864 MiB between repetitions (not investigated).
- Creating users: the harness creates them one API call at a time and waits out `429` answers. Mistgate's admin API allows 30 requests per second with a burst of 200, so the first 200 users take a fraction of a second (0.3 s in the panel-only test) and the remaining 800 are paced by the limit. The 38 s (38 to 50 in the three repetitions) is mostly that pacing, not the cost of creating a user.
- Many clients (C): 400 simultaneous tunnels, no failures anywhere, 18 % of one vCPU or less. Not a differentiator at this size.
- Bad day (D): the tunnel carries 64 streams while 300 subscription requests per second arrive from 1000 addresses and one user is added and one removed per second. 3x-ui restarts its Xray core when users change (512 streams dropped in each repetition and the single client reconnected 5 to 7 times in 120 s); the other three add and remove users in the running core without dropping connections. 3x-ui serves the storm at 129 requests per second (it was offered 300) and takes 0.7 s per user change; PasarGuard serves 78 per second and takes 1.5-1.8 s; Remnawave serves 299 per second at a 193 ms p95 and its memory in D reaches 1159 MiB (three Node.js workers on the same two vCPU as the Xray core). Mistgate serves all 300 per second at a 1 ms p95 and changes a user in 2-3 ms.
- Restart (E): restarting the panel container of 3x-ui restarts its Xray (design: the core is a child of the panel process; 128 streams dropped, 2 seconds without traffic). Restarting PasarGuard's panel container also interrupted the tunnel (128 streams dropped, 5 seconds without traffic): the node's core is restarted when the panel comes back (observed, mechanism not investigated). Restarting Remnawave's backend left the tunnel untouched but the admin API took 9.6-10.8 s to answer again. Mistgate's panel restarts in 0.3 s and its node keeps serving.
- The group is held at its quota in D (178-196 % of one vCPU for all four), so the control-plane rows compare how much of a saturated box each panel still has for its own work.

### The tunnel: phases B and D

The tunnel rows are published this time: the machine was quiet, and in both series the three repetitions of one panel are within 10 % of each other in every throughput cell (most within 5 %). Throughput is the download through one Hysteria2 tunnel to the sink on the bridge; the group is at 178-196 % of its 200 % quota in every run, so what is compared is the work the two vCPU can do. Medians of 3 repetitions, brackets are minimum-maximum.

| Gbit/s | Mistgate | 3x-ui | Remnawave | PasarGuard |
|:--|--:|--:|--:|--:|
| **Quota only.** B: 1 stream | 5.68 (5.50-5.88) | 3.99 (3.94-4.01) | 3.69 (3.54-3.70) | 3.91 (3.75-3.92) |
| B: 16 streams | 6.06 (5.77-6.08) | 5.73 (5.68-5.76) | 5.57 (5.44-5.57) | 5.72 (5.63-5.86) |
| B: 64 streams | 5.94 (5.43-6.01) | 5.78 (5.72-5.79) | 5.48 (5.45-5.58) | 5.71 (5.55-5.72) |
| D: 64 streams on the bad day | 5.15 (5.13-5.18) | 3.75 (3.66-3.76) | 1.67 (1.64-1.71) | 2.98 (2.93-3.01) |
| D against B64 | -13 % | -35 % | -70 % | -47 % |
| **Two physical cores, clients elsewhere.** B: 1 stream | 5.63 (5.26-5.67) | 3.83 (3.81-3.95) | 3.73 (3.66-3.85) | 3.90 (3.89-3.96) |
| B: 16 streams | 6.14 (6.10-6.20) | 5.65 (5.56-5.67) | 5.57 (5.44-5.57) | 5.70 (5.70-5.76) |
| B: 64 streams | 5.98 (5.93-6.01) | 5.76 (5.73-5.78) | 5.53 (5.47-5.54) | 5.77 (5.63-5.87) |
| D: 64 streams on the bad day | 5.31 (5.23-5.32) | 3.82 (3.79-3.85) | 2.60 (2.59-2.63) | 3.50 (3.47-3.51) |
| D against B64 | -11 % | -34 % | -53 % | -39 % |

What the table says, and what it does not:

- **One stream: Mistgate carries about 5.7 Gbit/s, the others 3.7 to 4.0.** The same gap, 42-54 %, shows in both series and in every repetition. With 16 and 64 streams all four reach 5.5 to 6.1 Gbit/s and Mistgate is 3 to 10 % ahead: the two vCPU are used up (the group sits at 184-194 %), and the clients too (330-340 % of a CPU), so the ceiling is the CPU, not a panel. Mistgate's node in October ran the same engine, and its profile showed 52 % of its CPU in UDP `sendmsg` and `recvmsg` with GSO in use; the November run does not explain the one-stream gap and no cause is claimed.
- **On the bad day Mistgate keeps 87-89 % of its speed, 3x-ui 65-66 %, PasarGuard 53-61 %, Remnawave 30-47 %.** The order is the same in both series. What eats the rest is the control plane that shares the two vCPU with the core: 3x-ui restarts Xray on every user change (the tunnel reconnects), Remnawave's Node.js workers and PasarGuard's Python process take CPU from the Xray core. The pinned series gave PasarGuard and Remnawave more (3.50 against 2.98, 2.60 against 1.67): with the group on two cores the threads that are not part of the core queue differently.
- **Small request through the loaded tunnel, p95.** Phase B, medians in ms, quota only: Mistgate 2.0 / 2.9 / 3.3 at 1 / 16 / 64 streams; the other three 1.2-1.3 / 2.0-2.2 / 2.4-2.5; pinned series: Mistgate 1.9 / 2.6 / 2.9, the others 1.1-1.2 / 1.7-2.0 / 2.2-2.8. **Mistgate is above the others by 0.6-0.9 ms at 1 and 16 streams and by 0.1-0.9 ms at 64, in both series**; everybody is between 1 and 3.6 ms, far from the 29 ms of the October first series, which was a harness fault (see [After the fixes](method.md#after-the-fixes)). The relative spread of several cells is above 15 % (the others' cells move by 0.1-0.7 ms), so read it as "about 1-3 ms for all, Mistgate slightly higher", not as a ranking.
- **Not published: the small request in phase D** (its p95 differs by 19-50 % between the repetitions of three of the four panels in each series) and the throughput of phase E.

### Cheapest server: 1 vCPU, 1 GB RAM, no swap (one repetition)

Same phases A, B, D and E, group limited to `CPUQuota=100%` and `MemoryMax=1G`, `GOMAXPROCS=1` in the cores, run on 24 November 2026 on the quiet machine. One repetition per panel only, so the spread is unknown; for that reason the tunnel rows of B and D (throughput, the small request through the tunnel) are not published here.

| | Mistgate | 3x-ui | Remnawave | PasarGuard |
|:--|--:|--:|--:|--:|
| A private memory (MiB) | 109 | 86 | 850 | 317 |
| D: streams dropped | 0 | 512 | 256 | 0 |
| D: storm served (requests/s of 300) / non-200 | 300 / 0 % | 109 / 0 % | 100 / 45.4 % | 55 / 0 % |
| D: subscription p95 (ms) | 8 | 680 | 404 | 1805 |
| D: admin add user p95 (ms) | 19 | 703 | 310 | 2497 |
| E: admin answers again after (s) | 0.5 | 1.5 | 13.1 | 7.7 |
| E: seconds without tunnel traffic / streams dropped | 0 / 0 | 2 / 128 | 2 / 128 | 5 / 128 |

Remnawave runs out of memory on a 1 GB server during D: the kernel killed `rw-api` eight times, `rw-processor` five times and `rw-scheduler` once (OOM kill, cgroup `bench-box.slice`, counted in the kernel log since the WSL instance started, where nothing else was killed), 45.4 % of the subscription requests failed with refused or reset connections and 44 admin calls failed; its tunnel also dropped 256 streams in D and 128 in E, where on 2 vCPU / 2 GB it dropped none (cause not investigated). At rest it already uses 850 MiB. It was not given more memory.

Mistgate's idle memory on this server, 109 MiB, is higher than its 92 MiB on the 2 vCPU server (October: 73 and 57). In October the difference was in the node agent, which runs in the same measured group; it was not looked at again. The group's memory also rises for the first minutes after the 1000 users are created, so the idle figure depends on where the window falls: this run settled for 30 s, the 2 vCPU runs for 60 s.

## Next

- [Method and profiling](method.md): how it was measured
- [Benchmarks](../benchmarks.md): the summary and the caveats
- [Comparison with other panels](../comparison.md): features, not numbers

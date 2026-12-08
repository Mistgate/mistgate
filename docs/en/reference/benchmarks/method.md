---
title: "Method and profiling"
description: "The profiling of Mistgate, the method of the measurements and the engine benchmark suite."
meta:
  Profiling: "Mistgate only"
  Repetitions: "three"
---

*Mistgate only*

## Profiling (Mistgate only)

**October, v0.1.32 and v0.1.33; not repeated in November.** A separate pass with `net/http/pprof` builds (added with `go build -overlay`, the repository is untouched), CPU profiles of 25-30 s, heap/allocs/goroutine/mutex/block profiles and `GODEBUG=gctrace=1`, for the idle panel, the subscription hammer (as shipped, and with limits and cache off), and the one-server phases B64, C and D for the panel and the node. These runs do not feed the numbers above. The full analysis is in [`results/profiling-summary.txt`](https://github.com/Mistgate/mistgate/blob/main/tools/bench/results/profiling-summary.txt); the raw profiles are not published. What it found:

- **The 429 path is already cheap.** About 37 µs of CPU per refused request, 49 % of it in socket system calls. It allocates 3.2 KB per request; 41 % of that is the standard library parsing the request, 19 % two copies of the request made by the panel's own middleware (`withStart`, `WithClientIP`), 25 % response header maps. Anon memory during the refusing was flat at 27 MiB (20 MiB before). The 79 MiB seen at the start of each run comes from hashing the owner password with argon2id (64 MiB) once, not from refusing requests.
- **A subscription render costs 51 µs of CPU from the cache and 614 µs without it** (62 KB and about 900 objects allocated). Half of the uncached CPU is SQLite parsing and planning the same statements again for every request (`sqlite3_prepare_v2`, 49.8 %); 16 % of the allocation is `strings.ToUpper` applied to whole SQL strings to test for a `SELECT` prefix.
- **The 1.7 s p99 of the uncached path is starvation, not a pause.** About 25 requests per second wait over 500 ms, every second of the run. With `GOMAXPROCS=4` the slow requests disappear (p99 86 ms, same throughput). The reader pool has 4 connections and `database/sql` hands a freed connection to a random waiter.
- **Node:** 52 % of CPU is UDP `sendmsg`/`recvmsg` (GSO is in use), 5 % AES-GCM, 19 % QUIC packet building. The hot allocation (37 %) and a contended mutex (`QStream.Write`) are in `apernet/quic-go` and the Hysteria core.
- **GC:** 2-6 collections per second, longest stop-the-world 0.26 ms when the group runs alone on its CPU and 46-49 ms when it is held at its quota in the one-server test.

### After the fixes

The tables of this section are from October (v0.1.32 and v0.1.33, as the column titles say) and were not repeated in November, apart from the tunnel paragraph at its end.

Three changes made from these findings are in v0.1.33 (and the fourth one below, too):

- **Store reads** (`perf(store)`): statements are prepared once per connection and reused, readers are admitted to the 4-connection pool in arrival order, both pools keep all their connections open, and the `SELECT` check no longer upper-cases whole queries.
- **Public requests** (`perf(http)`): one request context instead of two copies, constant response headers from shared slices, no `strings.NewReplacer` per call, pooled gzip writers for Mihomo subscriptions.
- **User changes and passwords** (`perf(fleet,auth)`): the per-node credential digest reuses one buffer per inbound (about 5 times fewer allocations per change at 1000 users; still one pass over all users), and only one argon2id hash runs at a time, so parallel sign-ins no longer stack 64 MiB each.

Measured again on the same machine on 10 October with the same scripts. The machine was 5-25 % slower that day than during the main series, so v0.1.32 was measured again next to the new build (n=1) and the comparison is against that control:

| Mistgate, panel only (1 vCPU, 1 GB) | v0.1.32, main series | v0.1.32, control | after the fixes (n=3) |
|:--|--:|--:|--:|
| Uncached subscription, requests per second (modified build, limits and cache off) | 1,630 | 1,296 | 3,034 (3,022-3,038) |
| Uncached subscription, p50 / p95 / p99 | 4.2 ms / 6.6 ms / 1.70 s | 5.1 ms / 8.4 ms / 2.14 s | 2.1 ms / 4.1 ms / 0.92 s |
| Render cache on, requests per second (modified build) | 19,580 | 13,481 | 15,416 (n=1) |
| Refused (429) answers per second, shipped build | 33,700 | 25,305 | 25,691 (n=1) |
| Idle private memory, 200 users (MiB) | 20 | 20 | 21 |

| Mistgate, one server (2 vCPU, 2 GB) | v0.1.32, main series | v0.1.32, control | after the first three fixes (n=3) | v0.1.33, corrected harness (n=3, 12 October) |
|:--|--:|--:|--:|--:|
| D: subscription p95 during the storm (ms) | 30 | 27 | 20 (20-20) | 1 (1-1) |
| D: admin add / remove user p95 (ms) | 25 / 16 | 39 / 32 | 32 / 30 | 4 / 3 |
| A: private memory (MiB) | 57 | 57 | 57 | 57 (56-58) |

The first three columns were measured with the harness that left Go inside the containers to size `GOMAXPROCS` by the host's CPUs (see below), the last one with the corrected harness and the fourth fix, so the step from 20 ms to 1 ms is the sum of both changes and was not separated. The other three panels moved little between the two series (for example the storm p95 of 3x-ui 969 ms before, 792 ms now; PasarGuard 1619 and 1814 ms), so the harness change does not explain the difference between panels. The throughput row of this table is dropped: it was taken with the old harness.

The uncached path is about twice as fast and its p99 halves, but the tail is not gone (0.92 s, not the hoped-for 0.1 s; see below). The storm in D is served with a 25-30 % lower p95. Everything else (the 429 path, memory, restart) is unchanged within the spread, as expected: the fixes did not touch it.

The remaining tail had another cause. A `database/sql` transaction starts a goroutine per transaction and per query, and the SQLite driver one per statement, to watch a cancellable context: about 25 per subscription fetch. On one CPU that overflowed the Go scheduler's local run queue into the global one, which a busy processor drains once in 61 rounds, so a connection whose HTTP read goroutine landed there waited up to a second. A fourth change (`perf(store)`, read batches on their own connections without context watchers) removes them. Same machine, same session, uncached variant, 3 repetitions:

| Mistgate, panel only (1 vCPU, 1 GB) | main before the change (control) | with the change |
|:--|--:|--:|
| Uncached subscription, requests per second | 4,066 | 4,580 |
| p50 / p95 / p99 | 1.6 / 3.1 / 682 ms | 11.0 / 20.8 / 23.5 ms |
| Slowest request | 780 ms | 32 ms |

The machine was faster that day, so compare the columns with each other, not with the tables above. The higher p50 is the fair share of 50 clients that never pause on a saturated server (50 / 4,580 per second = 10.9 ms); before, a few stalled clients left the others an idle server.

The small-request latency inside a loaded tunnel (phase B: 29 ms at p95 in two of three repetitions, 2.3 ms in the third; 67 ms on 1 vCPU) turned out to come from the test setup, not from the node. The quota of the one-server group is set on the systemd slice, and a container with its own cgroup namespace does not see it, so the node's Go runtime sized `GOMAXPROCS` by the host's CPUs, used up the 2-CPU quota about 80 ms into every 100 ms period and stood still for the rest of it (19 % of the time in a runtime trace). A probe every 100 ms always met the same phase of that period, either beside the pause or in it, hence the two levels. With `GOMAXPROCS` equal to the group's vCPUs, which is what the runtime picks on a real server, the node never stalls. Same binary and session, 64 streams, a probe every 97 ms so the phase drifts: p95 14.7-18.2 ms before, 3.3-3.6 ms after, and 4.2 Gbit/s became 5.4. The harness in `tools/bench` now gives every core container (Mistgate's node and the Xray cores of the other panels) `GOMAXPROCS` = vCPUs. The October re-run on v0.1.33 with this harness was disturbed by other load on the machine (one panel's 64-stream result swung between 1.5 and 4.2 Gbit/s from one repetition to the next, and the slow repetitions are the ones where the load generator got 177-185 % of a CPU instead of 320 %), so its tunnel rows were withdrawn. The November run on a quiet machine settles it: the small request of Mistgate is 1.9-3.3 ms at p95 in phase B, 0.6-0.9 ms above the others, not 29 ms, and the repetitions agree (see [The tunnel: phases B and D](results.md#the-tunnel-phases-b-and-d)).

Open work:

1. Measure the whole protocol of this page again on the next release (the fixes of the main branch are not in v0.2.1); explain the 6.4 MiB by which the one-server growth on this page exceeds the growth in the analysis (the node runs in a container here, natively there); fold the 145 migrations into a shorter chain, which is most of the slower cold start. See [Where the growth between v0.1.32 and v0.2.1 comes from](results.md#where-the-growth-between-v0132-and-v021-comes-from).
2. Measure the uncached subscription path and the supplementary builds again on v0.2.1, and the cold-cache pass.
3. Look at the one-stream gap of the tunnel (5.7 Gbit/s against 3.7-4.0): it is in Mistgate's favour, but no cause has been found.

*How it was measured*

## Method

### Machine

AMD Ryzen 7 7800X3D (8 cores, 16 threads), 15.5 GB RAM, Windows 11 host, WSL2 with Ubuntu 24.04.4, Linux 6.6.87.2-microsoft-standard-WSL2, Docker 29.4.1 with Compose v5.1.3, systemd cgroup driver, cgroup v2. The November runs were made on 24 November 2026 on a computer with nothing else running: the Windows side was 1-8 % busy before the series, and three unrelated containers sat idle in the same WSL instance. The one-minute load average at the start of each repetition (field `background` in the raw JSON) was 0.1-2.2 in the panel-only series and 2.1-6.0 in the one-server series; those are the teardown of the previous repetition, not other work, and every tunnel run also records how busy the whole machine was (22-33 % of its 16 threads in phase B, which is the group and the clients). The harness, the binaries and the panels' data were on the WSL ext4 disk, as in October (the results went to the Windows drive); a 9p mount would have changed start times and SQLite. The load generator and the sink ran in the same WSL instance, outside the limited cgroups.

### Limits

- Panel host: one systemd slice `bench-panel.slice` with `CPUQuota=100%`, `MemoryMax=1G`, `MemorySwapMax=0`, and pinned to one host CPU (`AllowedCPUs=15`, set at runtime with `systemctl set-property` before the series; the load generator was not in the slice and not pinned). Docker containers are created with `cgroup_parent: bench-panel.slice` and Mistgate is started with `systemd-run --slice=bench-panel.slice`, so every process of one panel (all containers of Remnawave included) shares the one budget. The slice is stopped and started before every repetition so that `memory.peak` starts from zero.
- One server: `bench-box.slice`, `CPUQuota=200%`, `MemoryMax=2G`, `MemorySwapMax=0`; for the cheapest-server repeat 100 % and 1G. Every core container (Mistgate's node, the Xray cores of the other panels) gets `GOMAXPROCS` equal to the vCPUs of the slice, because a container does not see the slice's quota and would otherwise size it by the host's 16 CPUs (see [After the fixes](#after-the-fixes)).
- Panel only: the slice is pinned to one host CPU (`AllowedCPUs=15`, set at runtime with `systemctl set-property` before the series), as in October. It is closer to a one-vCPU server than a quota alone (a quota lets a multi-threaded runtime burst on several host CPUs, then throttles it). In October one repetition without the pin was run for comparison (v0.1.32; not repeated):

| Panel-only, 1 repetition | pinned + quota (the October series) | quota only |
|:--|--:|--:|
| Mistgate: anon idle 200 users (MiB) / 429 answers per second | 20 / 33,700 | 24 / 15,750 (p99 77 ms against 7.4) |
| 3x-ui: 200 responses per second / p50 (ms) | 148 / 296 | 162 / 278 |
| PasarGuard: 200 responses per second / p50 (ms) | 274 / 166 | 102 / 467 |
| Remnawave: 200 responses per second / failed requests | 271 / 0 | 251 / 75 % (a worker was killed by the 1 GB limit, `oom_kill` 1) |
| Remnawave: anon during the load (MiB) | 870 | 786 |

  Idle memory, disk, start time and the 3x-ui numbers do not depend on the pin. PasarGuard and Remnawave do, under load: with a quota only, their threads spread over many host CPUs and are throttled by the quota. A real one-vCPU virtual machine behaves like the pinned case.
- One server: two series. The first used a quota only (`CPUQuota=200%`, not pinned), phases A to E. The second pinned the group to two physical cores and the clients to the others: `AllowedCPUs=0,1,8,9` (threads 0 and 8 are one core, 1 and 9 the next, as `lscpu -e` shows in WSL), `CPUQuota=200%`, `GOMAXPROCS=2`, the clients and the sink on CPUs 2-7 and 10-15, phases B and D, a probe every 97 ms so that its phase drifts against the 100 ms CFS period. WSL's CPU topology is virtual, see [What the numbers do not tell you](../benchmarks.md#what-the-numbers-do-not-tell-you).

### Measurements

- Memory and CPU: the cgroup files of the slice sampled once a second (`memory.current`, `memory.stat` anon/file/kernel, `cpu.stat`, `pids`). Idle figures: mean of the last 30 s of a 5-minute idle (memory) and the whole idle window (CPU). Peaks are the largest 1 Hz sample inside the window, and the kernel's `memory.peak` of the slice.
- Disk: sum of the `docker images` sizes of the images used (unpacked), or the size of the binary; data directory size after install and after 200 users.
- Cold start: from the start command (`docker compose up -d` or `systemd-run`) to the first HTTP 200 on the main port (Remnawave: `/api/auth/status`, which reads the database).
- Users: created one by one through each panel's documented API (Mistgate Connect-JSON with an owner session, 3x-ui `/panel/api/clients/add`, Remnawave `/api/users`, PasarGuard `/api/user`). Mistgate and the others were given the same invented names `user1` to `user200` (1000 in the one-server test).
- Load: `loadgen` (Go, standard library), 50 workers, round-robin over the links, one warm-up pass, 60 s, latency of 200 responses only; every other status is counted as an error.
- Order: the panel-only series ran the panels in rotation, three times each; the one-server series shuffled the order in every repetition (seeded by the repetition number). The data was wiped before each repetition.

### What was set up for each panel, and where it differs from the project's own instructions

- Mistgate: built from the v0.2.1 tag with the project's reproducible build (`release build`), without a release key, so it cannot update itself or install signed node bundles. Started with `serve --listen 127.0.0.1:18080 --trusted-proxy 127.0.0.1 --agent-listen <bridge address>`. A node agent had to connect once (in a container on an isolated network) because a link carries no server line until a node is active; the container is removed before measuring.
- 3x-ui: the published image instead of the compose file's `build:`; ports bound to 127.0.0.1; the first panel user, which since v3.10 is generated at random and printed once to the container log (October: `admin/admin`); one VLESS Reality inbound.
- Remnawave: the official compose file with the backend image pinned from `:3` to `3.4.11` (node 3.4.6); `X-Forwarded-For` and `X-Forwarded-Proto: https` sent on every request (the backend refuses requests that did not pass a TLS proxy); API token created from the dashboard session (`x-remnawave-client-type: browser`); the default config profile (one Shadowsocks inbound) and the default squad; one host.
- PasarGuard: the project's default compose file (host networking), image pinned to v5.6.0 (node v0.5.7), `UVICORN_HOST=127.0.0.1`; default core config (one Shadowsocks inbound); one host and one group; owner created with the temporary key from `pasarguard-cli generate-temp-key`.
- Nothing was tuned. TLS is not used on any panel (plain HTTP on loopback), although a real installation puts a TLS proxy in front.

### Reproduce

The scripts, compose files, the diff of the modified builds, the load generators and the aggregated results are in [`tools/bench`](https://github.com/Mistgate/mistgate/tree/main/tools/bench) in the repository, with a README: `py/bench.py` (panel only), `py/onebox.py` (one server), `py/profile_run.py` (profiling), `py/aggregate*.py`, `loadgen/`, `hyload/`, `compose/`, `profiling/` (the pprof overlay) and `results/` (tables and per-repetition CSVs). The raw JSON and the 1 Hz samples are not published. The harness creates and removes Docker images and systemd slices: run it on a test machine and read the README first.

*Separately*

## Engine benchmark suite

The tables above compare panels. This suite measures the engines inside the node (Hysteria2, VLESS and AmneziaWG) against their own earlier numbers, so a change that makes one of them slower is seen before a release. It is a regression check, not a comparison with other products.

**What it measures.** For each engine, between two network namespaces joined by a veth pair, with a third namespace as the "internet" behind the node:

- throughput of 1 and of 8 parallel streams (Mbit/s, download through the tunnel);
- CPU seconds per gigabyte the engine process used while it moved both phases (`/proc` user plus system time);
- p50 and p99 latency of a small request (64 bytes, every 20 ms) while the 8 streams load the link;
- the engine process's peak resident memory (`VmHWM`);
- handshakes per second: new Hysteria2 sessions (QUIC handshake plus authentication), new VLESS REALITY connections (each one a REALITY handshake and a VLESS session, no multiplexing), and for AmneziaWG a re-handshake of one peer with one ping, paced at WireGuard's own limit of one initiation per 20 ms, so it tops out near 30 and mainly shows that each one succeeds.

The engines are the real ones from this repository, started as the node starts them: Hysteria2 (self-signed certificate, pinned by the client), VLESS with REALITY over TCP (Vision) and over XHTTP, and AmneziaWG on the userspace backend with a real amneziawg-go client. The clients are the real client libraries (the Hysteria client, an in-process Xray client). The engine runs in its own process, so its CPU and memory are its own.

**Network variants.** `clean` (no shaping), `rtt50-loss1` (25 ms and 0.5 % each way on the client link: a 50 ms round trip with about 1 % lost) and `mtu1280` (the client link at an MTU of 1280). An engine that cannot carry traffic at all over a variant has no case for it: Hysteria2 over a 1280-byte link is skipped, because QUIC sends 1280-byte datagrams with the don't-fragment flag and the link drops them.

**Run it.** It needs Linux, root, `ip` (iproute2), `tc` for the netem variants, `nft` for AmneziaWG and Go, and it changes network state, so use WSL or a throwaway machine, never a fleet host. Every namespace is named `mg3-awg-b-*`; the host's own interfaces, routes and nft tables are not touched.

```sh
scripts/bench.sh                                  # all engines and variants; from Windows it runs itself in WSL as root
scripts/bench.sh --engines hysteria2,awg --variants clean --seconds 6
scripts/bench.sh --repeat 3 --update              # make a new baseline from the median of three runs
MISTGATE_BENCH=1 go test -tags bench ./internal/node/bench/ -run '^TestBench$' -count=1 -v -timeout 0   # as root on Linux, the same thing
```

Without `MISTGATE_BENCH=1`, without root, or without network namespaces the test skips with a message; without `tc` the netem variants are skipped, without `nft` AmneziaWG is. The report is JSON (`bench-report.json`, or `--out`): one object per `<engine>/<variant>`.

**The baseline.** `internal/node/bench/baseline.json` holds the numbers of a reference run, with the kernel, CPU count and Go version it was taken on. A run is compared with it metric by metric and **fails when a metric is more than 15 % worse** (lower throughput and handshakes, higher CPU per gigabyte, latency and memory). The threshold is `--threshold` (or `MISTGATE_BENCH_THRESHOLD`: `15`, `15%` or `0.15`). A change smaller than a minimum amount does not count however large it is in percent (5 Mbit/s, 0.3 CPU seconds per GB, 2 ms at p50 and 5 ms at p99, 8 MB, 2 handshakes per second), a case with no baseline is only noted, and so is a baseline case that was not run. Absolute numbers depend on the machine: a baseline taken on one machine says little about another. Make it on the machine that will check it, from the median of three runs (`--repeat 3 --update`), and read a failure on a shared machine as "measure again on a quiet one" before reading it as a regression.

**Behind the shared-port front.** `vless-tcp-front` and `vless-xhttp-front` are the same engines with their port shared by the agent's front (see [One 443 for everyone](../../guide/shared-port.md)): the engine takes its connections from the front's route instead of from a socket of its own. Each is held to the direct case of the same run, at the same threshold (15 % by default, with the same minimum amounts), whatever the baseline says, and a case in which the front handed the engine no connection fails. `MISTGATE_BENCH_LOOPBACK=1` runs the `clean` variant without namespaces and without root, on 127.0.0.1 to 127.0.0.3: its figures say how the front compares with the direct case on that machine, and are not comparable with the baseline's.

The GitHub workflow `bench` (**Actions → bench → Run workflow**) runs the same thing on a hosted runner. It starts by hand only, never on a pull request or a schedule.

**The reference run** (WSL2, kernel 6.6, 16 threads, the median of three runs of 4 s per phase; in-memory veth links, so the clean throughput is far above any real link and measures the engine's CPU, not a network):

| Case | 1 stream, Mbit/s | 8 streams, Mbit/s | CPU s per GB | p50 ms | p99 ms | RSS MB | Handshakes per s |
|---|--:|--:|--:|--:|--:|--:|--:|
| `awg/clean` | 4683 | 4307 | 4.8 | 9.1 | 37.2 | 394 | 32.8 |
| `awg/mtu1280` | 4926 | 3607 | 4.6 | 7.7 | 34.1 | 362 | 33.6 |
| `awg/rtt50-loss1` | 307 | 1785 | 8.0 | 59.7 | 102.8 | 351 | 3.9 |
| `hysteria2/clean` | 1753 | 2137 | 7.2 | 1.6 | 16.9 | 33 | 721.5 |
| `hysteria2/rtt50-loss1` | 612 | 1365 | 5.1 | 81.9 | 134.7 | 83 | 36.9 |
| `vless-tcp/clean` | 2894 | 16985 | 2.4 | 7.5 | 36.5 | 32 | 1106.8 |
| `vless-tcp/mtu1280` | 3454 | 17214 | 2.2 | 8.1 | 27.3 | 32 | 1092.8 |
| `vless-tcp/rtt50-loss1` | 370 | 2778 | 1.8 | 50.8 | 90.7 | 30 | 24.0 |
| `vless-xhttp/clean` | 931 | 1031 | 13.9 | 1.3 | 6.1 | 33 | 2633.3 |
| `vless-xhttp/mtu1280` | 711 | 869 | 16.3 | 9.1 | 105.9 | 33 | 1042.3 |
| `vless-xhttp/rtt50-loss1` | 255 | 347 | 7.5 | 116.9 | 184.0 | 31 | 69.3 |

CPU per gigabyte is the node process's own time, and the figures are for one 4-second phase on one machine: use them to see a change, not to rank the protocols. AmneziaWG ran on its userspace backend, whose process holds hundreds of megabytes of packet buffers; a kernel backend does its work outside the process, so its CPU and memory do not show in these two columns.

## Next

- [Results](results.md): the tables of the measurements
- [Benchmarks](../benchmarks.md): the summary and the caveats
- [Architecture](../architecture.md): what the parts are

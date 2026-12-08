---
title: "Benchmarks"
description: "Memory, CPU, disk, start time and subscription load of Mistgate, 3x-ui, Remnawave and PasarGuard on the same small server, with the method, versions and limits."
meta:
  Measured: "24 November 2026"
  Mistgate: "v0.2.1"
  Numbers: "medians of three repetitions"
---

*The main thing*

## Summary

- **Memory.** Alone on a 1 vCPU / 1 GB panel host, with 0 to 200 users, the Mistgate panel holds 39-44 MiB of private memory, 3x-ui 73-76, PasarGuard 273-277 and Remnawave 436-464. Mistgate is still the smallest, but it is 23 MiB heavier than in October (16-20) and its lead over 3x-ui shrank from 3.7 to 1.8 times. With the VPN core and the database on one server the first two change places: 92 MiB for Mistgate, 81 for 3x-ui, 312 for PasarGuard and 815 for Remnawave (October: 57, 74, 297, 761). The panel binary grew from 62 to 112 MB.
- **Users and restarts do not touch the tunnel.** Adding and removing users and restarting the panel under a running Hysteria2 tunnel dropped no connection in Mistgate or in Remnawave. 3x-ui restarts its Xray core when users change (512 streams dropped on the bad day) and when its container restarts (128); PasarGuard dropped 128 streams when its panel container restarted.
- **Tunnel speed is measured this time, on a quiet machine, with and without the core pinned to two physical cores.** With 16 and 64 parallel downloads all four panels reach 5.5 to 6.1 Gbit/s on the 2 vCPU box and Mistgate is 3 to 10 % ahead; with one stream Mistgate carries 5.7 Gbit/s against 3.7 to 4.0 for the others. On the bad day (64 streams while 300 subscription requests per second and one user change per second hit the panel) the tunnel keeps 87-89 % of its speed with Mistgate, 65-66 % with 3x-ui, 53-61 % with PasarGuard and 30-47 % with Remnawave. The repetitions of one panel are within 10 % of each other in every throughput cell, so the numbers are published (see [The tunnel: phases B and D](benchmarks/results.md#the-tunnel-phases-b-and-d)).
- **Weak spots of Mistgate.** The growth in memory and disk above; where it comes from, and what is already fixed in the main branch, is in [its own section](benchmarks/results.md#where-the-growth-between-v0132-and-v021-comes-from). A small request inside a loaded tunnel waits 0.6-0.9 ms longer at p95 than with the others (1.9-3.3 ms against 1.1-2.8; the 29 ms of October was a fault of the test setup, see [After the fixes](benchmarks/method.md#after-the-fixes)). Cold start doubled (0.33 to 0.66 s; still the fastest). Creating 1000 users through the API took 38 s, twice the 18 s of 3x-ui (Remnawave 26, PasarGuard 40), mostly because of the admin API rate limit (see the note under the one-server table). The uncached subscription path, which was slow in October, was not measured again on v0.2.1.
- **Subscription throughput of the shipped build is not measured:** it allows 60 fetches per link and hour, so the load test only measured how fast it refuses.
- One desktop CPU, one WSL2 machine, three repetitions: read [What the numbers do not tell you](#what-the-numbers-do-not-tell-you) before quoting any figure.

All tables of this page were measured on 24 November 2026 with the latest stable release of each panel (Mistgate v0.2.1, 3x-ui v3.11.0, Remnawave 3.4.11, PasarGuard v5.6.0); the sections that were not repeated say so and give their October date. Numbers are medians of 3 repetitions with the minimum and maximum in brackets, unless a cell says n=1. Everything ran on one desktop machine inside WSL2. The scripts, compose files and aggregated results are in [`tools/bench`](https://github.com/Mistgate/mistgate/tree/main/tools/bench) in the repository.

*Lineup*

## What was measured

Four panels, each installed as its own documentation describes, with its defaults. Each is the latest stable release of its project on 24 November 2026; the last column is the version of the October run.

| Panel | Version | How it was installed | Database | Processes in the measured group | October |
|:--|:--|:--|:--|:--|:--|
| Mistgate | v0.2.1 (built from the tag, no release key) | one static binary, `mistgate setup`, `mistgate serve` | SQLite | 1 | v0.1.32 (panel only), v0.1.33 (one server) |
| 3x-ui | v3.11.0 (Xray 26.10.21) | published image `ghcr.io/mhsanaei/3x-ui:v3.11.0`, project compose file | SQLite | 3: x-ui, the Xray core it supervises, fail2ban | v3.9.0 |
| Remnawave | panel 3.4.11, node 3.4.6 | official `docker-compose-prod.yml` (backend, Postgres 18.4, Valkey 9), image pinned | PostgreSQL | 21 to 23 in 3 containers | 3.4.5, node 3.4.2 |
| PasarGuard | v5.6.0, node v0.5.7 | the project's default (SQLite) compose file | SQLite | 1 (Python) | v5.4.1, node v0.5.4 |

Two scenarios:

1. **Panel only**: a small panel host, 1 vCPU and 1 GB RAM with no swap, no VPN traffic. Idle memory and CPU, disk, start time, creating 200 users through the API, and a subscription load (50 clients, 60 s, 200 users).
2. **One server**: panel, VPN core (or node) and the panel's database all on one box of 2 vCPU and 2 GB RAM with no swap, 1000 users, Hysteria2 for every panel. Run twice: with a CPU quota only (phases A to E), and with the box pinned to two physical cores and the clients on the others (phases B and D, the open work of the October page).

*Caveats*

## What the numbers do not tell you

- One desktop CPU, one WSL2 VM, three repetitions. Spreads are small in every table (the largest are Remnawave's idle memory on one server, 700 to 864 MiB, and its p99 under the subscription load), but a different CPU, kernel or filesystem will move absolute values. In November nothing else ran on the machine; in October other work did, and the tunnel rows of that series were withdrawn.
- **WSL2's CPU topology is virtual.** `lscpu -e` shows 16 threads, with n and n+8 as the two threads of one core, and the pinned series uses threads 0, 1, 8 and 9 on that basis. Hyper-V decides which host threads run the guest's CPUs and Windows can move them, so "two dedicated physical cores" means two cores as the guest sees them with nothing else of the guest on them, not a promise about the silicon. That the pinned and the quota-only series agree on phase B and on the order in phase D suggests the effect is small; it does not prove it is zero.
- The load is a closed loop with 50 clients: it shows the cost of a request, not the number of users a panel can serve. A real client fetches a subscription every few hours.
- The panels do different work per request and serve different links (Hysteria2, VLESS Reality, Shadowsocks). Remnawave and PasarGuard render a Shadowsocks line from a stored password; 3x-ui renders a VLESS Reality line; Mistgate renders a Hysteria2 line with a pinned certificate.
- Mistgate answers subscription requests from a 10 s cache of the user's data; the others do not (or do not say so). The cache-off variant above shows the effect.
- Databases differ: Remnawave needs PostgreSQL, the rest use SQLite. PasarGuard also supports PostgreSQL and MySQL; only its default was measured.
- Mistgate was measured with a node record whose agent is gone; the others with no node. The one-server test is the comparison that includes the core.
- Page cache is charged unevenly between panels and between windows: in October Mistgate's binary was copied by another cgroup and its file cache was small; in November the first window after setup held 224-321 MiB of it (the 112 MB binary and the files read during setup), while the other panels read their files under the group. This is why anon is the headline. The cold-cache pass of October (page cache dropped before every start) was not repeated.
- Not measured: VPN data-plane speed beyond Hysteria2 on loopback-like links (the sink and the clients are on the same machine, no network), other protocols, the admin web interface, Telegram bots, upgrade and backup, many nodes, high-latency or lossy paths, TLS in front of the panel, and anything over a week.

*Where to go*

## Parts of the page

- [Results](benchmarks/results.md): what changed since October, where the growth between v0.1.32 and v0.2.1 comes from, the tables for one panel and for one server with Hysteria2
- [Method and profiling](benchmarks/method.md): the profiling of Mistgate, the method of the measurements and the engine benchmark suite

## Next

- [Comparison with other panels](comparison.md): features, not numbers
- [Requirements](../getting-started/requirements.md): which server you need
- [Architecture](architecture.md): why the panel is light

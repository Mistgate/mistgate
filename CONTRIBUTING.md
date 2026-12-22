# Contributing

Thank you for helping. Small, focused pull requests are easiest to review; for a larger change, open an issue first.

## Development

You need Go 1.27 (the `toolchain` line in go.mod; `GOTOOLCHAIN=auto` fetches it), Node.js 22+, pnpm 10, make and a
POSIX shell (Git Bash or WSL on Windows).

```text
cmd/mistgate/            panel: serve, setup, backup, auth, mcp (stdio proxy), release, version
cmd/mistgate-node/       node agent: enroll, install, run, cleanup-net, awg prepare-kernel, version
proto/mistgate/          admin API and panel <-> agent API (Connect-RPC)
gen/, web/src/gen/       generated from proto/ (never edit by hand)
internal/panel/          panel modules: store, vault, auth, fleet, access, subs, protocols, health, update, provision, backup, warp, mcp, httpserver ...
internal/node/           agent modules: agent, engine, hysteria2, awg, warp, hostctl, doctor, torrentguard, update ...
web/                     admin SPA (Vite, React, TypeScript, TanStack Router/Query, Tailwind) and the user page
docs/, site/             the documentation (en, ru) and the static site built from it
scripts/                 end-to-end tests
```

Linux-only code (nftables, netlink, AmneziaWG, systemd) sits behind `//go:build linux` with stubs, so `go build ./...`,
`go vet ./...` and `go test ./...` work on Windows and macOS too.

```sh
make build                            # bin/mistgate-linux-{amd64,arm64}, bin/mistgate-node-linux-{amd64,arm64}
make dev                              # the panel in dev mode: decoy :8080, admin :8081, agent endpoint :8082, data in ./.data
cd web && pnpm install && pnpm dev    # Vite on http://localhost:5173 with hot reload, proxied to the admin on :8081
make test                             # go vet, go test, then pnpm typecheck, lint and vitest
make gen                              # buf lint + buf generate after editing proto/ (remote plugins: needs internet)
```

- On first start the dev panel prints a one-time setup link (`http://localhost:8081/setup#...`). Reset everything by
  stopping it and deleting `./.data`.
- If 8081 is taken, run the panel with `--admin-listen 127.0.0.1:<port>` and Vite with
  `MISTGATE_PANEL=http://127.0.0.1:<port> pnpm dev`.
- To try a node against the dev panel, run both in WSL (or a Linux VM): `mistgate serve --dev`, add the node in the
  admin, then `mistgate-node enroll ... --state-dir /tmp/node` and `mistgate-node run --state-dir /tmp/node` as root.
  The agent never dials private addresses, so test traffic against a public site.
- A binary built without `RELEASE_KEY` cannot update itself or its nodes; see
  [Releases and signing](docs/en/operations/releases.md).

End-to-end tests:

- `scripts/e2e-wsl.sh [--keep | --hold] [--m3 | --awg | --warp | --mihomo | --m3-only | --old-node <path>]`: the panel, a node,
  a real Hysteria2 client and self-update, optionally AmneziaWG clients, a fake WARP peer and a real mihomo. Runs as
  root in WSL in its own network namespace (`wsl -d Ubuntu -u root -- bash scripts/e2e-wsl.sh` from the repo root);
  needs go, curl, jq, python3 (with yaml for the tunnel steps), openssl, nft, ip, and internet access. 3 to 10 minutes.
  The last step before the retire check installs nodes over SSH on a real OpenSSH `sshd` of the run (needs
  `openssh-server`; its system service stays masked): wizard, cancel, retire while waiting, a truncated upload, a full
  install (`scripts/e2e/sshnode.sh`).
- `scripts/e2e-wsl.sh --edge [--ssh-only]`: the same against the Cloudflare edition, the panel being the Go wasm build in
  a local `wrangler dev` (needs node 22 and pnpm; nothing of a Cloudflare account is touched). It also installs nodes over
  SSH through the Provisioner Worker, with the agent streamed from a fake signed release and the Provisioner's script
  reloaded in the middle of an upload; `--ssh-only` skips the traffic steps.
- `scripts/e2e-mcp.sh [-mode listener|prefix|both] [-keep]`: API tokens and MCP against a real panel on loopback, any
  OS, no internet, about a minute.
- `scripts/e2e-wsl.sh --censor`: the isolated private-address TSPU lab; real node probes and client measurements assert
  `block_diagnosis` for IP/port/UDP blocks, TCP throttling, whitelist and operator-specific behavior, and a failed inbound.
  Run before a release that changes block diagnosis or its probe evidence.
- `scripts/e2e-wsl.sh --mcp-fleet`: starts the throwaway dev fleet, runs the full MCP read-tool sweep and no-secrets scan, then
  tears it down. Run before each release that changes MCP tools or their read contracts.
- `scripts/dev-fleet.sh [--netem "delay 25ms loss 0.5%"] | --down`: a throwaway panel and three node agents (de1, nl1, fi1) in
  network namespaces on one Linux host (WSL as root), for a coding agent to run `path_probe`, `node_trace`, `path_speed` and
  `checks_run_now` against real agents; prints the admin URL and an MCP token. See
  [AI agents](docs/en/getting-started/ai-agents.md).
- `scripts/bench.sh [--engines ...] [--variants ...] [--repeat 3] [--update]`: the engine benchmark suite (Hysteria2, VLESS,
  AmneziaWG; throughput, CPU per GB, latency under load, memory, handshakes; netem variants) against
  `internal/node/bench/baseline.json`, as root in WSL. Not run on pull requests; see
  [Benchmarks](docs/en/reference/benchmarks/method.md#engine-benchmark-suite).

Every stable tag builds a draft release in GitHub Actions; a maintainer rebuilds it from the tag on a machine with the
offline release key and signs only binaries that rebuild byte for byte. The whole procedure:
[Releases and signing](docs/en/operations/releases.md).

## Checks

Run what CI runs before you open a pull request (the toolchain is listed under [Development](#development)):

```sh
go vet ./... && go test ./...          # also passes on Windows and macOS: Linux-only code has stubs
gofmt -l .                             # must print nothing
cd web && pnpm install --frozen-lockfile && pnpm typecheck && pnpm lint && pnpm test && pnpm build
```

The store has two `database/sql` backends: SQLite for the VPS edition and D1 for `js/wasm`. New migrations
must avoid explicit `BEGIN`/`COMMIT`/`SAVEPOINT`, `-- +goose NO TRANSACTION`, and `PRAGMA foreign_keys`;
see [ADR 0002](design/adr/0002-database-sql-seam.md). Run the edge storage tests with
`pwsh -File scripts/test-edge-store.ps1`.

For a change to `docs/`, also build the documentation site; it fails on a broken internal link (see
[docs/README.md](docs/README.md) for the page conventions):

```sh
pnpm --dir site install --frozen-lockfile && pnpm --dir site build && pnpm --dir site test
```

A pull request that changes only `docs/`, `design/`, `video/`, the root `*.md` files, `llms.txt`, `.github/assets` and the
issue templates runs the jobs `docs` and
`site` alone, the others are skipped (`scripts/ci-code-changed.sh`); a new commit of a pull request ends the run of the one before.
A commit of `main` always gets a full run.

`make test` runs the same Go and web checks. Tests that need root (`MG_ROOT_TESTS=1`) and the scripts in `scripts/`
change network state: run them in WSL or on a disposable VM, never on a production host.

## Protocol buffers

Edit `proto/**/*.proto` first, then run `make gen` (`go tool buf lint` and `go tool buf generate`; the plugins are
remote, so it needs internet) and commit the regenerated `gen/` and `web/src/gen/` with your change. Never edit
generated files by hand. Changes to the agent protocol are additive: old agents must keep working.

## Patched cores

Four protocol cores and the RPC library are built with a patch, each through a `replace` in `go.mod` whose comment says what and why:

- `third_party/connect` is Connect (`connectrpc.com/connect`) with `NewUnaryHandler` cut to what has to know the message types: upstream
  compiled the whole handler again for every request and response struct, 15 KB of wasm for each of the panel's procedures (3.4 MB
  in the admin Worker). The copy holds the root package only, and its `MISTGATE.md` says what is patched and how to check it.
- `third_party/reality` and `third_party/hysteria-core` are copies of the upstream module in the repository (small trees), each
  with a `MISTGATE.md`: the version it copies, the changes, how to move it to a new upstream version. They are also published as
  branches `mistgate` of `github.com/Mistgate/REALITY` and `github.com/Mistgate/hysteria`; Mistgate builds from the copy.
- Xray-core is not copied: it is 8 MB in about 1200 files, which would bury every diff and every search. Mistgate builds from
  the public fork `github.com/Mistgate/Xray-core` (branch `mistgate`: upstream plus one commit), pinned by commit in the
  `replace`. The fork's README says what changed and how to move it to a new upstream version.
- MasterDnsVPN (the DNS tunnel of the node's `dnstunnel` engine, experimental) is not copied either: Mistgate builds from the public
  fork `github.com/Mistgate/MasterDnsVPN` (branch `mistgate`: upstream plus our commits; its `MISTGATE.md` says what changed and how to
  merge upstream), pinned by commit in the `replace`. The module is called `masterdnsvpn-go`, without a dot, as upstream names it. It
  is imported by `internal/node/dnstunnel` (and the vendorcheck test) only, so it stays out of the panel and the Workers.

`internal/vendorcheck` fails when a copy no longer matches the version `go.mod` requires, or when the Xray-core or MasterDnsVPN `replace`
names a base other than the required version. After any bump of one of these cores, run `go test ./internal/vendorcheck/` and, for Xray,
`go test -race ./internal/node/vless/` (the Vision race the fork fixes is what kept that package out of CI's race job).

## Conventions

- Code comments and identifiers are in English.
- UI strings live only in `web/src/i18n`, in English and Russian; English is the source of truth and `ru` is
  type-checked against it, with the same `{placeholders}` in both.
- Stdlib first; add a dependency only when it replaces real work. SQLite through `modernc.org/sqlite` (no cgo),
  migrations are goose SQL files in `internal/panel/store/migrations` (never edit an applied migration; add a new one).
- Secrets never reach logs; errors to clients are Connect codes with short messages.
- Each package with real logic has its tests next to it; small fakes instead of mock frameworks.
- **The code never names a real deployment.** Examples and fixtures use `example.com` hosts, node names like `de1`,
  addresses from `203.0.113.0/24` (and the other documentation ranges) and `2001:db8::/32`; no real domains,
  hosters, node addresses or people.

## License

Mistgate is published under the [GNU AGPL v3.0 only](LICENSE). Before your first pull request is merged, sign the
[Contributor License Agreement](CLA.md): you keep the copyright in your work and give the project a licence to use it,
including under other licences later. A bot comments on your pull request with the link; you sign by replying with the
sentence it gives, once for all your contributions.

How the check works, for contributors and for maintainers:

- The required status is `cla`. It covers whoever opened the pull request, the author of every commit and its committer
  (GitHub's own web-flow account as committer is not counted). The opener is included because the author of a commit is
  only an email anyone can write: posing as somebody who signed takes signing yourself. A commit whose author or committer
  email is not linked to a GitHub account cannot be signed for: add the email to your account or commit with a linked
  one, then push again.
- To sign, reply on the pull request with exactly `I have read the CLA Document and I hereby sign the CLA` and nothing
  else (white space around it and a closing full stop do not matter). Only the comment of a person who wrote or committed
  one of the commits, or opened the pull request, counts; it is recorded by GitHub account id in `signatures/cla.json`
  on the `cla-signatures` branch.
- Reply `recheck` to run the check again, for example after you have fixed an email. A first-time contributor's check
  waits for a maintainer to approve the workflow run; `recheck` starts it without that.
- The maintainers and bots who need not sign are the logins in the repository variable `CLA_ALLOWLIST` (comma-separated,
  exact names, no wildcards). A bot that is not listed is blocked: a bot cannot sign.
- The code is `tools/cla` (Go, standard library only); the workflows are `cla-request.yml` and `cla.yml`. The check runs
  from the default branch on `workflow_run` and `issue_comment`, never checks out the pull request and does not use
  `pull_request_target`.

## CI runner budget

The hourly runner-budget workflow counts completed jobs across both repositories and routes `race` and `go` using
`RUNNER_RACE` and `RUNNER_GO`, and the client's `service-macos` job using `RUNNER_MACOS` (Avrea, then Blacksmith, then GitHub's
`macos-latest`, whose machines can take hours to come). Add a fine-grained PAT as the `RUNNER_BUDGET_TOKEN` secret in this repository with
Actions read and Variables read/write on both repositories. Until then the budget workflow skips. `go` never uses
Avrea because its kernel lacks modules required by the tests. GitHub-hosted runners are the fallback.

The settings are repository variables on this repository: `RUNNER_BUDGET_REPOS` (comma-separated owner/repo list),
`RUNNER_LIMIT_AVREA` (default 3000), `RUNNER_LIMIT_BLACKSMITH` (default 2500), `RUNNER_LIMIT_BLACKSMITH_MACOS` (default 400),
`RUNNER_THRESHOLD` (default 0.9),
`RUNNER_MULTIPLIER_AVREA` (default 1), `RUNNER_ORDER_RACE` and `RUNNER_ORDER_MACOS` (default `avrea,blacksmith,github`) and
`RUNNER_ORDER_GO` (default `blacksmith,github`). `RUNNER_LABEL_<JOB>_<PROVIDER>` overrides a label. Monthly state
is stored in `RUNNER_BUDGET_STATE`; do not edit it unless intentionally resetting accounting. Blacksmith uses
whole minutes per job multiplied by vCPUs / 2. Its macOS minute counts as 20 and goes to an account of its own,
so macOS and Linux jobs cannot use up each other's limit; keep the two limits together within the monthly plan. The calculation is an estimate, not the provider billing statement:
runs are listed by creation time from 48 hours before the last check, so a re-run of an older run is not counted (the
90% threshold leaves room for that).

To force a runner temporarily, set `RUNNER_RACE`, `RUNNER_GO` or `RUNNER_MACOS` in each repository's Actions variables. The next
hourly run replaces it; to make the choice persist, change the corresponding `RUNNER_ORDER_*` (and label if needed).

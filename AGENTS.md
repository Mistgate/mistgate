# Mistgate: AI agent guide

Mistgate is a Go VPN fleet panel and node agent. The panel and agent are static Go binaries; the admin UI is embedded from `web/`. Read [`CONTRIBUTING.md`](CONTRIBUTING.md) before changing code and use [`docs/en/index.md`](docs/en/index.md) or [`docs/ru/index.md`](docs/ru/index.md) as the documentation map.

## Install and operate

- Panel setup, SSH node installation and manual node enrollment: [`docs/en/getting-started/install-panel.md`](docs/en/getting-started/install-panel.md), [`docs/en/getting-started/ssh-install.md`](docs/en/getting-started/ssh-install.md) and [`docs/en/getting-started/add-node.md`](docs/en/getting-started/add-node.md).
- AI-assisted setup: [`docs/en/getting-started/ai-agents.md`](docs/en/getting-started/ai-agents.md) (Russian: [`docs/ru/getting-started/ai-agents.md`](docs/ru/getting-started/ai-agents.md)) has ready prompts for installing the panel over SSH, running the fleet through MCP, and contributing. For an MCP client, connect with an admin-profile token to `<admin URL>mcp`; use `node_install_plan`, ask the user to approve the plan in the panel, then call `node_install_apply` with only the confirm token. Never ask for or pass the server password: the owner compares the host key and types the password on the approval screen, and the panel uses it from there.
- The owner starts SSH installation from **Nodes → Add node**. The four-step wizard stays in the panel's modal and supports root or an SSH login with non-interactive `sudo -n` on public Ubuntu 22.04+ and Debian 12+ hosts. It confirms the pinned host key, runs preflight, installs the currently trusted signed agent bundle, and waits for the agent. The Go page at `<admin URL>nodes/install` remains the advanced job and server-access manager for cancellation, recovery, and password rotation.
- Password changes use the node's **Server → SSH access** card in the SPA (Generate, or the owner's own of 12+ characters; the new password is then shown through the step-up reveal for 60 s), `node_server_password_rotate_plan` / `_apply` in MCP, or the **Доступ к серверам / Server access** section of the Go installer page. Through MCP the apply takes only the confirm token: the panel generates the new password itself and never returns it (the owner can reveal it on the SSH access card after step-up); on the Go page the owner types it. The panel verifies the new SSH login before committing it. A retired node keeps its saved access until the owner forgets it, and the panel no longer rotates it.
- Check [`docs/en/reference/mcp.md`](docs/en/reference/mcp.md) for the endpoint, limits and what an agent never gets, [`docs/en/reference/mcp/read.md`](docs/en/reference/mcp/read.md) and [`docs/en/reference/mcp/write.md`](docs/en/reference/mcp/write.md) for the full tool contract, and [`docs/en/reference/mcp/plan.md`](docs/en/reference/mcp/plan.md) for plan / apply and owner approvals; token profiles are in [`docs/en/reference/api.md`](docs/en/reference/api.md). Never put passwords, tokens or private keys in plan arguments, logs, audit fields, issue text or repository files.

## Repository map

- `cmd/mistgate/`: panel CLI and wiring; `cmd/mistgate-node/`: node agent CLI.
- `internal/panel/`: storage, auth, fleet, SSH provisioning, MCP, updates and WARP.
- `internal/node/`: node runtime, protocol engines, doctor and self-update.
- `proto/mistgate/`: Connect API contracts. Edit these sources, then regenerate `gen/` and `web/src/gen/` with `go tool buf lint && go tool buf generate`.
- `web/`: React/TypeScript admin and user interfaces; `docs/{en,ru}/`: documentation source; `site/`: static documentation renderer for Cloudflare Pages.
- `internal/panel/store/migrations/`: forward-only SQLite migrations; never edit a migration that has shipped.

The store has two `database/sql` backends: SQLite for the VPS edition and D1 for `js/wasm`. New migrations
must avoid explicit `BEGIN`/`COMMIT`/`SAVEPOINT`, `-- +goose NO TRANSACTION`, and `PRAGMA foreign_keys`;
see [ADR 0002](design/adr/0002-database-sql-seam.md). Run the edge storage tests with
`pwsh -File scripts/test-edge-store.ps1`.

## Build and verify

```sh
go test ./...
go vet ./...
cd web && pnpm typecheck && pnpm lint && pnpm test
cd ../site && pnpm test
```

For changes to a bounded package, start with its package tests and then run the full checks above. `make build` builds the static Linux panel and node binaries. `make test` runs the Go and web checks. On Windows, use PowerShell for local Go tests; Go tests do not require WSL unless a test explicitly asks for root or Linux networking.

## Safety and quality rules

- Keep remote installation in Go. Do not add shell installers or Docker as runtime dependencies.
- Confirm the SSH host key before authentication. Reject private, loopback, link-local and other non-public SSH targets. Never disable the pin or log remote command output.
- Seal passwords with the panel vault and record-specific associated data. Only return public connection metadata. MCP tool arguments, plans, approval text, audit events and results must never contain a password: a secret the owner must supply is entered on the approval screen (ApproveRequest), never through the agent.
- A risky MCP action must use plan/apply, have a procedure allow-list entry, and be tied to the exact approved procedure in `internal/panel/auth/policy_tokens.go`.
- Any claim that setup or recovery works should be backed by tests for cancellation/errors, redaction, and recovery after interruption where relevant.

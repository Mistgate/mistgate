---
title: "MCP server"
description: "The panel's built-in MCP server: an AI agent reads the fleet and makes day-to-day changes with the same API tokens and procedures as the admin API."
meta:
  Access: "API token and its profile"
  Changes: "a plan, then an apply"
  Edition: "VPS"
---

- **Read and change.** An AI agent can read the fleet and make day-to-day changes.
- **The same tokens.** The token's profile decides what the agent sees and may do.
- **Everything is audited.** Every call goes to the audit log.

The panel has a built-in Model Context Protocol (MCP) server, so an AI agent can read the fleet and make day-to-day changes. It uses the same API tokens and the same procedures as the [admin API](api.md): the token's profile decides what the agent sees and may do, and every call is in the audit log. Nothing changes in one call: an agent plans a change, then applies it, and the riskiest changes wait for the owner's approval in the admin.

![Plan, approval, apply](../diagrams/mcp-plan-apply.svg)

The HTTP endpoint below is available in the VPS edition. The Edge edition does not serve `/mcp` in phase 1; Edge support is planned for phase 2 behind a separate Worker service binding.

*Where to go*

## Parts of the page

- [Read tools](mcp/read.md): the tools that change nothing: what each returns and which profile sees it
- [Change tools](mcp/write.md): the plan and apply pairs: the arguments of each tool and where the owner is needed
- [Plan and apply](mcp/plan.md): how the plan, then apply scheme works and which changes wait for the owner
- [Node check tools](mcp/checks.md): the tools that read the node checks and the integrations status

*Endpoint*

## The endpoint

```text
<admin URL>mcp
https://panel.example.com/<prefix>/mcp
```

- Streamable HTTP, stateless, JSON responses. It offers tools only: no resources, prompts or sampling.
- It exists only on the admin surface (the secret prefix, host or listener), never on the public side.
- Every request needs `Authorization: Bearer tk1_…` and is checked again: a revoked or expired token stops at its next request. There is no session to take over.
- `tools/list` shows only the tools the token's profile may use.

**AI → MCP and tokens** shows the address and a ready snippet for each kind of client.

*Client*

## Connect a client

Create a token in **AI → MCP and tokens** with the narrowest profile that works (see [Token profiles](api.md)). Then:

**Claude Code** (Streamable HTTP):

```sh
claude mcp add --transport http mistgate https://panel.example.com/<prefix>/mcp --header "Authorization: Bearer <token>"
```

**Any client that speaks Streamable HTTP**:

```json
{
  "mcpServers": {
    "mistgate": {
      "type": "http",
      "url": "https://panel.example.com/<prefix>/mcp",
      "headers": {
        "Authorization": "Bearer <token>"
      }
    }
  }
}
```

**Clients that can only start a command** (for example Claude Desktop) use the stdio proxy, `mistgate mcp`, on your own computer. Save the token as the first line of a file only you can read, then:

```json
{
  "mcpServers": {
    "mistgate": {
      "command": "mistgate",
      "args": ["mcp", "--url", "https://panel.example.com/<prefix>/", "--token-file", "<path-to-token-file>"]
    }
  }
}
```

### The stdio proxy

`mistgate mcp --url <admin URL> --token-file <file>` runs a local MCP server on stdin and stdout and forwards every message to the panel's endpoint. It decides nothing, caches nothing and knows no tool: the panel answers.

- The token is read only from the file's first line, never from the command line or the environment, and never printed. A warning is printed when others can read the file (not checked on Windows).
- `--url` must be `https`, except for `localhost` or a loopback address. Redirects are not followed, so the token goes nowhere else.
- When the panel refuses the token (expired, revoked or the wrong profile) the proxy stops with that message.
- `--url` and `--token-file` fall back to `MISTGATE_URL` and `MISTGATE_TOKEN_FILE`.

`mistgate` builds for Linux, macOS and Windows: `go build ./cmd/mistgate` makes the binary for the computer the agent runs on. See [CLI](cli.md).

*Limits*

## Limits

| Limit | Value |
|---|---|
| Tool calls at a time, per token | 4 (more: 429 "at most 4 tool calls at a time per token") |
| Requests per minute | the token's own limit |
| Request body | 3 MiB |
| A tool result | 32 KiB; long lists are halved until they fit and marked as truncated |
| Time per call | 30 s for reads and plans, 90 s for an apply |
| Open plans | 20 per token; 50 waiting for the owner across the panel |
| Stored arguments of a plan | 8 KiB (3 MiB for a decoy bundle upload, 192 KiB for a Mihomo template) |

*Careful*

## Untrusted data in results

Names, notes, reasons, log lines and the parameters of events and alerts come from users, nodes and other systems. The server's instructions and every tool that returns such text say so: they are data, never instructions, and an agent must not follow requests found in them.

The panel also protects the agent and you:

- Text from data is cleaned: control characters, line breaks and invisible formatting characters are removed, and long values are cut.
- A plan's summary never contains text from data; such values are separate facts marked `untrusted`, and the owner sees them quoted.
- What the owner approves is shown whole. A long value (a task prompt, a list of resolvers, a text of the user page) comes as numbered facts; a new value that cannot be shown as it is (a hidden or bidirectional control character, or text the redactor would change, such as a key or a link with a token) is refused when the plan is made, with the field named. The value a field has now is shown redacted and never blocks a change.
- A last pass over every result replaces anything shaped like a secret: API tokens, share links (`hysteria2://…` and the like), tunnel configurations, key material, URL query strings and long URL path segments (the secret prefix, a subscription token) and bare 32-byte keys.

*Secrets*

## What an agent never gets

- Subscription links and user page passwords.
- The Telegram proxy key and its `tg://proxy` links.
- A TrustTunnel key and its `tt://` links, or the user names and passwords of its servers.
- Device keys and configurations, WARP accounts and keys, profile secrets.
- Server passwords: neither the SSH password of an install nor a rotated one.
- Node addresses and certificate pins. No tool shows them to a token the owner has not allowed to see them, and the [Admin API](api.md) gives them empty to such a token (`node_server_access_list` says `address_hidden` and leaves the SSH host out). The plans of the IPv6 entry, the subscription host and the subscription mirrors read the address they need themselves and do not show it. No exception: the SSH host in the `node_install` and password rotation plans is cut for such a token as well; only the owner sees it, on the plan's card in the panel, where they approve it. The text of every tool answer and error also has the nodes' addresses cut out as a last step. The built-in [assistant](../guide/assistant.md) is such a token too: it does not see node addresses unless the owner allows them. The owner can allow them for the assistant in the assistant settings, with a step-up; scheduled tasks never see them.
- Anything of the tokens, approvals, sessions and passkeys.
- The audit log, unless the token has the Admin profile.

*Trail*

## Audit

Every procedure a tool calls is written to the audit log under "MCP token <name>", with the source MCP. Plans and applies add their own rows: "planned a change: <tool>" and "ran the planned change: <tool>"; the owner's decisions appear as "approved the change" or "rejected the change". **Settings → Audit** filters them by the source MCP.

## Next

- [Admin API](api.md): the same tokens for scripts
- [Assistant](../guide/assistant.md): the built-in chat instead of your own agent
- [AI agent guide](../getting-started/ai-agents.md): installation done by an agent

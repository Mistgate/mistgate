# 0014. The assistant: a cloud model that runs the panel through its own MCP tools

Status: accepted, 2026-11-06.

## Context

The panel already has an agent surface: the MCP endpoint (`internal/panel/mcp`, [reference](../../docs/en/reference/mcp.md)).
Its tools are the panel's own procedures, called in process with the rights of an API token's profile; a change is a
`<tool>_plan` that describes it in the panel's words and an `_apply` that runs exactly that plan once; changes that touch
the fleet, many people or the user page wait for the owner, who approves with a passkey or an authenticator code; every
result passes a last scrub that removes anything shaped like a secret; text from users, nodes and other systems is marked
as untrusted data. To use it an owner needs an MCP client of their own (Claude Desktop, Claude Code, Cursor) on a computer.

The owner wants the same inside the panel: connect a cloud model with an API key, and talk to it in a chat that floats
over every page: ask about nodes, people, errors; set up subscriptions and groups; create and change anything, the
changes with a confirmation; and an assistant that remembers what it was told last time. The first providers are
Anthropic, DeepSeek, Z.ai and Ollama Cloud; others come later. MCP moves to the same page.

What must not happen: a key that leaks (to the browser, a log, the audit, another provider), panel secrets sent to a
provider, a model that changes something nobody confirmed, a prompt injected through a node name or a note that makes the
assistant act, a chat that reaches anything its human cannot.

## Decision

### One rule: the assistant is an MCP client of the panel, with the rights of the person who talks to it

- The panel runs the agent loop itself. Each turn opens an in-process MCP session (the go-sdk in-memory transport) to the
  panel's own MCP server, authenticated by a grant made for that turn: the admin who talks, acting with the MCP profile of
  their role (owner: Admin, operator: Operator, read-only: Readonly), source `assistant`. It sees exactly the tools an API
  token of that profile sees, with the same descriptions, scrub and untrusted-data marking. No tool, procedure or
  shortcut exists for the assistant alone, except the memory tools below.
- **The model never applies anything.** The `_apply` tools are not given to it. A plan it makes appears in the chat as a
  card: the panel's own summary, the facts (untrusted ones quoted), the danger notes, and **Apply** / **Cancel**. Only the
  human's click applies it, through `AssistantService.ApplyPlan`, which runs the apply with the confirm token on the
  server: the token goes neither to the model nor to the browser.
- A plan that needs the owner (`needs_approval`): when the owner is the one talking, the card asks for the passkey or the
  code and approves and applies in one step (the same `ApproveRequest` as in **Waiting for you**); when another admin
  talks, the card says it waits for the owner, and the plan is in **Waiting for you** as any agent's plan.
- Audit: every procedure is written as for MCP, with the actor "Assistant of <admin>" and the source `assistant`; plans and
  applies keep their rows. The conversation text is not in the audit.

### Providers

| Provider | Wire | Endpoint (fixed in code) | Models offered | Key check |
|---|---|---|---|---|
| Anthropic | Messages API, the official Go SDK (`anthropic-sdk-go/v2`) | `https://api.anthropic.com` | from `GET /v1/models`; default `claude-opus-5-5`, with Sonnet 5.5 and Haiku 5.5 named by price | `GET /v1/models` |
| DeepSeek | OpenAI Chat Completions | `https://api.deepseek.com` | from `GET /models` (context and output limits included); default `deepseek-flash` | `GET /models` |
| Z.ai | OpenAI Chat Completions | `https://api.z.ai/api/paas/v4` (the international platform, not the Coding Plan endpoints) | a list in code (no list endpoint): `glm-5.3`, the flash model | a one-token chat call |
| Ollama Cloud | OpenAI Chat Completions | `https://ollama.com/v1` | from `GET /v1/models`, only models that take tools | `GET /v1/models` |

- Two adapters behind one interface (`Stream(ctx, request) -> events`): the Anthropic one on the official SDK, and one
  small OpenAI-compatible client of our own for the other three (no SDK). The loop above them is provider-free: messages,
  tool calls, tool results, usage.
- Reasoning: Anthropic models think adaptively (`effort` from the owner's choice **Quick / Normal / Thorough**:
  low / medium / high; thinking blocks are passed back unchanged, the history is append-only); DeepSeek and Z.ai return
  `reasoning_content`, which is stored and sent back with its assistant message, as both require when tools are used.
  A refusal (`stop_reason: refusal` and the like) ends the turn with "The model declined this request".
- Tool choice is always `auto` (Z.ai and Ollama accept nothing else, Opus 5.5 rejects forced choice).
- Streaming: SSE from the providers, translated to one stream of chat events for the browser (text, tool started, tool
  done, plan card, memory saved, usage, done, error).
- No custom base URL in this phase: a free URL would be a way to send the key and the panel's data anywhere (and an SSRF
  path). An OpenAI-compatible "other provider" with an address is a later decision with its own guard.

### Keys and what leaves the panel

- A key is entered once, sealed with the panel vault (associated data `assistant-provider:<provider>`), never returned:
  the page shows the provider, the last four characters, when it was added and the last error. Adding, replacing and
  removing a key are owner-only, behind a fresh step-up, refused to API tokens; the audit row names the provider only.
- The panel talks to a provider only from the server (never the browser), over HTTPS with certificate checks, to the
  fixed address, without following a redirect to another host, with a size cap on every answer and timeouts.
- What a provider receives: the system prompt, the conversation, the tool definitions and the tool results. The results
  are what MCP returns (already scrubbed: no subscription links, keys, passwords, tokens, node addresses); the assistant's
  own context (memory, summaries, the page the admin is on) passes the same scrub. The browser warns before sending a
  message that looks like a key or a password.
- The provider card says where the data goes, from the provider's own policy: Anthropic (United States; API data is not
  used for training), Ollama Cloud (United States; not used for training), Z.ai (Singapore; the agreement says content is
  not stored), DeepSeek (China; the policy allows use for training). The owner picks knowing it.

### Prompt injection

- Names, notes, log lines, alert parameters stay marked untrusted (MCP already does it), and the system prompt says they are
  data. The defences that do not depend on the model obeying: it cannot apply (the human clicks); it has no tool that
  reaches the network or the outside (no fetch, no web search, no e-mail); it holds only the rights of the person.
- The chat renders Markdown without raw HTML and without images (an image URL is a way to send data out), links to the
  panel as panel links, other links as visible plain links that open in a new tab with `noreferrer`.
- A memory the model saves is shown in the chat ("Remembered: …", with Undo) and listed on the page: a planted memory is
  visible, and memory grants nothing.

### Memory

- **Notes** (per admin, at most 100 of 400 characters): the model saves and forgets them with `memory_save` and
  `memory_forget`; the admin adds, edits and deletes them on the page. All notes go into every conversation.
- **Panel notes for the assistant** (one text of the owner, up to 4000 characters): what the fleet is and how the owner
  wants it run ("nl1 is the test node", "never touch the group Family"). Every admin's assistant reads it.
- **Past conversations**: each conversation gets a title and a short summary written by the model when it goes idle or is
  compacted. The system prompt lists the last 20 titles; `conversation_search` (by words, over titles and summaries) and
  `conversation_read` (one past conversation, compacted) let the model look further back.
- **Long conversations** are compacted: past a share of the model's context, the older turns are replaced, from that point
  on, by a summary the model writes (a new segment; earlier requests are not edited, so thinking stays valid).
- Conversations and notes are sealed at rest (vault, associated data = their id), private to their admin (the owner can
  delete everyone's, not read them). Conversations are kept 90 days by default (owner setting: 7 to 365, or until
  deleted); notes are durable facts the admin sees and edits, and stay until deleted. The owner's panel notes are sealed too.
- **The new memory** (December 2026, in steps; the notes above stay in use until it is switched on). A second, tool-less model
  call beside the answer decides what is worth keeping, and quipu-embed, a WebAssembly core run in the panel by wazero, checks
  what it proposes. Everything of an admin is one sealed record (`assistant_memory_state`, associated data = the admin's id):
  the notes, and the changes of the last day for an undo. A save names the revision it read, so of two conversations that learn
  at once the later one reads again; revisions are random, never counted up, so a writer from before "Forget everything" cannot
  bring notes back. A record that does not open is an error, never an empty memory. So is one that a newer core wrote
  (`newer`), and a core that does not fit the wrapper (`contract`): the record stays as it is, the answer goes on without the
  memory. The core and the wrapper are of one release of quipu-embed (0.4.0, record format 1), the core the file attached to
  it, checked by its SHA-256. `assistant_memory_count` holds numbers only. It is the VPS edition's; the Cloudflare edition
  has the tables and leaves them empty.
  - **Counters** are kept for the current month and the 13 before it; the hourly cleaning drops older ones, with the memory off too.
    An admin's month (UTC, as the assistant's spending) is read from the admin's own counters; what the memory cost is one sum of
    everybody, for the owner. "Forget everything" leaves them, except when the record does not open
    (damaged, or of another core): then they go with it.
  - **Who has it:** `assistant_settings.memory_audience`, 1 the owner (the default), 2 everybody the assistant is open to. A turn asks
    once, and gets the notes, the tools and the learning of one memory, never of both. `memory_save` is not offered with the new one.
  - **The old notes** come over at the first use, in one import and with their dates. Each old row is then marked with the number its
    note got (`moved_id`): a stop between the two makes no copies, for the module knows its notes, also the deleted ones, by their
    words. -1 is a note the module refused (a password, too long): it stays in the old table, the assistant no longer reads it, and the
    page lists it under "Not carried over". -3 is one that was deleted or corrected there before its row was gone: nobody sees it. -2 is one whose copy the panel took away because the old notes were changed, or one written on the old memory: it comes over even if the new one forgot the same words.
    What finds no place waits, listed on the page. Notes without a letter (a smile, signs) are one note to the module: the page shows
    one, the old rows of the others stay until that one is deleted or corrected. When a deletion is taken back and
    a note that waited has the place by then, that note waits again. What is forgotten or corrected in the new memory is deleted in the old one too, and the other way
    round, so a switch brings nothing back. "Forget everything" waits for a move under way and empties the old table first. If the
    move fails, the turn uses the old notes and the next one tries again.
  - **Beside the answer:** the call uses the turn's provider and model at the lightest effort, for at most 20 seconds. A ready answer
    waits 3 seconds for it; a later note appears on the page. A direct "remember" or "forget" goes first, and the answer is told what
    came of it. A stop, a closed tab, a revoked access and the turn's time limit end it. Before the record is written, the access and the
    switch are read again. Follow-ups, scheduled tasks and read-only admins teach it nothing.
  - **Budget:** it counts like any call, and it is skipped when it would leave less than the running answers need. An answer that finds
    the budget held by it waits for its end and asks again.
  - **Failures** cost the note, never the answer. The log has the module's codes, not the text. A core that never returns is stopped by
    the module after 5 seconds (an import after 5 minutes, which a turn does not wait for): that turn uses the old notes. Without that
    limit it would stop the whole panel, for Go cannot interrupt the machine code wazero makes.
  - **Forgotten meanwhile:** what began before the record was erased writes nothing after it; the module sees to that. A change by hand is
    then refused (`memory_cleared`), and old notes on their way over stay unmarked and come with the next turn. A record may be
    empty: the first call of an admin begins it before the model is asked.
  - **Undo:** `UndoMemory` takes back one change (a deletion or a correction, by a person, by the model or in the chat) by its number
    in the admin's own record, while the new memory is on and the hourly cleaning has not erased it (about a day). "Forget everything"
    erases what waits for an undo too. The old row does not come back. No tool offers an undo: only a person brings a note back.
  - **With the new memory off** the old one shows a carried note only while its
    copy is in the new one with the same words: a row that could not be removed does not bring a deleted note back.
  - **In the chat:** "Remembering…" or "Forgetting…" while a direct request is written, and a line for every note remembered, corrected
    or forgotten. The lines are part of the sealed conversation, so the text of a forgotten note stays there until it is deleted.

### Limits

- Per turn: at most 24 tool calls, 120 s per model call, 10 minutes per turn; **Stop** ends a turn at once.
- Per admin: 20 turns a minute. Per provider: a monthly budget in US dollars set by the owner (estimated from the
  provider's price table and the usage each answer reports); at the budget the assistant stops with a clear message.
  The page shows the month's spend per provider and per admin.
- One turn at a time per conversation.

### Who uses it

The owner turns the assistant on and picks who may use it: **Only me** (default), **Admins** (owner and operators), or
**Everyone in the panel** (read-only admins too, with read tools only). Each acts with their own role.

### The page and the chat

- A new section **AI** in the navigation, with tabs:
  - **Assistant**: the four provider cards (connect, model, where the data goes, the month's spend), the default provider,
    **Quick / Normal / Thorough**, who may use it, the panel notes, retention, the monthly budget.
  - **Memory**: the admin's own notes and past conversations (open, delete, delete all).
  - **MCP**: what **Integrations → MCP** is today (address, client setup), with **Tokens**.
  - **Waiting for you**: the approvals, moved from Integrations (the badge moves with them).
  **Integrations** keeps Telegram. The old addresses redirect.
- The chat: a round button at the bottom corner of every admin page (and Ctrl/⌘+J) while the assistant is on for this
  admin; it opens a panel beside the page (full screen on a phone): the conversation with the answer streaming in, a line
  per tool call ("Read nodes · 12", expandable to the call), plan cards, "Remembered" chips, **Stop**, **New
  conversation**, the history. The page the admin is on goes with the message as a removable chip ("Node de1",
  "User anna", "Subscriptions → Who gets what").

### Editions

The VPS edition first. Amended 2026-11-06, when it was built: the assistant runs on the panel's own MCP server in
process, and the Cloudflare edition does not serve MCP yet; compiled into the admin Worker, the assistant and the MCP
runtime added 17 MB, two below Cloudflare's 64 MiB ceiling for a Worker. So on that edition the assistant is an
unavailable feature (`edition.Assistant`, its runtime left out of every `js/wasm` build, the RPCs answer "available on
the VPS edition", the AI page says so), and it comes together with MCP, in a Worker script of its own (the ADR 0009
pattern), not in the admin script.

Amended 2026-12-28: its messages stay out too. The admin messages are one Go package, which registers every message it has, so each
of the Workers carried about 365 KiB of the assistant's. The first line of `assistant.proto` is a build line that the generators
copy into the Go files; the names of the RPCs, which the Worker needs to refuse them, are strings in `auth/policy.go`, held to the
generated ones by a test. `scripts/check-edge-sizes.sh` fails when the messages come back.

### The assistant's credential

Each admin gets a hidden token row with the profile of their role and no secret ever issued: it is never listed among
the API tokens, refused on every external route (bearer auth, the MCP endpoint), and used only by the in-process MCP
session of that admin's turns. MCP plans keep its id, so ApplyPlan applies a plan with the same identity that made it;
the audit reads "Assistant of <admin>", source `assistant`.

## Consequences

- The assistant can do no more than the person who talks to it, and nothing at all without their click. The plan/apply
  machinery, the approvals, the scrub and the audit of MCP carry it.
- The MCP tools become the product's main surface: what the assistant cannot do is what MCP cannot do. "Set up
  subscriptions and groups, create and change anything" needs tools MCP lacks today: groups (list, create, change,
  delete, membership), the subscription settings (rules, texts, the device limit, AmneziaWG in the link apps, the user
  page options), DNS presets, node settings (name, note, country, entries and the subscription switches), alerts and their
  muting, read access to events, health and the audit for the owner. They are added as MCP tools, with plans where they
  change something, so external MCP clients get them too.
- Panel data goes to a third party the owner chose; the provider card says where. Secrets never do.
- New tables (sealed): providers, conversations and their messages, notes, usage per month.

## Implementation plan

1. Go (Codex): the MCP tools listed above, with plans, policy entries and tests (in a first pass, before the assistant).
2. Go (Codex): `AssistantService` (proto), storage and migrations, the vault sealing, the two adapters with recorded
   fixtures (no network in tests), the loop (limits, Stop, compaction, budgets), the in-process MCP grant, the memory
   tools, `ApplyPlan`, audit, edge build. Tests: a fake provider that tries to apply, to call a missing tool, to loop, to
   inject through a tool result; a key that never appears in logs, audit, errors or responses; plans applied only by the
   click; another admin's conversation unreadable; budget and rate refusals; the scrub on everything sent.
3. Admin (Claude): the **AI** section and its tabs, the floating chat, strings in en, ru, zh, fa, tr, dev-kit states and
   screenshots.
4. Docs (Claude, en/ru/zh): a guide page for the assistant (providers, data, memory, safety), MCP moved, the reference.

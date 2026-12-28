import { Code, ConnectError } from "@connectrpc/connect";
import { queryOptions, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { isStepUpCancelled, useStepUp } from "@/components/step-up";
import type { StatusKind } from "@/components/ui/status";
import { useToast } from "@/components/ui/toast";
import { ApprovalState, TokenProfile, type ListApiTokensResponse, type ListApprovalsResponse } from "@/gen/mistgate/admin/v1/integrations_pb";
import { useT, type T } from "@/i18n";
import { en, type MessageKey } from "@/i18n/en";
import { apiTokens, approvals } from "./api";
import { errorText, subHostVars } from "./errors";
import type { Fmt } from "./format";
import { plain, type Plain } from "./plain";
import { useIsOwner } from "./updates";
import { reveal, veilText } from "./private";

// Everything the Integrations screen and the sidebar badge read, plus the small pure helpers they share (token state,
// profile wording, the countdown of an approval, the words of a fact). The server sends keys and the panel's own short
// English facts (integrations.proto); the wording is in i18n/integrations.ts. Only the owner may call any of this.

export type Tokens = Plain<ListApiTokensResponse>;
export type Token = Tokens["tokens"][number];
/** `receivedMs` is the browser clock at the moment the answer arrived: with the server's `nowUnix` it makes a countdown that ignores a wrong local clock. */
export type Approvals = Plain<ListApprovalsResponse> & { receivedMs: number };
export type Approval = Approvals["approvals"][number];
export type Fact = Approval["facts"][number];

export const pollMs = 10_000;
export const tokenPollMs = 30_000;

export const tokensQuery = queryOptions({
  queryKey: ["api-tokens"],
  queryFn: async ({ signal }) => plain(await apiTokens.listApiTokens({}, { signal })),
  refetchInterval: tokenPollMs,
});

const approvalsOf = (awaitingOnly: boolean, historyLimit: number, key: string) =>
  queryOptions({
    queryKey: ["approvals", key],
    queryFn: async ({ signal }): Promise<Approvals> => ({ ...plain(await approvals.listApprovals({ awaitingOnly, historyLimit }, { signal })), receivedMs: Date.now() }),
    refetchInterval: pollMs,
  });

/** The page: what waits for the owner, then the latest hundred decided (the history is paged on the screen). */
export const approvalsQuery = approvalsOf(false, 100, "list");
/** The sidebar badge: only what waits. */
export const awaitingQuery = approvalsOf(true, 0, "awaiting");

/** How many changes wait for the owner's approval (0 for anyone else: the procedures are owner-only). Polls while the shell is mounted. */
export function useAwaitingApprovals(): number {
  const owner = useIsOwner();
  const q = useQuery({ ...awaitingQuery, enabled: owner });
  return owner ? (q.data?.awaiting ?? 0) : 0;
}

/** A clock for the countdowns. It ticks only while `active`, so a value read right after it turned on may be old (secondsLeft allows for that). */
export function useTick(active: boolean, everyMs = 1000): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!active) return;
    const id = setInterval(() => setNow(Date.now()), everyMs);
    return () => clearInterval(id);
  }, [active, everyMs]);
  return now;
}

// ---------------------------------------------------------------------------------------------------
// Tokens

export type TokenState = "active" | "expired" | "revoked";

/** `now` is the server's clock (ListApiTokensResponse.nowUnix), so a wrong local clock cannot revive an expired token. */
export function tokenState(tok: Pick<Token, "revokedUnix" | "expiresUnix">, now: number): TokenState {
  if (tok.revokedUnix > 0) return "revoked";
  return tok.expiresUnix <= now ? "expired" : "active";
}

/** Live tokens first (the server's order, newest first, is kept), the rest apart. */
export function splitTokens(list: readonly Token[], now: number): { live: Token[]; old: Token[] } {
  const live: Token[] = [];
  const old: Token[] = [];
  for (const tok of list) (tokenState(tok, now) === "active" ? live : old).push(tok);
  return { live, old };
}

export const profileOptions = [TokenProfile.READONLY, TokenProfile.OPERATOR, TokenProfile.ADMIN] as const;

const profiles: Record<TokenProfile, { key: MessageKey; desc: MessageKey; cls: string }> = {
  [TokenProfile.UNSPECIFIED]: { key: "int.tok.profile.readonly", desc: "int.tok.profile.readonly.desc", cls: "bg-surface-2 text-muted" },
  [TokenProfile.READONLY]: { key: "int.tok.profile.readonly", desc: "int.tok.profile.readonly.desc", cls: "bg-surface-2 text-muted" },
  [TokenProfile.OPERATOR]: { key: "int.tok.profile.operator", desc: "int.tok.profile.operator.desc", cls: "bg-accent-soft text-accent-text" },
  [TokenProfile.ADMIN]: { key: "int.tok.profile.admin", desc: "int.tok.profile.admin.desc", cls: "bg-danger-soft text-danger-text" },
};
export const profileInfo = (p: TokenProfile) => profiles[p] ?? profiles[TokenProfile.UNSPECIFIED];

/** Lifetimes on offer; "never" does not exist (the panel refuses more than a year). */
export const ttlOptions = [30, 90, 180, 365] as const;
export const defaultTtl = 90;
export const defaultRate = 120;
export const maxRate = 600;
export const maxName = 64;

/** The name the panel will accept: 1 to 64 characters after trimming. */
export const validName = (name: string) => {
  const n = name.trim();
  return n.length > 0 && [...n].length <= maxName;
};

/** Requests per minute from the field: a whole number in 1..600, else null. */
export function parseRate(text: string): number | null {
  const s = text.trim();
  if (!/^\d{1,4}$/.test(s)) return null;
  const n = Number(s);
  return n >= 1 && n <= maxRate ? n : null;
}

// ---------------------------------------------------------------------------------------------------
// MCP connection help

export type Client = "code" | "desktop" | "other" | "stdio";
export const clients: readonly Client[] = ["code", "desktop", "other", "stdio"];

/** The admin address (with the secret prefix) and the MCP endpoint next to it; both derive from <base href>, nothing is hard-coded. */
export const adminUrl = () => new URL("./", document.baseURI).href;
export const mcpUrl = () => new URL("mcp", document.baseURI).href;

/** A ready snippet per client. The token is always the placeholder `<token>` (or a token file): the real one is shown once, elsewhere. */
export function snippet(client: Client, mcp: string, admin: string): string {
  const name = "mistgate";
  switch (client) {
    case "code":
      return `claude mcp add --transport http ${name} ${mcp} --header "Authorization: Bearer <token>"`;
    case "desktop":
      return JSON.stringify({ mcpServers: { [name]: { command: name, args: ["mcp", "--url", admin, "--token-file", "<path-to-token-file>"] } } }, null, 2);
    case "other":
      return JSON.stringify({ mcpServers: { [name]: { type: "http", url: mcp, headers: { Authorization: "Bearer <token>" } } } }, null, 2);
    default:
      return `${name} mcp --url ${admin} --token-file <path-to-token-file>`;
  }
}

// ---------------------------------------------------------------------------------------------------
// Approvals

const states: Record<ApprovalState, { kind: StatusKind; key: MessageKey }> = {
  [ApprovalState.UNSPECIFIED]: { kind: "off", key: "approval.state.expired" },
  [ApprovalState.AWAITING]: { kind: "warn", key: "approval.state.awaiting" },
  [ApprovalState.APPROVED]: { kind: "ok", key: "approval.state.approved" },
  [ApprovalState.REJECTED]: { kind: "off", key: "approval.state.rejected" },
  [ApprovalState.EXPIRED]: { kind: "off", key: "approval.state.expired" },
  [ApprovalState.APPLYING]: { kind: "busy", key: "approval.state.applying" },
  [ApprovalState.APPLIED]: { kind: "ok", key: "approval.state.applied" },
  [ApprovalState.FAILED]: { kind: "bad", key: "approval.state.failed" },
  [ApprovalState.CANCELLED]: { kind: "off", key: "approval.state.cancelled" },
};
export const approvalStateInfo = (s: ApprovalState) => states[s] ?? states[ApprovalState.UNSPECIFIED];

/** Seconds until the approval expires, by the server's clock plus the time since the answer arrived; never below 0. */
export function secondsLeft(a: Pick<Approval, "expiresUnix">, data: Pick<Approvals, "nowUnix" | "receivedMs">, nowMs: number): number {
  // a tick older than the answer (the clock was idle) counts as no time passed
  const serverNow = data.nowUnix + Math.max(0, nowMs - data.receivedMs) / 1000;
  return Math.max(0, Math.ceil(a.expiresUnix - serverNow));
}

/** "9:41". */
export const clockText = (seconds: number) => `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`;

const hasKey = (k: string): k is MessageKey => Object.hasOwn(en, k);
const lookup = (t: T, key: string, vars?: Record<string, string | number>) => (hasKey(key) ? t(key, vars) : null);

/** The title of an MCP tool ("approval.tool.<tool>"); an unknown tool shows its code. */
export const toolTitle = (t: T, tool: string) => lookup(t, `approval.tool.${tool}`) ?? tool;
/** The title of a plan in the interface language: its tool's own words, or null for a tool that has none (its English line stands in). */
export const planTitle = (t: T, tool: string): string | null => lookup(t, `approval.tool.${tool}`);

/** The title of an approval (a card, a row of the history): with the names its facts carry when the plan has them, else the tool's general title. */
export const approvalTitle = (t: T, fmt: Fmt, a: Pick<Approval, "tool" | "facts">): Piece[] => planTitleWords(t, fmt, a.tool, a.facts) ?? [toolTitle(t, a.tool)];
/** The pieces of a title as one plain line (a button's label for a screen reader). */
export const pieceText = (pieces: readonly Piece[]) => pieces.map((p) => (typeof p === "string" ? p : p.data)).join("");

/** The plan tools whose facts carry no name, so their title is the general one ("approval.tool.<tool>") only (plan-vocabulary.test.ts). */
export const planTitleWithoutNames = [
  "announcement_delete", "announcement_upsert", "dns_settings_set", "node_check_source", "node_server_keys_add", "os_rollout_cancel", "os_rollout_pause", "os_rollout_resume", "os_rollout_start", "panel_ssh_key_rotate", "panel_ssh_key_rotate_finish", "profile_deploy", "profile_update", "resolver_rules_set", "retention",
  "subscription_link_limits_set", "subscription_page_set", "subscription_rules_set", "subscription_texts_set", "user_broadcast", "user_notify_settings_set",
];
/**
 * Every other plan tool has "approval.title.<tool>", with the facts' own keys as placeholders ("Close the alert on {node}"), and, where
 * the plan can be one of several, one of these variants: "approval.title.<tool>.<variant>". The variant is picked from the facts; with no
 * name to put in, or a message that does not exist, the general title stands.
 */
const sitePlace = (g: (key: string) => string) => (g("nodes") && g("panel") !== "true" ? "nodes" : !g("nodes") && g("panel") === "true" ? "panel" : "");
const manyUsers = (g: (key: string) => string) => (Number(g("count")) > 1 ? "many" : "");
export const planTitleVariants: Record<string, { names: string[]; pick: (get: (key: string) => string) => string }> = {
  decoy_site_assign: { names: ["nodes", "panel"], pick: sitePlace },
  decoy_site_unassign: { names: ["nodes", "panel"], pick: sitePlace },
  node_ipv6: { names: ["enable", "disable"], pick: (g) => g("action") },
  relay: { names: ["create", "enable", "disable", "port", "delete"], pick: (g) => g("action") },
  subscription_mihomo_template_set: { names: ["create", "remove"], pick: (g) => g("action") },
  subscription_routing_set: { names: ["create", "remove"], pick: (g) => g("action") },
  user_disable: { names: ["many"], pick: manyUsers },
  user_enable: { names: ["many"], pick: manyUsers },
  user_reset_traffic: { names: ["many"], pick: manyUsers },
};

/**
 * The title of a plan with the names its facts carry ("Turn on the relay of fi1 through msk1"), as pieces: the panel's words, and the names
 * from data. Null for a plan with none (the general title then stands), or when a name the message needs is not in the facts.
 */
export function planTitleWords(t: T, fmt: Fmt, tool: string, facts: readonly Pick<Fact, "key" | "value" | "untrusted" | "code" | "params" | "untrustedParams">[]): Piece[] | null {
  if (planTitleWithoutNames.includes(tool)) return null;
  const find = (key: string) => facts.find((f) => f.key === key && f.value.trim() !== "");
  const variant = planTitleVariants[tool]?.pick((key) => reveal(find(key)?.value ?? ""));
  const named = `approval.title.${tool}.${variant}`;
  const general = `approval.title.${tool}`;
  const key = variant && hasKey(named) ? named : hasKey(general) ? general : null;
  if (!key) return null;
  const used = [...new Set([...en[key].matchAll(/\{(\w+)\}/g)].map((m) => m[1]!))];
  const vars: Record<string, string> = {};
  const data: string[] = [];
  for (const name of used) {
    const f = find(name);
    if (!f) return null;
    const pieces = factWords(t, fmt, f);
    vars[name] = pieces.map((p) => (typeof p === "string" ? p : p.data)).join("");
    if (pieces.some((p) => typeof p !== "string")) data.push(name);
  }
  // the names go in after the message is made (their braces stay till then); a plural message is picked by {count}
  const holders = Object.fromEntries(used.map((n) => [n, `{${n}}`]));
  const text = en[key].includes("|") ? t.n(key, Number(reveal(vars.count ?? "1")), holders) : t(key, holders);
  return withPlates(text, vars, data);
}
/** The label of a fact ("approval.fact.<key>"); a profile settings field comes as "setting:<JSON pointer>". */
export function factLabel(t: T, key: string): string {
  if (key.startsWith("setting:")) return t("approval.fact.setting", { path: key.slice(8) });
  // "notes before", "title after": the text a change replaces, and the text that replaces it
  const side = /^(.+) (before|after)$/.exec(key);
  if (side && !hasKey(`approval.fact.${key}`)) return t(side[2] === "before" ? "approval.fact.suffix.before" : "approval.fact.suffix.after", { name: factLabel(t, side[1]!) });
  // the retention settings carry the names of the settings screen
  return lookup(t, `approval.fact.${key}`) ?? lookup(t, `obs.ret.f.${key}`) ?? key;
}
/** The note of a danger code ("approval.danger.<code>"). */
export const dangerText = (t: T, code: string) => lookup(t, `approval.danger.${code}`) ?? code;

// Values the panel words itself, matched on its English text. Anything from data (`untrusted`) or unknown stays as it came.
const knownValues: Record<string, MessageKey> = {
  "their connections end and their devices are dropped from the nodes": "approval.value.disable",
  "they can connect again": "approval.value.enable",
  "the node restarts its agent": "approval.value.restart",
  "the device is disconnected and must be set up again": "approval.value.device",
  "the device is disconnected and cannot come back until it is unblocked in the admin panel": "approval.value.device_blocked",
  pause: "approval.value.pause",
  resume: "approval.value.resume",
  cancel: "approval.value.cancel",
  "masked secret -> generated secret": "approval.value.secret_generated",
  "secret field changed": "approval.value.secret_changed",
  skipped: "approval.value.skipped",
  "People allowed to use both nodes get their own AmneziaWG relay key. AmneziaVPN users must download and import the new config; apps using a subscription link get it on refresh.": "approval.value.awg_keys_note",
};

const yesNo = (t: T, v: string) => (v === "true" ? t("int.ap.yes") : v === "false" ? t("int.ap.no") : v);

/**
 * The words of a fact value that is one token of the panel's own (a state, a mode, a log level): "approval.value.<group>.<token>", where
 * the group is the key (or the one several keys share). Any other value stays as it came.
 */
const tokenGroup: Record<string, string> = {
  current_mode: "backend", new_mode: "backend", running_backend: "backend", requested_mode: "mode",
  from: "level", to: "level", level: "level", default_after_restart: "level",
};
const tokenWords = (t: T, key: string, value: string): string | null => (/^[a-z0-9_-]{1,40}$/.test(value) ? lookup(t, `approval.value.${tokenGroup[key] ?? key}.${value}`) : null);

const reverseKnown: Record<string, MessageKey> = {
  "possible: both agents can run the bridge": "approval.value.reverse.possible",
  "UDP cannot use the bridge; auto uses DNAT": "approval.value.reverse.udp",
  "the entry's agent is too old (no relay-reverse/1): update it": "approval.value.reverse.entry_agent_old",
  "the exit's agent is too old (no relay-reverse/1): update it": "approval.value.reverse.exit_agent_old",
  "unknown; reverse requires an exit-to-entry check passed within 15 minutes": "approval.value.reverse.reach_unknown",
  "unknown; reverse needs a passing check from the exit within 15 minutes": "approval.value.reverse.reach_unknown",
  "stale; reverse requires an exit-to-entry check passed within 15 minutes": "approval.value.reverse.reach_stale",
  "stale; reverse needs a passing check from the exit within 15 minutes": "approval.value.reverse.reach_stale",
};

/** The relay's reverse bridge and its reach, as the panel words them; "unavailable: <why>" wraps one of its own reasons. */
function reverseText(t: T, value: string, fmt?: Fmt): string {
  if (reverseKnown[value]) return t(reverseKnown[value]);
  const m = /^unavailable: (.+)$/.exec(value);
  if (m) return t("approval.value.reverse.unavailable", { why: reverseKnown[m[1]!] ? t(reverseKnown[m[1]!]!) : m[1]! });
  // a check that ran: "reach at 2026-11-18 14:20 UTC" (the hint of the exit's check) or "ok other at ..." / "ok  at ..." (a stage: its status, its code)
  const at = /^(\w+)(?:\s+(\w+))?\s+at (\d{4}-\d\d-\d\d \d\d:\d\d) UTC$/.exec(value);
  const unix = at ? Date.parse(`${at[3]!.replace(" ", "T")}Z`) / 1000 : NaN;
  if (!at || !fmt || Number.isNaN(unix)) return value;
  const word = lookup(t, `approval.value.reverse.verdict.${at[1]}`) ?? lookup(t, `approval.value.relay.stage.${at[1]}`) ?? at[1]!;
  return t("approval.value.reverse.checked", { what: at[2] ? `${word} (${at[2]})` : word, time: fmt.dateTime(unix) });
}

/** "7 -> 14 days" / "24 -> 48 hours": a retention setting changing. */
function retentionText(t: T, value: string): string | null {
  const m = /^(\d+) -> (\d+) (days|hours)$/.exec(value);
  if (!m) return null;
  const unit = (n: string) => t.n(m[3] === "days" ? "approval.value.days" : "approval.value.hours", Number(n));
  return t("common.fromTo", { from: unit(m[1]!), to: unit(m[2]!) });
}

// a profile's subscription formats, as the panel names them ("singbox_json: xhttp"), by the profiles screen's short names
const formatKey: Record<string, MessageKey> = {
  base64_uris: "profiles.fmt.base64",
  mihomo_yaml: "profiles.fmt.mihomo",
  xray_json: "subs.fmt.xray",
  singbox_json: "profiles.fmt.singbox",
};

/** "mihomo_yaml: full", "singbox_json: xhttp" (the reason it drops the profile), "base64_uris: unavailable". */
function formatText(t: T, value: string): string {
  const m = /^(\w+): (\w+)$/.exec(value);
  if (!m) return value;
  const id = m[1]!;
  const status = m[2]!;
  const format = formatKey[id] ? t(formatKey[id]) : id;
  if (status === "full") return t("approval.value.format.yes", { format });
  if (status === "unavailable") return t("approval.value.format.no", { format });
  return t("approval.value.format.noWhy", { format, why: lookup(t, `profiles.fmt.why.${status}`) ?? status });
}

/** What a fact says, in the UI language where the panel's own wording is known. */
export function factText(t: T, f: Pick<Fact, "key" | "value" | "untrusted">, fmt?: Fmt): string {
  if (f.untrusted) return f.value;
  // a hidden value is matched by its real text; only the panel's own words come of it, anything else stays hidden
  const real = reveal(f.value);
  const out = panelText(t, { ...f, value: real }, fmt);
  return out === real ? f.value : out;
}

function panelText(t: T, f: Pick<Fact, "key" | "value">, fmt?: Fmt): string {
  if (f.value === "true" || f.value === "false") return yesNo(t, f.value);
  if (f.key === "progress") {
    const m = /^(\d+) of (\d+) nodes finished$/.exec(f.value);
    if (m) return t("approval.value.progress", { done: m[1]!, total: m[2]! });
  }
  if (f.key === "format") return formatText(t, f.value);
  // an inbound's warning codes, joined: "none", or "port_lossy, warp_missing"
  if (f.key === "warnings") return f.value === "none" ? t("approval.value.none") : f.value.split(", ").map((c) => lookup(t, `approval.value.warn.${c}`) ?? c).join("; ");
  const key = knownValues[f.value];
  if (key) return t(key);
  // why an OS update cannot start: the code of the panel's own answer, worded as the OS update screens word it
  if (f.key === "update_block") return lookup(t, `os.block.${f.value}`) ?? f.value;
  if (f.key === "reverse_bridge" || f.key === "reverse_reach") return reverseText(t, f.value, fmt);
  return tokenWords(t, f.key, f.value) ?? retentionText(t, f.value) ?? f.value;
}

/** A piece of a fact as the owner reads it: the panel's words, or a value from data (a name) that goes on a plate of its own. */
export type Piece = string | { data: string };

const resetKey: Record<string, MessageKey> = {
  none: "users.reset.none",
  day: "users.reset.day",
  week: "users.reset.week",
  month: "users.reset.month",
  rolling_month: "users.reset.rolling",
};
const appsKey: Record<string, MessageKey> = {
  default: "approval.value.apps.both", // no choice given: both apps are on
  both: "approval.value.apps.both",
  happ: "approval.value.apps.happ",
  amnezia: "approval.value.apps.amnezia",
  "both+telegram": "approval.value.apps.bothTg",
  "happ+telegram": "approval.value.apps.happTg",
  "amnezia+telegram": "approval.value.apps.amneziaTg",
};

/** One side of a "from -> to" change, by the field it belongs to; the raw value where there is no better word. */
function changeSide(t: T, fmt: Fmt, key: string, v: string): string {
  const n = Number(v);
  switch (key) {
    case "quota":
      return n === 0 ? t("approval.value.unlimited") : fmt.bytes(n);
    case "quota_reset":
      return resetKey[v] ? t(resetKey[v]) : v;
    case "expires":
      return n === 0 ? t("approval.value.noTerm") : fmt.date(n);
    case "speed_limit":
    case "device_speed_limit":
      return n === 0 ? t("approval.value.noLimit") : fmt.mbit(n);
    case "apps":
      return appsKey[v] ? t(appsKey[v]) : v;
    case "app_mistgate": // the Mistgate app switch: on or off
      return lookup(t, `approval.value.${v}`) ?? v;
    case "nodes":
      return v === "all" ? t("approval.value.allNodes") : /^\d+$/.test(v) ? t.n("approval.value.nodes", n) : v;
    case "kind": // an app of the subscription page: happ, amnezia
      return lookup(t, `subs.kind.${v}`) ?? v;
    case "recommended":
      return yesNo(t, v);
  }
  return tokenWords(t, key, v) ?? yesNo(t, v);
}

/** "Node is unreachable · Critical": the health screen's title where it needs no values, else a word of its own. */
function alertWords(t: T, kind: string, severity: string): string {
  const title = `health.alert.${kind}.title`;
  const what = lookup(t, `approval.alert.${kind}`) ?? (hasKey(title) && !en[title].includes("{") ? t(title) : kind);
  return [what, lookup(t, `hl.sev.${severity}`) ?? severity].filter(Boolean).join(" · ");
}

/** A message with its values filled in, where each value from data becomes a plate of its own. */
function withPlates(template: string, vars: Record<string, string>, data: readonly string[]): Piece[] {
  const out: Piece[] = [];
  for (const s of template.split(/(\{\w+\})/)) {
    const name = /^\{(\w+)\}$/.exec(s)?.[1];
    const piece: Piece = name === undefined ? s : data.includes(name) ? { data: vars[name] ?? "" } : (vars[name] ?? "");
    const last = out.at(-1);
    if (typeof piece === "string" && typeof last === "string") out[out.length - 1] = last + piece;
    else if (piece !== "") out.push(piece);
  }
  return out;
}

// relay_plan (internal/panel/mcp/tools_relay.go): the panel's own English sentences, matched exactly and one after another (an
// effect is two of them joined); a value that is not made of them reads as it came.
const relaySentences: [string, MessageKey][] = [
  ["The entry node only sees who connects and how much, never contents or keys; accounting, limits and credentials stay on the exit.", "approval.value.relay.entryNote"],
  [
    'Once it is on, everyone who may use that server and may use the entry node gets a second server marked "via" and the entry\'s country in their subscription at its next refresh (every 12 hours by default); the servers they already use do not change.',
    "approval.value.relay.onNote",
  ],
  ['At their next subscription refresh the second server marked "via" leaves the subscriptions; anyone using it has to pick another server.', "approval.value.relay.offNote"],
  ['People who use the second server marked "via" need their subscription refreshed to get the new port.', "approval.value.relay.portNote"],
  ["A relay that is on installs the new forward and the path is checked from outside; if that fails the relay is switched off.", "approval.value.relay.portOnNote"],
  [
    "after it is made the entry tries the exit's server (leg), then the relay is switched on and a third node reaches the exit through the entry (path); if either fails the relay stays switched off",
    "approval.value.relay.checks",
  ],
  ["the server has a hop range; the relay passes its one port only", "approval.value.relay.hop"],
];

function relaySentencesText(t: T, value: string): string | null {
  const out: string[] = [];
  let rest = value.trim();
  while (rest) {
    const hit = relaySentences.find(([sentence]) => rest.startsWith(sentence));
    if (!hit) return null;
    out.push(t(hit[1]));
    rest = rest.slice(hit[0].length).trim();
  }
  return out.length > 0 ? out.join(" ") : null;
}

/** "leg ok", "path fail (timeout)", "leg did not run": a stage of the relay's last check. */
function relayStage(t: T, text: string): string {
  const m = /^(?:leg|path) (?:(did not run)|(ok|fail|skipped)(?: \((.+)\))?)$/.exec(text);
  if (!m) return text;
  if (m[1]) return t("approval.value.relay.stage.none");
  const word = t(`approval.value.relay.stage.${m[2] as "ok"}`);
  return m[2] === "fail" && m[3] ? `${word} (${m[3]})` : word;
}

/** The facts of relay_plan in the UI language; null for any other fact, or a value the panel did not word this way. */
function relayWords(t: T, fmt: Fmt, f: Pick<Fact, "key" | "value" | "untrusted">): Piece[] | null {
  const v = reveal(f.value);
  switch (f.key) {
    case "exit_seen_from_inside":
    case "entry_seen_from_inside": {
      // the verdict is the panel's word; the networks come from the probes, so they stay on a plate of their own
      const m = /^(ok|partial|blocked|listed|no_data)(?:, dark for (.+))?$/.exec(v);
      if (!m) return null;
      const verdict = t(`approval.value.relay.country.${m[1] as "ok"}`);
      return m[2] ? withPlates(t("approval.value.relay.dark", { verdict, networks: "{networks}" }), { networks: veilText(m[2]) }, ["networks"]) : [verdict];
    }
  }
  if (f.untrusted) return null;
  switch (f.key) {
    case "action":
      return hasKey(`approval.value.action.${v}`) ? [t(`approval.value.action.${v}` as MessageKey)] : null;
    case "switched_on":
      return [yesNo(t, v)];
    case "entry_port": {
      const auto = /^chosen by the panel: the exit's port (\d+) when it is free on the entry, else a free one$/.exec(v);
      if (auto) return [t("approval.value.relay.portAuto", { port: auto[1]! })];
      const move = /^(\d+) -> (\d+)$/.exec(v);
      return move ? [t("common.fromTo", { from: move[1]!, to: move[2]! })] : null;
    }
    case "entry_reaches_exit": {
      const m = /^(reach|partial|blocked|no_data)(?: \((\w*)\))?$/.exec(v);
      if (!m) return null;
      const key = m[1] === "reach" ? (m[2] === "refs_pass" ? "refs" : "tspu") : m[1];
      return [t(`approval.value.relay.reach.${key as "tspu"}`)];
    }
    case "last_check": {
      if (v === "never checked") return [t("approval.value.relay.neverChecked")];
      const m = /^(\d{4}-\d\d-\d\d \d\d:\d\d) UTC: (leg .+), (path .+)$/.exec(v);
      const unix = m ? Date.parse(`${m[1]!.replace(" ", "T")}Z`) / 1000 : NaN;
      if (!m || Number.isNaN(unix)) return null;
      return [t("approval.value.relay.lastCheck", { time: fmt.dateTime(unix), leg: relayStage(t, m[2]!), path: relayStage(t, m[3]!) })];
    }
    case "checks":
    case "warning":
    case "effect": {
      const text = relaySentencesText(t, v);
      return text ? [text] : null;
    }
  }
  return null;
}

/**
 * A fact in the UI language. A coded fact (ApprovalFact.code, its values in params) is worded here; a value from data
 * stays on a plate of its own, inside the words or instead of them; an unknown code reads as the panel wrote it.
 */
export function factWords(t: T, fmt: Fmt, f: Pick<Fact, "key" | "value" | "untrusted" | "code" | "params" | "untrustedParams">): Piece[] {
  const p = f.params ?? {};
  // sides from data (an app's link, a profile's name or setting): each on a plate of its own, every side when the whole fact is data
  if (f.code === "change" && f.untrustedParams?.length) return withPlates(t("common.fromTo"), p, f.untrusted ? ["from", "to"] : f.untrustedParams);
  // a coded fact with names from data: the panel's sentence of the code, each name on a plate of its own
  const sentence = f.code ? plateSentence(t, f) : null;
  if (sentence) return sentence;
  const relay = relayWords(t, fmt, f);
  if (relay) return relay;
  if (f.untrusted) return [{ data: f.value }];
  const num = (k: string) => Number(reveal(p[k] ?? "0"));
  // the panel's words for a hidden value; a value it has no word for stays hidden
  const worded = (v: string, words: (real: string) => string) => {
    const real = reveal(v);
    const out = words(real);
    return out === real ? v : out;
  };
  const side = (key: string, v: string) => worded(v, (real) => changeSide(t, fmt, key, real));
  switch (f.code ?? "") {
    case "":
      // a size in bytes is written as the screens write it
      return [f.key === "bytes" && /^\d+$/.test(reveal(f.value)) ? fmt.bytes(Number(reveal(f.value))) : factText(t, f, fmt)];
    case "boolean":
      return [worded(p.value ?? f.value, (v) => yesNo(t, v))];
    case "utc_offset": {
      // the offset of an update schedule's time zone, in minutes: "UTC+03:00"
      const m = num("minutes");
      return [`UTC${m < 0 ? "-" : "+"}${String(Math.trunc(Math.abs(m) / 60)).padStart(2, "0")}:${String(Math.abs(m) % 60).padStart(2, "0")}`];
    }
    case "transport":
      return [lookup(t, `approval.value.transport.${reveal(p.value ?? "")}`) ?? p.value ?? f.value];
    case "change":
      return [t("common.fromTo", { from: side(f.key, p.from ?? ""), to: side(f.key, p.to ?? "") })];
    case "quota":
      return [num("bytes") === 0 ? t("approval.value.unlimited") : `${fmt.bytes(num("bytes"))}, ${side("quota_reset", p.reset ?? "")}`];
    case "never":
      return [t("approval.value.noTerm")];
    case "days":
      return [t.n("approval.value.days", num("n"))];
    case "all":
      return [t("approval.value.allNodes")];
    case "some":
      return [t.n("approval.value.nodes", num("n"))];
    case "seconds":
      return [fmt.duration(num("n"))];
    case "time":
      return [num("unix") === 0 ? t("approval.value.never") : fmt.dateTime(num("unix"))];
    case "bytes":
      return [fmt.bytes(num("bytes"))];
    case "progress":
      return [t("approval.value.progress", { done: p.done ?? "", total: p.total ?? "" })];
    case "alert":
      return [alertWords(t, p.kind ?? "", p.severity ?? "")];
    case "user_change_limit":
      return [t("approval.value.user_change_limit", { used: p.used ?? "", limit: p.limit ?? "" })];
  }
  const apps = f.key === "apps" ? appsKey[reveal(f.code)] : undefined;
  if (apps) return [t(apps)];
  if (f.key === "kind") return [changeSide(t, fmt, "kind", f.code)];
  if (f.key === "fix") {
    // the code is the doctor's fix id; restart_inbound names its profile, a name from data
    const full = `approval.value.fix.${f.code}`;
    // a profile's name is data whatever the server says about it
    if (p.profile !== undefined && hasKey(full)) return withPlates(t(full), p, [...(f.untrustedParams ?? []), "profile"]);
    return [lookup(t, `health.fix.${f.code}.label`) ?? f.value];
  }
  return [valueWords(t, `approval.value.${f.code}`, p) ?? factText(t, f, fmt)];
}

/** The codes factWords words itself, one by one (every other code has a message "approval.value.<code>"; plan-vocabulary.test.ts). */
export const structuralCodes = ["change", "quota", "never", "days", "all", "some", "seconds", "time", "bytes", "progress", "alert", "user_change_limit", "boolean", "default", "replaces", "direct_in_subscriptions", "utc_offset", "transport"];

/** A message of a coded fact with its values; a plural one ("a|b") by {n}. Null when the dictionary has no such message. */
function valueWords(t: T, key: string, p: Record<string, string>): string | null {
  if (!hasKey(key)) return null;
  return en[key].includes("|") && p.n !== undefined ? t.n(key, Number(p.n), p) : t(key, p);
}

const replacedWords: Record<string, MessageKey> = {
  builtin: "approval.value.replaces.builtin",
  panel: "approval.value.replaces.panel",
  dir: "approval.value.replaces.dir",
  own: "approval.value.replaces.site",
  site: "approval.value.replaces.site",
};

/** The coded facts whose values include names from data: the sentence is the panel's, the names sit on plates. Null for any other fact. */
function plateSentence(t: T, f: Pick<Fact, "key" | "value" | "code" | "params" | "untrustedParams">): Piece[] | null {
  const p = f.params ?? {};
  if (f.code === "replaces") {
    // what the target shows now, which the site replaces: "the panel: its directory", "de1: the site Bakery"
    const target = p.target ?? t("approval.value.thePanel");
    const key = replacedWords[reveal(p.previous ?? "")];
    if (!key) return null;
    return withPlates(t(key), { target, site: p.site ?? "" }, [...(p.target ? ["target"] : []), "site"]);
  }
  if (f.code === "direct_in_subscriptions") {
    return withPlates(t(p.included === "true" ? "approval.value.direct.on" : "approval.value.direct.off"), p, ["profile", "protocol"]);
  }
  return null;
}

/**
 * What came of an approved change, or why it failed, in the UI language (Approval.outcome_code). Null when the code has
 * no wording here: the UI then shows the panel's own line.
 */
export function outcomeText(t: T, fmt: Fmt, a: Pick<Approval, "state" | "outcomeCode" | "outcomeParams">): string | null {
  const code = a.outcomeCode;
  if (!code) return null;
  if (a.state === ApprovalState.FAILED) {
    // a change that would have stopped the node's mirror or the routers' gate says so in the same words as on the profile's own screen
    const why = code === "sub_mirror_inbound_unfit" || code === "router_gate_inbound_unfit" ? t(`err.${code}`, subHostVars(t, a.outcomeParams ?? {})) : lookup(t, `approval.fail.${code}`);
    return why ? t("approval.failed", { text: why }) : null;
  }
  const key = `approval.outcome.${code}`;
  if (!hasKey(key) && !hasKey(`${key}.${a.outcomeParams?.direction}`)) return null;
  const p = a.outcomeParams ?? {};
  if (p.seconds !== undefined) return t(key as MessageKey, { time: fmt.duration(Number(p.seconds)) });
  // a code with variants: by direction (a speed test), by where a site went (nodes, the panel, both)
  const variant = code === "decoy_site_assigned" ? (Number(p.n) > 0 ? (p.panel === "true" ? "both" : "") : "panel") : (p.direction ?? "");
  const used = (variant ? `${key}.${variant}` : key) as MessageKey;
  if (!hasKey(used)) return null;
  return en[used].includes("|") && p.n !== undefined ? t.n(used, Number(p.n), p) : t(used, p);
}

// ---------------------------------------------------------------------------------------------------
// Errors and changes. Create, revoke and approve each ask for a fresh step-up (useStepUp runs the dialog and repeats the call).

/** A failed call as one sentence: the panel's short English messages are replaced, the rest goes through errorText. */
export function callErrorText(e: unknown, t: T): string {
  switch (ConnectError.from(e).code) {
    case Code.ResourceExhausted:
      return t("int.err.limit");
    case Code.AlreadyExists:
      return t("int.err.nameTaken");
    case Code.NotFound:
      return t("int.err.gone");
    case Code.FailedPrecondition:
      return t("int.err.notWaiting");
    default:
      return errorText(e, t);
  }
}

export type NewToken = { name: string; profile: TokenProfile; ttlDays: number; rateLimitPerMin: number; allowBulkUserChanges: boolean; allowNodeAddresses: boolean };

/** A read-only token changes nobody: the hourly limit of user changes and its exemption mean nothing for it. */
export const changesUsers = (profile: TokenProfile) => profile !== TokenProfile.READONLY;

export function useTokenActions() {
  const t = useT();
  const toast = useToast();
  const qc = useQueryClient();
  const guard = useStepUp();
  const refresh = () => qc.invalidateQueries({ queryKey: tokensQuery.queryKey });
  const fail = (e: unknown) => {
    if (!isStepUpCancelled(e)) toast.error(callErrorText(e, t));
  };

  // The secret goes to `onSecret` and nowhere else: it must not sit in the mutation cache after the dialog is closed.
  const create = useMutation({
    mutationFn: async ({ token, onSecret }: { token: NewToken; onSecret: (secret: string) => void }) => {
      const r = await guard(() => apiTokens.createApiToken(token), token.allowNodeAddresses ? t("aip.adr.newWhat", { name: token.name }) : undefined);
      onSecret(r.secret);
      return r.token?.name ?? token.name;
    },
    onSuccess: (name) => toast(t("int.tok.created", { name })),
    onError: fail,
    onSettled: refresh,
  });
  const revoke = useMutation({
    mutationFn: async (tok: { id: string; name: string }) => {
      await guard(() => apiTokens.revokeApiToken({ id: tok.id }));
      return tok.name;
    },
    onSuccess: (name) => toast(t("int.tok.revoked", { name })),
    onError: fail,
    onSettled: refresh,
  });
  // The exemption from the hourly limit of user changes: the owner's call, behind the step-up like the token itself.
  const setBulk = useMutation({
    mutationFn: async (tok: { id: string; name: string; allow: boolean }) => {
      await guard(() => apiTokens.setApiTokenBulk({ id: tok.id, allow: tok.allow }));
      return tok;
    },
    onSuccess: (tok) => toast(t(tok.allow ? "int.tok.bulk.saved.on" : "int.tok.bulk.saved.off", { name: tok.name })),
    onError: fail,
    onSettled: refresh,
  });
  // Whether the token sees node addresses (PnAI "Токены: адреса нод"): the owner's call, behind the step-up; its own failure line.
  const setAdr = useMutation({
    mutationFn: async (tok: { id: string; name: string; allow: boolean }) => {
      await guard(() => apiTokens.setApiTokenNodeAddresses({ id: tok.id, allow: tok.allow }), tok.allow ? t("aip.adr.what", { name: tok.name }) : undefined);
      return tok;
    },
    onSuccess: (tok) => toast(t(tok.allow ? "aip.adr.savedOn" : "aip.adr.savedOff", { name: tok.name })),
    onError: (e) => {
      if (!isStepUpCancelled(e)) toast.error(t("aip.adr.fail"));
    },
    onSettled: refresh,
  });
  return { create, revoke, setBulk, setAdr };
}

export function useApprovalActions() {
  const t = useT();
  const toast = useToast();
  const qc = useQueryClient();
  const guard = useStepUp();
  const settled = () => qc.invalidateQueries({ queryKey: ["approvals"] });
  const fail = (e: unknown) => {
    if (!isStepUpCancelled(e)) toast.error(callErrorText(e, t));
  };
  // a node_install approval also carries the owner's login choice (the panel key or the SSH password) and the host key they confirmed
  // The variables carry the SSH password: with gcTime 0 the caller's reset when it settles drops the finished mutation, and
  // the password with it, from the mutation cache at once (by default it would stay there for five minutes).
  const approve = useMutation({
    mutationFn: (req: { id: string; sshPassword?: string; usePanelKey?: boolean; confirmedFingerprint?: string }) => guard(() => approvals.approve(req)),
    gcTime: 0,
    onSuccess: () => toast(t("int.ap.approved")),
    onError: fail,
    onSettled: settled,
  });
  // refusing is always safe: no step-up
  const reject = useMutation({
    mutationFn: (id: string) => approvals.reject({ id }),
    onSuccess: () => toast(t("int.ap.rejected")),
    onError: fail,
    onSettled: settled,
  });
  return { approve, reject, busy: approve.isPending || reject.isPending };
}

/**
 * A broadcast plan (`user_broadcast`) as the board draws it: who gets it in the broadcast screen's words, the text whole (a long text comes in
 * "(i/n) " pieces), the sound and the channels; the facts the view does not show itself stay for the generic list.
 */
export type BroadcastPlan = { title: Piece[]; who: Piece[]; text: string; loud: boolean; where: "both" | "tg" | "app"; reach?: Fact; notBefore: number };
export function broadcastPlan(t: T, facts: readonly Pick<Fact, "key" | "value" | "untrusted" | "code" | "params" | "untrustedParams">[]): BroadcastPlan {
  const texts = facts.filter((f) => f.key === "broadcast_text").map((f) => f.value);
  const text = texts.length > 1 ? texts.map((v) => v.replace(/^\(\d+\/\d+\) /, "")).join("") : (texts[0] ?? "");
  const aud = facts.find((f) => f.key === "broadcast_audience");
  const p = aud?.params ?? {};
  const who: Piece[] =
    aud?.code === "broadcast_group"
      ? withPlates(t("bc.who.group", { name: "{name}" }), { name: p.names ?? "" }, ["name"])
      : aud?.code === "broadcast_users"
        ? [t.n("bc.who.users", Number(p.n ?? 0))]
        : [t("bc.who.all")];
  const ch = reveal(facts.find((f) => f.key === "broadcast_channels")?.value ?? "");
  const loud = facts.find((f) => f.key === "broadcast_loud");
  const next = facts.find((f) => f.key === "broadcast_not_before");
  // the title with who in it ("Broadcast to people: group Family"), the group's name on its plate
  const [before = "", after = ""] = t("bc.ap.title", { who: "\u0000" }).split("\u0000");
  return {
    title: [before, ...who, after].filter((x) => x !== ""),
    who,
    text,
    loud: reveal(loud?.params?.value ?? loud?.value ?? "") === "true",
    where: ch === "Telegram" ? "tg" : ch === "Mistgate app" ? "app" : "both",
    reach: facts.find((f) => f.key === "broadcast_reach") as Fact | undefined,
    notBefore: Number(reveal(next?.params?.unix ?? "0")),
  };
}
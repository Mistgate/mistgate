import { queryOptions, useQuery } from "@tanstack/react-query";
import type { GetIntegrationStatusResponse } from "@/gen/mistgate/admin/v1/integrations_pb";
import type { MessageKey } from "@/i18n/en";
import { integrationStatus } from "./api";
import { plain, type Plain } from "./plain";

// The registry of the panel's outside links (IntegrationStatusService, notes/integrations-inventory.md 5.4): one read of every row, with one
// status model. The server sends a state, a short code of a fixed dictionary and a few numbers, never a secret; the SPA writes the words
// (i18n/igreg.ts). Every admin reads it; a row that is the owner's to see comes as "needs_owner" with nothing in it.

export type IntegrationStatus = Plain<GetIntegrationStatusResponse>;
export type IgRow = IntegrationStatus["rows"][number];

export const igPollMs = 60_000;

export const integrationStatusQuery = queryOptions({
  queryKey: ["integration-status"],
  queryFn: async ({ signal }) => plain(await integrationStatus.getIntegrationStatus({}, { signal })),
  refetchInterval: igPollMs,
});

/** What the registry draws for a row: the board's eight states (colour only on the first four), plus the one a non-owner gets. */
export type Kind = "ok" | "warn" | "crit" | "wait" | "off" | "none" | "edge" | "blind" | "no" | "owner";

/** The board's state of a row. The watcher that the panel has not heard of is "blind" (the panel cannot tell "none" from "down"); the Cloudflare edition row on a VPS says "not in this edition". */
export function kindOf(r: Pick<IgRow, "id" | "state" | "reason">): Kind {
  switch (r.state) {
    case "ok":
      return "ok";
    case "degraded":
      return "warn";
    case "broken":
      return "crit";
    case "needs_action":
      return "wait";
    case "off":
      return r.id === "edge_edition" ? "edge" : "off";
    case "not_configured":
      return r.id === "panel_watcher" && r.reason === "not_seen" ? "blind" : "none";
    case "edition_unavailable":
      return "edge";
    case "needs_owner":
      return "owner";
    default:
      return "none";
  }
}

/** The kinds that need a look: the registry's "Требует внимания" card, a group's count and the menu's number. */
export const isBad = (k: Kind) => k === "crit" || k === "warn" || k === "wait";
/** The kinds that call for the assistant (the ones a person cannot just wait out). */
export const isBroken = (k: Kind) => k === "crit" || k === "warn";

const severity: Record<Kind, number> = { crit: 0, wait: 1, warn: 2, ok: 3, off: 4, none: 5, edge: 6, blind: 7, no: 8, owner: 9 };
/** The rows that need a look: broken first, then those that wait for the owner, then the unstable ones; the server's order inside each. */
export function attention(rows: IgRow[]): IgRow[] {
  return rows
    .map((r, i) => ({ r, i, k: kindOf(r) }))
    .filter((x) => isBad(x.k))
    .sort((a, b) => severity[a.k] - severity[b.k] || a.i - b.i)
    .map((x) => x.r);
}

/** How many rows need a look (the number at Integrations in the menu). */
export const attentionCount = (rows: IgRow[]) => rows.filter((r) => isBad(kindOf(r))).length;

/** The number beside Integrations in the menu: every admin reads the registry, so every admin gets it. */
export function useIntegrationProblems(): number {
  const q = useQuery(integrationStatusQuery);
  return attentionCount(q.data?.rows ?? []);
}

/** The groups of the board and which column each sits in; the server's `group` is the key. An unknown group goes to the end of the second column. */
export const groupColumns: readonly (readonly string[])[] = [
  ["notify", "cloudflare", "addresses", "clients"],
  ["reach", "ai", "updates", "ops"],
];
export const knownGroups = new Set(groupColumns.flat());

export const groupKey = (g: string) => `igr.g.${g}` as MessageKey;
export const nameKey = (id: string) => `igr.n.${id}` as MessageKey;
export const descKey = (id: string) => `igr.d.${id}` as MessageKey;
export const kindKey = (k: Kind) => `igr.st.${k}` as MessageKey;

const reasons = new Set([
  "revoked", "unreachable", "conflict", "no_chat", "alerts_off", "same_as_owner", "unknown_state", "not_seen", "last_backup_failed", "retention_failed",
  "no_key", "waiting", "failing", "no_secret", "attention", "node_down", "no_admin_url", "not_ready", "bridge_down", "cert", "caa_lost", "check_failed",
  "unsupported", "needs_key", "limited", "no_answer", "skipped", "control_failed", "no_probes", "no_balance", "tier_too_low", "cap_reached", "edge",
  "no_token", "read_failed", "parser_broken",
]);
/** The words for a reason code, or null for a code the SPA has no words for (the caller then shows the code). */
export const reasonKey = (code: string): MessageKey | null => (reasons.has(code) ? (`igr.r.${code}` as MessageKey) : null);

/** The rows' own pages, where they differ from the server's `page`: the Telegram card and the watcher's values live inside Integrations now. */
const inside: Record<string, { tab: "telegram" | "ext" }> = { telegram_admin_bot: { tab: "telegram" }, panel_watcher: { tab: "ext" } };

export type Target = { to: string; search: Record<string, string>; where: MessageKey | null; inside: boolean };

/** Where the fix button of a problem row goes: the board sends a lost CAA record to "what to create outside", every other row to where it is set up. */
export function fixTargetOf(r: Pick<IgRow, "id" | "page" | "reason">): Target | null {
  if (r.id === "subscription_host" && r.reason === "caa_lost") return { to: "/integrations", search: { tab: "ext" }, where: "igr.w.ext", inside: true };
  return targetOf(r);
}

/** Where a row is set up: the route and its search, and the board's name of the place ("Настройки → Бэкапы"). */
export function targetOf(r: Pick<IgRow, "id" | "page">): Target | null {
  const own = inside[r.id];
  if (own) return { to: "/integrations", search: { tab: own.tab }, where: own.tab === "telegram" ? "igr.w.telegram" : "igr.w.ext", inside: true };
  const page = r.page;
  if (!page || !page.startsWith("/") || page.startsWith("//")) return null;
  const [path = "", query = ""] = page.split("?");
  const search = Object.fromEntries(new URLSearchParams(query));
  return { to: path, search, where: whereOf(path, search), inside: path === "/integrations" };
}

/** The board's names of the places the server sends rows to. */
function whereOf(path: string, search: Record<string, string>): MessageKey | null {
  const tab = search.tab;
  switch (path) {
    case "/settings/backups":
      return "igr.w.backups";
    case "/settings/security":
      return "igr.w.security";
    case "/settings/domains":
      return "igr.w.domains";
    case "/settings/system":
      return "igr.w.system";
    case "/settings/notify":
      return "igr.w.notify";
    case "/ai":
      return tab === "mcp" ? "igr.w.mcp" : tab === "approvals" ? "igr.w.approvals" : tab === "tasks" ? "igr.w.tasks" : "igr.w.assistant";
    case "/reachability":
      return "igr.w.sources";
    case "/subscriptions":
      return "igr.w.rules";
    case "/decoys":
      return "igr.w.decoys";
    case "/nodes":
      return "igr.w.exit";
    case "/updates":
      return "igr.w.updates";
    default:
      return null;
  }
}

/** The MCP tools that belong to a row: what an agent may read or plan about it. The names are the panel's (checked against the tool list in the test). Tokens, secrets and keys are never among them. */
export const toolsOf: Record<string, readonly string[]> = {
  telegram_admin_bot: [],
  telegram_people_bot: ["user_notify_settings_get", "user_notify_settings_set_plan", "user_notify_settings_set_apply", "user_notify_log", "user_broadcast_plan", "user_broadcast_apply"],
  panel_watcher: [],
  assistant: [],
  mcp_tokens: ["audit_search"],
  approvals: ["proposals_list", "automation_get"],
  scheduled_tasks: ["tasks_list", "task_get", "task_runs", "task_run_now", "task_create_plan", "task_update_plan", "task_delete_plan"],
  turnstile: [],
  backups: ["backup_status"],
  warp: ["warp_status", "warp_restart_plan", "warp_restart_apply", "warp_reregister_plan", "warp_reregister_apply"],
  domains: [],
  subscription_host: ["subscription_host_get", "subscription_host_set_plan", "subscription_host_move_plan", "subscription_host_disable_plan", "subscription_host_caa_waive_plan"],
  client_api: ["client_api_settings", "client_logs", "outdated_devices"],
  decoy_photos: ["decoy_sites_list"],
  updates: ["updates_status", "os_updates_status", "update_timezone_plan", "update_download_timeout_plan"],
  metrics: ["panel_logs", "panel_resources", "log_level_plan", "retention_status"],
  reach_globalping: ["checks_results", "reachability_history"],
  reach_blocklists: ["checks_results", "reachability_history"],
  reach_tspuprobe: ["checks_results", "node_tspu_matrix"],
  reach_cheburcheck: ["checks_results", "reachability_history"],
  reach_bsbord: ["checks_results", "reachability_history"],
  reach_klick: ["klick_reports"],
  reach_ownprobe: [],
  edge_edition: [],
};
/** The tool every row has: it reads this very registry. */
export const statusTool = "integrations_status";

/** The button a problem row gets, where the board names the fix; the rest say "Open". */
export function fixKey(r: Pick<IgRow, "id" | "reason">): MessageKey {
  if (r.id === "telegram_admin_bot" && r.reason === "revoked") return "igr.act.token";
  if (r.id === "backups") return "igr.act.backups";
  if (r.id === "subscription_host" && r.reason === "caa_lost") return "igr.act.record";
  if (r.id === "reach_ownprobe") return "igr.act.probes";
  return "igr.act.open";
}

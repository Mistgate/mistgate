import type { IntegrationStatus } from "@/lib/igstatus";

// Development only. The rows of the registry as the panel's IntegrationStatusService answers (proto/mistgate/admin/v1/integrations.proto), made up: the registry of the board
// (PnIg) with its three views. The ids, groups, pages and the graph (dependsOn, affects) are the server's own constants (internal/panel/integrations/integrations.go);
// the states and reasons are the board's story: the admins' bot lost its token, so the backup that failed told nobody.
//   "problems": the board's first view; "calm": the third (everything works); anything else a scene says on top of them is a modifier of `rows`.

const NOW = Math.floor(Date.now() / 1000);
const H = 3600;

type Spec = { id: string; group: string; page: string; ownerOnly?: boolean; dependsOn?: string[]; affects?: string[] };
const reach = (s: string) => `/reachability?tab=sources&source=${s}`;
const specs: Spec[] = [
  { id: "telegram_admin_bot", group: "notify", page: "/integrations", dependsOn: ["domains"], affects: ["telegram_people_bot", "panel_watcher", "backups", "updates", "approvals"] },
  { id: "telegram_people_bot", group: "notify", page: "/settings/notify", dependsOn: ["telegram_admin_bot"] },
  { id: "panel_watcher", group: "notify", page: "/integrations", dependsOn: ["telegram_admin_bot", "domains"] },
  { id: "assistant", group: "ai", page: "/ai", ownerOnly: true, affects: ["approvals", "scheduled_tasks"] },
  { id: "mcp_tokens", group: "ai", page: "/ai?tab=mcp", ownerOnly: true, affects: ["approvals"] },
  { id: "approvals", group: "ai", page: "/ai?tab=approvals", ownerOnly: true, dependsOn: ["telegram_admin_bot"] },
  { id: "scheduled_tasks", group: "ai", page: "/ai?tab=tasks", affects: ["telegram_admin_bot"] },
  { id: "turnstile", group: "cloudflare", page: "/settings/security", ownerOnly: true, dependsOn: ["domains"] },
  { id: "backups", group: "cloudflare", page: "/settings/backups", ownerOnly: true, dependsOn: ["telegram_admin_bot"], affects: ["updates"] },
  { id: "warp", group: "cloudflare", page: "/nodes", dependsOn: ["updates"] },
  { id: "domains", group: "addresses", page: "/settings/domains", ownerOnly: true, affects: ["telegram_admin_bot", "turnstile", "subscription_host", "reach_ownprobe", "panel_watcher"] },
  { id: "subscription_host", group: "addresses", page: "/settings/domains", dependsOn: ["domains", "updates"] },
  { id: "client_api", group: "clients", page: "/subscriptions?tab=rules", dependsOn: ["domains"] },
  { id: "decoy_photos", group: "clients", page: "/decoys", ownerOnly: true },
  { id: "updates", group: "updates", page: "/updates", affects: ["subscription_host", "warp"] },
  { id: "metrics", group: "ops", page: "/settings/system", ownerOnly: true },
  { id: "reach_globalping", group: "reach", page: reach("globalping") },
  { id: "reach_blocklists", group: "reach", page: reach("lists") },
  { id: "reach_tspuprobe", group: "reach", page: reach("tspu") },
  { id: "reach_cheburcheck", group: "reach", page: reach("cheburcheck") },
  { id: "reach_bsbord", group: "reach", page: reach("bsbord") },
  { id: "reach_klick", group: "reach", page: reach("klick") },
  { id: "reach_ownprobe", group: "reach", page: reach("probes"), dependsOn: ["domains"] },
  { id: "edge_edition", group: "cloudflare", page: "" },
];

type State = { state: string; reason?: string; count?: number; lastOk?: number };
const ok = (count = 0, lastOk = 0): State => ({ state: "ok", count, lastOk });

/** What each row says: the board's story (`calm` puts right what is broken in it). */
function states(calm: boolean): Record<string, State> {
  return {
    telegram_admin_bot: calm ? ok(2, NOW - 300) : { state: "broken", reason: "revoked", lastOk: NOW - 18 * H },
    telegram_people_bot: ok(14, NOW - 40 * 60),
    panel_watcher: { state: "not_configured", reason: "not_seen" },
    assistant: ok(1),
    mcp_tokens: ok(2, NOW - H),
    approvals: calm ? ok() : { state: "needs_action", reason: "waiting", count: 1 },
    scheduled_tasks: ok(),
    turnstile: { state: "off" },
    backups: calm ? ok(0, NOW - 6 * H) : { state: "broken", reason: "last_backup_failed", lastOk: NOW - 30 * H },
    warp: ok(2),
    domains: ok(),
    subscription_host: calm ? ok() : { state: "degraded", reason: "caa_lost", lastOk: NOW - 2 * H },
    client_api: ok(),
    decoy_photos: { state: "not_configured" },
    updates: ok(0, NOW - 20 * 60),
    metrics: { state: "not_configured" },
    reach_globalping: ok(0, NOW - 3 * 60),
    reach_blocklists: ok(0, NOW - 40 * 60),
    reach_tspuprobe: ok(0, NOW - 40 * 60),
    reach_cheburcheck: { state: "off" },
    reach_bsbord: { state: "off" },
    reach_klick: ok(),
    reach_ownprobe: calm ? ok(2, NOW - 5 * 60) : { state: "degraded", reason: "no_answer", count: 1, lastOk: NOW - 6 * H },
    edge_edition: { state: "off" },
  };
}

/**
 * The answer of GetIntegrationStatus, in the shape the query cache holds (plain numbers). `owner: false` is a helper or an observer: the rows that are the owner's
 * to see come as "needs_owner" with nothing in them.
 */
export function registryData(opts: { calm?: boolean; owner?: boolean; edge?: boolean } = {}): IntegrationStatus {
  const st = states(!!opts.calm);
  if (opts.edge) st.edge_edition = { state: "ok", reason: "edge", count: 12 };
  const rows = specs.map((s) => {
    const x = st[s.id]!;
    const hidden = s.ownerOnly && opts.owner === false;
    return {
      id: s.id,
      group: s.group,
      state: hidden ? "needs_owner" : x.state,
      reason: hidden ? "" : (x.reason ?? ""),
      checkedUnix: NOW - 120,
      lastOkUnix: hidden ? 0 : (x.lastOk ?? 0),
      count: hidden ? 0 : (x.count ?? 0),
      page: s.page,
      dependsOn: s.dependsOn ?? [],
      affects: s.affects ?? [],
    };
  });
  return { rows, checkedUnix: NOW - 120 };
}

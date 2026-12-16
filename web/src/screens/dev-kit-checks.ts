import { Code, ConnectError } from "@connectrpc/connect";
import { nodeCheck } from "@/lib/api";

// Development only: the panel behind the node checks (NodeCheckService) for the scenes of the dev kit. The data is in the proto's shape and made up:
// the nodes de1, nl1, fi1 and msk1, the operators A to E, the documentation networks; nothing leaves the page.
//   node page:     /dev-kit?only=nodepage-frame&tab=checks&cq=<kind>[&ck=<section>][&ip=6][&state=calm|down|viewer][&lang=…][&theme=…]
//   Nodes view:    /dev-kit?only=nodes-page&state=checks
//   Reachability:  /dev-kit?only=reach-page&state=ports
// the speed card (ck=speed) follows the same kinds: never, queued, running, stale, error, unsupported, offline and retry (a press is answered "too soon") are its states; paused (the button waits an hour), notarget (no node in Russia) and targetoff (none of them is connected) are its own
// kind: now (what the panel serves today: the IP region is built, the sites are not, Unimplemented; the databases disagree on the country) | full (the sites are built too) | ok | ru (a node in Russia) | never | queued | running | partial | stale | error | unsupported | offline | retry | noip | dc

export const checkKinds = ["now", "full", "ok", "ru", "never", "queued", "running", "partial", "stale", "error", "unsupported", "offline", "retry", "noip", "dc", "fleet", "paused", "notarget", "targetoff"] as const;
export type CheckKind = (typeof checkKinds)[number];
export const checkKindOf = (s: string | null): CheckKind | undefined => (checkKinds.includes(s as CheckKind) ? (s as CheckKind) : undefined);

const NOW = () => Math.floor(Date.now() / 1000);
const H = 3600;

type Head = { check: string; family: number; state: string; error: string; startedUnix: number; finishedUnix: number; durationMs: number; trigger: string; agentCap: string; retryAfterS: number; progressDone: number; progressTotal: number };
function head(check: string, family: number, state: string, o: Partial<Head> = {}): Head {
  const never = state === "never_run" || state === "queued" || state === "running" || state === "no_ipv6";
  return { check, family, state, error: "", startedUnix: 0, finishedUnix: never ? 0 : NOW() - 2 * H, durationMs: 14_000, trigger: "schedule", agentCap: "", retryAfterS: 0, progressDone: 0, progressTotal: 0, ...o };
}

// the thirty networks of the country: the operators A to E, the cities, what they are, who asked
const cities = ["Moscow", "Saint Petersburg", "Kazan", "Novosibirsk", "Yekaterinburg", "Samara", "Rostov-on-Don", "Ufa", "Krasnoyarsk", "Perm", "Voronezh", "Volgograd", "Krasnodar", "Saratov", "Tyumen", "Omsk", "Chelyabinsk", "Nizhny Novgorod", "Irkutsk", "Khabarovsk", "Vladivostok", "Tomsk", "Kaliningrad", "Murmansk", "Sochi", "Tula", "Yaroslavl", "Kirov", "Penza", "Orenburg"];
const kinds = ["home", "mobile", "dc", "home", "mobile", "home"] as const;
const sources = ["globalping", "tspuprobe", "cheburcheck", "bsbord", "ownprobe"] as const;

type PortKind = "ok" | "partial" | "bad";
// which networks see 443/tcp: the share is the verdict
const stateAt = (i: number, kind: PortKind): string => {
  if (i % 15 === 7) return "probe_unusable";
  if (kind === "ok") return i === 4 || i === 11 ? "dpi_cut" : i === 17 ? "timeout" : "open";
  if (kind === "partial") return i % 4 === 1 ? "dpi_cut" : i % 9 === 5 ? "timeout" : "open";
  return i % 5 === 0 || i % 5 === 3 || i % 5 === 4 ? (i % 2 ? "dpi_cut" : "timeout") : "open";
};

function vantages(kind: PortKind, dcOnly = false) {
  return cities.map((city, i) => {
    const k = dcOnly ? "dc" : kinds[i % kinds.length]!;
    const s = stateAt(i, kind);
    return {
      city,
      region: "",
      asn: 64496 + (i % 5),
      org: `Operator ${"ABCDE"[i % 5]}`,
      kind: k,
      source: sources[i % sources.length]!,
      controlOk: true,
      atUnix: NOW() - 2 * H,
      ports: [
        { port: 443, proto: "tcp", state: s, rttMs: s === "open" ? 38 + ((i * 7) % 60) : 0, detail: "" },
        { port: 8443, proto: "tcp", state: i % 6 === 2 ? "dpi_cut" : "open", rttMs: i % 6 === 2 ? 0 : 41 + ((i * 5) % 50), detail: "" },
        { port: 8443, proto: "udp", state: sources[i % sources.length] === "ownprobe" ? "unsupported" : "not_tested", rttMs: 0, detail: "" },
      ],
    };
  });
}

function summarize(sites: ReturnType<typeof vantages>, port: number, proto: string, role: string, dcOnly: boolean) {
  const at = sites.map((v) => v.ports.find((p) => p.port === port && p.proto === proto)?.state ?? "not_tested");
  if (proto === "udp") return { port, proto, role, open: 0, answered: 0, total: sites.length, pct: 0, dpiCut: 0, refused: 0, timeout: 0, verdict: "unknown", confidence: "uncertain", note: "no_udp_probe_sources" };
  const count = (s: string) => at.filter((x) => x === s).length;
  const answered = at.filter((x) => x !== "probe_unusable" && x !== "unsupported" && x !== "not_tested").length;
  const open = count("open");
  const pct = answered ? Math.round((open / answered) * 100) : 0;
  return { port, proto, role, open, answered, total: sites.length, pct, dpiCut: count("dpi_cut"), refused: count("refused"), timeout: count("timeout"), verdict: answered === 0 ? "unknown" : pct >= 80 ? "ok" : pct >= 50 ? "partial" : "bad", confidence: dcOnly ? "dc_only" : "eyeball", note: "" };
}

const targets = [
  { nodeName: "de1", port: 443, proto: "tcp", verdict: "open", dpiHop: 0, rttMs: 51, note: "" },
  { nodeName: "de1", port: 8443, proto: "tcp", verdict: "open", dpiHop: 0, rttMs: 52, note: "" },
  { nodeName: "nl1", port: 443, proto: "tcp", verdict: "open", dpiHop: 0, rttMs: 44, note: "" },
  { nodeName: "nl1", port: 8443, proto: "tcp", verdict: "blocked", dpiHop: 6, rttMs: 0, note: "" },
  { nodeName: "fi1", port: 443, proto: "tcp", verdict: "open", dpiHop: 0, rttMs: 29, note: "" },
  { nodeName: "fi1", port: 8443, proto: "udp", verdict: "unknown", dpiHop: 0, rttMs: 0, note: "udp_not_supported_by_tspuprobe" },
];

/** The kind a node's reads follow: in the fleet scenes each node has its own look; on a node's page the kind is the page's. */
const kindOf = (nodeId: string, kind: CheckKind): CheckKind => (kind === "fleet" ? ({ nod_de1: "now", nod_nl1: "ok", nod_fi1: "partial", nod_msk1: "ru" } as Record<string, CheckKind>)[nodeId] ?? "ok" : kind);
const nameOf = (nodeId: string) => nodeId.replace(/^nod_/, "");

function matrix(nodeId: string, family: number, kind: CheckKind) {
  const k = kindOf(nodeId, kind);
  const base = { nodeId, nodeName: nameOf(nodeId), updatedUnix: NOW() - 2 * H, sources: [], summary: [] as unknown[], sites: [] as unknown[] };
  const idle = (state: string, o: Partial<Head> = {}) => ({ ...base, head: head("tspu_reach", family, state, o) });
  if (family === 6 && k === "noip") return idle("no_ipv6");
  if (k === "never") return idle("never_run");
  if (k === "retry") return idle("never_run", { retryAfterS: 540 });
  if (k === "queued") return idle("queued", { retryAfterS: 20 });
  if (k === "running") return idle("running", { startedUnix: NOW() - 38, progressDone: 17, progressTotal: 30 });
  if (k === "error") return idle("error", { error: "control_failed" });
  if (k === "unsupported") return idle("unsupported");
  if (k === "noip") return idle("no_ipv6");
  const pk: PortKind = k === "ok" || k === "full" ? "ok" : "partial";
  const sites = vantages(k === "ok" ? "ok" : pk, k === "dc");
  const state = k === "stale" ? "stale" : k === "partial" ? "partial" : k === "offline" ? "node_offline" : "done";
  const out = {
    ...base,
    head: head("tspu_reach", family, state, k === "stale" ? { finishedUnix: NOW() - 3 * 86400 } : k === "offline" ? { finishedUnix: NOW() - 5 * H } : {}),
    sites,
    summary: [
      summarize(sites, 443, "tcp", "reality", k === "dc"),
      summarize(sites, 8443, "tcp", "trojan", false),
      summarize(sites, 8443, "udp", "hysteria2", false),
    ],
  };
  if (k === "ru") {
    return { ...base, head: head("tspu_reach", family, "done"), outbound: { head: head("dpi_from_node", 4, "done"), referenceBlocked: "ok", referenceOpen: "ok", targets } };
  }
  return out;
}

function latency(nodeId: string, family: number, hours: number, kind: CheckKind) {
  const k = kindOf(nodeId, kind);
  const base = { nodeId, nodeName: nameOf(nodeId), windowHours: hours, groups: [] as unknown[] };
  const idle = (state: string, o: Partial<Head> = {}) => ({ ...base, head: head("ping_map", family, state, o) });
  if (family === 6 && k === "noip") return idle("no_ipv6");
  if (k === "never") return idle("never_run");
  if (k === "queued") return idle("queued");
  if (k === "running") return idle("running", { startedUnix: NOW() - 20, progressDone: 6, progressTotal: 20 });
  if (k === "error") return idle("error", { error: "no_network" });
  if (k === "unsupported") return idle("unsupported");
  if (k === "noip") return idle("no_ipv6");
  const lossy = k === "now" || k === "full" || k === "partial" || k === "dc" || k === "stale" || k === "fleet";
  const pt = (name: string, country: string, kind2: string, rtt: number, loss: number) => ({ name, country, kind: kind2, metric: "icmp_rtt", rttMs: rtt, lossPct: loss, samples: 60 });
  const worst = pt("Operator C, Kazan", "RU", "ownprobe-mobile", 112, 8.4);
  const groups = [
    {
      id: "ru",
      points: 12,
      noPoints: false,
      rttMinMs: 31,
      rttAvgMs: 48,
      rttMaxMs: 112,
      lossPct: lossy ? 2.1 : 0,
      lossyPoints: lossy ? 3 : 0,
      worst: lossy ? worst : undefined,
      items: [...(lossy ? [worst] : []), pt("Operator A, Moscow", "RU", "globalping", 31, 0), { name: "msk1", country: "RU", kind: "fleet-node", metric: "udp_loss", rttMs: 0, lossPct: lossy ? 0.4 : 0, samples: 150 }],
    },
    { id: "neighbors", points: 6, noPoints: false, rttMinMs: 22, rttAvgMs: 37, rttMaxMs: 64, lossPct: 0, lossyPoints: 0, worst: undefined, items: [pt("Operator B, Minsk", "BY", "globalping", 22, 0)] },
    { id: "europe", points: 8, noPoints: false, rttMinMs: 9, rttAvgMs: 21, rttMaxMs: 38, lossPct: 0, lossyPoints: 0, worst: undefined, items: [pt("Operator D, Paris", "FR", "globalping", 14, 0)] },
    { id: "world", points: 0, noPoints: true, rttMinMs: 0, rttAvgMs: 0, rttMaxMs: 0, lossPct: 0, lossyPoints: 0, worst: undefined, items: [] },
  ];
  return { ...base, head: head("ping_map", family, k === "stale" ? "stale" : k === "partial" ? "partial" : k === "offline" ? "node_offline" : "done", k === "stale" ? { finishedUnix: NOW() - 3 * 86400 } : {}), groups };
}

// the sources of the IP region: [id, country, ms, reason, kind]
type Src = [string, string, number, string, string];
const geo4: Src[] = [["cloudflare", "NL", 180, "ok", "online"], ["ipinfo", "DE", 260, "ok", "online"], ["ipwho_is", "NL", 310, "ok", "online"], ["country_is", "NL", 150, "ok", "online"], ["geojs", "NL", 290, "ok", "online"], ["ipquery", "NL", 330, "ok", "online"], ["ipapi_co", "", 0, "limited", "online"], ["ip_api", "", 0, "no_answer", "online"], ["iptoasn", "NL", 0, "ok", "offline"], ["dbip_lite", "NL", 0, "ok", "offline"]];
const geo6: Src[] = [["cloudflare", "DE", 190, "ok", "online"], ["ipinfo", "", 0, "unsupported_family", "online"], ["ipwho_is", "DE", 300, "ok", "online"], ["country_is", "NL", 160, "ok", "online"], ["geojs", "DE", 280, "ok", "online"], ["ipquery", "", 0, "unsupported_family", "online"], ["ipapi_co", "DE", 350, "ok", "online"], ["ip_api", "", 0, "unsupported_family", "online"], ["iptoasn", "DE", 0, "ok", "offline"], ["dbip_lite", "DE", 0, "ok", "offline"]];
const svc4: Src[] = [["google", "NL", 210, "ok", "online"], ["youtube", "NL", 230, "ok", "online"], ["apple", "NL", 190, "ok", "online"], ["steam", "DE", 340, "ok", "online"], ["ookla", "NL", 170, "ok", "online"], ["jetbrains", "NL", 240, "ok", "online"], ["bing", "", 0, "parser_broken", "online"]];
const svc6: Src[] = [["google", "DE", 220, "ok", "online"], ["youtube", "DE", 240, "ok", "online"], ["apple", "DE", 200, "ok", "online"], ["steam", "", 0, "unsupported_family", "online"], ["ookla", "DE", 180, "ok", "online"], ["jetbrains", "", 0, "unsupported_family", "online"], ["bing", "", 0, "parser_broken", "online"]];

function group(list: Src[], declared: string, dbs: boolean) {
  const got = list.filter((s) => s[3] === "ok");
  const tally = new Map<string, number>();
  for (const s of got) tally.set(s[1], (tally.get(s[1]) ?? 0) + 1);
  const top = [...tally.entries()].sort((x, y) => y[1] - x[1])[0];
  const dissent: Record<string, number> = {};
  for (const [k, v] of tally) if (k !== top![0]) dissent[k] = v;
  return {
    consensus: top![0],
    votes: top![1],
    answered: got.length,
    total: list.length,
    dissent,
    matchDeclared: dbs ? (top![0] === declared ? "match" : "mismatch") : "",
    sources: list.map((s) => ({ id: s[0], kind: s[4], country: s[1], reason: s[3], latencyMs: s[2] })),
    mismatchStreak: 0,
    alertOpen: false,
  };
}

function region(nodeId: string, kind: CheckKind) {
  const declared = nodeId === "nod_msk1" ? "RU" : "DE";
  // the databases name the Netherlands for a node declared in Germany (the board's scene) unless the scene is the quiet one
  const mismatch = kind !== "ok" && kind !== "fleet" && kind !== "ru" && nodeId !== "nod_msk1";
  const flip = (list: Src[]): Src[] => list.map((s) => (s[1] === "NL" ? [s[0], "DE", s[2], s[3], s[4]] : s)) as Src[];
  const v4g = group(mismatch ? geo4 : flip(geo4), declared, true);
  const v4s = group(mismatch ? svc4 : flip(svc4), declared, false);
  const result = (family: number) => {
    const g = family === 4 ? v4g : group(geo6, declared, true);
    const s = family === 4 ? v4s : group(svc6, declared, false);
    if (family === 4 && mismatch) Object.assign(g, { mismatchStreak: kind === "partial" ? 1 : 2, alertOpen: kind !== "partial" });
    return {
      head: head("ip_region", family, kind === "error" && family === 4 ? "error" : family === 6 && kind === "noip" ? "no_ipv6" : "done", kind === "error" && family === 4 ? { error: "no_network" } : {}),
      egressIsNodeAddress: true,
      asn: { number: 64500, org: "Example Hosting GmbH", ipType: "hosting" },
      geoDb: g,
      services: s,
      flags: [
        { id: "search_captcha", value: family === 6 ? "yes" : "no", good: family === 6 ? "bad" : "good", reason: "" },
        { id: "youtube_premium", value: "yes", good: "good", reason: "" },
        { id: "youtube_music", value: "yes", good: "good", reason: "" },
        { id: "chatgpt", value: "", good: "", reason: "no_answer" },
        { id: "reddit_guest", value: family === 6 ? "no" : "yes", good: family === 6 ? "bad" : "good", reason: "" },
        { id: "netflix", value: mismatch && family === 4 ? "originals_only" : "yes", good: mismatch && family === 4 ? "bad" : "good", reason: "" },
      ],
      reputation: { anonymizer: "no", listsMatched: mismatch ? 1 : 0, listNames: mismatch ? ["list-a"] : [], inRuBlocklists: "no" },
    };
  };
  return { nodeId, nodeName: nameOf(nodeId), declaredCountry: declared, results: [result(4), result(6)], v4V6Split: mismatch ? 9 : 0, changes: [] };
}
// the sites of the check (the board's "Сайты"): the controls are not listed; the ids are the panel's list
type Site = [id: string, verdict: string, layer: string, http: number, ms: number];
const geoSites: Site[] = [
  ["spotify", "available", "ok", 200, 260],
  ["netflix", "available", "ok", 200, 410],
  ["disneyplus", "geo_blocked", "body_marker", 200, 520],
  ["hulu", "geo_blocked", "redirect_region", 302, 480],
  ["chatgpt", "available", "ok", 200, 290],
  ["claude", "available", "ok", 200, 240],
  ["copilot", "available", "ok", 200, 310],
  ["patreon", "challenge", "http_status", 403, 330],
  ["google_play", "available", "ok", 200, 200],
  ["app_store", "available", "ok", 200, 190],
  ["twitch", "available", "ok", 200, 240],
  ["mongodb", "available", "ok", 200, 220],
];
const ruSites: Site[] = [
  ["youtube", "available", "ok", 200, 230],
  ["discord", "available", "ok", 200, 270],
  ["instagram", "available", "ok", 200, 250],
  ["facebook", "available", "ok", 200, 260],
  ["x", "available", "ok", 200, 210],
  ["linkedin", "available", "ok", 200, 300],
  ["telegram_web", "available", "ok", 200, 180],
  ["whatsapp_web", "available", "ok", 200, 200],
  ["signal", "available", "ok", 200, 220],
  ["rutracker", "available", "ok", 200, 280],
  ["amnezia", "available", "ok", 200, 340],
  ["outline", "available", "ok", 200, 290],
];
// over IPv6 three sites that open over IPv4 are cut at the network (hosters' IPv6 is cut by them); a partial run leaves two undecided
const v6Cut: Record<string, Site> = {
  netflix: ["netflix", "blocked_network", "tls_reset", 0, 0],
  app_store: ["app_store", "blocked_network", "tcp_timeout", 0, 0],
  instagram: ["instagram", "blocked_network", "tls_reset", 0, 0],
};
const unclear: Record<string, Site> = { copilot: ["copilot", "unknown", "http_status", 429, 0], mongodb: ["mongodb", "unknown", "", 0, 0] };

function siteGroup(id: string, list: Site[], family: number, partial: boolean) {
  const sites = list.map((x) => (family === 6 && v6Cut[x[0]]) || (partial && unclear[x[0]]) || x).map(([sid, verdict, layer, http, ms]) => ({ id: sid, verdict, layer, http, ms }));
  const count = (v: string) => sites.filter((x) => x.verdict === v).length;
  const answered = sites.filter((x) => ["available", "geo_blocked", "blocked_network"].includes(x.verdict)).length;
  return { id, available: count("available"), answered, total: sites.length, geoBlocked: count("geo_blocked"), blockedNetwork: count("blocked_network"), sites };
}

function siteAccess(nodeId: string, kind: CheckKind) {
  const k = kindOf(nodeId, kind);
  const result = (family: number) => {
    const idle = (state: string, o: Partial<Head> = {}) => ({ head: head("site_reach", family, state, o), controlOk: false, groups: [] as unknown[] });
    if (family === 6 && k === "noip") return idle("no_ipv6");
    if (k === "never" || k === "ru") return idle("never_run");
    if (k === "retry") return idle("never_run", { retryAfterS: 540 });
    if (k === "queued") return idle("queued", { retryAfterS: 20 });
    if (k === "running") return idle("running", { startedUnix: NOW() - 38, progressDone: 9, progressTotal: 24 });
    if (k === "error") return idle("error", { error: "control_failed" });
    if (k === "unsupported") return idle("unsupported");
    const partial = k === "partial";
    const state = k === "stale" ? "stale" : partial ? "partial" : k === "offline" ? "node_offline" : "done";
    return {
      head: head("site_reach", family, state, k === "stale" ? { finishedUnix: NOW() - 3 * 86400 } : k === "offline" ? { finishedUnix: NOW() - 5 * H } : { durationMs: 94_000 }),
      controlOk: true,
      groups: [siteGroup("geo_restricted", geoSites, family, partial), siteGroup("blocked_in_ru", ruSites, family, partial)],
    };
  };
  return { nodeId, nodeName: nameOf(nodeId), results: [result(4), result(6)] };
}
const fleetRows = [
  { nodeId: "nod_de1", nodeName: "de1", declaredCountry: "DE", consensusCountry: "NL", geoVotes: 4, geoAnswered: 5, v4V6Split: 0, flags: [{ id: "netflix", value: "originals_only", good: "bad", reason: "" }], geoSitesAvailable: 7, geoSitesAnswered: 8, ruSitesAvailable: 10, ruSitesAnswered: 10, tspuOpen: 19, tspuAnswered: 28, tspuVerdict: "partial", dpiCuts: 7, worstLossGroup: "ru", worstLossPct: 2.1, states: [head("ip_region", 4, "done"), head("tspu_reach", 4, "done")] },
  { nodeId: "nod_nl1", nodeName: "nl1", declaredCountry: "NL", consensusCountry: "NL", geoVotes: 5, geoAnswered: 5, v4V6Split: 0, flags: [{ id: "youtube_premium", value: "yes", good: "good", reason: "" }], geoSitesAvailable: 8, geoSitesAnswered: 8, ruSitesAvailable: 10, ruSitesAnswered: 10, tspuOpen: 26, tspuAnswered: 28, tspuVerdict: "ok", dpiCuts: 2, worstLossGroup: "", worstLossPct: 0, states: [head("ip_region", 4, "done"), head("tspu_reach", 4, "done")] },
  { nodeId: "nod_fi1", nodeName: "fi1", declaredCountry: "FI", consensusCountry: "FI", geoVotes: 5, geoAnswered: 5, v4V6Split: 0, flags: [], geoSitesAvailable: 6, geoSitesAnswered: 8, ruSitesAvailable: 9, ruSitesAnswered: 10, tspuOpen: 11, tspuAnswered: 27, tspuVerdict: "bad", dpiCuts: 14, worstLossGroup: "neighbors", worstLossPct: 11.5, states: [head("ip_region", 4, "stale", { finishedUnix: NOW() - 3 * 86400 }), head("tspu_reach", 4, "done")] },
  { nodeId: "nod_msk1", nodeName: "msk1", declaredCountry: "RU", consensusCountry: "RU", geoVotes: 5, geoAnswered: 5, v4V6Split: 0, flags: [], geoSitesAvailable: 0, geoSitesAnswered: 0, ruSitesAvailable: 0, ruSitesAnswered: 0, tspuOpen: 0, tspuAnswered: 0, tspuVerdict: "unknown", dpiCuts: 0, worstLossGroup: "europe", worstLossPct: 0.4, states: [head("ip_region", 4, "never_run"), head("dpi_from_node", 4, "done")] },
];

// the speed to the fleet's node in Russia (msk1): eight weeks, one run failed; a node's own states as the panel names them
function speed(nodeId: string, kind: CheckKind) {
  const k = kindOf(nodeId, kind);
  const D = 86400;
  const run = (days: number, down: number, up: number, ping: number, jitter: number, o: Record<string, unknown> = {}) => ({
    atUnix: NOW() - days * D - H,
    state: "done",
    error: "",
    trigger: "schedule",
    targetName: "msk1",
    downMbitS: down,
    upMbitS: up,
    pingMs: ping,
    jitterMs: jitter,
    volumeMb: 904,
    durationMs: 142_000,
    ...o,
  });
  const failed = (days: number, error: string) => run(days, 0, 0, 0, 0, { state: "error", error, volumeMb: 0, durationMs: 30_000 });
  const weeks = [run(5, 412.4, 380.1, 38, 2.4), run(12, 398.7, 371.9, 39, 3.1, { trigger: "button" }), failed(19, "timeout"), run(26, 421.3, 388.8, 38, 2.2), run(33, 276.5, 240.2, 47, 6.8), run(40, 405.0, 377.4, 38, 2.9), run(47, 410.2, 379.9, 39, 2.5), run(54, 388.6, 362.3, 41, 3.4)];
  const good = weeks.filter((r) => r.state === "done");
  const old = (days: number) => weeks.map((r) => ({ ...r, atUnix: r.atUnix - days * D }));
  const base = { nodeId, nodeName: nameOf(nodeId), target: "ok", targetName: "msk1", last: weeks[0], history: weeks };
  const idle = (state: string, o: Partial<Head> = {}, extra: Record<string, unknown> = {}) => ({ ...base, last: undefined, history: [], head: head("node_speed", 0, state, o), ...extra });
  if (k === "never") return idle("never_run");
  if (k === "queued") return idle("queued");
  if (k === "running") return idle("running", { startedUnix: NOW() - 38 });
  if (k === "unsupported") return idle("unsupported");
  if (k === "notarget") return idle("no_target", {}, { target: "no_target", targetName: "" });
  if (k === "targetoff") return idle("never_run", {}, { target: "target_offline" });
  const at = (r: { atUnix: number }) => ({ finishedUnix: r.atUnix });
  if (k === "stale") return { ...base, last: old(6)[0], history: old(6), head: head("node_speed", 0, "stale", at(old(6)[0]!)) };
  if (k === "error") return { ...base, last: good[0], history: [failed(0, "unreachable"), ...weeks], head: head("node_speed", 0, "error", { error: "unreachable", finishedUnix: NOW() - 600, retryAfterS: 0 }) };
  if (k === "offline") return { ...base, head: head("node_speed", 0, "node_offline", at(weeks[0]!)) };
  return { ...base, head: head("node_speed", 0, "done", { ...at(weeks[0]!), durationMs: 142_000, retryAfterS: k === "paused" ? 2340 : 0 }) };
}

const unimplemented = async () => {
  throw new ConnectError("not built yet", Code.Unimplemented);
};

/** The panel's answers for a scene, put on the shared client (nothing leaves the page). */
export function installChecks(kind: CheckKind) {
  const sitesBuilt = kind !== "now"; // the panel of today answers the IP region and not the sites
  Object.assign(nodeCheck as unknown as Record<string, unknown>, {
    getIpRegion: async (r: { nodeId: string }) => region(r.nodeId, kind),
    getSiteAccess: sitesBuilt ? async (r: { nodeId: string }) => siteAccess(r.nodeId, kind) : unimplemented,
    getTspuMatrix: async (r: { nodeId: string; family?: number }) => matrix(r.nodeId, r.family || 4, kind),
    getLatencyMap: async (r: { nodeId: string; family?: number; hours?: number }) => latency(r.nodeId, r.family || 4, r.hours || 24, kind),
    getNodeSpeed: async (r: { nodeId: string }) => speed(r.nodeId, kind),
    getFleetChecks: async () => ({ rows: fleetRows }),
    runNodeCheck: async () => (kind === "retry" ? { state: "", error: "too_soon", retryAfterS: 540 } : kind === "now" ? { state: "", error: "unsupported_check", retryAfterS: 0 } : { state: "queued", error: "", retryAfterS: 0 }),
  });
}

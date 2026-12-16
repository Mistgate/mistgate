import { Code, ConnectError } from "@connectrpc/connect";
import { nodeCheck } from "@/lib/api";

// Development only: the panel behind the node checks (NodeCheckService) for the scenes of the dev kit. The data is in the proto's shape and made up:
// the nodes de1, nl1, fi1 and msk1, the operators A to E, the documentation networks; nothing leaves the page.
//   node page:     /dev-kit?only=nodepage-frame&tab=checks&cq=<kind>[&ck=<section>][&ip=6][&state=calm|down|viewer][&lang=…][&theme=…]
//   Nodes view:    /dev-kit?only=nodes-page&state=checks
//   Reachability:  /dev-kit?only=reach-page&state=ports
// kind: now (what the panel serves today: the IP region and the sites are not built, Unimplemented) | full (everything built, the databases disagree on
// the country) | ok | ru (a node in Russia) | never | queued | running | partial | stale | error | unsupported | offline | retry | noip | dc

export const checkKinds = ["now", "full", "ok", "ru", "never", "queued", "running", "partial", "stale", "error", "unsupported", "offline", "retry", "noip", "dc", "fleet"] as const;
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
  if (family === 6 && (k === "noip" || nodeId === "nod_de1")) return idle("no_ipv6");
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
  if (family === 6 && (k === "noip" || nodeId === "nod_de1")) return idle("no_ipv6");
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

function region(nodeId: string, kind: CheckKind) {
  const mismatch = kind === "full";
  const result = (family: number) => ({
    head: head("ip_region", family, family === 6 ? "no_ipv6" : "done"),
    egressIsNodeAddress: true,
    asn: { number: 64500, org: "Example Cloud", ipType: "hosting" },
    geoDb: { consensus: mismatch ? "NL" : "DE", votes: mismatch ? 4 : 5, answered: 5, total: 6, dissent: {}, matchDeclared: mismatch ? "mismatch" : "match", sources: [] },
    services: { consensus: mismatch ? "NL" : "DE", votes: 3, answered: 4, total: 5, dissent: {}, matchDeclared: "", sources: [] },
    flags: [
      { id: "anonymizer", value: "no", good: "good", reason: "" },
      { id: "in_ru_blocklists", value: "no", good: "good", reason: "" },
      { id: "streaming", value: mismatch ? "originals_only" : "yes", good: mismatch ? "bad" : "good", reason: "" },
    ],
    reputation: { anonymizer: "no", listsMatched: 0, listNames: [], inRuBlocklists: "no" },
  });
  return { nodeId, nodeName: nameOf(nodeId), declaredCountry: nodeId === "nod_msk1" ? "RU" : "DE", results: [result(4)], v4V6Split: 0, changes: [] };
}

function siteAccess(nodeId: string) {
  return {
    nodeId,
    nodeName: nameOf(nodeId),
    results: [
      {
        head: head("site_reach", 4, "done"),
        controlOk: true,
        groups: [
          { id: "geo_restricted", available: 7, answered: 8, total: 8, geoBlocked: 1, blockedNetwork: 0, sites: [] },
          { id: "blocked_in_ru", available: 10, answered: 10, total: 10, geoBlocked: 0, blockedNetwork: 0, sites: [] },
        ],
      },
    ],
  };
}

const fleetRows = [
  { nodeId: "nod_de1", nodeName: "de1", declaredCountry: "DE", consensusCountry: "NL", geoVotes: 4, geoAnswered: 5, v4V6Split: 0, flags: [{ id: "streaming", value: "originals_only", good: "bad", reason: "" }], geoSitesAvailable: 7, geoSitesAnswered: 8, ruSitesAvailable: 10, ruSitesAnswered: 10, tspuOpen: 19, tspuAnswered: 28, tspuVerdict: "partial", dpiCuts: 7, worstLossGroup: "ru", worstLossPct: 2.1, states: [head("ip_region", 4, "done"), head("tspu_reach", 4, "done")] },
  { nodeId: "nod_nl1", nodeName: "nl1", declaredCountry: "NL", consensusCountry: "NL", geoVotes: 5, geoAnswered: 5, v4V6Split: 0, flags: [{ id: "anonymizer", value: "no", good: "good", reason: "" }], geoSitesAvailable: 8, geoSitesAnswered: 8, ruSitesAvailable: 10, ruSitesAnswered: 10, tspuOpen: 26, tspuAnswered: 28, tspuVerdict: "ok", dpiCuts: 2, worstLossGroup: "", worstLossPct: 0, states: [head("ip_region", 4, "done"), head("tspu_reach", 4, "done")] },
  { nodeId: "nod_fi1", nodeName: "fi1", declaredCountry: "FI", consensusCountry: "FI", geoVotes: 5, geoAnswered: 5, v4V6Split: 0, flags: [], geoSitesAvailable: 6, geoSitesAnswered: 8, ruSitesAvailable: 9, ruSitesAnswered: 10, tspuOpen: 11, tspuAnswered: 27, tspuVerdict: "bad", dpiCuts: 14, worstLossGroup: "neighbors", worstLossPct: 11.5, states: [head("ip_region", 4, "stale", { finishedUnix: NOW() - 3 * 86400 }), head("tspu_reach", 4, "done")] },
  { nodeId: "nod_msk1", nodeName: "msk1", declaredCountry: "RU", consensusCountry: "RU", geoVotes: 5, geoAnswered: 5, v4V6Split: 0, flags: [], geoSitesAvailable: 0, geoSitesAnswered: 0, ruSitesAvailable: 0, ruSitesAnswered: 0, tspuOpen: 0, tspuAnswered: 0, tspuVerdict: "unknown", dpiCuts: 0, worstLossGroup: "europe", worstLossPct: 0.4, states: [head("ip_region", 4, "never_run"), head("dpi_from_node", 4, "done")] },
];

const unimplemented = async () => {
  throw new ConnectError("not built yet", Code.Unimplemented);
};

/** The panel's answers for a scene, put on the shared client (nothing leaves the page). */
export function installChecks(kind: CheckKind) {
  const built = kind === "full" || kind === "ok" || kind === "fleet";
  Object.assign(nodeCheck as unknown as Record<string, unknown>, {
    getIpRegion: built ? async (r: { nodeId: string }) => region(r.nodeId, kind) : unimplemented,
    getSiteAccess: built ? async (r: { nodeId: string }) => siteAccess(r.nodeId) : unimplemented,
    getTspuMatrix: async (r: { nodeId: string; family?: number }) => matrix(r.nodeId, r.family || 4, kind),
    getLatencyMap: async (r: { nodeId: string; family?: number; hours?: number }) => latency(r.nodeId, r.family || 4, r.hours || 24, kind),
    getFleetChecks: async () => ({ rows: fleetRows }),
    runNodeCheck: async () => (kind === "retry" ? { state: "", error: "too_soon", retryAfterS: 540 } : kind === "now" ? { state: "", error: "unsupported_check", retryAfterS: 0 } : { state: "queued", error: "", retryAfterS: 0 }),
  });
}

import { Code, ConnectError } from "@connectrpc/connect";
import { NodeResolverMode as M, NodeResolverState as S } from "@/gen/mistgate/admin/v1/node_pb";
import { nodes as nodesApi } from "@/lib/api";
import type { Resolver, ResolverFleet, ResolverRow } from "@/lib/resolver";

// Development only: the made-up node resolver of the dev kit's scenes (dev-kit-resolver.tsx, and the Exit tab in dev-kit-node-page.tsx).
// Nodes de1, nl1, fi1, est1, sg1, msk1 and their likes; every number is invented.

const NOW = Math.floor(Date.now() / 1000);
/** Today at this local time, or an hour ago when that has not come yet: the scenes say "since 14:32". */
const at = (h: number, m: number) => {
  const s = Math.floor(new Date().setHours(h, m, 0, 0) / 1000);
  return s < NOW ? s : s - 86_400;
};

export const resolver = (state: S, o: Partial<Resolver> = {}): Resolver => ({
  state, mode: M.SELF, latencyMs: 12, errorCode: "", checkedUnix: NOW - 60, stateSinceUnix: NOW - 7200, addressGiven: false, ready: state === S.OK, blockSupported: true, blockNames: 190_000, blockUpdatedUnix: NOW - 3600, day: undefined, ...o,
});
/** The day of a node: queries a minute now, and the shares of the cache and of the blocked. */
export const day = (perMin: number, cache = 0, blocked = 0, queries = perMin * 1000) => ({ queries, cacheHits: Math.round(queries * cache), blocked: Math.round(queries * blocked), fallbacks: 0, servfail: 0, queriesPerMin: perMin });

const row = (name: string, countryCode: string, enabled: boolean, r: Resolver, resolverVersion = enabled ? "0.1.8" : ""): ResolverRow => ({ nodeId: `nod_${name}`, name, countryCode, version: r.state === S.AGENT_OLD ? "0.1.71" : "0.1.86", resolver: r, enabled, resolverVersion });
const fleetOf = (nodes: ResolverRow[]): ResolverFleet => {
  const sum = (k: "queries" | "cacheHits" | "blocked" | "queriesPerMin") => nodes.reduce((n, x) => n + (x.resolver?.day?.[k] ?? 0), 0);
  return {
    nodes,
    total: { queries: sum("queries"), cacheHits: sum("cacheHits"), blocked: sum("blocked"), fallbacks: 0, servfail: 0, queriesPerMin: sum("queriesPerMin") },
    nodesTotal: nodes.length,
    nodesReady: nodes.filter((n) => n.resolver?.ready).length,
    nodesBlockReady: 0,
    nodesOn: nodes.filter((n) => n.enabled).length,
  };
};

const off = (o?: Partial<Resolver>) => resolver(S.OFF, { mode: M.UNSPECIFIED, latencyMs: 0, checkedUnix: 0, ...o });
const old = () => resolver(S.AGENT_OLD, { mode: M.UNSPECIFIED, latencyMs: 0, checkedUnix: 0 });
const de1 = () => row("de1", "DE", true, resolver(S.OK, { day: day(412, 0.87, 0.13) }));
const nl1 = () => row("nl1", "NL", true, resolver(S.OK, { day: day(268, 0.85, 0.11) }));
const fi1Fallback = () => row("fi1", "FI", true, resolver(S.FALLBACK, { stateSinceUnix: at(13, 5), day: day(95, 0.71, 0.12) }));
const sg1Down = () => row("sg1", "SG", true, resolver(S.DOWN, { stateSinceUnix: at(14, 32), errorCode: "probe_timeout" }));
const est1Awg = () => row("est1", "EE", true, resolver(S.DEGRADED, { errorCode: "firewall_failed" }));
const msk1Old = () => row("msk1", "RU", false, old());

/** What ListDnsPresets says of the resolver: its two addresses. */
export const readiness = { nodesTotal: 4, nodesReady: 2, nodesBlockReady: 0, nodesOn: 2, address: "192.0.2.53", blockAddress: "192.0.2.54" };

export const fleets: Record<string, () => ResolverFleet> = {
  off: () => fleetOf([row("de1", "DE", false, off()), row("nl1", "NL", false, off()), row("fi1", "FI", false, off()), row("msk1", "RU", false, off())]),
  part: () => fleetOf([de1(), nl1(), row("fi1", "FI", false, off({ mode: M.STANDBY, addressGiven: true })), msk1Old()]),
  all: () =>
    fleetOf([
      sg1Down(),
      est1Awg(),
      fi1Fallback(),
      row("nl2", "NL", true, resolver(S.UNKNOWN, { checkedUnix: NOW - 18 * 60 })),
      de1(),
      row("nl1", "NL", true, resolver(S.OK, { mode: M.SERVERS, day: day(0) })),
      row("fi2", "FI", false, off({ mode: M.STANDBY, addressGiven: true })),
      row("de2", "DE", false, off()),
      msk1Old(),
    ]),
  ok: () => fleetOf([de1(), nl1()]),
  fallback: () => fleetOf([de1(), nl1(), fi1Fallback()]),
  awg: () => fleetOf([de1(), nl1(), est1Awg()]),
  // half of the nodes went to a new version, one has not said its own
  versions: () => fleetOf([de1(), nl1(), { ...row("fi1", "FI", true, resolver(S.OK, { day: day(140, 0.8, 0.1) })), resolverVersion: "0.1.7" }, { ...row("sg1", "SG", true, resolver(S.OK, { day: day(33, 0.6, 0.2) })), resolverVersion: "" }]),
  // the switch was just turned on: no report yet; and an old agent that already runs the resolver
  fresh: () => fleetOf([row("de1", "DE", true, resolver(S.UNKNOWN, { mode: M.UNSPECIFIED, latencyMs: 0, checkedUnix: 0 })), row("nl1", "NL", true, old())]),
  many: () => fleetOf(["sg1", "sg2", "sg3", "sg4", "sg5"].map((n) => row(n, "SG", true, resolver(S.DOWN, { stateSinceUnix: at(14, 32) })))),
  long: () => fleetOf([row("frankfurt-primary-edge-1", "DE", true, resolver(S.FALLBACK, { stateSinceUnix: NOW - 3 * 86_400, day: day(12_480, 0.871, 0.004) })), nl1(), msk1Old()]),
  // more nodes answer than the card with the addresses names
  eight: () => fleetOf(["de1", "de2", "fi1", "fi2", "nl1", "nl2", "sg1", "us1"].map((n) => row(n, n.slice(0, 2).toUpperCase(), true, resolver(S.OK, { day: day(140, 0.8, 0.1) })))),
  empty: () => fleetOf([]),
};

/** The resolver on the Exit tab of de1 (?rsv=): what GetNode says of it. "none" and "none-off": a panel that does not send the state. */
export const cards = {
  off: { on: false, r: off() },
  standby: { on: false, r: off({ mode: M.STANDBY, addressGiven: true }) },
  on: { on: true, r: resolver(S.OK, { addressGiven: true, day: day(412, 0.87, 0.13) }) },
  servers: { on: true, r: resolver(S.OK, { mode: M.SERVERS, addressGiven: true, day: day(268, 0.85, 0.11) }) },
  unused: { on: true, r: resolver(S.OK, { day: day(0) }) },
  first: { on: true, r: resolver(S.OK, { latencyMs: 0, checkedUnix: 0, day: day(0) }) },
  down: { on: true, r: resolver(S.DOWN, { stateSinceUnix: at(14, 32), errorCode: "probe_timeout" }) },
  "down-off": { on: false, r: resolver(S.DOWN, { mode: M.STANDBY, addressGiven: true, stateSinceUnix: at(14, 32) }) },
  awg: { on: true, r: resolver(S.DEGRADED, { errorCode: "listen_failed" }) },
  fallback: { on: true, r: resolver(S.FALLBACK, { addressGiven: true, stateSinceUnix: at(13, 5), day: day(95, 0.71, 0.12) }) },
  unknown: { on: true, r: resolver(S.UNKNOWN, { checkedUnix: NOW - 18 * 60 }) },
  old: { on: false, r: old() },
  "old-on": { on: true, r: old() },
  ru: { on: false, r: off() },
  none: { on: true, r: undefined },
  "none-off": { on: false, r: undefined },
} satisfies Record<string, { on: boolean; r: Resolver | undefined }>;
export type CardKind = keyof typeof cards;
export const cardKinds = Object.keys(cards) as CardKind[];
export const cardKindOf = (s: string | null): CardKind | undefined => cardKinds.find((k) => k === s);

/** Asked for when a scene starts, not on import: a test that mocks the api without `nodes` still loads this file. */
const stub = () => nodesApi as unknown as Record<string, unknown>;
const later = (ms: number) => new Promise((r) => setTimeout(r, ms));

/** The panel of the scenes: a node in Russia asks to confirm, "refuse" says no to every change, the rest go through after a moment. */
export function installUpdateNode(refuse: boolean, inRussia: (id: string) => boolean, apply: (id: string, on: boolean) => void) {
  stub().updateNode = async (req: { nodeId: string; nodeResolverEnabled?: boolean; nodeResolverCountryConfirmed?: boolean }) => {
    await later(400);
    if (refuse) throw new ConnectError("the panel does not answer", Code.Unavailable);
    if (req.nodeResolverEnabled && inRussia(req.nodeId) && !req.nodeResolverCountryConfirmed) throw new ConnectError("node_resolver_country_unconfirmed", Code.FailedPrecondition);
    if (req.nodeResolverEnabled !== undefined) apply(req.nodeId, req.nodeResolverEnabled);
    return {};
  };
}

/** GetResolverFleet of a scene, answered here; a switch turned in the scene changes what the next read says, like a node that reported. */
export function installFleet(state: string, refuse: boolean) {
  if (state === "load") {
    stub().getResolverFleet = () => new Promise(() => {});
    return;
  }
  if (state === "error" || state === "none") {
    stub().getResolverFleet = async () => {
      throw state === "none" ? new ConnectError("not built", Code.Unimplemented) : new ConnectError("the panel does not answer", Code.Unavailable);
    };
    return;
  }
  let fleet = (fleets[state] ?? fleets.part!)();
  stub().getResolverFleet = async () => fleet;
  installUpdateNode(
    refuse,
    (id) => fleet.nodes.find((n) => n.nodeId === id)?.countryCode === "RU",
    (id, on) => {
      fleet = fleetOf(fleet.nodes.map((n) => (n.nodeId === id ? row(n.name, n.countryCode, on, on ? resolver(S.OK, { day: day(0) }) : off()) : n)));
    },
  );
}

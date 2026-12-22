import { Code, ConnectError } from "@connectrpc/connect";
import { NodeResolverState } from "@/gen/mistgate/admin/v1/node_pb";
import { NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import { dns } from "@/lib/api";
import { nodesQuery } from "@/lib/queries";
import { setRulesDemo, type RulesDemo } from "./dns/demo";
import { resolverRulesQuery, type Rules } from "./dns/rules-model";
import { demoNodes } from "./dev-kit-decoys-data";
import { boardPresets, clientSupport, providers } from "./dev-kit-subs-dns-data";
import type { SceneDef, World } from "./dev-kit-subs-page";
import { dnsPresetsQuery } from "./subscriptions/queries";

// Development only. The scenes of "Ad blocking" (screens/dns/blocking.tsx, rules.tsx): the two lists with the owner's rules, the fields empty,
// typed and not saved, saving, refused (a name that is not one, more than 1000), changed somewhere else meanwhile; names in a national script; the
// helper; who gets the blocking, with and without the nodes' reports (the preset and the reports come with later releases); the Cloudflare
// edition; loading and failed. Registered in dev-kit-subs-page.tsx (?only=subs-page&state=block…; the gallery is ?only=pn-dns). The panel answers
// from here as the real one does (it cleans, sorts and versions the names); nothing leaves the page.

const hung = () => new Promise<never>(() => {});
const unavailable = () => Promise.reject(new ConnectError("the panel does not answer", Code.Unavailable));

const base: Rules = { block: ["ads.example.org", "tracker.example.net"], allow: ["shop.example.com"], version: "v1", supported: true, unicodeNames: {} };

/** The panel of a scene: keeps the rules, refuses what the real one refuses. */
function panel(w: World, start: Rules) {
  let now = start;
  let n = 1;
  const view = () => ({ rules: { block: now.block, allow: now.allow }, version: now.version, supported: now.supported, unicodeNames: now.unicodeNames });
  w.patch(dns, {
    getResolverRules: (async () => view()) as () => unknown,
    setResolverRules: (async (r: { rules: { block: string[]; allow: string[] }; version: string }) => {
      const clean = (list: "block" | "allow") => {
        const names = r.rules[list].map((v) => {
          const name = v.toLowerCase().replace(/^https?:\/\//, "").replace(/\/.*$/, "").replace(/^www\./, "");
          if (!/^[^\s_]+\.[^\s_]+$/.test(name)) throw new ConnectError(`resolver_rule_invalid: ${new URLSearchParams({ domain: v, list })}`, Code.InvalidArgument);
          return name;
        });
        const set = [...new Set(names)].sort();
        if (set.length > 1000) throw new ConnectError(`resolver_rules_too_many: list=${list}`, Code.InvalidArgument);
        return set;
      };
      const next = { block: clean("block"), allow: clean("allow") };
      if (r.version !== now.version) throw new ConnectError("resolver_rules_stale", Code.Aborted);
      now = { ...now, ...next, version: `v${++n}` };
      return view();
    }) as (r: never) => unknown,
  });
  w.seed(resolverRulesQuery.queryKey, now);
}

/** The preset of the nodes' resolver is there, and the nodes say how it is doing (`reports`). */
const who = (reports: boolean) => (w: World) => {
  const preset = { ...boardPresets[0]!, id: "dns_builtin_node", name: "Резолвер Mistgate", isDefault: false, blockAds: true, nodeResolver: true };
  w.seed(dnsPresetsQuery.queryKey, { presets: [preset, ...boardPresets], providers, clientSupport });
  if (!reports) return;
  const at = Math.floor(Date.now() / 1000) - 7200;
  const of = [
    { on: true, state: NodeResolverState.OK, names: 352480 },
    { on: true, state: NodeResolverState.OK, names: 0 },
    { on: false, state: NodeResolverState.OFF, names: 0 },
    { on: false, state: NodeResolverState.AGENT_OLD, names: 0 },
  ];
  w.seed(nodesQuery.queryKey, {
    nodes: demoNodes.slice(0, 4).map((n, i) => ({
      id: n.id, name: n.name, countryCode: n.cc, location: "", provider: "Example Cloud", address: n.address, status: NodeStatus.ONLINE, protocols: [], online: [], warp: { state: 0 }, agentVersion: "0.1.86",
      nodeResolverEnabled: of[i]!.on, nodeResolverSupported: i < 3, resolver: { state: of[i]!.state, blockSupported: i < 3, blockNames: of[i]!.names, blockUpdatedUnix: of[i]!.names ? at : 0 },
    })),
    expectedAgentVersion: "0.1.86",
  });
};

type Make = { rules?: Partial<Rules>; demo?: RulesDemo; tune?: (w: World) => void; h?: number };
const scene = (state: string, title: string, o: Make = {}): SceneDef => ({
  state,
  tab: "blocking",
  title: `Ad blocking: ${title}`,
  h: o.h ?? 1000,
  setup: (w) => {
    setRulesDemo(o.demo ?? {});
    panel(w, { ...base, ...o.rules });
    o.tune?.(w);
  },
});
const stuck = (fn: () => Promise<never>) => (w: World) => {
  w.qc.removeQueries({ queryKey: resolverRulesQuery.queryKey });
  w.patch(dns, { getResolverRules: fn });
  void w.qc.prefetchQuery({ queryKey: resolverRulesQuery.queryKey, queryFn: fn });
};
/** The same scene on the phone, in the light theme and in Persian (right to left). */
const looks = (s: SceneDef): SceneDef[] => [
  { ...s, state: `${s.state}-light`, title: `${s.title}, light`, params: "&theme=light" },
  { ...s, state: `${s.state}-phone`, title: `${s.title}, phone 390`, w: 390, h: 1700 },
  { ...s, state: `${s.state}-fa`, title: `${s.title}, Persian`, params: "&lang=fa" },
];

const typed = { block: "tracker.example.net\nads.example.org", allow: "shop.example.com\nshop_example" };
const first = scene("block", "the lists and the owner's rules");
const mine = scene("block-dirty", "typed and not saved (a wrong name in it: Save says which)", { demo: { draft: typed } });
const stale = scene("block-stale", "the rules were changed somewhere else while these were typed", { rules: { block: ["ads.example.org", "new.example.net"], version: "v7" }, demo: { draft: { allow: "shop.example.com\nbank.example.com" }, from: base } });
const reports = scene("block-who", "who gets it, with what each node holds", { tune: who(true), h: 1100 });

export const blockScenes: SceneDef[] = [
  first,
  scene("block-empty", "no rules yet", { rules: { block: [], allow: [] } }),
  mine,
  stale,
  scene("block-busy", "the save is on its way", { demo: { draft: { allow: "shop.example.com\nbank.example.com" }, busy: true } }),
  scene("block-idn", "names in a national script read as they were written", { rules: { block: ["ads.example.org", "xn--80aanufhx.xn--p1ai"], unicodeNames: { "xn--80aanufhx.xn--p1ai": "реклама.рф" } } }),
  scene("block-many", "a thousand names in a field", { rules: { block: Array.from({ length: 1000 }, (_, i) => `ads${String(i).padStart(4, "0")}.example.org`) } }),
  scene("block-who-none", "who gets it, before the nodes report", { tune: who(false) }),
  reports,
  scene("block-helper", "a helper reads"),
  scene("block-edge", "the Cloudflare edition", { rules: { block: [], allow: [], supported: false }, h: 600 }),
  scene("block-load", "the rules are being asked for", { tune: stuck(hung), h: 500 }),
  scene("block-err", "the panel does not answer", { tune: stuck(unavailable), h: 500 }),
  ...looks(first),
  ...looks(mine),
  ...looks(stale),
  ...looks(reports),
];

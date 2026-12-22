import { Code, ConnectError } from "@connectrpc/connect";
import { AdblockListState, AdblockVerdict } from "@/gen/mistgate/admin/v1/dns_pb";
import { NodeResolverState } from "@/gen/mistgate/admin/v1/node_pb";
import { NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import { adblockListsQuery, type AdblockList, type AdblockLists } from "@/lib/adblock";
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
// helper; the state of the lists and the check of a domain; who gets the blocking, with and without the nodes' reports (the preset and the
// reports come with later releases); the Cloudflare edition; loading and failed. Registered in dev-kit-subs-page.tsx
// (?only=subs-page&state=block…; the gallery is ?only=pn-dns). The panel answers from here as the real one does (it cleans, sorts and versions the names); nothing leaves the page.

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

/** The lists of a scene as GetAdblockLists has them: all downloaded, but for what `change` says of each. */
const listsOf = (change: Partial<AdblockList>[] = [], builtNames = 352480) => (): AdblockLists => {
  const now = Math.floor(Date.now() / 1000);
  const list = (i: number, id: string, names: number, hours: number): AdblockList => ({ id, url: `https://lists.example.com/${id}.txt`, names, updatedUnix: now - hours * 3600, state: AdblockListState.READY, errorCode: "", nextTryUnix: 0, ...change[i] });
  return { lists: [list(0, "hagezi_normal", 202107, 2), list(1, "adguard_dns", 207943, 3)], builtNames, builtUnix: builtNames && now - 7200 };
};
const nextTry = () => Math.floor(Date.now() / 1000) + 40 * 60;
const failed = (errorCode: string, more: Partial<AdblockList> = {}): Partial<AdblockList> => ({ state: AdblockListState.FAILED, errorCode, nextTryUnix: nextTry(), ...more });
const noCopy = { names: 0, updatedUnix: 0 };

/** The panel of a scene for the lists and the domain check. null: an older panel, which has neither. A retry is taken up two reads later and then works. */
function lists(w: World, start: AdblockLists | null) {
  w.seed(adblockListsQuery.queryKey, start);
  if (!start) {
    const no = () => Promise.reject(new ConnectError("not available", Code.Unimplemented));
    w.patch(dns, { getAdblockLists: no, retryAdblockLists: no, checkAdblockDomain: no });
    return;
  }
  const again = { ...start, lists: start.lists.map((l) => (l.state === AdblockListState.FAILED ? { ...l, state: AdblockListState.DOWNLOADING, errorCode: "", nextTryUnix: 0 } : l)) };
  let reads = -1; // since the retry
  w.patch(dns, {
    getAdblockLists: async () => {
      if (reads >= 0) reads++;
      return reads < 3 ? start : reads < 5 ? again : listsOf()();
    },
    retryAdblockLists: async () => {
      if (reads >= 0) throw new ConnectError("adblock_retry_too_soon", Code.ResourceExhausted);
      reads = 0;
      return {};
    },
    checkAdblockDomain: (async ({ domain }: { domain: string }) => {
      const name = domain.toLowerCase().replace(/^https?:\/\//, "").replace(/\/.*$/, "");
      if (!/^[^\s.]+(\.[^\s.]+)+$/.test(name)) throw new ConnectError("adblock_domain_invalid", Code.InvalidArgument);
      return /(^|\.)ads\./.test(name) ? byList(name) : { domain: name, verdict: AdblockVerdict.NOT_BLOCKED, listId: "", rule: "" };
    }) as (r: never) => unknown,
  });
}
const byList = (domain: string) => ({ domain, verdict: AdblockVerdict.BLOCKED_BY_LIST, listId: "hagezi_normal", rule: `||${domain}^` });
/** The domain check of a scene, answered. */
const checked = (name: string, answer: { verdict: AdblockVerdict; listId?: string; rule?: string }): RulesDemo => ({ check: { name, result: { typed: name, answer: { domain: name, listId: "", rule: "", ...answer } } } });
const refused = (name: string, code: Code, message: string): RulesDemo => ({ check: { name, result: { error: new ConnectError(message, code) } } });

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

type Make = { rules?: Partial<Rules>; demo?: RulesDemo; tune?: (w: World) => void; h?: number; /** null: the panel has no such calls */ lists?: (() => AdblockLists) | null };
const scene = (state: string, title: string, o: Make = {}): SceneDef => ({
  state,
  tab: "blocking",
  title: `Ad blocking: ${title}`,
  h: o.h ?? 1000,
  setup: (w) => {
    setRulesDemo(o.demo ?? {});
    panel(w, { ...base, ...o.rules });
    lists(w, o.lists === null ? null : (o.lists ?? listsOf())());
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

const ads = "ads.example.com";
const loaded = scene("block-lists", "both lists are downloaded, and one of them blocks the name", { demo: checked(ads, byList(ads)), tune: who(true), h: 1200 });
const loading = scene("block-lists-loading", "the first download of the lists", { lists: listsOf([0, 1].map(() => ({ ...noCopy, state: AdblockListState.DOWNLOADING })), 0) });
const old = scene("block-lists-failed", "a list did not download, its last copy works (Try again is taken up a moment later)", { lists: listsOf([{}, failed("unreachable", { updatedUnix: Math.floor(Date.now() / 1000) - 3 * 86400 })]), demo: checked(ads, byList(ads)) });

const listScenes: SceneDef[] = [
  loaded,
  loading,
  old,
  scene("block-lists-none", "neither list has ever downloaded", { lists: listsOf([failed("http_status", noCopy), failed("canary", { ...noCopy, nextTryUnix: 1 })], 0) }),
  scene("block-lists-unsaved", "the nodes have the new list, its copy was not saved", { lists: listsOf([{}, failed("store_failed")]) }),
  scene("block-lists-unused", "no node needs the lists", { lists: listsOf([0, 1].map(() => ({ ...noCopy, state: AdblockListState.NOT_NEEDED })), 0) }),
  scene("block-lists-unread", "the panel has just started and has not read its copies", { lists: listsOf([{ names: 0 }, { names: 0 }], 0) }),
  scene("block-lists-helper", "a list did not download, as a helper sees it", { lists: listsOf([{}, failed("shrunk")]) }),
  scene("block-lists-old", "an older panel: no state, no domain check", { lists: null }),
  scene("block-check-free", "the domain check: not blocked", { demo: checked("shop.example.org", { verdict: AdblockVerdict.NOT_BLOCKED }) }),
  scene("block-check-except", "the domain check: an exception of a list", { demo: checked("ok.ads.example.com", { verdict: AdblockVerdict.ALLOWED_BY_LIST, listId: "adguard_dns", rule: "@@||ok.ads.example.com^" }) }),
  scene("block-check-rule", "the domain check: the owner's own rule", { demo: checked("cdn.tracker.example.net", { verdict: AdblockVerdict.BLOCKED_BY_OWN_RULE, rule: "tracker.example.net" }) }),
  scene("block-check-safe", "the domain check: a name of the panel", { demo: checked("panel.example.com", { verdict: AdblockVerdict.PROTECTED }) }),
  scene("block-check-bad", "the domain check: not a name", { demo: refused("ads example", Code.InvalidArgument, "adblock_domain_invalid") }),
  scene("block-check-busy", "the domain check: another one is running", { demo: refused(ads, Code.Aborted, "adblock_check_busy") }),
  ...looks(loaded),
  ...looks(loading),
  ...looks(old),
];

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
  scene("block-edge", "the Cloudflare edition", { rules: { block: [], allow: [], supported: false }, lists: null, h: 600 }),
  scene("block-load", "the rules are being asked for", { tune: stuck(hung), h: 500 }),
  scene("block-err", "the panel does not answer", { tune: stuck(unavailable), h: 500 }),
  ...looks(first),
  ...looks(mine),
  ...looks(stale),
  ...looks(reports),
  ...listScenes,
];

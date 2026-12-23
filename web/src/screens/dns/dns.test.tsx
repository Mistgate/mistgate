import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet, RouterProvider } from "@tanstack/react-router";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import { AdblockListState, DnsPresetSchema, GetAdblockListsResponseSchema } from "@/gen/mistgate/admin/v1/dns_pb";
import { NodeResolverState } from "@/gen/mistgate/admin/v1/node_pb";
import { fill, setLang } from "@/i18n";
import { en } from "@/i18n/en";
import { nodesQuery } from "@/lib/queries";
import { plain } from "@/lib/plain";
import { meQuery } from "@/lib/session";
import { dnsPresetsQuery } from "@/screens/subscriptions/queries";
import { DnsScreen } from ".";
import { fieldChanged, rangeOf, rebase, resolverRulesQuery, type Rules } from "./rules-model";
import { validateDnsSearch } from "./tabs";

// /dns: its tabs, and "Ad blocking" with the owner's own rules. The router is the real one (in memory), so leaving with something typed is
// what a person meets; the panel is `panel` below, which cleans, versions and refuses as SetResolverRules does (internal/panel/dns/rules.go).

const api = vi.hoisted(() => ({ get: vi.fn(), set: vi.fn(), fleet: vi.fn(), lists: vi.fn() }));
vi.mock("@/lib/api", async (orig) => ({ ...(await orig<object>()), nodes: { getResolverFleet: api.fleet, listNodes: () => new Promise(() => {}) }, dns: { getResolverRules: api.get, setResolverRules: api.set, getAdblockLists: api.lists, listDnsPresets: () => new Promise(() => {}) } }));

type Held = { block: string[]; allow: string[]; version: string; unicodeNames: Record<string, string>; supported: boolean };
let panel: Held;
const answer = () => ({ rules: { block: panel.block, allow: panel.allow }, version: panel.version, supported: panel.supported, unicodeNames: panel.unicodeNames });
/** Somebody else saves the rules. */
const elsewhere = (p: Partial<Held>) => (panel = { ...panel, ...p, version: `${panel.version}+` });

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  window.scrollTo = () => {};
});
let root: Root | null = null;
let host: HTMLDivElement;
let qc: QueryClient;
beforeEach(() => {
  panel = { block: ["ads.example.org", "tracker.example.net"], allow: ["shop.example.com"], version: "v1", unicodeNames: {}, supported: true };
  api.get.mockReset().mockImplementation(async () => answer());
  api.fleet.mockReset().mockImplementation(() => new Promise(() => {}));
  api.lists.mockReset().mockRejectedValue(new ConnectError("x", Code.Unimplemented)); // an older panel: the lists and the domain check are in adblock.test.tsx
  api.set.mockReset().mockImplementation(async (r: { rules: { block: string[]; allow: string[] }; version: string }) => {
    if (r.version !== panel.version) throw new ConnectError("resolver_rules_stale", Code.Aborted);
    const clean = (l: string[]) => [...new Set(l.map((x) => x.toLowerCase().replace(/^https?:\/\/(www\.)?/, "").replace(/\/.*/, "")))].sort();
    panel = { ...panel, block: clean(r.rules.block), allow: clean(r.rules.allow), version: `${panel.version}s` };
    return answer();
  });
});
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = null;
  setLang("en");
});

const wait = (ms = 0) => act(async () => void (await new Promise((r) => setTimeout(r, ms))));
const settle = async () => {
  for (let i = 0; i < 5; i++) await wait();
};
let router: ReturnType<typeof makeRouter>;
function makeRouter(at: string) {
  const top = createRootRoute({ component: Outlet });
  const page = createRoute({ getParentRoute: () => top, path: "/dns", validateSearch: validateDnsSearch, component: () => <DnsScreen /> });
  const other = createRoute({ getParentRoute: () => top, path: "/nodes", component: () => <p>the nodes</p> });
  return createRouter({ routeTree: top.addChildren([page, other]), history: createMemoryHistory({ initialEntries: [at] }) });
}
async function mount({ role = Role.OWNER, at = "/dns?tab=blocking", seed }: { role?: Role; at?: string; seed?: (c: QueryClient) => void } = {}) {
  host = document.createElement("div");
  document.body.append(host);
  qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(meQuery.queryKey, { admin: { id: "a", role } } as never);
  seed?.(qc);
  router = makeRouter(at);
  root = createRoot(host);
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <RouterProvider router={router as never} />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  await settle();
}
const text = () => document.body.textContent ?? "";
const box = (label: string) => {
  const l = [...host.querySelectorAll("label")].find((x) => x.textContent === label);
  return document.getElementById(l?.htmlFor ?? "") as HTMLTextAreaElement;
};
const block = () => box(en["dn.bk.block"]);
const allow = () => box(en["dn.bk.allow"]);
const button = (label: string) => [...document.querySelectorAll("button")].find((b) => b.textContent === label)!;
const off = (label: string) => button(label).disabled || button(label).getAttribute("aria-disabled") === "true";
const click = async (label: string) => {
  await act(async () => button(label).click());
  await settle();
};
async function write(el: HTMLTextAreaElement, value: string) {
  await act(async () => {
    el.focus();
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(el, value);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  });
}
const refetch = async () => {
  await act(async () => void (await qc.refetchQueries({ queryKey: ["dns", "rules"] })));
  await settle();
};
const search = () => router.state.location.search as { tab?: string };
const reload = en["dn.bk.reload"];

describe("the tabs", () => {
  it("keeps only a known tab other than the first in the address", () => {
    expect(validateDnsSearch({ tab: "blocking" })).toEqual({ tab: "blocking" });
    expect(validateDnsSearch({ tab: "resolver" })).toEqual({ tab: "resolver" });
    for (const tab of ["presets", "dns", 1, undefined]) expect(validateDnsSearch({ tab, user: "x" })).toEqual({});
  });
  const strip = () => [...host.querySelectorAll('[role="tab"]')].map((x) => x.textContent);
  const chosen = () => host.querySelector('[role="tab"][aria-selected="true"]')!.textContent;
  const fleet = (state: NodeResolverState) => ({ nodes: [{ nodeId: "n1", name: "de1", countryCode: "DE", version: "", enabled: true, resolverVersion: "", resolver: { state } }], nodesTotal: 1, nodesReady: 0, nodesBlockReady: 0, nodesOn: 1 });
  it("has the Resolver tab where the panel collects it, with a dot when a node needs a look", async () => {
    api.fleet.mockResolvedValue(fleet(NodeResolverState.OK));
    await mount({ at: "/dns?tab=resolver" });
    expect(strip()).toEqual(["Presets", "Resolver", "Ad blocking"]);
    expect(chosen()).toBe("Resolver");
    expect(host.querySelector(".sb-tabs .mk")).toBeNull();
    api.fleet.mockResolvedValue(fleet(NodeResolverState.DOWN));
    await act(async () => void (await qc.refetchQueries({ queryKey: ["resolver-fleet"] })));
    await settle();
    expect(host.querySelector(".sb-tabs .mk")!.getAttribute("aria-label")).toBe(en["dn.tab.mark"]);
  });
  it("a link to it opens it before the panel has said that it has one", async () => {
    await mount({ at: "/dns?tab=resolver" });
    expect(chosen()).toBe("Resolver");
  });
  it("has a dot on Ad blocking when a list failed", async () => {
    const lists = (state: AdblockListState) => create(GetAdblockListsResponseSchema, { lists: [{ id: "hagezi_normal", state: AdblockListState.READY }, { id: "adguard_dns", state }] });
    api.lists.mockResolvedValue(lists(AdblockListState.DOWNLOADING));
    await mount();
    const dots = () => [...host.querySelectorAll(".sb-tabs .mk")].map((x) => x.closest('[role="tab"]')!.textContent);
    expect(dots()).toEqual([]);
    api.lists.mockResolvedValue(lists(AdblockListState.FAILED));
    await act(async () => void (await qc.refetchQueries({ queryKey: ["dns", "adblock-lists"] })));
    await settle();
    expect(dots()).toEqual(["Ad blocking"]);
  });
  it("a panel that does not collect it has no such tab, and a link to it opens the presets", async () => {
    api.fleet.mockRejectedValue(new ConnectError("x", Code.Unimplemented));
    await mount({ at: "/dns?tab=resolver" });
    expect(strip()).toEqual(["Presets", "Ad blocking"]);
    expect(chosen()).toBe("Presets");
  });
  it("an unknown tab in the address opens the presets, not an empty page", async () => {
    await mount({ at: "/dns?tab=nope" });
    expect(host.querySelector('[role="tab"][aria-selected="true"]')!.textContent).toBe("Presets");
    expect(host.querySelector(".sb-tab")!.childElementCount).toBeGreaterThan(0);
  });
  it("opens on the presets, and goes to Ad blocking and back by the strip", async () => {
    await mount({ at: "/dns" });
    const tabs = () => [...host.querySelectorAll('[role="tab"]')];
    expect(tabs().map((t) => t.textContent)).toEqual(["Presets", "Ad blocking"]);
    expect(tabs()[0]!.getAttribute("aria-selected")).toBe("true");
    await act(async () => (tabs()[1] as HTMLElement).click());
    await settle();
    expect(search()).toEqual({ tab: "blocking" });
    expect(block()).toBeTruthy();
    await act(async () => (tabs()[0] as HTMLElement).click());
    await settle();
    expect(search()).toEqual({});
  });
});

describe("Ad blocking", () => {
  it("names the two lists with their sources, and has no card nor room for who gets it while there is no such preset", async () => {
    await mount({ seed: (c) => c.setQueryData(dnsPresetsQuery.queryKey, { presets: [{ id: "dns_builtin_adblock", name: "x" }], providers: [], clientSupport: [] } as never) });
    const links = [...host.querySelectorAll<HTMLAnchorElement>(".bk-lr a")];
    expect(links.map((a) => a.getAttribute("aria-label"))).toEqual(["Source of HaGeZi Multi NORMAL", "Source of AdGuard DNS filter"]);
    expect(links.every((a) => a.href.startsWith("https://github.com/") && a.rel === "noreferrer")).toBe(true);
    expect(text()).not.toContain(en["dn.bk.who"]);
    expect(text()).toContain(en["dn.bk.nobody"]);
    expect(host.querySelector(".bk-2")!.className).toBe("bk-2");
    expect(host.querySelectorAll("[role=switch]")).toHaveLength(0);
  });

  // through the schema, as an answer comes: a field the panel left out is there with its empty value, and "Presets" has to draw that too
  const preset = (c: QueryClient) => c.setQueryData(dnsPresetsQuery.queryKey, { presets: [plain(create(DnsPresetSchema, { id: "dns_builtin_node", name: "Mistgate resolver" }))], providers: [], clientSupport: [] });
  const node = (name: string, on: boolean, resolver?: object, status = NodeStatus.ONLINE) => ({ id: name, name, countryCode: "DE", status, nodeResolverEnabled: on, resolver });
  it("says who gets it once the preset is there, without rows while no node reports its resolver", async () => {
    await mount({ seed: (c) => (preset(c), c.setQueryData(nodesQuery.queryKey, { nodes: [node("de1", true)] } as never)) });
    expect(text()).toContain(fill(en["dn.bk.whoText"], { preset: "Mistgate resolver", ads: en["subs.dns.blockAds"] }));
    expect(text()).not.toContain(en["dn.bk.nobody"]);
    expect(host.querySelector(".bk-2")!.className).toBe("bk-2 two");
    expect(host.querySelectorAll(".bk-nd")).toHaveLength(0);
    await click(en["dn.bk.openPresets"]);
    expect(search()).toEqual({});
    expect(host.querySelector("[data-preset=dns_builtin_node]")!.textContent).toContain("Mistgate resolver");
  });
  it("lists what each node that reports holds", async () => {
    const s = NodeResolverState;
    await mount({
      seed: (c) => {
        preset(c);
        c.setQueryData(nodesQuery.queryKey, {
          nodes: [
            node("de1", true, { state: s.OK, blockSupported: true, blockNames: 352480, blockUpdatedUnix: Math.floor(Date.now() / 1000) - 7200 }),
            node("nl1", true, { state: s.OK, blockSupported: true, blockNames: 0, blockUpdatedUnix: 0 }),
            node("fi1", false, { state: s.OFF, blockSupported: true, blockNames: 5, blockUpdatedUnix: 1 }),
            node("msk1", false, { state: s.AGENT_OLD, blockSupported: false, blockNames: 0, blockUpdatedUnix: 0 }),
            node("gone", true, { state: s.OK, blockSupported: true, blockNames: 5, blockUpdatedUnix: 1 }, NodeStatus.RETIRED),
            node("mute", true),
            node("sg1", true, { state: s.DOWN, blockSupported: true, blockNames: 5, blockUpdatedUnix: 1 }),
            node("est1", true, { state: s.UNKNOWN, blockSupported: true, blockNames: 5, blockUpdatedUnix: 1 }),
            node("de2", true, { state: s.DEGRADED, blockSupported: true, blockNames: 5, blockUpdatedUnix: 1 }),
            node("de3", true, { state: s.DEGRADED, blockSupported: true, blockNames: 0, blockUpdatedUnix: 0 }),
            node("nl2", true, { state: s.FALLBACK, blockSupported: true, blockNames: 5, blockUpdatedUnix: Math.floor(Date.now() / 1000) - 7200 }),
          ],
        } as never);
      },
    });
    expect([...host.querySelectorAll(".bk-nd")].map((r) => r.textContent)).toEqual([
      expect.stringMatching(/^de1352,480 names, 2 h/),
      `nl1${en["dn.bk.nodeNone"]}`,
      `fi1${en["dn.bk.nodeOff"]}`,
      `msk1${en["dn.bk.nodeOld"]}`,
      `sg1${en["rsv.st.down"]}`,
      `est1${en["rsv.st.unknown"]}`,
      `de2${en["dn.bk.nodePart"]}`,
      `de3${en["dn.bk.nodeNone"]}`,
      expect.stringMatching(/^nl25 names, 2 h/),
    ]);
  });

  it("the Cloudflare edition has the words why, and no form", async () => {
    panel.supported = false;
    await mount();
    expect(text()).toContain(en["dn.bk.edgeT"]);
    expect(host.querySelector("textarea")).toBeNull();
    expect(text()).not.toContain(en["dn.bk.lists"]);
  });

  it("a first read that fails can be tried again", async () => {
    api.get.mockRejectedValueOnce(new ConnectError("x", Code.Unavailable));
    await mount();
    expect(text()).toContain(en["err.network"]);
    await click(en["common.retry"]);
    expect(block().value).toBe("ads.example.org\ntracker.example.net");
  });
});

describe("the owner's own rules", () => {
  it("sends both lists with the version they were read at and shows what the panel made of them", async () => {
    await mount();
    expect(off(en["subs.save"])).toBe(true);
    await write(allow(), "shop.example.com\n\n  https://www.Bank.example/login  \n");
    expect(off(en["subs.save"])).toBe(false);
    await click(en["subs.save"]);
    expect(api.set).toHaveBeenCalledWith({ rules: { block: ["ads.example.org", "tracker.example.net"], allow: ["shop.example.com", "https://www.Bank.example/login"] }, version: "v1" });
    expect(allow().value).toBe("bank.example\nshop.example.com");
    expect(text()).toContain(en["subs.saved"]);
    expect(off(en["subs.save"])).toBe(true);
    // the next save goes on from the new version
    await write(block(), "");
    await click(en["subs.save"]);
    expect(api.set).toHaveBeenLastCalledWith({ rules: { block: [], allow: ["bank.example", "shop.example.com"] }, version: "v1s" });
    expect(block().value).toBe("");
  });

  it("Discard brings the panel's rules back", async () => {
    await mount();
    await write(block(), "x.example");
    await click(en["subs.discard"]);
    expect(block().value).toBe("ads.example.org\ntracker.example.net");
    expect(off(en["subs.discard"])).toBe(true);
  });

  it("follows the panel while nothing is typed, and a blank line does not stop it once the field is left", async () => {
    await mount();
    elsewhere({ block: ["one.example"] });
    await refetch();
    expect(block().value).toBe("one.example");
    await write(block(), "one.example\n");
    expect(block().value).toBe("one.example\n"); // the line a person is about to write on
    expect(off(en["subs.save"])).toBe(true);
    await act(async () => block().blur());
    elsewhere({ block: ["two.example"] });
    await refetch();
    expect(block().value).toBe("two.example");
  });

  it("a poll does not touch what is typed; when the rules moved on it says so and puts the edits on the new ones", async () => {
    await mount();
    await write(block(), "ads.example.org\nmine.example"); // tracker.example.net is taken out, mine.example written
    await refetch();
    expect(block().value).toBe("ads.example.org\nmine.example");
    expect(text()).not.toContain(en["dn.bk.stale"]);
    elsewhere({ block: ["ads.example.org", "theirs.example", "tracker.example.net"], allow: [] });
    await refetch();
    expect(block().value).toBe("ads.example.org\nmine.example");
    expect(text()).toContain(en["dn.bk.stale"]);
    expect(off(en["subs.save"])).toBe(true);
    await click(reload);
    expect(block().value).toBe("ads.example.org\ntheirs.example\nmine.example");
    expect(allow().value).toBe("");
    expect(text()).not.toContain(en["dn.bk.stale"]);
    expect(host.querySelector("[role=status]")!.textContent).toBe(en["dn.bk.reloaded"]);
    expect(document.activeElement).toBe(button(en["subs.save"]));
    await click(en["subs.save"]);
    expect(api.set).toHaveBeenCalledTimes(1);
    expect(panel.block).toEqual(["ads.example.org", "mine.example", "theirs.example"]);
  });

  it("a save the panel refuses as stale keeps every letter, also when the rules cannot be read again", async () => {
    await mount();
    await write(allow(), "shop.example.com\nmine.example");
    elsewhere({ allow: ["shop.example.com", "theirs.example"] }); // nobody told this page
    await click(en["subs.save"]);
    expect(allow().value).toBe("shop.example.com\nmine.example");
    expect(document.querySelector(".bk-st")!.getAttribute("role")).toBe("alert");
    api.get.mockRejectedValueOnce(new ConnectError("x", Code.Unavailable));
    await click(reload);
    expect(text()).toContain(en["err.network"]);
    expect(allow().value).toBe("shop.example.com\nmine.example");
    let arrive = () => {};
    api.get.mockImplementationOnce(() => new Promise((done) => (arrive = () => done(answer()))));
    await click(reload);
    expect(allow().readOnly).toBe(true); // the edits are on their way to the new rules
    expect(off(en["subs.discard"])).toBe(true);
    await act(async () => arrive());
    await settle();
    expect(allow().readOnly).toBe(false);
    expect(allow().value).toBe("shop.example.com\ntheirs.example\nmine.example");
    expect(text()).not.toContain(en["err.network"]);
  });

  it("after a stale save Discard shows the new rules, and the next edit is not called stale", async () => {
    await mount();
    await write(allow(), "mine.example");
    elsewhere({ allow: ["theirs.example"] });
    await click(en["subs.save"]);
    await click(en["subs.discard"]);
    expect(allow().value).toBe("theirs.example");
    await write(allow(), "theirs.example\nmine.example");
    expect(document.querySelector(".bk-st")).toBeNull();
    await click(en["subs.save"]);
    expect(panel.allow).toEqual(["mine.example", "theirs.example"]);
  });

  it("a text no list of 1000 names can have is refused here, in words about the list", async () => {
    await mount();
    await write(block(), "0.0.0.0 ads.example.org\n".repeat(20_000));
    await click(en["subs.save"]);
    expect(api.set).not.toHaveBeenCalled();
    expect(text()).toContain(en["err.resolver_rules_too_many"]);
  });

  it("a later read that fails leaves the form with what is typed in it", async () => {
    await mount();
    await write(block(), "mine.example");
    api.get.mockRejectedValue(new ConnectError("x", Code.Unavailable));
    await refetch();
    expect(block().value).toBe("mine.example");
  });

  it("a read that left before the save does not bring the old rules back", async () => {
    await mount();
    await write(block(), "new.example");
    const old = answer();
    let late: (v: unknown) => void = () => {};
    api.get.mockImplementationOnce(() => new Promise((r) => (late = r)));
    void qc.refetchQueries({ queryKey: ["dns", "rules"] });
    await settle();
    await click(en["subs.save"]);
    await act(async () => late(old));
    await settle();
    expect(block().value).toBe("new.example");
    expect((qc.getQueryData(resolverRulesQuery.queryKey) as Rules).version).toBe("v1s");
  });

  it("takes no typing while a save is on its way", async () => {
    await mount();
    let done: (v: unknown) => void = () => {};
    api.set.mockImplementationOnce(() => new Promise((r) => (done = r)));
    await write(block(), "new.example");
    await click(en["subs.save"]);
    expect(block().readOnly && allow().readOnly).toBe(true);
    expect(off(en["subs.save"]) && off(en["subs.discard"])).toBe(true);
    await act(async () => done(answer()));
    await settle();
    expect(block().readOnly).toBe(false);
  });

  it("shows a wrong name at the field it is in, selects its line and goes there", async () => {
    await mount();
    await write(block(), "fine.example");
    await write(allow(), "shop.example.com\nshop_example\nx.example");
    api.set.mockRejectedValueOnce(new ConnectError("resolver_rule_invalid: domain=shop_example&list=allow", Code.InvalidArgument));
    await click(en["subs.save"]);
    expect(allow().getAttribute("aria-invalid")).toBe("true");
    expect(block().getAttribute("aria-invalid")).toBeNull();
    const said = allow().getAttribute("aria-describedby")!.split(" ").map((x) => document.getElementById(x)!.textContent);
    expect(said).toEqual([fill(en["err.resolver_rule_invalid"], { domain: "shop_example" }), en["dn.bk.allowHint"]]);
    expect(document.activeElement).toBe(allow());
    expect(allow().value.slice(allow().selectionStart, allow().selectionEnd)).toBe("shop_example");
    // the other field does not clear it, its own does
    await write(block(), "fine.example\nmore.example");
    expect(allow().getAttribute("aria-invalid")).toBe("true");
    await write(allow(), "shop.example.com");
    expect(allow().getAttribute("aria-invalid")).toBeNull();
    expect(block().value).toBe("fine.example\nmore.example");
  });

  it("shows “more than 1000” at the field it is about", async () => {
    await mount();
    await write(block(), Array.from({ length: 1001 }, (_, i) => `a${i}.example`).join("\n"));
    api.set.mockRejectedValueOnce(new ConnectError("resolver_rules_too_many: list=block", Code.InvalidArgument));
    await click(en["subs.save"]);
    expect(block().getAttribute("aria-invalid")).toBe("true");
    expect(text()).toContain(en["err.resolver_rules_too_many"]);
    expect(allow().getAttribute("aria-invalid")).toBeNull();
    expect(block().value.split("\n")).toHaveLength(1001);
    expect(document.activeElement).toBe(block());
  });

  it("says another failure by the buttons and keeps the text", async () => {
    await mount();
    await write(block(), "mine.example");
    api.set.mockRejectedValueOnce(new ConnectError("x", Code.Unavailable));
    await click(en["subs.save"]);
    expect(host.querySelector(".bk-sv [role=alert]")!.textContent).toBe(en["err.network"]);
    expect(block().value).toBe("mine.example");
    expect(off(en["subs.save"])).toBe(false);
  });

  it("reads punycode in its own script and sends it back as the panel stores it", async () => {
    const puny = "xn--80aanufhx.xn--p1ai";
    panel.block = ["ads.example.org", puny];
    panel.unicodeNames = { [puny]: "реклама.рф" };
    await mount();
    expect(block().value).toBe("ads.example.org\nреклама.рф");
    await write(block(), "реклама.рф\nновое.рф");
    await click(en["subs.save"]);
    expect(api.set.mock.calls[0]![0].rules.block).toEqual([puny, "новое.рф"]);
  });

  it.each([Role.HELPER, Role.READONLY])("role %s reads the rules and has nothing to change them with", async (role) => {
    await mount({ role });
    expect(block().value).toBe("ads.example.org\ntracker.example.net");
    expect(block().readOnly && allow().readOnly).toBe(true);
    expect(button(en["subs.save"])).toBeUndefined();
    expect(text()).toContain(en["subs.dnsOpt.ownerOnly"]);
  });
});

describe("leaving with something typed", () => {
  const asked = () => document.querySelector("[role=dialog]")?.textContent?.includes(en["sx.leave.title"]) ?? false;
  const goTo = async (to: "/nodes" | "/dns") => {
    act(() => void router.navigate({ to }));
    await settle();
  };
  it("asks before another tab (the strip or a link from the search window) and before another page; Stay keeps the text", async () => {
    await mount();
    await write(block(), "mine.example");
    for (const leave of [() => act(async () => (host.querySelector('[role="tab"]') as HTMLElement).click()), () => goTo("/dns"), () => goTo("/nodes")]) {
      await leave();
      await settle();
      expect(asked()).toBe(true);
      expect(text()).toContain(en["dn.leave.text"]);
      await click(en["sx.leave.stay"]);
      expect(block().value).toBe("mine.example");
      expect(search()).toEqual({ tab: "blocking" });
      await wait(250);
    }
    await goTo("/nodes");
    await click(en["sx.leave.go"]);
    expect(router.state.location.pathname).toBe("/nodes");
    expect(text()).toContain("the nodes");
  });
  it("does not ask when nothing is typed, nor after a save", async () => {
    await mount();
    await write(block(), "mine.example");
    await click(en["subs.save"]);
    await goTo("/nodes");
    expect(asked()).toBe(false);
    expect(router.state.location.pathname).toBe("/nodes");
  });
});

describe("the model of a field", () => {
  const rules = (block: string[], version = "v1"): Rules => ({ block, allow: [], version, supported: true, unicodeNames: {} });
  it("counts neither the order, a name twice nor empty lines as a change", () => {
    expect(fieldChanged("b.example\n\n a.example \nb.example", rules(["a.example", "b.example"]), "block")).toBe(false);
    expect(fieldChanged("a.example", rules(["a.example", "b.example"]), "block")).toBe(true);
    expect(fieldChanged("a.example\nc.example", rules(["a.example", "b.example"]), "block")).toBe(true);
  });
  it("puts edits on newer rules without doubling what both wrote", () => {
    expect(rebase("a\nnew", rules(["a", "b"]), rules(["a", "b", "new", "c"]), "block")).toBe("a\nnew\nc");
  });
  it("finds the refused line, also one the panel cut", () => {
    expect(rangeOf("a\n  bad \nc", "bad")).toEqual([2, 8]);
    expect(rangeOf(`a\n${"x".repeat(120)}`, `${"x".repeat(100)}…`)).toEqual([2, 122]);
    expect(rangeOf("a\nb", "gone")).toBeNull();
    expect(rangeOf("a\nb", "")).toBeNull();
  });
});

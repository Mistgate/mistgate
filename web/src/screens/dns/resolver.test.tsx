import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, useState, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { NodeResolverMode as M, NodeResolverState as S } from "@/gen/mistgate/admin/v1/node_pb";
import { setLang } from "@/i18n";
import { en } from "@/i18n/en";
import { resolverFleetQuery, useResolverTab } from "@/lib/resolver";
import { ResolverTab } from "./resolver";
import { useMoveToRussia } from "./resolver-switch";

// DNS → Resolver: the words of every state, the numbers, who may turn the switches and what a press does while the panel is slow, refuses
// or asks about a node in Russia.

const api = vi.hoisted(() => ({ getResolverFleet: vi.fn(), updateNode: vi.fn(), listDnsPresets: vi.fn(), me: vi.fn() }));
vi.mock("@/lib/api", () => ({
  nodes: { getResolverFleet: (...a: unknown[]) => api.getResolverFleet(...a), updateNode: (...a: unknown[]) => api.updateNode(...a) },
  dns: { listDnsPresets: (...a: unknown[]) => api.listDnsPresets(...a) },
  auth: { me: (...a: unknown[]) => api.me(...a) },
}));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, params, search, className }: { children?: ReactNode; to: string; params?: { id: string }; search?: object; className?: string }) => (
    <a href={params ? to.replace("$id", params.id) : to} data-search={JSON.stringify(search ?? {})} className={className}>
      {children}
    </a>
  ),
}));

const NOW = Math.floor(Date.now() / 1000);
type Node = Record<string, unknown> & { nodeId: string; name: string; enabled: boolean; resolver?: Record<string, unknown> };
const day = (queries: number, cacheHits = 0, blocked = 0, queriesPerMin = 0, fallbacks = 0) => ({ queries, cacheHits, blocked, fallbacks, servfail: 0, queriesPerMin });
const node = (name: string, state: S, enabled: boolean, r: Record<string, unknown> = {}, o: Record<string, unknown> = {}): Node => ({
  nodeId: `nod_${name}`,
  name,
  countryCode: "DE",
  version: "0.1.86",
  enabled,
  resolverVersion: enabled ? "0.1.8" : "",
  resolver: { state, mode: M.SELF, latencyMs: 12, errorCode: "", checkedUnix: NOW - 60, stateSinceUnix: 0, addressGiven: false, ready: false, blockSupported: false, blockNames: 0, blockUpdatedUnix: 0, ...r },
  ...o,
});
const fleetOf = (nodes: Node[], total = day(0)) => ({ nodes, total, nodesTotal: nodes.length, nodesReady: 0, nodesBlockReady: 0, nodesOn: nodes.filter((n) => n.enabled).length });
const answers = (nodes: Node[], total?: ReturnType<typeof day>) => api.getResolverFleet.mockImplementation(async () => fleetOf(nodes, total));
const deferred = () => {
  let ok!: () => void;
  let no!: (e: unknown) => void;
  const promise = new Promise((res, rej) => ((ok = () => res({})), (no = rej)));
  return { promise, ok, no };
};

let root: Root | null = null;
let host: HTMLDivElement | null = null;
let qc: QueryClient;
beforeEach(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  setLang("en");
  api.me.mockResolvedValue({ admin: { id: "adm_1", role: Role.OWNER } });
  api.listDnsPresets.mockResolvedValue({ presets: [{ id: "dns_builtin_node", userCount: 2 }], providers: [], clientSupport: [], resolverReadiness: { address: "192.0.2.53", blockAddress: "192.0.2.54" } });
  api.updateNode.mockResolvedValue({});
});
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  setLang("en");
  for (const m of Object.values(api)) m.mockReset();
});

const settle = async (n = 6) => {
  for (let i = 0; i < n; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
};
async function mount(what: ReactNode = <ResolverTab />) {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>{what}</ToastProvider>
      </QueryClientProvider>,
    ),
  );
  await settle();
}
const poll = async () => {
  await act(async () => void (await qc.refetchQueries({ queryKey: resolverFleetQuery.queryKey })));
  await settle();
};
const text = () => document.body.textContent ?? "";
const row = (name: string) => document.querySelector<HTMLElement>(`[data-node="${name}"]`)!;
const order = () => [...document.querySelectorAll<HTMLElement>("[data-node]")].map((r) => r.dataset.node);
const word = (name: string) => row(name).querySelector(".rsv-s")!.textContent;
const why = (name: string) => row(name).querySelector(".rsv-x")?.textContent;
const cell = (name: string, c: "q" | "k" | "z" | "v") => row(name).querySelector(`.rsv-${c} .rsv-m`)?.textContent ?? "";
const title = () => document.getElementById("rsv-title")!.textContent;
const under = () => document.querySelector(".rsv-h p")?.textContent ?? "";
const numbers = () => [...document.querySelectorAll(".rsv-n .v")].map((d) => d.textContent);
const sw = (name: string) => row(name).querySelector<HTMLElement>("[role=switch]")!;
const on = (el: HTMLElement) => el.getAttribute("aria-checked") === "true";
const locked = (el: HTMLElement) => el.hasAttribute("data-disabled") || el.getAttribute("aria-disabled") === "true";
// a toast is a dialog too, not a modal one
const dialog = () => document.querySelector<HTMLElement>("[role=dialog]:not([aria-modal=false])");
const button = (label: string) => [...document.querySelectorAll("button")].find((b) => b.textContent?.trim() === label);
const click = async (el: Element | null | undefined) => {
  await act(async () => void el?.dispatchEvent(new MouseEvent("click", { bubbles: true })));
  await settle();
};

describe("the states of a node", () => {
  it.each([
    ["answers by itself", S.OK, true, {}, "answersby itself", undefined],
    ["answers through the node's servers", S.OK, true, { mode: M.SERVERS }, "answersthrough the node’s servers", undefined],
    ["the fallback path", S.FALLBACK, true, { stateSinceUnix: 0 }, "fallback path", undefined],
    ["no answer", S.DOWN, true, {}, "no answer", en["rsv.why.down"]],
    ["trouble in some AmneziaWG tunnels", S.DEGRADED, true, {}, "trouble in AmneziaWG", en["rsv.why.awg"]],
    ["no fresh report", S.UNKNOWN, true, { checkedUnix: NOW - 18 * 60 }, "no data", "No fresh report. Last check 18 min ago"],
    ["just switched on, the last report is about the forwarding", S.UNKNOWN, true, { mode: M.STANDBY, addressGiven: true }, "no data", en["rsv.ex.first"]],
    ["switched on long after its last report", S.UNKNOWN, true, { mode: M.STANDBY, addressGiven: true, checkedUnix: NOW - 18 * 60 }, "no data", "No fresh report. Last check 18 min ago"],
    ["no report at all", S.UNKNOWN, true, { checkedUnix: 0 }, "no data", "No fresh report"],
    ["off", S.OFF, false, {}, "off", en["rsv.why.off"]],
    ["off, a subscription may carry its address", S.OFF, false, { mode: M.STANDBY, addressGiven: true }, "off", en["rsv.why.standby"]],
    ["an old agent", S.AGENT_OLD, false, {}, "agent is outdated", en["rsv.why.old"]],
    ["an old agent that runs it", S.AGENT_OLD, true, {}, "agent is outdated", en["rsv.why.oldOn"]],
  ] as const)("%s", async (_name, state, enabled, r, said, because) => {
    answers([node("de1", state, enabled, r)]);
    await mount();
    expect(word("de1")).toBe(said);
    expect(why("de1")).toBe(because);
  });

  it("says since when it does not answer, and leads to the node's Doctor", async () => {
    answers([node("sg1", S.DOWN, true, { stateSinceUnix: NOW - 60 })]);
    await mount();
    expect(word("sg1")).toMatch(/^no answersince .*\d\d:\d\d$/);
    const link = [...row("sg1").querySelectorAll("a")].find((a) => a.textContent === "Doctor sg1")!;
    expect([link.getAttribute("href"), link.dataset.search]).toEqual(["/nodes/nod_sg1", JSON.stringify({ tab: "doctor" })]);
  });

  it("a switch that was just turned off: neither trouble nor \"answers\" of a moment ago beside it", async () => {
    answers([node("de1", S.UNKNOWN, false), node("nl1", S.OK, false, { addressGiven: true }), node("sg1", S.DOWN, true)]);
    await mount();
    expect([word("de1"), word("nl1")]).toEqual(["off", "off"]);
  });

  it("a node in Russia that is off: better start abroad", async () => {
    answers([node("msk1", S.OFF, false, {}, { countryCode: "RU" })]);
    await mount();
    expect(why("msk1")).toBe(en["rsv.why.ru"]);
  });

  it("a panel that sends no state of the node: only on or off", async () => {
    answers([node("de1", S.OK, true, {}, { resolver: undefined }), node("nl1", S.OK, false, {}, { resolver: undefined })]);
    await mount();
    expect([word("de1"), why("de1"), word("nl1"), why("nl1")]).toEqual(["on", "", "off", ""]);
  });
});

describe("the numbers", () => {
  it("are shares of the day's queries, for a node and for all of them; the fallback questions are no share", async () => {
    answers([node("de1", S.OK, true, { day: day(1000, 870, 130, 412, 500) }), node("nl1", S.OK, true, { day: day(0) })], day(2000, 1720, 240, 680, 500));
    await mount();
    expect([cell("de1", "q"), cell("de1", "k"), cell("de1", "z"), cell("de1", "v")]).toEqual(["412", "87%", "13%", "0.1.8"]);
    expect(numbers()).toEqual(["680", "86%", "12%", "0.1.8"]);
    expect(text()).not.toContain("50%");
    expect(text()).not.toContain("25%");
  });

  it("a few blocked queries are not zero", async () => {
    answers([node("de1", S.OK, true, { day: day(1000, 996, 4) }), node("nl1", S.OK, true, { day: day(1000, 0, 0) })]);
    await mount();
    expect([cell("de1", "z"), cell("nl1", "z")]).toEqual(["<1%", "0%"]);
  });

  it("are a dash without queries, never a zero share", async () => {
    answers([node("de1", S.OK, true, { day: day(0) }), node("nl1", S.OK, true)]);
    await mount();
    for (const n of ["de1", "nl1"]) expect([cell(n, "q"), cell(n, "k"), cell(n, "z")]).toEqual(["0", "—", "—"]);
    expect(numbers().slice(0, 3)).toEqual(["0", "—", "—"]);
    expect(document.querySelector(".rsv-k .bar")).toBeNull();
  });

  it("the version: on all the nodes where it is on, on some of them, or not known, and an empty one is not drawn", async () => {
    answers([node("de1", S.OK, true), node("fi1", S.OFF, false)]);
    await mount();
    expect(text()).toContain(en["rsv.ver.all"]);

    answers([node("de1", S.OK, true), node("nl1", S.OK, true), node("fi1", S.OK, true, {}, { resolverVersion: "0.1.7" }), node("sg1", S.OK, true, {}, { resolverVersion: "" })]);
    await poll();
    expect(numbers()[3]).toBe("0.1.8");
    expect(text()).toContain("on 2 of 4 where it is on");
    expect(cell("fi1", "v")).toBe("0.1.7");
    expect(row("sg1").querySelector(".rsv-v")!.textContent).toBe("");

    // what most of them run, not the newest
    answers([node("de1", S.OK, true), ...["nl1", "fi1"].map((n) => node(n, S.OK, true, {}, { resolverVersion: "0.1.7" }))]);
    await poll();
    expect(numbers()[3]).toBe("0.1.7");

    answers([node("de1", S.OK, true, {}, { resolverVersion: "" })]);
    await poll();
    expect(numbers()[3]).toBe("—");
  });
});

describe("the answer in words", () => {
  it("the worst goes to the title, the rest and the count under it", async () => {
    answers([node("de1", S.OK, true), node("fi1", S.FALLBACK, true), node("est1", S.DEGRADED, true), node("sg1", S.DOWN, true), node("msk1", S.AGENT_OLD, false)]);
    await mount();
    expect(title()).toBe("sg1 does not answer");
    expect(under()).toBe("On est1 the resolver answers only in some of the AmneziaWG tunnels. fi1 could not do it itself and asks Quad9, Cloudflare or the host’s server, sites open. On at 4 of 5 nodes");
    expect(order()).toEqual(["sg1", "est1", "fi1", "de1", "msk1"]);
    expect(["sg1", "est1", "fi1", "de1"].map((n) => ["bad", "warn", "ok"].find((c) => row(n).classList.contains(c)))).toEqual(["bad", "bad", "warn", "ok"]);
    expect(row("fi1").querySelector("a")!.textContent).toBe("Doctor fi1");
  });

  it("several names agree with the verb, and past three it counts", async () => {
    answers(["sg1", "sg2"].map((n) => node(n, S.DOWN, true)));
    await mount();
    expect(title()).toBe("sg1 and sg2 do not answer");
    answers(["sg1", "sg2", "sg3", "sg4", "sg5"].map((n) => node(n, S.DOWN, true)));
    await poll();
    expect(title()).toBe("sg1, sg2, sg3 and 2 more do not answer");
  });

  it("works on two of four: names the old agent, once somebody can get the address at all", async () => {
    const nodes = [node("de1", S.OK, true), node("nl1", S.OK, true), node("fi1", S.OFF, false, { addressGiven: true }), node("msk1", S.AGENT_OLD, false)];
    answers(nodes);
    await mount();
    expect(title()).toBe("The resolver works on 2 of 4 nodes");
    expect(under()).toContain("Link subscriptions that contain msk1 are entirely on the fallback servers");
    act(() => root?.unmount());
    host?.remove();
    api.listDnsPresets.mockResolvedValue({ presets: [{ id: "dns_cf", userCount: 4 }], providers: [], clientSupport: [] });
    await mount();
    expect(under()).not.toContain("Link subscriptions");
  });

  it("says they find the names themselves only when all of them do", async () => {
    answers([node("de1", S.OK, true), node("nl1", S.OK, true)]);
    await mount();
    expect(under()).toBe(en["rsv.ex.self"]);
    answers([node("de1", S.OK, true), node("nl1", S.OK, true, { mode: M.SERVERS })]);
    await poll();
    expect(under()).toBe("");
  });

  it("nothing to brag about: the nodes it is on have no fresh report", async () => {
    answers([node("de1", S.UNKNOWN, true)]);
    await mount();
    expect(title()).toBe("No fresh report from de1");
  });

  it("off on all nodes: what it is for and how to start, without numbers", async () => {
    answers([node("de1", S.OFF, false), node("nl1", S.OFF, false)]);
    await mount();
    expect(title()).toBe(en["rsv.h.off"]);
    expect(text()).toContain(en["rsv.plus.roots"]);
    expect(numbers()).toEqual([]);
    expect(text()).not.toContain(en["rsv.qpm"]);
    expect(text()).not.toContain(en["rsv.who"]);
  });

  it("off on all nodes: whom a switch would move depends on who has the preset", async () => {
    const off = [node("de1", S.OFF, false), node("nl1", S.OFF, false)];
    const again = async (presets: object[], nodes = off) => {
      act(() => root?.unmount());
      host?.remove();
      answers(nodes);
      api.listDnsPresets.mockResolvedValue({ presets, providers: [], clientSupport: [] });
      await mount();
    };
    answers(off);
    await mount(); // two people have it
    expect(text()).toContain(en["rsv.inUse"]);
    expect(text()).not.toContain(en["rsv.nobody"]);
    await again([{ id: "dns_builtin_node", userCount: 0 }]);
    expect(text()).toContain(`${en["rsv.nobody"]}. ${en["rsv.nobody.preset"]}`);
    expect(text()).not.toContain(en["rsv.inUse"]);
    await again([{ id: "dns_builtin_node", userCount: 0 }], [node("de1", S.OFF, false, { mode: M.STANDBY, addressGiven: true })]);
    for (const k of ["rsv.inUse", "rsv.nobody"] as const) expect(text()).not.toContain(en[k]);
    expect(text()).toContain(en["rsv.nolog"]);
    await again([]);
    expect(text()).toContain(en["rsv.nobody"]);
    expect(text()).not.toContain(en["rsv.nobody.preset"]);
    // the presets are not read yet: nothing is said of the people
    act(() => root?.unmount());
    host?.remove();
    api.listDnsPresets.mockReturnValue(new Promise(() => {}));
    await mount();
    expect(text()).not.toContain(en["rsv.nobody"]);
    expect(text()).toContain(en["rsv.nolog"]);
  });

  it("a node that is off but still forwards and does not answer is trouble, not \"off on all nodes\"", async () => {
    answers([node("fi1", S.DOWN, false, { addressGiven: true, mode: M.STANDBY })]);
    await mount();
    expect(title()).toBe("fi1 does not answer");
  });

  it("speaks Russian in the masculine of the resolver", async () => {
    setLang("ru");
    answers([node("de1", S.OK, true), node("fi1", S.OFF, false, { addressGiven: true })]);
    await mount();
    expect(word("de1")).toBe("отвечаетсам");
    expect(why("fi1")).toContain("другим серверам");
    expect(title()).toBe("Резолвер работает на 1 из 2 нод");
  });
});

describe("who gets the address", () => {
  it("is told only by a panel that has the built-in preset", async () => {
    answers([node("de1", S.OK, true)]);
    await mount();
    expect(text()).toContain(en["rsv.who.link.text"]);
    act(() => root?.unmount());
    host?.remove();
    api.listDnsPresets.mockResolvedValue({ presets: [], providers: [], clientSupport: [] });
    await mount();
    expect(text()).not.toContain(en["rsv.who"]);
  });
});

describe("the switches", () => {
  it.each([["a helper", Role.HELPER], ["an observer", Role.READONLY]])("%s sees the states without them", async (_name, role) => {
    api.me.mockResolvedValue({ admin: { id: "adm_2", role } });
    answers([node("de1", S.OK, true), node("msk1", S.AGENT_OLD, false)]);
    await mount();
    expect(document.querySelector("[role=switch]")).toBeNull();
    expect(word("de1")).toContain("answers");
    expect(text()).toContain(en["rsv.ownerOnly"]);
    expect([...row("msk1").querySelectorAll("a")]).toEqual([]);
  });

  it("an old agent cannot be switched on and leads to Updates; one that runs the resolver can still be switched off", async () => {
    answers([node("msk1", S.AGENT_OLD, false), node("nl1", S.AGENT_OLD, true)]);
    await mount();
    expect(locked(sw("msk1"))).toBe(true);
    expect(row("msk1").querySelector("a")!.getAttribute("href")).toBe("/updates");
    expect(locked(sw("nl1"))).toBe(false);
    await click(sw("nl1"));
    expect(api.updateNode).toHaveBeenCalledWith({ nodeId: "nod_nl1", nodeResolverEnabled: false });
  });

  it("a press shows at once, a poll that still brings the old value does not take it back, and the fleet is read again after it", async () => {
    answers([node("de1", S.OFF, false), node("nl1", S.OK, true)]);
    const call = deferred();
    api.updateNode.mockReturnValue(call.promise);
    await mount();
    await click(sw("de1"));
    expect(on(sw("de1"))).toBe(true);
    // the switch is ahead of the report: "off" beside a switch that is on would be a lie
    expect(word("de1")).toBe("on");
    await poll();
    expect(on(sw("de1"))).toBe(true);
    const reads = api.getResolverFleet.mock.calls.length;
    answers([node("de1", S.OK, true), node("nl1", S.OK, true)]);
    call.ok();
    await settle();
    expect(on(sw("de1"))).toBe(true);
    expect(api.getResolverFleet.mock.calls.length).toBeGreaterThan(reads);
    expect(word("de1")).toBe("answersby itself");
    expect(api.updateNode).toHaveBeenCalledTimes(1);
  });

  it("a read that began before the change does not bring the old value back", async () => {
    answers([node("de1", S.OFF, false), node("nl1", S.OK, true)]);
    await mount();
    const call = deferred();
    api.updateNode.mockReturnValue(call.promise);
    await click(sw("de1"));
    let late!: (v: unknown) => void;
    api.getResolverFleet.mockReturnValueOnce(new Promise((r) => (late = r)));
    act(() => void qc.refetchQueries({ queryKey: resolverFleetQuery.queryKey }));
    api.getResolverFleet.mockReturnValue(new Promise(() => {})); // the read after the change is slow
    call.ok();
    await settle();
    late(fleetOf([node("de1", S.OFF, false), node("nl1", S.OK, true)]));
    await settle();
    expect(on(sw("de1"))).toBe(true);
  });

  it("a refusal puts it back and says why", async () => {
    answers([node("de1", S.OFF, false)]);
    api.updateNode.mockRejectedValue(new ConnectError("down", Code.Unavailable));
    await mount();
    await click(sw("de1"));
    expect(on(sw("de1"))).toBe(false);
    expect(word("de1")).toBe("off");
    expect(text()).toContain(en["err.network"]);
  });

  it("two quick presses: one call at a time, the last press wins", async () => {
    answers([node("de1", S.OFF, false)]);
    const first = deferred();
    api.updateNode.mockReturnValueOnce(first.promise);
    await mount();
    await click(sw("de1"));
    await click(sw("de1"));
    expect(on(sw("de1"))).toBe(false);
    expect(api.updateNode).toHaveBeenCalledTimes(1);
    first.ok();
    await settle();
    expect(api.updateNode.mock.calls.map(([r]) => (r as { nodeResolverEnabled: boolean }).nodeResolverEnabled)).toEqual([true, false]);
    expect(on(sw("de1"))).toBe(false);
  });

  it("the rows keep their places when a state changes, and a new node comes last", async () => {
    answers([node("de1", S.OFF, false), node("nl1", S.OK, true)]);
    await mount();
    expect(order()).toEqual(["nl1", "de1"]);
    answers([node("sg1", S.DOWN, true), node("de1", S.DOWN, true), node("nl1", S.OFF, false)]);
    await poll();
    expect(order()).toEqual(["nl1", "de1", "sg1"]);
  });

  it("a poll keeps the focus on the switch", async () => {
    answers([node("de1", S.OFF, false), node("nl1", S.OK, true)]);
    await mount();
    const el = sw("de1");
    el.focus();
    answers([node("de1", S.UNKNOWN, true), node("nl1", S.DOWN, true)]);
    await poll();
    expect(document.activeElement).toBe(el);
    expect(on(el)).toBe(true);
  });
});

describe("a node in Russia", () => {
  const ru = () => node("msk1", S.OFF, false, {}, { countryCode: "RU" });

  it("asks before anything is sent; Cancel leaves it off, a yes sends the confirmation", async () => {
    answers([ru()]);
    await mount();
    await click(sw("msk1"));
    expect(dialog()?.textContent).toContain("Switch the resolver on at msk1?");
    expect(on(sw("msk1"))).toBe(false);
    await poll();
    expect(dialog()).not.toBeNull(); // a poll does not shut the window
    await click(button(en["common.cancel"]));
    expect(api.updateNode).not.toHaveBeenCalled();
    await click(sw("msk1"));
    await click(button(en["rsv.ru.go"]));
    expect(api.updateNode).toHaveBeenCalledTimes(1);
    expect(api.updateNode).toHaveBeenCalledWith({ nodeId: "nod_msk1", nodeResolverEnabled: true, nodeResolverCountryConfirmed: true });
  });

  it("switching it off there asks nothing", async () => {
    answers([node("msk1", S.OK, true, {}, { countryCode: "RU" })]);
    await mount();
    await click(sw("msk1"));
    expect(dialog()).toBeNull();
    expect(api.updateNode).toHaveBeenCalledWith({ nodeId: "nod_msk1", nodeResolverEnabled: false });
  });

  it("the panel's own refusal leads to the same question, not to a red note", async () => {
    answers([node("de1", S.OFF, false)]);
    api.updateNode.mockRejectedValueOnce(new ConnectError("node_resolver_country_unconfirmed", Code.FailedPrecondition));
    await mount();
    await click(sw("de1"));
    expect(dialog()?.textContent).toContain("Switch the resolver on at de1?");
    expect(on(sw("de1"))).toBe(false);
    expect(text()).not.toContain(en["err.node_resolver_country_unconfirmed"]);
    await click(button(en["rsv.ru.go"]));
    expect(api.updateNode).toHaveBeenLastCalledWith({ nodeId: "nod_de1", nodeResolverEnabled: true, nodeResolverCountryConfirmed: true });
  });

  it("that refusal asks nothing once the switch has been turned back", async () => {
    answers([node("de1", S.OFF, false)]);
    const call = deferred();
    api.updateNode.mockReturnValueOnce(call.promise);
    await mount();
    await click(sw("de1"));
    await click(sw("de1"));
    call.no(new ConnectError("node_resolver_country_unconfirmed", Code.FailedPrecondition));
    await settle();
    expect(dialog()).toBeNull();
    expect(on(sw("de1"))).toBe(false);
  });

  it("a move there refused after its form has gone is an error like any other: there is nowhere to ask", async () => {
    let move!: ReturnType<typeof useMoveToRussia>;
    function Form({ give }: { give: (m: typeof move) => void }) {
      const m = useMoveToRussia({ name: "de1", owner: true, confirm: () => {} });
      give(m);
      return <>{m.dialog}</>;
    }
    await mount(<Form give={(m) => (move = m)} />);
    act(() => root?.unmount());
    expect(move.refused(new ConnectError("node_resolver_country_unconfirmed", Code.FailedPrecondition))).toBe(false);
  });
});

it("the panel asks about Russia when the tab is gone: the refusal is said, not lost", async () => {
  answers([node("de1", S.OFF, false)]);
  const call = deferred();
  api.updateNode.mockReturnValue(call.promise);
  function Page() {
    const [shown, set] = useState(true);
    return shown ? (
      <>
        <button onClick={() => set(false)}>leave</button>
        <ResolverTab />
      </>
    ) : null;
  }
  await mount(<Page />);
  await click(sw("de1"));
  await click(button("leave"));
  call.no(new ConnectError("node_resolver_country_unconfirmed", Code.FailedPrecondition));
  await settle();
  expect(dialog()).toBeNull();
  expect(text()).toContain(en["err.node_resolver_country_unconfirmed"]);
});

describe("no table", () => {
  function Probe() {
    const tab = useResolverTab();
    return <i data-tab={`${tab.shown} ${tab.mark}`} />;
  }
  const tab = () => document.querySelector<HTMLElement>("[data-tab]")!.dataset.tab;

  it("a panel that does not collect the state: no tab for the section, nothing drawn, nothing asked again", async () => {
    api.getResolverFleet.mockRejectedValue(new ConnectError("not built", Code.Unimplemented));
    await mount(
      <>
        <Probe />
        <main>
          <ResolverTab />
        </main>
      </>,
    );
    expect(tab()).toBe("false false");
    expect(document.querySelector("main")!.textContent).toBe("");
    const every = resolverFleetQuery.refetchInterval as (q: unknown) => number | false;
    expect(every({ state: { data: null } })).toBe(false);
    expect(every({ state: { data: undefined } })).toBe(10_000);
  });

  it("a panel that does not answer: the tab is there and says so, with another try", async () => {
    api.getResolverFleet.mockRejectedValue(new ConnectError("down", Code.Unavailable));
    await mount(
      <>
        <Probe />
        <ResolverTab />
      </>,
    );
    expect(tab()).toBe("true false");
    expect(text()).toContain(en["err.network"]);
    answers([node("sg1", S.DOWN, true)]);
    await click(button(en["common.retry"]));
    expect(title()).toBe("sg1 does not answer");
    expect(tab()).toBe("true true");
  });

  it.each([
    ["the fallback path", S.FALLBACK, true],
    ["trouble in AmneziaWG", S.DEGRADED, true],
    ["no fresh report", S.UNKNOWN, false],
  ])("the dot: %s", async (_name, state, marked) => {
    answers([node("de1", S.OK, true), node("nl1", state, true)]);
    await mount(<Probe />);
    expect(tab()).toBe(`true ${marked}`);
  });

  it("while it loads the section does not know yet", async () => {
    api.getResolverFleet.mockReturnValue(new Promise(() => {}));
    await mount(
      <>
        <Probe />
        <ResolverTab />
      </>,
    );
    expect(tab()).toBe("undefined false");
    expect(text()).toContain(en["common.loading"]);
  });

  it("no nodes: says so and leads to them", async () => {
    answers([]);
    await mount();
    expect(text()).toContain(en["nodes.emptyTitle"]);
    expect(document.querySelector("a")!.getAttribute("href")).toBe("/nodes");
  });
});

describe("the addresses to type by hand", () => {
  const card = () => document.getElementById("addresses");
  const listed = () => [...card()!.querySelectorAll(".rsv-al > div")].map((d) => [...d.querySelectorAll("span[id], bdi")].map((x) => x.textContent));
  const warn = () => card()!.querySelector(".rsv-warn")!;

  it("gives both, says how to type them and copies the one that was pressed", async () => {
    const writeText = vi.fn(async () => {});
    vi.stubGlobal("navigator", Object.assign(Object.create(navigator), { clipboard: { writeText } }));
    answers([node("de1", S.OK, true)]);
    await mount();
    expect(listed()).toEqual([["Resolver", "192.0.2.53"], ["With ad blocking", "192.0.2.54"]]);
    expect([...card()!.querySelectorAll("[role=group]")].map((g) => document.getElementById(g.getAttribute("aria-labelledby")!)?.textContent)).toEqual(["Resolver", "With ad blocking"]); // two buttons "Copy"
    expect(card()!.textContent).toContain(en["rsv.adr.how"]);
    for (const b of card()!.querySelectorAll("button")) await click(b);
    expect(writeText.mock.calls).toEqual([["192.0.2.53"], ["192.0.2.54"]]);
    vi.unstubAllGlobals();
  });
  it("names only the nodes that are on and answer now", async () => {
    answers([
      node("de1", S.OK, true),
      node("nl1", S.FALLBACK, true),
      node("lost1", S.UNKNOWN, true),
      node("down1", S.DOWN, true),
      node("awg1", S.DEGRADED, true),
      node("old1", S.AGENT_OLD, true),
      node("off1", S.OFF, false, { mode: M.STANDBY, addressGiven: true, ready: true }),
      node("first1", S.OK, true, { latencyMs: 0, checkedUnix: 0 }),
      node("just1", S.OK, false),
    ]);
    await mount();
    expect(warn().querySelector("b")!.textContent).toBe("Answering now: nl1 and de1");
    expect(warn().textContent).toContain(en["rsv.adr.nowText"]);
    expect(warn().classList).not.toContain("bad");
  });
  it("names three of many", async () => {
    answers(["a1", "a2", "a3", "a4", "a5", "a6", "a7", "a8"].map((n) => node(n, S.OK, true)));
    await mount();
    expect(warn().querySelector("b")!.textContent).toBe("Answering now: a1, a2, a3 and 5 more");
  });
  it("keeps the addresses and warns when no node answers", async () => {
    answers([node("de1", S.DOWN, true), node("nl1", S.UNKNOWN, true)]);
    await mount();
    expect(listed()).toHaveLength(2);
    expect(warn().textContent).toBe(en["rsv.adr.none"] + en["rsv.adr.noneText"]);
    expect(warn().classList).toContain("bad");
  });
  it("is not there while the resolver is off everywhere, though a marked node may be silent", async () => {
    answers([node("de1", S.OFF, false), node("nl1", S.DOWN, false, { mode: M.STANDBY, addressGiven: true })]);
    await mount();
    expect(card()).toBeNull();
  });
  it("has one address on the Cloudflare edition, and is the same for an observer", async () => {
    api.me.mockResolvedValue({ admin: { id: "adm_1", role: Role.READONLY }, edition: "edge", unavailable: ["node_blocking"] });
    answers([node("de1", S.OK, true)]);
    await mount();
    expect(listed()).toEqual([["Resolver", "192.0.2.53"]]);
    expect(card()!.querySelectorAll("button")).toHaveLength(1);
  });
  it("comes into view for a link that leads to it, and only then", async () => {
    const scroll = vi.fn();
    Element.prototype.scrollIntoView = scroll;
    answers([node("de1", S.OK, true)]);
    await mount();
    expect(scroll).not.toHaveBeenCalled();
    act(() => root?.unmount());
    host?.remove();
    location.hash = "#addresses";
    await mount();
    const first = card();
    await poll();
    answers([node("de1", S.OFF, false)]); // the card goes and comes back with the switch
    await poll();
    expect(card()).toBeNull();
    answers([node("de1", S.OK, true), node("nl1", S.OK, true)]);
    await poll();
    expect(card()).toBeTruthy();
    expect(scroll.mock.instances).toEqual([first]);
    location.hash = "";
    delete (Element.prototype as { scrollIntoView?: unknown }).scrollIntoView;
  });
});

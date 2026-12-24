import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import { NodeResolverMode as M, NodeResolverState as S } from "@/gen/mistgate/admin/v1/node_pb";
import { setLang } from "@/i18n";
import { en } from "@/i18n/en";
import { nodeQuery } from "@/lib/queries";
import { ResolverCard } from "./exit-resolver";
import { NodeHeader } from "./header";

// Node → Exit: the card of the node's own resolver in every state, its switch, and the version in the node's header.

const api = vi.hoisted(() => ({ getNode: vi.fn(), updateNode: vi.fn(), listDnsPresets: vi.fn(), me: vi.fn() }));
vi.mock("@/lib/api", () => ({
  nodes: { getNode: (...a: unknown[]) => api.getNode(...a), updateNode: (...a: unknown[]) => api.updateNode(...a) },
  dns: { listDnsPresets: (...a: unknown[]) => api.listDnsPresets(...a) },
  auth: { me: (...a: unknown[]) => api.me(...a) },
}));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, search, hash, className }: { children?: ReactNode; to: string; search?: object; hash?: string; className?: string }) => (
    <a href={hash ? `${to}#${hash}` : to} data-search={JSON.stringify(search ?? {})} className={className}>
      {children}
    </a>
  ),
}));

const NOW = Math.floor(Date.now() / 1000);
const day = (queries: number, cacheHits = 0, blocked = 0) => ({ queries, cacheHits, blocked, fallbacks: 0, servfail: 0, queriesPerMin: 0 });
const resolver = (state: S, o: Record<string, unknown> = {}) => ({ state, mode: M.SELF, latencyMs: 12, errorCode: "", checkedUnix: NOW - 120, stateSinceUnix: 0, addressGiven: false, ready: false, blockSupported: false, blockNames: 0, blockUpdatedUnix: 0, ...o });
const nodeOf = (enabled: boolean, r?: ReturnType<typeof resolver>, o: Record<string, unknown> = {}) => ({ id: "nod_1", name: "de1", countryCode: "DE", address: "203.0.113.7", location: "", provider: "", status: NodeStatus.ONLINE, agentVersion: "0.1.86", nodeResolverEnabled: enabled, nodeResolverSupported: true, resolver: r, ...o });
const presets = (...list: { id: string; userCount: number }[]) => api.listDnsPresets.mockResolvedValue({ presets: list, providers: [], clientSupport: [], resolverReadiness: { address: "192.0.2.53", blockAddress: "192.0.2.54" } });

let root: Root | null = null;
let host: HTMLDivElement | null = null;
beforeEach(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  setLang("en");
  api.me.mockResolvedValue({ admin: { id: "adm_1", role: Role.OWNER } });
  presets({ id: "dns_builtin_node", userCount: 3 });
  api.updateNode.mockResolvedValue({});
});
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  for (const m of Object.values(api)) m.mockReset();
});

const settle = async (n = 6) => {
  for (let i = 0; i < n; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
};
/** The card as the page draws it: over what GetNode said last. */
function Page() {
  const node = useQuery(nodeQuery("nod_1")).data?.node;
  return node ? <ResolverCard node={node} /> : null;
}
async function draw(what: ReactNode) {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>{what}</ToastProvider>
      </QueryClientProvider>,
    ),
  );
  await settle();
}
async function mount(node: ReturnType<typeof nodeOf>) {
  api.getNode.mockImplementation(async () => ({ node }));
  await draw(<Page />);
}
const text = () => document.body.textContent ?? "";
const lead = () => document.getElementById("rsv-ex-lead")!.textContent;
const block = () => [...document.querySelectorAll(".rsv-b")].map((b) => [b.querySelector("b")!.textContent, b.children[1]!.querySelector("span")!.textContent]);
const sw = () => document.querySelector<HTMLElement>("[role=switch]")!;
const on = () => sw().getAttribute("aria-checked") === "true";
const locked = () => sw().hasAttribute("data-disabled") || sw().getAttribute("aria-disabled") === "true";
// a toast is a dialog too, not a modal one
const dialog = () => document.querySelector<HTMLElement>("[role=dialog]:not([aria-modal=false])");
const button = (label: string) => [...document.querySelectorAll("button")].find((b) => b.textContent?.trim() === label);
const click = async (el: Element | null | undefined) => {
  await act(async () => void el?.dispatchEvent(new MouseEvent("click", { bubbles: true })));
  await settle();
};

describe("the resolver's card", () => {
  it("off: the server's DNS as before, and it can be switched back", async () => {
    await mount(nodeOf(false, resolver(S.OFF)));
    expect(on()).toBe(false);
    expect(lead()).toBe(en["rsv.why.off"]);
    expect(text()).toContain(en["rsv.ex.offNote"]);
    expect(block()).toEqual([]);
    expect(text()).not.toContain(en["rsv.ex.listsLink"]);
  });

  it("off, but a subscription may carry its address: it forwards, and why", async () => {
    await mount(nodeOf(false, resolver(S.OFF, { mode: M.STANDBY, addressGiven: true })));
    expect(lead()).toBe(en["rsv.ex.standby"]);
    expect(text()).toContain(en["rsv.ex.standbyNote"]);
    expect(text()).not.toContain(en["rsv.ex.offNote"]);
  });

  it("gives the address to type by hand, only while it is on and answers", async () => {
    const line = () => document.querySelector(".rsv-ad");
    for (const state of [S.OK, S.FALLBACK]) {
      await mount(nodeOf(true, resolver(state)));
      expect(line()!.querySelector("span")!.textContent).toBe("Address for manual setup: 192.0.2.53");
      expect(line()!.querySelector("button")!.getAttribute("aria-label")).toBe("Copy: 192.0.2.53");
      const more = line()!.querySelector("a")!;
      expect([more.getAttribute("href"), more.dataset.search]).toEqual(["/dns#addresses", '{"tab":"resolver"}']);
      act(() => root?.unmount());
      host?.remove();
    }
    const quiet: [boolean, S][] = [[true, S.DOWN], [true, S.DEGRADED], [true, S.UNKNOWN], [true, S.AGENT_OLD], [false, S.OFF], [false, S.OK]];
    for (const [enabled, state] of quiet) {
      await mount(nodeOf(enabled, resolver(state, { addressGiven: true })));
      expect(line()).toBeNull();
      act(() => root?.unmount());
      host?.remove();
    }
  });

  it("on: how it answers, the shares of the day, where the lists are", async () => {
    await mount(nodeOf(true, resolver(S.OK, { addressGiven: true, day: day(1000, 870, 130) })));
    expect(on()).toBe(true);
    expect(lead()).toBe(en["rsv.ex.self"]);
    expect(block()).toEqual([[en["rsv.ex.ok.self"], "Answer in 12 ms, checked 2 min ago"]]);
    expect(text()).toContain("In 24 hours 87% of answers came from the cache, 13% of queries were blocked. No log of queries is kept");
    expect(text()).toContain(en["rsv.ex.listsLink"]);
    expect(text()).not.toContain(en["rsv.ex.unused"]);
  });

  it("through the node's own servers it does not claim to find the addresses itself", async () => {
    await mount(nodeOf(true, resolver(S.OK, { mode: M.SERVERS })));
    expect(lead()).toBe(en["rsv.ex.servers"]);
    expect(block()[0]![0]).toBe(en["rsv.ex.ok.servers"]);
  });

  it("the first check has not finished: no time that was not measured", async () => {
    await mount(nodeOf(true, resolver(S.OK, { latencyMs: 0, checkedUnix: 0 })));
    expect(block()[0]![1]).toBe(en["rsv.ex.first"]);
  });

  it("the preset is not chosen for anyone: says so only while nobody was given the address and nobody asks", async () => {
    presets({ id: "dns_builtin_node", userCount: 0 });
    await mount(nodeOf(true, resolver(S.OK, { day: day(0) })));
    expect(text()).toContain(en["rsv.ex.unused"]);
    expect(text()).toContain(en["rsv.ex.dayNone"]);
  });
  it.each([
    ["the address was given out", { addressGiven: true }, [{ id: "dns_builtin_node", userCount: 0 }]],
    ["somebody asks it", { day: day(5) }, [{ id: "dns_builtin_node", userCount: 0 }]],
    ["the panel has no such preset", {}, [{ id: "dns_cf", userCount: 0 }]],
  ])("does not say nobody uses it when %s", async (_name, r, list) => {
    presets(...list);
    await mount(nodeOf(true, resolver(S.OK, r)));
    expect(text()).not.toContain(en["rsv.ex.unused"]);
  });

  it("does not answer: since when, for whom, and the way to Doctor", async () => {
    await mount(nodeOf(true, resolver(S.DOWN, { stateSinceUnix: NOW - 60 })));
    expect(lead()).toMatch(/^On, but has not answered since .*\d\d:\d\d\. Sites may not open/);
    const link = [...document.querySelectorAll("a")].find((a) => a.textContent === en["rsv.ex.doctor"])!;
    expect(link.dataset.search).toBe(JSON.stringify({ tab: "doctor" }));
    expect(block()).toEqual([]);
  });

  it("switched off and the forwarding does not answer: it does not say \"on\"", async () => {
    await mount(nodeOf(false, resolver(S.DOWN, { mode: M.STANDBY, addressGiven: true })));
    expect(lead()).toBe(`${en["rsv.ex.downOff"]}. ${en["rsv.why.down"]}`);
    expect(text()).not.toContain(en["rsv.ex.standbyNote"]);
    act(() => root?.unmount());
    host?.remove();
    await mount(nodeOf(false, resolver(S.DOWN, { mode: M.STANDBY, addressGiven: true, stateSinceUnix: NOW - 60 })));
    expect(lead()!.startsWith(en["rsv.ex.downOffSince"].split("{time}")[0]!)).toBe(true);
  });

  it("trouble in AmneziaWG: in some of its tunnels, the other protocols work", async () => {
    await mount(nodeOf(true, resolver(S.DEGRADED, { errorCode: "firewall_failed" })));
    expect(lead()).toBe(`${en["rsv.ex.awg"]}. ${en["rsv.why.awg"]}`);
  });

  it("the fallback path and no fresh report have their own lines", async () => {
    await mount(nodeOf(true, resolver(S.FALLBACK)));
    expect(block()).toEqual([[en["rsv.ex.fallback"], en["rsv.why.fallback"]]]);
    act(() => root?.unmount());
    host?.remove();
    await mount(nodeOf(true, resolver(S.UNKNOWN, { checkedUnix: NOW - 18 * 60 })));
    expect(lead()).toBe(en["rsv.ex.on"]);
    expect(block()).toEqual([[en["rsv.ex.unknown"], "No fresh report. Last check 18 min ago"]]);
  });

  it("an old agent: the switch is locked, the way leads to Updates; one that runs the resolver can be switched off", async () => {
    await mount(nodeOf(false, resolver(S.AGENT_OLD), { agentVersion: "0.1.71", nodeResolverSupported: false }));
    expect(locked()).toBe(true);
    expect(block()).toEqual([[en["rsv.ex.old"], "Agent 0.1.71 has no resolver of its own yet"]]);
    expect(document.querySelector("a")!.getAttribute("href")).toBe("/updates");
    act(() => root?.unmount());
    host?.remove();
    await mount(nodeOf(true, resolver(S.AGENT_OLD), { agentVersion: "0.1.71", nodeResolverSupported: false }));
    expect(locked()).toBe(false);
    expect(block()[0]![0]).toBe(en["rsv.ex.oldOn"]);
    expect(text()).not.toContain(en["rsv.ex.listsLink"]);
    act(() => root?.unmount());
    host?.remove();
    // rolled back after a subscription took its address: such an agent forwards nothing
    await mount(nodeOf(false, resolver(S.AGENT_OLD, { addressGiven: true }), { agentVersion: "0.1.71", nodeResolverSupported: false }));
    expect(text()).not.toContain(en["rsv.ex.standbyNote"]);
  });
});

describe("a panel that does not send the state yet", () => {
  it.each([
    [true, en["rsv.ex.on"]],
    [false, en["rsv.ex.off"]],
  ])("on = %s: only the switch and that word", async (enabled, said) => {
    await mount(nodeOf(enabled));
    expect(on()).toBe(enabled);
    expect(locked()).toBe(false);
    expect(lead()).toBe(said);
    expect(block()).toEqual([]);
    expect(document.querySelector(".rsv-d")).toBeNull();
  });

  it("still knows an old agent, and a node whose agent has never come", async () => {
    await mount(nodeOf(false, undefined, { nodeResolverSupported: false, agentVersion: "0.1.71" }));
    expect(locked()).toBe(true);
    expect(block()[0]![0]).toBe(en["rsv.ex.old"]);
    act(() => root?.unmount());
    host?.remove();
    await mount(nodeOf(false, undefined, { nodeResolverSupported: false, agentVersion: "" }));
    expect(locked()).toBe(true);
    expect(block()).toEqual([]);
    expect(text()).toContain(en["node.status.pending"]);
  });
});

describe("the switch", () => {
  it.each([["a helper", Role.HELPER], ["an observer", Role.READONLY]])("%s sees the state without it", async (_name, role) => {
    api.me.mockResolvedValue({ admin: { id: "adm_2", role } });
    await mount(nodeOf(true, resolver(S.OK)));
    expect(document.querySelector("[role=switch]")).toBeNull();
    expect(block()[0]![0]).toBe(en["rsv.ex.ok.self"]);
    expect(text()).toContain(en["rsv.ownerOnly"]);
  });

  it("goes on at once, and the card says only \"on\" until the panel has a state for it", async () => {
    await mount(nodeOf(false, resolver(S.OFF)));
    let ok!: (v: unknown) => void;
    api.updateNode.mockReturnValue(new Promise((r) => (ok = r)));
    await click(sw());
    expect(on()).toBe(true);
    expect(lead()).toBe(en["rsv.ex.on"]);
    expect(api.updateNode).toHaveBeenCalledWith({ nodeId: "nod_1", nodeResolverEnabled: true });
    api.getNode.mockImplementation(async () => ({ node: nodeOf(true, resolver(S.OK)) }));
    await act(async () => ok({}));
    await settle();
    expect(on()).toBe(true);
    expect(lead()).toBe(en["rsv.ex.self"]);
  });

  it("goes back when the panel refuses", async () => {
    await mount(nodeOf(true, resolver(S.OK)));
    api.updateNode.mockRejectedValue(new ConnectError("down", Code.Unavailable));
    await click(sw());
    expect(on()).toBe(true);
    expect(lead()).toBe(en["rsv.ex.self"]);
    expect(text()).toContain(en["err.network"]);
  });

  it("in Russia asks first", async () => {
    await mount(nodeOf(false, resolver(S.OFF), { name: "msk1", countryCode: "RU" }));
    await click(sw());
    expect(api.updateNode).not.toHaveBeenCalled();
    expect(dialog()?.textContent).toContain("Switch the resolver on at msk1?");
    await click(button(en["rsv.ru.go"]));
    expect(api.updateNode).toHaveBeenCalledWith({ nodeId: "nod_1", nodeResolverEnabled: true, nodeResolverCountryConfirmed: true });
  });
});

describe("the resolver's version in the node's header", () => {
  // unlike the agent's 0.1.86, so that one is not taken for the other
  const header = (node: ReturnType<typeof nodeOf>, version: string) =>
    draw(<NodeHeader data={{ node, facts: { engineVersions: [{ protocol: "resolver", version, build: "", kernel: false }] }, inbounds: [] } as never} doctorN={0} restartOff="" onRestart={() => {}} onDoctor={() => {}} />);

  it.each([
    ["on", nodeOf(true), "0.9.3", true],
    ["off, but it still forwards", nodeOf(false, resolver(S.OFF, { addressGiven: true })), "0.9.3", true],
    ["off", nodeOf(false, resolver(S.OFF)), "0.9.3", false],
    ["on, the version is not known", nodeOf(true), "", false],
  ])("%s", async (_name, node, version, shown) => {
    await header(node, version);
    expect(document.querySelector("header")!.textContent!.includes(en["rsv.meta"])).toBe(shown);
    expect(document.querySelector("header")!.textContent!.includes("0.9.3")).toBe(shown);
  });
});

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { App, InboundState, NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import { CheckStatus } from "@/gen/mistgate/admin/v1/health_pb";
import { SubFormat } from "@/gen/mistgate/admin/v1/subscription_pb";
import type { ProfileSummary } from "@/gen/mistgate/admin/v1/profile_pb";
import type { Tx } from "@/screens/users/t";
import { ProfilesScreen } from "./list";
import { settingsLine } from "./list-row";
import { kindOf } from "./pf-bits";
import { validateProfilesSearch } from "./search";

let role = Role.OWNER;
let runsEngines: { version: string; nodeIds: string[] }[] = [];
const updateGroup = vi.fn();
let nodeStatus: Record<string, NodeStatus> = {};
const all = [SubFormat.BASE64_URIS, SubFormat.MIHOMO_YAML, SubFormat.XRAY_JSON, SubFormat.SINGBOX_JSON];
const hist = (ok: number) => Array.from({ length: 48 }, (_, i) => ({ startUnix: 1000 + i * 1800, ok, failed: 0, latencyMs: 30 }));
const cell = (inboundId: string, ms: number) => ({ deployed: true, inboundId, last: { status: CheckStatus.OK, atUnix: Math.floor(Date.now() / 1000) - 240, latencyMs: ms, responseMs: ms, errorCode: "", errorDetail: "" }, failStreak: 0, history: hist(5), responseHourMs: ms, latencyHourMs: ms });
/** A cell whose last round failed, for the n-th time in a row. */
const lost = (inboundId: string, failStreak: number) => ({ ...cell(inboundId, 0), last: { ...cell(inboundId, 0).last, status: CheckStatus.FAILED, errorCode: "timeout" }, failStreak });
let tgStreak = 0;
let groupsFail = false;
let withWg = false; // a profile of plain WireGuard beside the four
const none = { deployed: false, inboundId: "", failStreak: 0, history: [] };
vi.mock("@/lib/api", async (orig) => ({
  ...(await orig<object>()),
  profiles: {
    listProfiles: () =>
      Promise.resolve({
        savedProfileOrder: [],
        profiles: [
          // the server's order: the list sorts by protocol (Hysteria2, VLESS, AmneziaWG, MTProto) and keeps it within one
          { id: "p_tg", name: "tg", protocol: "mtproto", nodeCount: 1, userCount: 3, summary: "TCP 443 · Fake TLS · www.example.com", warnings: [], engines: [], formats: all.map((format) => ({ format, ok: false, note: "unsupported" })) },
          { id: "p_run", name: "runs", protocol: "vless", nodeCount: 2, userCount: 5, summary: "XHTTP 443 · REALITY · WARP", warnings: [], engines: runsEngines, formats: all.map((format) => ({ format, ok: format !== SubFormat.SINGBOX_JSON, note: format === SubFormat.SINGBOX_JSON ? "xhttp" : "" })) },
          { id: "p_lonely", name: "lonely", protocol: "awg", nodeCount: 1, userCount: 0, summary: "UDP 51842 · AWG 3.1 · DNS", warnings: [{ code: "inbound_failed", params: { node: "de1", inbound: "inb_1", error: "listen udp :51842: bind: address already in use" } }], engines: [], formats: all.map((format) => ({ format, ok: format === SubFormat.MIHOMO_YAML, note: format === SubFormat.MIHOMO_YAML ? "" : "awg" })) },
          ...(withWg ? [{ id: "p_wg", name: "nas", protocol: "awg", awgVersion: "wg", nodeCount: 1, userCount: 0, summary: "UDP 51843 · WireGuard", warnings: [], engines: [], formats: [] }] : []),
          { id: "p_nowhere", name: "nowhere", protocol: "hysteria2", nodeCount: 0, userCount: 5, summary: "UDP 8443 · hop 20000-30000 · Salamander · Let's Encrypt", warnings: [], engines: [], formats: all.map((format) => ({ format, ok: true, note: "" })) },
        ],
      }),
    getProfile: ({ profileId }: { profileId: string }) =>
      Promise.resolve({
        profile: { id: profileId, engines: runsEngines },
        settingsJson: "{}",
        awgKeys: profileId === "p_wg" ? 3 : 0,
        inbounds: ["de1", "nl1"].map((n) => ({ id: `inb_run_${n}`, profileId, protocol: "vless", nodeId: `nod_${n}`, nodeName: n, port: 443, state: InboundState.ACTIVE, lastError: "", engine: { protocol: "vless", version: runsEngines.find((e) => e.nodeIds.includes(`nod_${n}`))?.version ?? "", build: "", kernel: false } })),
      }),
    listProtocols: () =>
      Promise.resolve({
        protocols: [
          { id: "hysteria2", displayName: "Hysteria2", apps: [App.HAPP] },
          { id: "vless", displayName: "VLESS", apps: [App.HAPP] },
          { id: "awg", displayName: "AmneziaWG", apps: [App.AMNEZIA] },
          { id: "mtproto", displayName: "MTProto", apps: [App.TELEGRAM] },
        ],
      }),
  },
  health: {
    // columns: the four profiles; rows: de1 (runs, lonely), nl1 (runs, tg)
    getChecks: () =>
      Promise.resolve({
        nowUnix: Math.floor(Date.now() / 1000),
        intervalS: 300,
        columns: [
          { profileId: "p_tg", profileName: "tg", protocol: "mtproto" },
          { profileId: "p_run", profileName: "runs", protocol: "vless" },
          { profileId: "p_lonely", profileName: "lonely", protocol: "awg" },
          { profileId: "p_nowhere", profileName: "nowhere", protocol: "hysteria2" },
        ],
        rows: [
          { nodeId: "nod_de1", nodeName: "de1", countryCode: "DE", nodeStatus: NodeStatus.ONLINE, cells: [none, cell("inb_run_de1", 41), cell("inb_1", 0), none] },
          { nodeId: "nod_nl1", nodeName: "nl1", countryCode: "NL", nodeStatus: NodeStatus.ONLINE, cells: [tgStreak ? lost("inb_tg", tgStreak) : cell("inb_tg", 77), cell("inb_run_nl1", 63), none, none] },
        ],
        countryChecks: [],
      }),
  },
  nodes: {
    listNodes: () => Promise.resolve({ nodes: ["de1", "nl1"].map((n) => ({ id: `nod_${n}`, name: n, countryCode: n.slice(0, 2).toUpperCase(), location: "", status: nodeStatus[n] ?? NodeStatus.ONLINE, agentVersion: "v0.2.4" })) }),
    getFleetConnections: () => Promise.resolve({ nodes: [{ nodeId: "nod_de1", inbounds: [{ inboundId: "inb_run_de1", connects: 12, unsupported: [], hours: [], clients: [] }] }] }),
  },
  relays: { listRelays: () => Promise.resolve({ relays: [] }) },
  users: { listUsers: () => Promise.resolve({ users: [], counts: { all: 140 } }) },
  auth: { me: () => Promise.resolve({ admin: { id: "adm_1", role } }) },
  groups: { updateGroup: (r: unknown) => (updateGroup(r), Promise.resolve({})), listGroups: () => groupsFail ? Promise.reject(new Error("away")) : Promise.resolve({ groups: [{ id: "g", name: "Family", profileIds: ["p_run", "p_nowhere", "p_tg"], userCount: 5, dnsPresetId: "", happNodes: 2, amneziaNodes: 0 }] }) },
}));

// the router: the list reads its filters from the URL and writes them back through navigate({ search })
let search: Record<string, unknown> = {};
let rerender = () => {};
const opened = vi.fn();
vi.mock("@tanstack/react-router", () => ({
  useSearch: () => search,
  useNavigate: () => (o: { to?: string; search?: Record<string, unknown> | ((prev: Record<string, unknown>) => Record<string, unknown>) }) => {
    if (typeof o.search === "function") search = o.search(search);
    else opened(o);
    rerender();
    return Promise.resolve();
  },
  Link: ({ children, to, className, params, search: q, ...rest }: { children?: ReactNode; to: string; className?: string; params?: { id: string }; search?: Record<string, unknown> }) => (
    <a href={to.replace("$id", params?.id ?? "") + (q ? `?${new URLSearchParams(q as Record<string, string>).toString()}` : "")} className={className} {...rest}>
      {children}
    </a>
  ),
}));

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});

let root: Root | null = null;
let host: HTMLDivElement | null = null;
beforeEach(() => {
  search = {};
  role = Role.OWNER;
  runsEngines = [{ version: "26.11.9", nodeIds: ["nod_de1", "nod_nl1"] }];
  nodeStatus = {};
  tgStreak = 0;
  groupsFail = false;
  withWg = false;
});
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  opened.mockReset();
  updateGroup.mockReset();
});

const settle = async () => {
  for (let i = 0; i < 6; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
};
async function mount() {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const draw = () => root!.render(<QueryClientProvider client={qc}><ToastProvider><ProfilesScreen /></ToastProvider></QueryClientProvider>);
  rerender = () => act(draw);
  await act(async () => draw());
  await settle();
}
const rows = () => [...document.querySelectorAll<HTMLElement>("[role=listitem]")];
const names = () => rows().map((r) => r.querySelector("b")!.textContent);
const issues = () => [...document.querySelectorAll<HTMLElement>(".pq-i")];
const row = (name: string) => rows().find((r) => r.querySelector("b")!.textContent === name)!;
const chip = (start: string) => [...document.querySelectorAll<HTMLElement>(".vp-p button, .pq-st [role=radio]")].find((r) => r.textContent!.startsWith(start))!;
const button = (label: string) => [...document.querySelectorAll("button")].find((b) => b.textContent === label)!;

describe("the profiles list", () => {
  it("offers a new profile to the owner only: the helper and the observer read the list", async () => {
    await mount();
    expect(document.body.textContent).toContain("New profile");
    act(() => root?.unmount());
    host?.remove();
    for (const r of [Role.HELPER, Role.READONLY]) {
      role = r;
      await mount();
      expect(names()).toEqual(["nowhere", "runs", "lonely", "tg"]);
      expect(document.body.textContent).not.toContain("New profile");
      expect(document.body.textContent).not.toContain("Put on nodes");
      act(() => root?.unmount());
      host?.remove();
    }
  });

  it("is one row per profile in the protocols' order, the name being a link to it", async () => {
    await mount();
    expect(names()).toEqual(["nowhere", "runs", "lonely", "tg"]);
    const link = row("runs").querySelector("a")!;
    expect(link.getAttribute("href")).toBe("/profiles/p_run");
    expect(link.getAttribute("aria-label")).toBe("Open profile runs");
  });

  it("puts the version after the protocol's name, and the nodes with their latency, the worst first", async () => {
    await mount();
    expect(row("runs").querySelector(".vr-w")!.textContent).toBe("VLESS · Xray 26.11.9 · XHTTP 443 · REALITY · WARP");
    // AmneziaWG goes by the 3.1 of its settings; a profile on no node has no version
    expect(row("lonely").querySelector(".vr-w")!.textContent).toBe("AWG 3.1 · UDP 51842 · DNS");
    expect(row("nowhere").querySelector(".vr-w")!.textContent).toBe("Hysteria2 · UDP 8443 · hop 20000-30000 · Salamander · Let's Encrypt");
    const chips = (name: string) => [...row(name).querySelectorAll("[data-chip]")].map((c) => c.textContent);
    expect(chips("runs")).toEqual(["de141", "nl163"]);
    expect(chips("lonely")).toEqual(["de1failed"]);
    expect(row("nowhere").textContent).toContain("Not on any node");
    expect(row("runs").querySelector(".pq-c")!.textContent).toBe("12");
    expect(row("lonely").querySelector(".pq-c")!.textContent).toBe("—");
  });

  it("counts the people and names their groups, and says when nobody has the profile", async () => {
    await mount();
    expect(row("runs").querySelector(".pq-g")!.textContent).toBe("5 peopleFamily");
    expect(row("lonely").querySelector(".pq-g")!.textContent).toBe("Not given to anyone");
  });

  it("says in the opened row what the formats leave out; for Mist and AmneziaWG's keys that is by design, not news", () => {
    const t = Object.assign((k: string) => k, { opt: (k: string) => k }) as unknown as Tx;
    const drops = all.map((format) => ({ format, ok: false, note: "unsupported" }));
    const mist = { protocol: "mist", summary: "TCP 9443 · HTTP/2 · Let's Encrypt", formats: drops, engines: [] } as unknown as ProfileSummary;
    const tg = { protocol: "mtproto", summary: "TCP 443", formats: drops, engines: [] } as unknown as ProfileSummary;
    expect(settingsLine(mist, undefined, t)).toBe("mist · TCP 9443 · HTTP/2 · Let's Encrypt");
    expect(settingsLine(tg, undefined, t)).not.toBe("mtproto · TCP 443");
    expect(kindOf("mist")).toBe("mi");
  });

  it("keeps plain WireGuard apart from AmneziaWG: its own name, chip and filter", async () => {
    withWg = true;
    await mount();
    expect(names()).toEqual(["nowhere", "runs", "lonely", "nas", "tg"]);
    expect(row("nas").querySelector(".vr-w")!.textContent).toBe("WireGuard · UDP 51843");
    expect(row("nas").querySelector(".pv-g")!.classList.contains("wr")).toBe(true);
    await act(async () => chip("WireGuard").click());
    expect(search).toEqual({ protocol: "wg" });
    expect(names()).toEqual(["nas"]);
    await act(async () => chip("AmneziaWG").click());
    expect(names()).toEqual(["lonely"]);
    await act(async () => chip("AmneziaWG").click());
    await act(async () => row("nas").querySelector<HTMLButtonElement>(".pq-x")!.click());
    await settle();
    expect(row("nas").textContent).toContain("WireGuard · UDP 51843 · 3 keys");
  });

  it("filters by protocol, name and state through the URL, each count being what that choice would show", async () => {
    await mount();
    expect(chip("All protocols").textContent).toBe("All protocols4");
    expect(chip("VLESS").textContent).toBe("VLESS1");
    await act(async () => chip("VLESS").click());
    expect(search).toEqual({ protocol: "vless" });
    expect(names()).toEqual(["runs"]);

    await act(async () => chip("All protocols").click());
    const box = document.querySelector<HTMLInputElement>("input[type=search]")!;
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(box, "  NO ");
      box.dispatchEvent(new Event("input", { bubbles: true }));
    });
    expect(search).toEqual({ q: "NO" });
    expect(names()).toEqual(["nowhere"]);
    expect(chip("All protocols").textContent).toBe("All protocols1");
  });

  it("opens on the state in the URL, and says when nothing matches with a way back", async () => {
    search = { state: "idle" };
    await mount();
    expect(names()).toEqual(["nowhere"]);
    expect(chip("Hysteria2").textContent).toBe("Hysteria21");
    expect(chip("VLESS").textContent).toBe("VLESS0");
    expect(chip("Not deployed").getAttribute("aria-checked")).toBe("true");

    search = { protocol: "vless", state: "idle" };
    rerender();
    expect(rows()).toHaveLength(0);
    expect(document.body.textContent).toContain("Nothing matches these filters");
    await act(async () => button("Reset filters").click());
    expect(search).toEqual({});
    expect(names()).toHaveLength(4);
  });
});

describe("a row opened on its nodes", () => {
  const opener = (name: string) => row(name).querySelector<HTMLButtonElement>(".pq-x")!;
  const servers = (name: string) => [...row(name).querySelectorAll(".vd-r")];

  it("opens by its button or a press beside the links, one row at a time, and says which it is", async () => {
    await mount();
    expect(opener("runs").getAttribute("aria-expanded")).toBe("false");
    await act(async () => opener("runs").click());
    await settle();
    expect(opener("runs").getAttribute("aria-expanded")).toBe("true");
    expect(document.getElementById(opener("runs").getAttribute("aria-controls")!)).not.toBeNull();
    expect(servers("runs").map((r) => r.querySelector(".vd-n a")!.textContent)).toEqual(["de1", "nl1"]);
    expect(servers("runs")[0]!.textContent).toContain("Xray 26.11.9");
    expect(servers("runs")[0]!.textContent).toContain("41 ms");
    expect(servers("runs")[0]!.textContent).toContain("12 connections");
    // sing-box has no XHTTP: a fact in the opened row, not a remark
    expect(row("runs").querySelector(".pq-da p")!.textContent).toContain("sing-box");
    await act(async () => row("tg").querySelector<HTMLElement>(".pq-g")!.click());
    expect(opener("runs").getAttribute("aria-expanded")).toBe("false");
    expect(opener("tg").getAttribute("aria-expanded")).toBe("true");
  });

  it("offers Update node only where a node is behind the others, and only leads to the Updates page", async () => {
    runsEngines = [{ version: "26.11.9", nodeIds: ["nod_de1"] }, { version: "26.10.1", nodeIds: ["nod_nl1"] }];
    await mount();
    const mixed = row("runs").querySelector<HTMLButtonElement>(".vr-mx")!;
    expect(mixed.textContent).toBe("different versions");
    // what the tooltip shows is in the button's name
    expect(mixed.getAttribute("aria-label")).toBe("different versions: 26.11.9 on de1, 26.10.1 on nl1");
    await act(async () => mixed.click());
    await settle();
    const [de1, nl1] = servers("runs");
    expect(de1!.textContent).not.toContain("older than on the others");
    expect(de1!.querySelector(".vd-a a")).toBeNull();
    expect(nl1!.textContent).toContain("Xray 26.10.1older than on the others");
    expect(nl1!.querySelector(".vd-a a")!.getAttribute("href")).toBe("/updates?tab=agents");
    // and it is no remark: neither a line of "What to fix" nor the state filter knows of it
    expect(issues().some((i) => i.textContent!.includes("runs"))).toBe(false);
    expect(chip("With remarks").textContent).toBe("With remarks2");
  });

  it("tells a helper the version without the button, and says a node is being updated instead of offering it", async () => {
    runsEngines = [{ version: "26.11.9", nodeIds: ["nod_de1"] }, { version: "26.10.1", nodeIds: ["nod_nl1"] }];
    role = Role.HELPER;
    await mount();
    await act(async () => opener("runs").click());
    await settle();
    expect(servers("runs")[1]!.textContent).toContain("older than on the others");
    expect(servers("runs")[1]!.querySelector(".vd-a a")).toBeNull();
    act(() => root?.unmount());
    host?.remove();
    role = Role.OWNER;
    nodeStatus = { nl1: NodeStatus.UPDATING };
    await mount();
    await act(async () => opener("runs").click());
    await settle();
    expect(servers("runs")[1]!.querySelector(".vd-a")!.textContent).toBe("updating");
  });

  it("does not tell a node out of touch to update: what it ran is a memory", async () => {
    runsEngines = [{ version: "26.11.9", nodeIds: ["nod_de1"] }, { version: "26.10.1", nodeIds: ["nod_nl1"] }];
    nodeStatus = { nl1: NodeStatus.DOWN };
    await mount();
    await act(async () => opener("runs").click());
    await settle();
    expect(servers("runs")[1]!.querySelector(".vd-v")!.textContent).toBe("Xray 26.10.1, when last online");
    expect(servers("runs")[1]!.querySelector(".vd-a a")).toBeNull();
  });
});

describe("what to fix", () => {
  const said = () => issues().map((i) => i.querySelector("b")!.textContent);

  it("lists the worst first, each with the way to its cure, and shows the rest on demand", async () => {
    await mount();
    expect(said()).toEqual(["“lonely” is not working on de1", "“lonely” isn’t given to anyone", "“nowhere” isn’t on any node"]);
    expect(issues()[0]!.textContent).toContain("udp/51842");
    expect(issues()[0]!.querySelector("a")!.getAttribute("href")).toBe("/profiles/p_lonely?tab=servers");
    expect(issues()[2]!.textContent).toContain("The “Family” group is waiting for it");
    expect(issues()[2]!.querySelector("a")!.getAttribute("href")).toBe("/profiles/p_nowhere?tab=servers&put=true");
    expect(document.querySelector(".pq-at [aria-expanded]")).toBeNull();
  });

  it("names a check from its second failed round in a row, not from the first", async () => {
    tgStreak = 1;
    await mount();
    expect(said()).toHaveLength(3);
    expect(chip("With remarks").textContent).toBe("With remarks2");
    act(() => root?.unmount());
    host?.remove();
    tgStreak = 2;
    await mount();
    expect(said()[1]).toBe("“tg” fails its check on nl1");
    expect(issues()[1]!.textContent).toContain("2 rounds in a row");
    // the state filter counts by the same rule
    expect(chip("With remarks").textContent).toBe("With remarks3");
  });

  it("does not say that nobody has the profiles when the groups did not load", async () => {
    groupsFail = true;
    await mount();
    expect(document.body.textContent).not.toContain("given to anyone");
    expect(document.querySelector("[role=alert]")).not.toBeNull();
  });

  it("gives the profile to a group right there", async () => {
    await mount();
    await act(async () => issues()[1]!.querySelector("button")!.click());
    await settle();
    expect(updateGroup).toHaveBeenCalledWith({ groupId: "g", addProfileIds: ["p_lonely"] });
  });

  it("keeps what is not theirs from a helper and an observer", async () => {
    role = Role.HELPER;
    await mount();
    expect(issues()[1]!.querySelector("button")!.textContent).toBe("Family");
    expect(issues()[2]!.querySelector("a")).toBeNull();
    act(() => root?.unmount());
    host?.remove();
    role = Role.READONLY;
    await mount();
    expect(issues()[1]!.querySelector("button")).toBeNull();
    expect(issues()[0]!.querySelector("a")!.textContent).toBe("Open the server");
  });
});

describe("the matrix \"Where it passes\"", () => {
  it("is a view of its own in the URL, a column per node and a cell where the profile is", async () => {
    await mount();
    await act(async () => [...document.querySelectorAll<HTMLElement>(".pv-seg [role=radio]")].at(-1)!.click());
    expect(search).toEqual({ view: "where" });
    expect(document.querySelector("[role=list]")).toBeNull();
    expect([...document.querySelectorAll(".pv-mh .pv-nh")].map((n) => n.querySelector(".mono")!.textContent)).toEqual(["de1", "nl1"]);
    const cellsOf = (name: string) => [...[...document.querySelectorAll(".pv-mr")].find((r) => r.querySelector(".pv-n b")?.textContent === name)!.querySelectorAll(".pv-c")];
    expect(cellsOf("runs").map((c) => c.textContent)).toEqual(["41 ms12 conn.", "63 ms"]);
    // where the profile is not: a quiet plus for the owner, a link to the profile
    expect(cellsOf("lonely")[1]!.className).toContain("none");
    expect(cellsOf("lonely")[1]!.querySelector("a")).not.toBeNull();
    // a server that did not start
    expect(cellsOf("lonely")[0]!.className).toContain("bad");
    expect(cellsOf("lonely")[0]!.textContent).toBe("failed");
  });

  it("opens the drawer of a cell and shuts it on Escape; the helper has no plus", async () => {
    search = { view: "where" };
    await mount();
    const target = [...document.querySelectorAll<HTMLButtonElement>("button.pv-c")].find((b) => b.getAttribute("aria-label")!.startsWith("runs, de1"))!;
    await act(async () => target.click());
    const drawer = document.querySelector("aside.pv-dr")!;
    expect(drawer.getAttribute("aria-label")).toBe("Server on the node");
    expect(drawer.textContent).toContain("runs on de1");
    expect(drawer.textContent).toContain("12 connections");
    expect(drawer.textContent).toContain("Open profile ›");
    await act(async () => void drawer.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })));
    expect(document.querySelector("aside.pv-dr")).toBeNull();
    act(() => root?.unmount());
    host?.remove();
    role = Role.HELPER;
    await mount();
    expect(document.querySelector(".pv-c.none a")).toBeNull();
  });
});

describe("New profile from the list", () => {
  it("opens the wizard, or straight the wizard of the protocol the list is filtered by", async () => {
    await mount();
    const create = () => button("New profile");
    await act(async () => create().click());
    expect(opened).toHaveBeenLastCalledWith({ to: "/profiles/new", search: {} });
    search = { protocol: "vless" };
    rerender();
    await act(async () => create().click());
    expect(opened).toHaveBeenLastCalledWith({ to: "/profiles/new", search: { protocol: "vless" } });
  });
});

describe("the list's URL", () => {
  it("keeps known filters, turns a typed number back into text and drops the rest", () => {
    expect(validateProfilesSearch({ protocol: "vless", q: 443, state: "warp" })).toEqual({ protocol: "vless", q: "443", state: "warp" });
    expect(validateProfilesSearch({ protocol: "../x", q: "", state: "broken" })).toEqual({});
    expect(validateProfilesSearch({ view: "where" })).toEqual({ view: "where" });
    expect(validateProfilesSearch({ view: "grid" })).toEqual({});
  });
});

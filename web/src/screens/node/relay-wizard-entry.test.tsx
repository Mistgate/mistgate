import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { InboundState, NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import { CountryVerdict } from "@/gen/mistgate/admin/v1/health_pb";
import { batchOf, setBatch, setJob, startJob } from "./relay-job";
import { useWays, WaysTab } from "./ways";

// "Carry more nodes through msk1" (relay-wizard-entry.tsx): the wizard of an entry's page. The words are the English ones of the panel; what is looked at is what a
// person sees and does: the boxes, the buttons, the lines under them, never the classes.

const listRelays = vi.fn();
const listRelayCandidates = vi.fn();
const createRelay = vi.fn();
const checkRelay = vi.fn();
const updateRelay = vi.fn();
let role = Role.OWNER;
let countryChecks: object[] = [];
let nodes: object[] = [];
vi.mock("@/lib/api", () => ({
  relays: {
    listRelays: (...a: unknown[]) => listRelays(...a),
    listRelayCandidates: (...a: unknown[]) => listRelayCandidates(...a),
    createRelay: (...a: unknown[]) => createRelay(...a),
    checkRelay: (...a: unknown[]) => checkRelay(...a),
    updateRelay: (...a: unknown[]) => updateRelay(...a),
    deleteRelay: vi.fn(),
  },
  health: {
    getChecks: (req: { nodeId: string }) =>
      Promise.resolve({ nowUnix: now, intervalS: 300, columns: [], rows: [], countryChecks: countryChecks.filter((c) => !req.nodeId || (c as { nodeId: string }).nodeId === req.nodeId) }),
    getDoctor: () => Promise.resolve({ nowUnix: now, nodes: [] }),
  },
  nodes: { listNodes: () => Promise.resolve({ nodes }), checkPorts: vi.fn() },
  profiles: { updateInbound: vi.fn() },
  countryReach: { getCountryReachability: () => Promise.resolve({ settings: { country: "RU" } }) },
  subscriptions: { getSubscriptionSettings: () => Promise.resolve({ settings: { updateIntervalHours: 12 }, effectiveTitle: "", serverSamples: [] }) },
  auth: { me: () => Promise.resolve({ admin: { id: "adm_1", role } }) },
}));
let search: Record<string, unknown> = {};
const navigate = vi.fn();
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, className }: { children?: ReactNode; to: string; className?: string }) => (
    <a href={to} className={className}>
      {children}
    </a>
  ),
  useSearch: () => search,
  useNavigate: () => navigate,
}));

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  Element.prototype.scrollIntoView ??= () => {};
});

const now = Math.floor(Date.now() / 1000);
const fleet = (...names: string[]) => [
  { id: "nod_msk1", name: "msk1", countryCode: "RU", location: "Moscow", status: NodeStatus.ONLINE },
  { id: "nod_de1", name: "de1", countryCode: "DE", location: "Frankfurt", status: NodeStatus.ONLINE, hasMetrics: true, cpuPct: 90 },
  { id: "nod_fi1", name: "fi1", countryCode: "FI", location: "Helsinki", status: NodeStatus.ONLINE, hasMetrics: true, cpuPct: 20 },
  { id: "nod_nl1", name: "nl1", countryCode: "NL", location: "Amsterdam", status: NodeStatus.ONLINE },
  { id: "nod_nl2", name: "nl2", countryCode: "NL", location: "Amsterdam", status: NodeStatus.ONLINE },
  { id: "nod_msk2", name: "msk2", countryCode: "RU", location: "Moscow", status: NodeStatus.ONLINE },
].filter((n) => n.name === "msk1" || names.includes(n.name));
const country = (nodeId: string, verdict: CountryVerdict) => ({
  nodeId, country: "RU", verdict, atUnix: now - 600, probes: [], reason: "", eyeball: true, confidence: "eyeball", listedBy: [], cdnProvider: "", cdnRegion: "",
  sources: ["globalping"], globalpingVerdict: verdict, tspuVerdict: CountryVerdict.UNSPECIFIED, tspuPorts: [], dpiHop: 0, tspuVantageId: "", tspuVantageName: "", tspuAtUnix: 0, noProbe: [],
  vantages: [{ source: "globalping", key: "MTS", network: "MTS", region: "", asn: "", kind: "mobile", state: verdict === CountryVerdict.OK ? "reach" : "dark", atUnix: now - 600, dpiHop: 0, icmpOk: false, tcpOk: false }],
  sourceVerdicts: [],
});
const relay = (over: Record<string, unknown> = {}) => ({
  id: "rly_1", inboundId: "inb_nl2_v", exitNodeId: "nod_nl2", exitNodeName: "nl2", profileId: "prf_v", profileName: "VLESS", protocol: "vless", viaNodeId: "nod_msk1", viaNodeName: "msk1",
  network: "tcp", port: 2053, exitPort: 2053, enabled: true, state: InboundState.ACTIVE, lastError: "", toIp: "203.0.113.22", appliedUnix: now - 3600, exitLive: true, agentSupported: true, createdUnix: now - 7200,
  bytes: 0, packets: 0, countedUnix: 0, bps: 0, check: { ok: true, leg: { status: "ok", atUnix: now } }, monitor: { atUnix: now, ok: true, stage: "", code: "", responseMs: 182, failStreak: 0 },
  ...over,
});
const cand = (exit: string, over: Record<string, unknown>) => ({
  inboundId: `inb_${exit}_v`, nodeId: `nod_${exit}`, nodeName: exit, profileId: "prf_v", profileName: "VLESS", protocol: "vless", network: "tcp", port: 2053, unsupported: "", hop: false, relayId: "",
  country: { verdict: "blocked", dark: ["MTS"], atUnix: now }, reach: { verdict: "reach", source: "tspu_row", atUnix: now }, exitReachesEntry: { verdict: "", source: "", atUnix: 0 },
  audience: { people: 14, staticAwgDevices: 0 },
  ...over,
});
/** de1 has two servers (TCP 2053 and UDP 4443), fi1 two (TCP 2053, which de1 takes first, and UDP 2053, the same number on another network), nl2 is on already, nl1 was never probed, msk2 is in the country of msk1. */
const offered = () => [
  cand("de1", {}),
  cand("de1", { inboundId: "inb_de1_h", profileName: "Hysteria2", protocol: "hysteria2", network: "udp", port: 4443 }),
  cand("fi1", {}),
  cand("fi1", { inboundId: "inb_fi1_h", profileName: "Hysteria2", protocol: "hysteria2", network: "udp", port: 2053 }),
  cand("nl2", { relayId: "rly_1" }),
  cand("nl1", { reach: { verdict: "", source: "", atUnix: 0 } }),
  cand("msk2", {}),
];

const msk1 = () =>
  ({
    node: { id: "nod_msk1", name: "msk1", countryCode: "RU", address: "198.51.100.20", status: NodeStatus.ONLINE, bandwidthMbps: 0 },
    inbounds: [],
    portChecks: [],
    tcpChecks: [],
    facts: {},
  }) as never;

function Tab({ data }: { data: never }) {
  const w = useWays(data);
  return <WaysTab data={data} ways={w} />;
}

let root: Root | null = null;
let host: HTMLDivElement | null = null;
let qc: QueryClient;
const ui = (data: never) => (
  <QueryClientProvider client={qc}>
    <ToastProvider>
      <Tab data={data} />
    </ToastProvider>
  </QueryClientProvider>
);
async function mount(data: never) {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await act(async () => root!.render(ui(data)));
  await settle();
}
const settle = async () => {
  for (let i = 0; i < 10; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
};
const click = (b: Element | undefined | null) => act(async () => void b?.dispatchEvent(new MouseEvent("click", { bubbles: true })));
const dialog = () => document.querySelector<HTMLElement>("[role=dialog]")!;
const text = () => document.body.textContent ?? "";
const buttonIn = (el: ParentNode, label: string) => [...el.querySelectorAll("button")].find((b) => b.textContent?.trim() === label);
const step = () => dialog().querySelector<HTMLElement>("[data-testid=relay-wizard-entry]")!.dataset.step;
/** The box of a node on the first step, found by the name the screen reader reads for it. */
const nodeBox = (name: string) => [...dialog().querySelectorAll<HTMLInputElement>("input[type=checkbox]")].find((b) => document.getElementById(b.getAttribute("aria-labelledby") ?? "")?.textContent?.includes(name))!;
/** The group of a node on the second step and its server boxes. */
const group = (name: string) => [...dialog().querySelectorAll<HTMLElement>(".wy-pl")].find((g) => g.querySelector(".h b")?.textContent === name)!;
const serverBox = (name: string, profile: string) => [...group(name).querySelectorAll<HTMLLabelElement>("label")].find((l) => l.textContent?.includes(profile))!.querySelector("input")!;
const pickNodes = async (...names: string[]) => {
  for (const n of names) await click(nodeBox(n));
};
const next = async () => {
  await click(buttonIn(dialog(), "Next"));
};

/** A server that goes through: the relay is made, checks, is turned on; `held` keeps the call of a server until it is let go. */
function serversGo(held: Record<string, Promise<unknown>> = {}) {
  createRelay.mockImplementation(async (req: { inboundId: string }) => {
    await held[req.inboundId];
    return { relay: relay({ id: `rly_${req.inboundId}`, inboundId: req.inboundId, enabled: false, state: InboundState.PENDING }) };
  });
  checkRelay.mockImplementation(async (req: { id: string }) => ({ relay: relay({ id: req.id, enabled: false, check: { ok: true, leg: { status: "ok", atUnix: now } } }) }));
  updateRelay.mockImplementation(async (req: { id: string }) => ({ relay: relay({ id: req.id }) }));
}
const hold = () => {
  let release: (v?: unknown) => void = () => {};
  const p = new Promise((r) => (release = r));
  return { p, release: () => release() };
};

beforeEach(() => {
  role = Role.OWNER;
  search = { tab: "ways", add: "from:nod_msk1" };
  nodes = fleet("de1", "fi1", "nl1", "nl2", "msk2");
  countryChecks = [country("nod_de1", CountryVerdict.BLOCKED), country("nod_msk1", CountryVerdict.OK), country("nod_fi1", CountryVerdict.OK), country("nod_nl1", CountryVerdict.OK), country("nod_nl2", CountryVerdict.OK), country("nod_msk2", CountryVerdict.OK)];
  listRelays.mockResolvedValue({ relays: [relay()] });
  listRelayCandidates.mockResolvedValue({ agentSupported: true, entryCountry: { verdict: "ok", dark: [], atUnix: now }, candidates: offered() });
});
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  for (const m of [listRelays, listRelayCandidates, createRelay, checkRelay, updateRelay, navigate]) m.mockReset();
  setJob(undefined);
  setBatch(undefined);
});

describe("the nodes", () => {
  it("opens from the address with every other node, the ones people cannot open directly first, and Next waits for a choice", async () => {
    await mount(msk1());
    expect(dialog().getAttribute("aria-labelledby")).toBeTruthy();
    expect(dialog().textContent).toContain("Carry more nodes through msk1");
    expect(step()).toBe("1");
    const names = [...dialog().querySelectorAll<HTMLInputElement>("input[type=checkbox]")].map((b) => document.getElementById(b.getAttribute("aria-labelledby")!)?.textContent);
    expect(names).toHaveLength(5);
    expect(names[0]).toContain("de1"); // the one nobody opens straight from Russia
    expect(dialog().textContent).toContain("People cannot open them directly");
    expect(dialog().textContent).toContain("The rest");
    expect(dialog().textContent).toContain("0 of 2 servers"); // de1
    expect(dialog().textContent).toContain("Choose at least one node");
    expect(buttonIn(dialog(), "Next")!.disabled).toBe(true);
    // the steps are named, the first is the current one
    expect(dialog().querySelector("[aria-current=step]")?.textContent).toContain("Nodes");
  });

  it("several nodes can be chosen, the footer counts them and Next opens the servers", async () => {
    await mount(msk1());
    await pickNodes("de1", "fi1");
    expect(nodeBox("de1").checked).toBe(true);
    expect(nodeBox("fi1").checked).toBe(true);
    expect(dialog().textContent).toContain("2 nodes chosen");
    await pickNodes("fi1");
    expect(dialog().textContent).toContain("1 node chosen");
    await pickNodes("fi1");
    await next();
    expect(step()).toBe("2");
    expect(dialog().textContent).toContain("What people get");
    expect(group("de1")).toBeDefined();
    expect(group("fi1")).toBeDefined();
    expect(dialog().textContent).toContain("Through msk1: 4 servers, 2 nodes");
  });

  it("a node whose servers all go through msk1 already is greyed, cannot be chosen and says so", async () => {
    await mount(msk1());
    const box = nodeBox("nl2");
    expect(box.disabled).toBe(true);
    expect(dialog().textContent).toContain("all its servers already go through msk1");
    expect(dialog().textContent).toContain("1 of 1 server"); // on already
    await click(box);
    expect(box.checked).toBe(false);
    expect(dialog().textContent).toContain("Choose at least one node");
  });

  it("says what it does not know of a node and what a node in msk1’s own country will not give", async () => {
    await mount(msk1());
    expect(dialog().textContent).toContain("There was no TSPU probe from msk1 to nl1 yet");
    expect(dialog().textContent).toContain("In the same country as msk1");
    expect(nodeBox("nl1").getAttribute("aria-describedby")).toBeTruthy();
  });

  it("loading shows a skeleton that says so, and an answer that never came a line with Try again", async () => {
    listRelayCandidates.mockReturnValue(new Promise(() => {}));
    await mount(msk1());
    expect(dialog().querySelector("[aria-label='Loading nodes']")).not.toBeNull();
    expect(buttonIn(dialog(), "Next")!.disabled).toBe(true);
    act(() => root?.unmount());
    host?.remove();
    listRelayCandidates.mockRejectedValueOnce(new Error("no answer"));
    await mount(msk1());
    expect(dialog().textContent).toContain("Could not load the servers of the nodes");
    expect(dialog().textContent).toContain("Nodes and ways were not changed");
    listRelayCandidates.mockResolvedValue({ agentSupported: true, entryCountry: { verdict: "ok", dark: [], atUnix: now }, candidates: offered() });
    await click(buttonIn(dialog(), "Try again"));
    await settle();
    expect(dialog().textContent).not.toContain("Could not load the servers of the nodes");
    expect(nodeBox("de1")).toBeDefined();
  });

  it("with no other node it says so and leads to the nodes; with every node on already it says that", async () => {
    nodes = fleet();
    listRelayCandidates.mockResolvedValue({ agentSupported: true, entryCountry: { verdict: "ok", dark: [], atUnix: now }, candidates: [] });
    await mount(msk1());
    expect(dialog().textContent).toContain("There are no other nodes");
    expect(dialog().querySelector("a")?.getAttribute("href")).toBe("/nodes");
    expect(dialog().querySelector("a")?.textContent).toBe("Add a node");
    act(() => root?.unmount());
    host?.remove();
    nodes = fleet("nl2");
    listRelayCandidates.mockResolvedValue({ agentSupported: true, entryCountry: { verdict: "ok", dark: [], atUnix: now }, candidates: [cand("nl2", { relayId: "rly_1" })] });
    await mount(msk1());
    expect(dialog().textContent).toContain("All nodes already go through msk1");
  });

  it("a node whose servers cannot go is not said to go already, and neither is the whole list", async () => {
    nodes = fleet("de1");
    listRelayCandidates.mockResolvedValue({ agentSupported: true, entryCountry: { verdict: "ok", dark: [], atUnix: now }, candidates: [cand("de1", { unsupported: "protocol" })] });
    listRelays.mockResolvedValue({ relays: [] });
    await mount(msk1());
    expect(dialog().textContent).not.toContain("All nodes already go through msk1");
    expect(dialog().textContent).not.toContain("all its servers already go through msk1");
    expect(dialog().textContent).toContain("none of its servers can go through msk1 yet");
  });

  it("a node with one server on and one that cannot go is done: all it can have goes already", async () => {
    nodes = fleet("de1");
    listRelayCandidates.mockResolvedValue({
      agentSupported: true,
      entryCountry: { verdict: "ok", dark: [], atUnix: now },
      candidates: [cand("de1", { relayId: "rly_1" }), cand("de1", { inboundId: "inb_de1_h", unsupported: "protocol" })],
    });
    listRelays.mockResolvedValue({ relays: [relay({ inboundId: "inb_de1_v", exitNodeId: "nod_de1", exitNodeName: "de1" })] });
    await mount(msk1());
    expect(dialog().textContent).toContain("All nodes already go through msk1");
  });

  it("the box of a node is described by its country, its reach, its load and how many servers are on", async () => {
    await mount(msk1());
    const ids = nodeBox("de1").getAttribute("aria-describedby")!.split(" ");
    const said = ids.map((i) => document.getElementById(i)?.textContent ?? "").join(" | ");
    expect(said).toContain("Germany");
    expect(said).toContain("90 %");
    expect(said).toContain("0 of 2 servers");
  });

  it("the address of another node opens no wizard, and the window over another node starts over", async () => {
    search = { tab: "ways", add: "from:nod_other" };
    await mount(msk1());
    expect(document.querySelector("[role=dialog]")).toBeNull();
    search = { tab: "ways", add: "from:nod_msk1" };
    await act(async () => root!.render(ui(msk1())));
    await settle();
    await pickNodes("de1");
    expect(nodeBox("de1").checked).toBe(true);
    // the same window over another node: what was chosen is not carried over
    const other = { ...(msk1() as object), node: { id: "nod_msk2", name: "msk2", countryCode: "RU", address: "198.51.100.21", status: NodeStatus.ONLINE, bandwidthMbps: 0 } } as never;
    search = { tab: "ways", add: "from:nod_msk2" };
    await act(async () => root!.render(ui(other)));
    await settle();
    expect(dialog().textContent).toContain("Carry more nodes through msk2");
    expect(step()).toBe("1");
    expect([...dialog().querySelectorAll<HTMLInputElement>("input[type=checkbox]")].some((b) => b.checked)).toBe(false);
  });

  it("a reader gets no wizard", async () => {
    role = Role.HELPER;
    await mount(msk1());
    expect(document.querySelector("[role=dialog]")).toBeNull();
  });
});

describe("what people get", () => {
  it("a server that asks for a port a chosen one has taken is told the panel picks another; the same number on another network is no clash", async () => {
    // nl2 is on 2090 of msk1 (its server is on 2053 of nl2): that is not the number de1 asks for
    listRelays.mockResolvedValue({ relays: [relay({ port: 2090 })] });
    await mount(msk1());
    await pickNodes("de1", "fi1");
    await next();
    expect(group("de1").textContent).toContain("tcp/2053 on msk1");
    expect(group("fi1").textContent).toContain("udp/2053 on msk1");
    const clashes = [...dialog().querySelectorAll<HTMLElement>(".wy-pl label")].filter((l) => l.textContent?.includes("port: the panel picks a free one on msk1"));
    expect(clashes).toHaveLength(1);
    expect(group("fi1").contains(clashes[0]!)).toBe(true);
    expect(clashes[0]!.textContent).toContain("VLESS");
    // let de1’s TCP server go, and fi1 takes the port itself
    await click(serverBox("de1", "VLESS"));
    expect(dialog().textContent).not.toContain("port: the panel picks a free one on msk1");
    expect(group("fi1").textContent).toContain("tcp/2053 on msk1");
  });

  it("the ports that the relays of msk1 hold already, on or off, count: a server asking for one is told the panel picks another", async () => {
    // nl2 holds tcp/2053 of msk1 (on), a relay of another node holds udp/4443 (off)
    listRelays.mockResolvedValue({
      relays: [relay(), relay({ id: "rly_9", inboundId: "inb_other", exitNodeId: "nod_nl1", exitNodeName: "nl1", network: "udp", port: 4443, enabled: false, state: InboundState.PENDING })],
    });
    await mount(msk1());
    await pickNodes("de1");
    await next();
    const taken = (profile: string) => [...group("de1").querySelectorAll<HTMLLabelElement>("label")].find((l) => l.textContent?.includes(profile))!.textContent;
    expect(taken("VLESS")).toContain("port: the panel picks a free one on msk1");
    expect(taken("Hysteria2")).toContain("port: the panel picks a free one on msk1");
  });

  it("counts the keys that need a new file, AmneziaVPN's and plain WireGuard's each under its own name", async () => {
    const awg = (v: string, n: number) => cand("de1", { inboundId: `inb_de1_${v}`, profileName: v, protocol: "awg", awgVersion: v, network: "udp", port: 4000 + n, audience: { people: 14, staticAwgDevices: n } });
    listRelayCandidates.mockResolvedValue({ agentSupported: true, entryCountry: { verdict: "ok", dark: [], atUnix: now }, candidates: [awg("3.1", 2), awg("wg", 3)] });
    await mount(msk1());
    await pickNodes("de1");
    await next();
    expect(group("de1").textContent).toContain("AmneziaVPN: 2 devices");
    expect(group("de1").textContent).toContain("WireGuard: 3 devices, get the new file “via RU” on the person’s card");
  });

  it("does not say that people get plain WireGuard by themselves: not counted, and alone it leaves only its keys, or nothing", async () => {
    const wg = (exit: string, n: number) => cand(exit, { inboundId: `inb_${exit}_wg`, profileName: "Routers", protocol: "awg", awgVersion: "wg", network: "udp", port: 51842, audience: { people: 20, staticAwgDevices: n } });
    listRelayCandidates.mockResolvedValue({ agentSupported: true, entryCountry: { verdict: "ok", dark: [], atUnix: now }, candidates: [cand("de1", {}), wg("de1", 3), wg("fi1", 0)] });
    await mount(msk1());
    await pickNodes("de1", "fi1");
    await next();
    const got = (exit: string) => [...group(exit).querySelectorAll(".wy-ez-get p")].map((p) => p.textContent);
    const sum = () => dialog().querySelector(".wy-ez-sum")!.textContent;
    expect(got("de1")).toEqual(["14 people get de1 through msk1", "WireGuard: 3 devices, get the new file “via RU” on the person’s card"]);
    expect(group("fi1").querySelector(".wy-ez-get")).toBeNull();
    // fi1 sends only plain WireGuard: no way to each node, but de1's lists and keys do get one
    expect(sum()).not.toContain("Auto");
    expect(sum()).toContain("AmneziaVPN keys");
    await click(serverBox("fi1", "Routers"));
    expect(sum()).toContain("Auto picks the fastest one itself");
    await click(serverBox("fi1", "Routers"));
    await click(serverBox("de1", "VLESS"));
    expect(got("de1")).toEqual(["WireGuard: 3 devices, get the new file “via RU” on the person’s card"]);
    expect(sum()).not.toContain("Auto");
    expect(sum()).not.toContain("AmneziaVPN");
    await click(serverBox("de1", "Routers"));
    expect(got("de1")).toEqual(["No servers: de1 stays as it is"]);
  });

  it("says how many people get each node and what a node with no server left stays", async () => {
    await mount(msk1());
    await pickNodes("de1");
    await next();
    expect(group("de1").textContent).toContain("14 people get de1 through msk1");
    await click(serverBox("de1", "VLESS"));
    await click(serverBox("de1", "Hysteria2"));
    expect(group("de1").textContent).toContain("No servers: de1 stays as it is");
    expect(buttonIn(dialog(), "Check and turn on")!.disabled).toBe(true);
    await click(buttonIn(dialog(), "Back"));
    expect(step()).toBe("1");
    expect(nodeBox("de1").checked).toBe(true);
  });
});

describe("the run", () => {
  it("goes exit by exit, one server at a time, and ends with how many nodes are on", async () => {
    const first = hold();
    serversGo({ inb_de1_v: first.p });
    await mount(msk1());
    await pickNodes("de1", "fi1");
    await next();
    await click(buttonIn(dialog(), "Check and turn on"));
    await settle();
    expect(step()).toBe("3");
    expect(dialog().textContent).toContain("Checking and turning on · 0 of 4");
    expect(dialog().textContent).toContain("You can close the window: the run goes on");
    // nothing of fi1 starts while de1’s first server is on its way
    expect(createRelay).toHaveBeenCalledTimes(1);
    expect(createRelay).toHaveBeenLastCalledWith(expect.objectContaining({ inboundId: "inb_de1_v", viaNodeId: "nod_msk1" }));
    first.release();
    await settle();
    const calls = createRelay.mock.calls.map((c) => (c[0] as { inboundId: string }).inboundId);
    expect(calls).toEqual(["inb_de1_v", "inb_de1_h", "inb_fi1_v", "inb_fi1_h"]);
    expect(dialog().textContent).toContain("Done · 4 of 4");
    expect(dialog().textContent).toContain("msk1 now carries 2 more nodes");
    expect(dialog().textContent).toContain("People get the new ways with the next subscription update");
    expect(buttonIn(dialog(), "Done")).toBeDefined();
    const bar = dialog().querySelector("[role=progressbar]")!;
    expect(bar.getAttribute("aria-valuenow")).toBe("100");
  });

  it.each([
    ["plain WireGuard alone", false, false],
    ["plain WireGuard and VLESS", true, true],
    ["plain WireGuard is on, VLESS is not", true, false],
  ])("the end promises the next subscription update only when it brings something: %s", async (_name, vless, says) => {
    serversGo();
    const wg = cand("de1", { inboundId: "inb_de1_wg", profileName: "Routers", protocol: "awg", awgVersion: "wg", network: "udp", port: 51842 });
    listRelayCandidates.mockResolvedValue({ agentSupported: true, entryCountry: { verdict: "ok", dark: [], atUnix: now }, candidates: [...(vless ? [cand("de1", {})] : []), wg] });
    if (vless && !says) {
      const { ConnectError, Code } = await import("@connectrpc/connect");
      createRelay.mockRejectedValueOnce(new ConnectError("timeout", Code.Unavailable)); // VLESS goes first
    }
    await mount(msk1());
    await pickNodes("de1");
    await next();
    await click(buttonIn(dialog(), "Check and turn on"));
    await settle();
    const rows = [...dialog().querySelectorAll("[role=group][aria-label=de1] [data-state]")].map((r) => r.getAttribute("data-state"));
    expect(rows).toEqual(vless ? [says ? "ok" : "bad", "ok"] : ["ok"]);
    expect(dialog().textContent).toContain("msk1 now carries 1 more node");
    expect([...dialog().querySelectorAll(".wy-lead")].map((p) => p.textContent)).toEqual(says ? ["People get the new ways with the next subscription update"] : []);
  });

  it("a node that did not come up is said in its own line, and the end counts the nodes that are on", async () => {
    serversGo();
    const { ConnectError, Code } = await import("@connectrpc/connect");
    createRelay.mockImplementation(async (req: { inboundId: string }) => {
      if (req.inboundId.startsWith("inb_fi1")) throw new ConnectError("timeout", Code.Unavailable);
      return { relay: relay({ id: `rly_${req.inboundId}`, inboundId: req.inboundId, enabled: false, state: InboundState.PENDING }) };
    });
    await mount(msk1());
    await pickNodes("de1", "fi1");
    await next();
    await click(buttonIn(dialog(), "Check and turn on"));
    await settle();
    expect(dialog().textContent).toContain("msk1: 1 of 2 nodes are on");
    expect(dialog().textContent).toContain("A server that does not work is not given to people");
    const fi1 = dialog().querySelector("[role=group][aria-label=fi1]")!;
    expect(fi1.querySelectorAll("[data-state=bad]")).toHaveLength(2);
    expect(dialog().querySelector("[role=group][aria-label=de1]")!.querySelectorAll("[data-state=ok]")).toHaveLength(2);
    // a server can be checked again, and the one made already is not made twice
    expect(buttonIn(fi1, "Check once more")).toBeDefined();
  });

  it("Stop lets the server that runs finish, starts no other and clears the queue", async () => {
    const first = hold();
    serversGo({ inb_de1_v: first.p });
    await mount(msk1());
    await pickNodes("de1", "fi1");
    await next();
    await click(buttonIn(dialog(), "Check and turn on"));
    await settle();
    await click(buttonIn(dialog(), "Stop"));
    expect(buttonIn(dialog(), "Stopping after this one…")).toBeDefined();
    expect(dialog().textContent).toContain("The current server is being finished, the next ones will not start");
    first.release();
    await settle();
    expect(createRelay).toHaveBeenCalledTimes(1);
    expect(dialog().textContent).toContain("Stopped · 1 of 4");
    expect(dialog().textContent).toContain("What is on stays, the rest is untouched");
    expect(batchOf("nod_msk1")?.state).toBe("stopped");
    const states = [...dialog().querySelectorAll("[data-state]")].map((r) => r.getAttribute("data-state"));
    expect(states).toEqual(["ok", "none", "none", "none"]);
    expect(dialog().textContent).toContain("not started");
    // the queue is free for a new run
    await click(buttonIn(dialog(), "Done"));
    expect(batchOf("nod_msk1")).toBeUndefined();
  });

  it("goes on when the window is closed: the strip over the ways says how far it is and opens the window at its end, and the end comes as a toast", async () => {
    const first = hold();
    serversGo({ inb_fi1_v: first.p });
    await mount(msk1());
    await pickNodes("fi1");
    await next();
    await click(buttonIn(dialog(), "Check and turn on"));
    await settle();
    // fi1 has two servers; the first one’s call is let go at the end
    await click(buttonIn(dialog(), "Close"));
    expect(navigate).toHaveBeenLastCalledWith(expect.objectContaining({ search: { tab: "ways" } }));
    search = { tab: "ways" };
    await act(async () => root!.render(ui(msk1())));
    await settle();
    expect(document.querySelector("[role=dialog]")).toBeNull();
    const strip = document.querySelector<HTMLElement>("[data-testid=relay-queue-strip]")!;
    expect(strip.tagName).toBe("BUTTON");
    expect(strip.textContent).toContain("Carrying through msk1 · 0 of 2");
    await click(strip);
    expect(navigate).toHaveBeenLastCalledWith(expect.objectContaining({ search: expect.objectContaining({ add: "from:nod_msk1" }) }));
    // the run finishes with nobody looking: a toast, and the strip goes
    first.release();
    await settle();
    expect(document.querySelector("[data-testid=relay-queue-strip]")).toBeNull();
    expect(text()).toContain("msk1 now carries 1 more node");
    expect(batchOf("nod_msk1")).toBeUndefined();
  });

  /** fi1 does not come up the first time; the server asked for again goes when `again` is let go. */
  async function fi1Fails() {
    serversGo();
    const { ConnectError, Code } = await import("@connectrpc/connect");
    const again = hold();
    let broken = true;
    createRelay.mockImplementation(async (req: { inboundId: string }) => {
      if (req.inboundId.startsWith("inb_fi1") && broken) throw new ConnectError("timeout", Code.Unavailable);
      if (req.inboundId.startsWith("inb_fi1")) await again.p;
      return { relay: relay({ id: `rly_${req.inboundId}`, inboundId: req.inboundId, enabled: false, state: InboundState.PENDING }) };
    });
    await mount(msk1());
    await pickNodes("fi1");
    await next();
    await click(buttonIn(dialog(), "Check and turn on"));
    await settle();
    broken = false;
    return again;
  }
  const fi1Group = () => dialog().querySelector("[role=group][aria-label=fi1]")!;

  it("a server run again after the end keeps the queue when the window is closed over it: the end is a toast, and nothing is left behind", async () => {
    const again = await fi1Fails();
    expect(dialog().textContent).toContain("msk1: 0 of 1 node is on");
    await click(buttonIn(fi1Group(), "Check once more"));
    await settle();
    expect(dialog().textContent).toContain("Checking and turning on");
    // the window is closed while the server goes: the queue is not dropped from under the run
    await click(buttonIn(dialog(), "Close"));
    expect(batchOf("nod_msk1")).toBeDefined();
    search = { tab: "ways" };
    await act(async () => root!.render(ui(msk1())));
    await settle();
    again.release();
    await settle();
    expect(text()).toContain("msk1 now carries 1 more node");
    expect(batchOf("nod_msk1")).toBeUndefined();
  });

  it("the button that goes away when pressed leaves the focus in the window", async () => {
    const again = await fi1Fails();
    const retry = buttonIn(fi1Group(), "Check once more")!;
    retry.focus();
    await click(retry);
    expect(dialog().contains(document.activeElement)).toBe(true);
    expect(document.activeElement).not.toBe(document.body);
    again.release();
    await settle();
  });

  it("a part whose exit has a run of its own through msk1 is not started, is said so, and the bar still reaches its end", async () => {
    const own = hold();
    serversGo({ inb_de1_v: own.p });
    await mount(msk1());
    // the exit's own wizard is running de1 through msk1 (its first server is held)
    startJob(
      { t: ((k: string) => k) as never, qc, entry: { id: "nod_msk1", name: "msk1", cc: "RU" }, hours: 12, way: "auto" },
      { id: "nod_de1", name: "de1", cc: "DE" },
      offered()
        .filter((c) => c.nodeName === "de1")
        .map((c) => ({ c: c as never })),
      false,
    );
    await pickNodes("de1", "fi1");
    await next();
    await click(buttonIn(dialog(), "Check and turn on"));
    await settle();
    expect(dialog().textContent).toContain("msk1: 1 of 1 node is on");
    expect(dialog().textContent).toContain("Done · 2 of 2");
    expect(dialog().querySelector("[role=progressbar]")!.getAttribute("aria-valuenow")).toBe("100");
    const de1 = dialog().querySelector("[role=group][aria-label=de1]")!;
    expect([...de1.querySelectorAll("[data-state]")].map((r) => r.getAttribute("data-state"))).toEqual(["none", "none"]);
    expect(de1.textContent).toContain("not started");
    own.release();
    await settle();
  });

  it("asked for again over a run, the window opens at its last step", async () => {
    const first = hold();
    serversGo({ inb_de1_v: first.p });
    await mount(msk1());
    await pickNodes("de1");
    await next();
    await click(buttonIn(dialog(), "Check and turn on"));
    await settle();
    await click(buttonIn(dialog(), "Close"));
    search = { tab: "ways" };
    await act(async () => root!.render(ui(msk1())));
    await settle();
    search = { tab: "ways", add: "from:nod_msk1" };
    await act(async () => root!.render(ui(msk1())));
    await settle();
    expect(step()).toBe("3");
    expect(dialog().textContent).toContain("Checking and turning on");
    first.release();
    await settle();
  });
});

describe("the entry’s list", () => {
  it("the row of Carry more nodes opens the wizard", async () => {
    search = { tab: "ways" };
    listRelays.mockResolvedValue({ relays: [relay()] });
    await mount(msk1());
    const row = [...document.querySelectorAll("button")].find((b) => b.textContent?.includes("Carry more nodes…"))!;
    expect(row.textContent).toContain("pick several nodes at once, the wizard checks each way");
    await click(row);
    expect(navigate).toHaveBeenLastCalledWith(expect.objectContaining({ search: expect.objectContaining({ add: "from:nod_msk1" }) }));
  });

  it("a pair says what a client would wait: the best answer of its servers, and nothing when the panel has none", async () => {
    search = { tab: "ways" };
    listRelays.mockResolvedValue({
      relays: [relay({ id: "rly_a", monitor: { atUnix: now, ok: true, stage: "", code: "", responseMs: 182, failStreak: 0 } }), relay({ id: "rly_b", inboundId: "inb_nl2_h", monitor: { atUnix: now, ok: true, stage: "", code: "", responseMs: 91, failStreak: 0 } })],
    });
    await mount(msk1());
    const pair = document.getElementById("way-tab-out:nod_nl2")!;
    expect(pair.textContent).toContain("as a client: 91 ms");
    expect(pair.textContent).not.toContain("182 ms");
    act(() => root?.unmount());
    host?.remove();
    listRelays.mockResolvedValue({ relays: [relay({ monitor: undefined })] });
    await mount(msk1());
    expect(document.getElementById("way-tab-out:nod_nl2")!.textContent).not.toContain("as a client");
  });
});

import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { setLang } from "@/i18n";
import { FleetChecks } from "./fleet";
import { ReachPorts } from "./reach-ports";

// Nodes -> Checks (the fleet table) and Reachability -> Sites (who in the country sees the nodes' ports).

const api = vi.hoisted(() => ({ getFleetChecks: vi.fn(), getTspuMatrix: vi.fn(), getLatencyMap: vi.fn() }));
vi.mock("@/lib/api", () => ({
  basepath: "/",
  nodeCheck: {
    getFleetChecks: (...a: unknown[]) => api.getFleetChecks(...a),
    getTspuMatrix: (...a: unknown[]) => api.getTspuMatrix(...a),
    getLatencyMap: (...a: unknown[]) => api.getLatencyMap(...a),
  },
}));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, className, to, params, search }: { children?: ReactNode; className?: string; to?: string; params?: unknown; search?: unknown }) => (
    <a className={className} data-to={to} data-params={JSON.stringify(params)} data-search={JSON.stringify(search)}>
      {children}
    </a>
  ),
}));

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});
let root: Root | null = null;
let host: HTMLDivElement | null = null;
beforeEach(() => setLang("en"));
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  for (const m of [api.getFleetChecks, api.getTspuMatrix, api.getLatencyMap]) m.mockReset();
});

async function mount(ui: ReactNode) {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await act(async () => root!.render(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>));
  for (let i = 0; i < 6; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
}
const text = () => document.body.textContent ?? "";
const click = (el: Element | undefined) => act(async () => void el?.dispatchEvent(new MouseEvent("click", { bubbles: true })));
const chip = (label: string) => [...document.querySelectorAll(".ck-chips button")].find((b) => b.textContent?.startsWith(label));
const lines = () => [...document.querySelectorAll(".ck-ft .ck-tr:not(.hd)")];

const NOW = () => Math.floor(Date.now() / 1000);
const state = (s: string) => ({ check: "tspu_reach", family: 4, state: s, error: "", startedUnix: 0, finishedUnix: s === "never_run" ? 0 : NOW() - 7200, durationMs: 0, trigger: "", agentCap: "", retryAfterS: 0, progressDone: 0, progressTotal: 0 });
const row = (name: string, o: Record<string, unknown> = {}) => ({ nodeId: `nod_${name}`, nodeName: name, declaredCountry: "DE", consensusCountry: "DE", geoVotes: 5, geoAnswered: 5, v4V6Split: 0, flags: [], geoSitesAvailable: 8, geoSitesAnswered: 8, ruSitesAvailable: 10, ruSitesAnswered: 10, tspuOpen: 27, tspuAnswered: 28, tspuVerdict: "ok", dpiCuts: 1, worstLossGroup: "", worstLossPct: 0, states: [state("done")], ...o });

describe("Nodes -> Checks", () => {
  const rows = [
    row("de1", { consensusCountry: "NL", geoVotes: 4 }),
    row("nl1"),
    row("fi1", { tspuVerdict: "bad", tspuOpen: 9, dpiCuts: 14, worstLossGroup: "neighbors", worstLossPct: 11.5, states: [state("stale")] }),
    row("pl1", { geoAnswered: 0, consensusCountry: "", tspuAnswered: 0, tspuVerdict: "unknown", dpiCuts: 0, states: [state("never_run")] }),
  ];
  beforeEach(() => api.getFleetChecks.mockResolvedValue({ rows }));

  it("lists the nodes by their checks and lights the rows with a difference", async () => {
    await mount(<FleetChecks />);
    expect(lines()).toHaveLength(4);
    const on = lines().filter((l) => l.classList.contains("on")).map((l) => l.querySelector(".ck-nn b")?.textContent);
    expect(on).toEqual(["de1", "fi1"]);
    expect(text()).toContain("declared: Germany");
    expect(text()).toContain("11.5%");
    expect(text()).toContain("Not run");
  });

  it("shows the download speed to Russia, with the upload and ping in the hint, and a dash before the first run", async () => {
    api.getFleetChecks.mockResolvedValue({
      rows: [
        row("de1", { speedAtUnix: BigInt(NOW() - 3600), speedDownMbitS: 412.4, speedUpMbitS: 380.1, speedPingMs: 38 }),
        row("nl1", { speedAtUnix: BigInt(NOW() - 3600), speedDownMbitS: 41.26, speedUpMbitS: 9.5, speedPingMs: 61.2 }),
        row("fi1", { speedAtUnix: 0n, speedDownMbitS: 0 }),
      ],
    });
    await mount(<FleetChecks />);
    const speedCell = (i: number) => lines()[i]!.querySelectorAll("a")[6]!;
    expect(speedCell(0).textContent).toBe("412");
    expect(speedCell(0).querySelector("[title]")?.getAttribute("title")).toBe("Upload 380 Mbit/s · Ping 38 ms");
    expect(speedCell(1).textContent).toBe("41.3");
    expect(speedCell(1).querySelector("[title]")?.getAttribute("title")).toBe("Upload 9.5 Mbit/s · Ping 61.2 ms");
    expect(speedCell(2).textContent).toBe("-");
  });

  it("filters by the country, the old result and the cut port", async () => {
    await mount(<FleetChecks />);
    expect(chip("All")?.textContent).toContain("4");
    await click(chip("Country differs"));
    expect(lines().map((l) => l.querySelector(".ck-nn b")?.textContent)).toEqual(["de1"]);
    await click(chip("Out of date"));
    expect(lines().map((l) => l.querySelector(".ck-nn b")?.textContent)).toEqual(["fi1"]);
    await click(chip("Port is cut"));
    expect(lines().map((l) => l.querySelector(".ck-nn b")?.textContent)).toEqual(["fi1"]);
    await click(chip("All"));
    expect(lines()).toHaveLength(4);
  });

  it("opens the check on the node's page from a cell", async () => {
    await mount(<FleetChecks />);
    const cell = lines()[2]!.querySelectorAll("a")[4]!;
    expect(cell.getAttribute("data-to")).toBe("/nodes/$id");
    expect(cell.getAttribute("data-params")).toBe('{"id":"nod_fi1"}');
    expect(cell.getAttribute("data-search")).toBe('{"tab":"checks","ck":"port"}');
  });

  it("says so when there are no nodes, and when the panel does not answer the read", async () => {
    api.getFleetChecks.mockResolvedValue({ rows: [] });
    await mount(<FleetChecks />);
    expect(text()).toContain("There are no nodes yet");
    await act(async () => root!.unmount());
    root = null;
    host?.remove();
    api.getFleetChecks.mockRejectedValue(new ConnectError("not built", Code.Unimplemented));
    await mount(<FleetChecks />);
    expect(text()).toContain("There are no nodes yet");
  });
});

describe("Reachability -> Sites", () => {
  const site = (i: number, st: string, org = "A") => ({ city: `City ${i}`, region: "", asn: 64496 + i, org: `Operator ${org}`, kind: "home", source: "globalping", controlOk: true, atUnix: 0, ports: [{ port: 443, proto: "tcp", state: st, rttMs: 40, detail: "" }] });
  const summary = (open: number, answered: number, verdict: string) => ({ port: 443, proto: "tcp", role: "reality", open, answered, total: answered, pct: Math.round((open / answered) * 100), dpiCut: answered - open, refused: 0, timeout: 0, verdict, confidence: "eyeball", note: "" });
  const m = (name: string, states: string[], verdict: string) => ({ nodeId: `nod_${name}`, nodeName: name, head: state("done"), updatedUnix: 0, summary: [summary(states.filter((s) => s === "open").length, states.length, verdict)], sites: states.map((s, i) => site(i, s)), sources: [] });
  const nodes = [
    { id: "nod_de1", name: "de1", countryCode: "DE" },
    { id: "nod_nl1", name: "nl1", countryCode: "NL" },
    { id: "nod_msk1", name: "msk1", countryCode: "RU" },
  ];
  beforeEach(() => {
    api.getTspuMatrix.mockImplementation(async (r: { nodeId: string }) =>
      r.nodeId === "nod_de1" ? m("de1", ["open", "open", "open", "open"], "ok") : r.nodeId === "nod_nl1" ? m("nl1", ["open", "dpi_cut", "open", "timeout"], "partial") : { nodeId: "nod_msk1", nodeName: "msk1", head: state("done"), updatedUnix: 0, summary: [], sites: [], sources: [], outbound: { head: state("done"), referenceBlocked: "ok", referenceOpen: "ok", targets: [] } },
    );
    api.getLatencyMap.mockResolvedValue({ nodeId: "x", nodeName: "x", head: state("done"), windowHours: 24, groups: [] });
  });

  it("shows a strip and a verdict for each node, and the node in the country apart", async () => {
    await mount(<ReachPorts nodes={nodes} />);
    expect(document.querySelectorAll(".rp-mr")).toHaveLength(3);
    expect(document.querySelectorAll(".rp-ru")).toHaveLength(1);
    expect(text()).toContain("Reachable · 100%");
    expect(text()).toContain("Some networks");
    expect(text()).toContain("msk1 stands in the country");
    expect(document.querySelectorAll(".rp-mr .ck-cl")).toHaveLength(2);
  });

  it("lists the networks where a node did not open, and every network on request", async () => {
    await mount(<ReachPorts nodes={nodes} />);
    const rows = () => document.querySelectorAll(".rp-tb .ck-tr:not(.hd)");
    expect(rows()).toHaveLength(2);
    expect(text()).toContain("Where at least one node did not open");
    await click([...document.querySelectorAll("button")].find((b) => b.textContent === "Show all 4 sites"));
    expect(rows()).toHaveLength(4);
    expect(text()).toContain("All 4 sites");
  });

  it("says there is nothing yet when no node has a result", async () => {
    api.getTspuMatrix.mockResolvedValue({ nodeId: "x", nodeName: "x", head: state("never_run"), updatedUnix: 0, summary: [], sites: [], sources: [] });
    await mount(<ReachPorts nodes={nodes} />);
    expect(text()).toContain("There are no results yet");
  });

  it("switches to UDP and says it cannot be checked", async () => {
    api.getTspuMatrix.mockImplementation(async (r: { nodeId: string }) => ({ ...m(r.nodeId.slice(4), ["open"], "ok"), summary: [summary(1, 1, "ok"), { port: 8443, proto: "udp", role: "hysteria2", open: 0, answered: 0, total: 1, pct: 0, dpiCut: 0, refused: 0, timeout: 0, verdict: "unknown", confidence: "uncertain", note: "no_udp_probe_sources" }] }));
    await mount(<ReachPorts nodes={nodes.slice(0, 2)} />);
    await click([...document.querySelectorAll("[role=radio]")].find((r) => r.textContent === "UDP · Hysteria2"));
    expect(text()).toContain("UDP from Russia cannot be checked reliably");
    expect(document.querySelectorAll(".rp-tb")).toHaveLength(0);
  });
});

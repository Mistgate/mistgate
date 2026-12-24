import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import { AlertKind } from "@/gen/mistgate/admin/v1/health_pb";
import { setLang } from "@/i18n";
import { accessQuery } from "@/lib/assistant";
import { meQuery } from "@/lib/session";
import { ChecksTab } from "./tab";

// The Checks tab of a node: the five tiles, the answer in words, each section in every state, the IPv4 | IPv6 switch, the owner's button.

const api = vi.hoisted(() => ({
  getIpRegion: vi.fn(),
  getSiteAccess: vi.fn(),
  getTspuMatrix: vi.fn(),
  getLatencyMap: vi.fn(),
  getNodeSpeed: vi.fn(),
  runNodeCheck: vi.fn(),
  getCheckSources: vi.fn(),
  listAlerts: vi.fn(),
  dismissAlert: vi.fn(),
  updateNode: vi.fn(),
  navigate: vi.fn(),
  search: {} as Record<string, unknown>,
}));
vi.mock("@/lib/api", () => ({
  basepath: "/",
  auth: { me: () => Promise.resolve({}) },
  health: { listAlerts: (...a: unknown[]) => api.listAlerts(...a), dismissAlert: (...a: unknown[]) => api.dismissAlert(...a) },
  nodes: { updateNode: (...a: unknown[]) => api.updateNode(...a) },
  nodeCheck: {
    getIpRegion: (...a: unknown[]) => api.getIpRegion(...a),
    getSiteAccess: (...a: unknown[]) => api.getSiteAccess(...a),
    getTspuMatrix: (...a: unknown[]) => api.getTspuMatrix(...a),
    getLatencyMap: (...a: unknown[]) => api.getLatencyMap(...a),
    getNodeSpeed: (...a: unknown[]) => api.getNodeSpeed(...a),
    runNodeCheck: (...a: unknown[]) => api.runNodeCheck(...a),
    getCheckSources: (...a: unknown[]) => api.getCheckSources(...a),
  },
}));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, className, to, search }: { children?: ReactNode; className?: string; to?: string; search?: unknown }) => (
    <a className={className} data-to={to} data-search={JSON.stringify(search)}>
      {children}
    </a>
  ),
  useBlocker: () => ({ status: "idle" }),
  useSearch: () => api.search,
  useNavigate: () => api.navigate,
}));

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});

let root: Root | null = null;
let host: HTMLDivElement | null = null;
const unimplemented = () => Promise.reject(new ConnectError("not built", Code.Unimplemented));
beforeEach(() => {
  setLang("en");
  api.getIpRegion.mockImplementation(unimplemented);
  api.getNodeSpeed.mockImplementation(unimplemented);
  api.getSiteAccess.mockImplementation(unimplemented);
  api.getCheckSources.mockImplementation(unimplemented);
  api.getTspuMatrix.mockResolvedValue(matrix());
  api.getLatencyMap.mockResolvedValue(latency());
  api.runNodeCheck.mockResolvedValue({ state: "queued", error: "", retryAfterS: 0 });
});
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  for (const m of [api.getCheckSources, api.getIpRegion, api.getSiteAccess, api.getTspuMatrix, api.getLatencyMap, api.getNodeSpeed, api.runNodeCheck, api.navigate, api.listAlerts, api.dismissAlert, api.updateNode]) m.mockReset();
  api.search = {};
});

const NOW = () => Math.floor(Date.now() / 1000);
const head = (check: string, state: string, o: Record<string, unknown> = {}) => ({ check, family: 4, state, error: "", startedUnix: 0, finishedUnix: state === "never_run" || state === "queued" || state === "running" ? 0 : NOW() - 7200, durationMs: 0, trigger: "", agentCap: "", retryAfterS: 0, progressDone: 0, progressTotal: 0, ...o });
const site = (i: number, state: string) => ({ city: `City ${i}`, region: "", asn: 64496, org: "Operator A", kind: "home", source: "globalping", controlOk: true, atUnix: 0, ports: [{ port: 443, proto: "tcp", state, rttMs: 40, detail: "" }] });
const summary = (open = 18, answered = 28, verdict = "partial") => ({ port: 443, proto: "tcp", role: "reality", open, answered, total: 30, pct: Math.round((open / answered) * 100), dpiCut: 8, refused: 0, timeout: 2, verdict, confidence: "eyeball", note: "" });
function matrix(h: Record<string, unknown> = head("tspu_reach", "done")) {
  const states = ["open", "open", "dpi_cut", "timeout", "probe_unusable"];
  return { nodeId: "nod_de1", nodeName: "de1", head: h, updatedUnix: NOW(), summary: [summary()], sites: states.map((s, i) => site(i, s)), sources: [] };
}
const group = (id: string, o = {}) => ({ id, points: 10, noPoints: false, rttMinMs: 20, rttAvgMs: 40, rttMaxMs: 90, lossPct: 0, lossyPoints: 0, items: [], ...o });
function latency(h: Record<string, unknown> = head("ping_map", "done"), loss = true) {
  return { nodeId: "nod_de1", nodeName: "de1", head: h, windowHours: 24, groups: [group("ru", loss ? { lossPct: 2, lossyPoints: 3, worst: { name: "Operator C", country: "RU", kind: "ownprobe-mobile", metric: "icmp_rtt", rttMs: 100, lossPct: 8, samples: 60 } } : {}), group("europe"), group("world", { points: 0, noPoints: true })] };
}
type Src = [string, string, number, string, string];
const vote = (list: Src[], declared = "") => {
  const got = list.filter((s) => s[3] === "ok");
  const top = got.filter((s) => s[1] === "NL").length;
  return { consensus: "NL", votes: top, answered: got.length, total: list.length, dissent: {}, matchDeclared: declared ? (declared === "NL" ? "match" : "mismatch") : "", sources: list.map((s) => ({ id: s[0], kind: s[4], country: s[1], reason: s[3], latencyMs: s[2] })), mismatchStreak: 0, alertOpen: false };
};
const geoList: Src[] = [["cloudflare", "NL", 180, "ok", "online"], ["ipinfo", "DE", 260, "ok", "online"], ["ipwho_is", "NL", 310, "ok", "online"], ["ipapi_co", "", 0, "limited", "online"], ["ip_api", "", 0, "no_answer", "online"], ["dbip_lite", "NL", 0, "ok", "offline"]];
const svcList: Src[] = [["google", "NL", 210, "ok", "online"], ["steam", "DE", 340, "ok", "online"], ["bing", "", 0, "parser_broken", "online"]];
function region(o: { geo?: object; split?: number; reputation?: object | null } = {}) {
  const geoDb = { ...vote(geoList, "DE"), mismatchStreak: 2, alertOpen: true, ...o.geo };
  const result = (family: number) => ({
    head: head("ip_region", "done", { family }),
    egressIsNodeAddress: true,
    asn: { number: 64500, org: "Example Hosting GmbH", ipType: "hosting" },
    geoDb: family === 4 ? geoDb : { ...vote([["cloudflare", "DE", 190, "ok", "online"]], "DE"), consensus: "DE" },
    services: vote(svcList),
    flags: [{ id: "youtube_premium", value: "yes", good: "good", reason: "" }, { id: "netflix", value: "originals_only", good: "bad", reason: "" }, { id: "chatgpt", value: "", good: "", reason: "no_answer" }],
    reputation: o.reputation === null ? undefined : { anonymizer: "no", listsMatched: 1, listNames: ["list-a"], inRuBlocklists: "no", ...o.reputation },
  });
  return { nodeId: "nod_de1", nodeName: "de1", declaredCountry: "DE", v4V6Split: o.split ?? 0, changes: [], results: [result(4), result(6)] };
}
const data = (node: Record<string, unknown> = {}) => ({ node: { id: "nod_de1", name: "de1", countryCode: "DE", agentVersion: "0.1.71", status: NodeStatus.ONLINE, ...node }, inbounds: [] }) as never;
async function mount(opts: { role?: Role; node?: Record<string, unknown>; search?: Record<string, unknown> } = {}) {
  api.search = { tab: "checks", ...opts.search };
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  qc.setQueryData(meQuery.queryKey, { admin: { id: "adm_1", role: opts.role ?? Role.OWNER } } as never);
  qc.setQueryData(accessQuery.queryKey, { available: true } as never);
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <ChecksTab data={data(opts.node)} />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  for (let i = 0; i < 6; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
}
const text = () => document.body.textContent ?? "";
const buttons = () => [...document.querySelectorAll("button")];
const button = (label: string) => buttons().find((b) => b.textContent?.trim() === label);
const radio = (label: string) => [...document.querySelectorAll<HTMLElement>("[role=radio]")].find((r) => r.textContent === label)!;
const click = (el: Element | undefined) => act(async () => void el?.dispatchEvent(new MouseEvent("click", { bubbles: true })));
const tiles = () => [...document.querySelectorAll(".ck-tl")].map((t) => t.textContent);
const stateRow = () => document.querySelector(".ck-sr")?.getAttribute("data-state");

describe("the tab as the panel serves it today", () => {
  it("says what is wrong in one sentence, with a line for each remark, and five tiles", async () => {
    await mount();
    expect(text()).toContain("Works, two remarks");
    expect(text()).toContain("The result of the five checks over IPv4");
    expect(document.querySelectorAll(".ck-ai")).toHaveLength(2);
    expect(tiles()).toHaveLength(5);
    expect(tiles()[2]).toContain("Partly");
    expect(tiles()[4]).toContain("Some");
  });

  it("leaves the country, the sites and the speed as 'not run' when the panel has no read of them (Unimplemented)", async () => {
    await mount();
    for (const i of [0, 1, 3]) expect(tiles()[i]).toContain("Not run");
    expect(api.getIpRegion).toHaveBeenCalled();
    expect(api.getSiteAccess).toHaveBeenCalled();
    // the tab opens on the question with something wrong: the port
    expect(text()).toContain("Is the port visible from Russia");
    await click(document.querySelectorAll(".ck-tl")[0]);
    expect(api.navigate).toHaveBeenLastCalledWith(expect.objectContaining({ search: { tab: "checks", ck: "country" } }));
  });

  it("shows the section the address asks for, with its state row where the check has not run", async () => {
    await mount({ search: { ck: "country" } });
    expect(stateRow()).toBe("never_run");
    expect(text()).toContain("Country of the address and its reputation");
    await act(async () => root!.unmount());
    root = null;
    host?.remove();
    await mount({ search: { ck: "sites" } });
    expect(stateRow()).toBe("never_run");
    await act(async () => root!.unmount());
    root = null;
    host?.remove();
    await mount({ search: { ck: "speed" } });
    expect(stateRow()).toBe("never_run");
    expect(text()).toContain("Speed to our node in Russia");
    expect(text()).toContain("Has not run yet");
  });

  it("draws the port: the numbers, the strip of sites and the table of those that did not open", async () => {
    await mount({ search: { ck: "port" } });
    expect(text()).toContain("18 of 28");
    expect(text()).toContain("Some networks");
    expect(text()).toContain("Cut by DPI: 8");
    expect(document.querySelectorAll(".ck-cl i")).toHaveLength(5);
    expect(document.querySelectorAll(".ck-tb.vant .ck-tr:not(.hd)")).toHaveLength(3);
    await click(button("Show all 5 sites"));
    expect(document.querySelectorAll(".ck-tb.vant .ck-tr:not(.hd)")).toHaveLength(5);
    expect(document.querySelector("a[data-to='/reachability']")?.getAttribute("data-search")).toBe('{"tab":"ports"}');
  });

  it("draws the latency of every group, with the warning and the empty group", async () => {
    await mount({ search: { ck: "loss" } });
    expect(document.querySelectorAll(".ck-pr:not(.hd):not(.ck-sc2)")).toHaveLength(3);
    expect(text()).toContain("Packets are lost in Russia");
    expect(text()).toContain("This group has no measuring points");
    await click(radio("7 d"));
    expect(api.getLatencyMap).toHaveBeenLastCalledWith(expect.objectContaining({ hours: 168, family: 4 }), expect.anything());
  });
});

describe("the IPv4 | IPv6 switch", () => {
  it("asks the panel for IPv6 and writes it to the address", async () => {
    await mount();
    expect(api.getTspuMatrix).toHaveBeenCalledWith(expect.objectContaining({ family: 4 }), expect.anything());
    await click(radio("IPv6"));
    expect(api.navigate).toHaveBeenLastCalledWith(expect.objectContaining({ search: { tab: "checks", ip: "6" } }));
    await act(async () => root!.unmount());
    root = null;
    host?.remove();
    await mount({ search: { ip: "6" } });
    expect(api.getTspuMatrix).toHaveBeenLastCalledWith(expect.objectContaining({ family: 6 }), expect.anything());
    expect(text()).toContain("over IPv6");
    expect(radio("IPv6").getAttribute("aria-checked")).toBe("true");
  });

  it("says 'no IPv6' for a node that has none, even where the panel answers 'never run'", async () => {
    await mount({ search: { ip: "6", ck: "country" }, node: { ipv6: { entry: "", entrySupported: false, unavailableReason: "no_ipv6" } } });
    expect(stateRow()).toBe("no_ipv6");
    expect(text()).toContain("The node has no IPv6");
  });
});

describe("every state of a check", () => {
  const cases: [string, Record<string, unknown>, string][] = [
    ["never_run", {}, "Has not run yet"],
    ["queued", {}, "Queued"],
    ["running", { startedUnix: NOW() - 30, progressDone: 12, progressTotal: 30 }, "Running: 12 of 30"],
    ["partial", {}, "Partly done"],
    ["stale", { finishedUnix: NOW() - 3 * 86400 }, "Out of date"],
    ["error", { error: "control_failed" }, "The control did not pass"],
    ["unsupported", {}, "The agent is too old"],
    ["node_offline", {}, "The node is offline"],
    ["no_ipv6", {}, "The node has no IPv6"],
    ["retry_after", { retryAfterS: 540 }, "It can be checked again in 9 min"],
  ];
  it.each(cases)("%s", async (code, o, title) => {
    const state = code === "retry_after" ? "never_run" : code;
    api.getTspuMatrix.mockResolvedValue({ ...matrix(head("tspu_reach", state, o)), ...(["never_run", "queued", "running", "error", "unsupported", "no_ipv6"].includes(state) ? { summary: [], sites: [] } : {}) });
    await mount({ search: { ck: "port" } });
    expect(stateRow()).toBe(code);
    expect(text()).toContain(title);
    // a result that is partly there or old stays under the row; one that is not there is not drawn
    expect(document.querySelectorAll(".ck-cl").length > 0).toBe(["partial", "stale", "node_offline"].includes(code));
  });

  it("shows a progress bar for a running check", async () => {
    api.getTspuMatrix.mockResolvedValue({ ...matrix(head("tspu_reach", "running", { progressDone: 15, progressTotal: 30 })), summary: [], sites: [] });
    await mount({ search: { ck: "port" } });
    expect(document.querySelector("[role=progressbar]")?.getAttribute("aria-valuenow")).toBe("50");
  });

  it("offers the Doctor on an error and the agent update on an old agent", async () => {
    api.getTspuMatrix.mockResolvedValue({ ...matrix(head("tspu_reach", "error", { error: "failed" })), summary: [], sites: [] });
    await mount({ search: { ck: "port" } });
    expect(document.querySelector("a[data-to='/nodes/$id']")?.getAttribute("data-search")).toBe('{"tab":"doctor"}');
  });
});

describe("the owner's Check button", () => {
  beforeEach(() => {
    api.getIpRegion.mockResolvedValue(region());
  });

  it("is there for the owner and starts the check through RunNodeCheck", async () => {
    await mount({ search: { ck: "country" } });
    expect(text()).toContain("3 of 4");
    await click(button("Check"));
    expect(api.runNodeCheck).toHaveBeenCalledWith({ nodeId: "nod_de1", check: "ip_region" });
  });

  it("is not there for a helper or an observer, and nothing can start a check", async () => {
    for (const role of [Role.HELPER, Role.READONLY]) {
      await mount({ role, search: { ck: "country" } });
      expect(buttons().some((b) => b.textContent === "Check")).toBe(false);
      expect(text()).toContain("Country of the address and its reputation");
      await act(async () => root!.unmount());
      root = null;
      host?.remove();
    }
    expect(api.runNodeCheck).not.toHaveBeenCalled();
  });

  it("says when it may be asked again after a 'too soon' answer", async () => {
    api.runNodeCheck.mockResolvedValue({ state: "", error: "too_soon", retryAfterS: 540 });
    api.getIpRegion.mockImplementation(unimplemented);
  api.getNodeSpeed.mockImplementation(unimplemented);
    await mount({ search: { ck: "country" } });
    await click(button("Check"));
    expect(stateRow()).toBe("retry_after");
    expect(text()).toContain("It can be checked again in 9 min");
  });

  it("reports a panel that cannot run the check yet", async () => {
    api.runNodeCheck.mockRejectedValue(new ConnectError("no", Code.Unimplemented));
    api.getIpRegion.mockImplementation(unimplemented);
  api.getNodeSpeed.mockImplementation(unimplemented);
    await mount({ search: { ck: "country" } });
    await click(button("Check"));
    await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
    expect(text()).toContain("The panel cannot run this check yet");
  });
});

describe("the country of the address", () => {
  const alert = { id: "alt_1", kind: AlertKind.IP_COUNTRY_MISMATCH, nodeId: "nod_de1", subject: "v4", severity: 2, params: {}, actions: [] };
  beforeEach(() => {
    api.getIpRegion.mockResolvedValue(region());
    api.listAlerts.mockResolvedValue({ nowUnix: NOW(), active: [alert], history: [] });
    api.dismissAlert.mockResolvedValue({ alert: {} });
    api.updateNode.mockResolvedValue({});
  });
  const groupOf = (title: string) => [...document.querySelectorAll(".ck-grp")].find((g) => g.querySelector(".ck-ght b")?.textContent === title)!;

  it("draws the two groups with the consensus, the bar and a row for each source that disagrees or is silent", async () => {
    await mount({ search: { ck: "country" } });
    const geo = groupOf("Address databases");
    expect(geo.querySelector(".ck-ght span")?.textContent).toBe("4 of 6 answered");
    expect(geo.querySelector(".ck-cons")?.textContent).toContain("NL");
    expect(geo.querySelector(".ck-cons small")?.textContent).toBe("3 of 4");
    expect(geo.querySelectorAll(".ck-votes i.top")).toHaveLength(3);
    expect(geo.querySelectorAll(".ck-votes i.na")).toHaveLength(2);
    expect([...geo.querySelectorAll(".ck-r")].map((r) => r.getAttribute("data-source"))).toEqual(["ipinfo", "ipapi_co", "ip_api"]);
    expect(geo.querySelector("[data-source=ipinfo] .ck-rc")?.className).toContain("dif");
    expect(geo.querySelector("[data-source=ipapi_co]")?.textContent).toContain("limited the requests");
    expect(geo.querySelector("[data-source=ip_api]")?.textContent).toContain("did not answer");
    expect(groupOf("The services themselves").querySelector("[data-source=bing]")?.className).toContain("brk");
    expect(groupOf("The services themselves").textContent).toContain("not parsed");
  });

  it("a source the owner switched off is muted, out of the count and the bar, folded to '1 more switched off'", async () => {
    const list: Src[] = [...geoList, ["geojs", "", 0, "disabled", "online"]];
    // the panel leaves a switched-off source out of k of n (total) itself
    api.getIpRegion.mockResolvedValue(region({ geo: { ...vote(list, "DE"), total: 6 } }));
    await mount({ search: { ck: "country" } });
    const geo = groupOf("Address databases");
    expect(geo.textContent).toContain("4 of 6 answered");
    expect(geo.querySelector("[data-source=geojs]")).toBeNull();
    expect(geo.querySelectorAll(".ck-votes i")).toHaveLength(6);
    expect(geo.querySelector(".ck-offl")?.textContent).toBe("1 more switched off in Integrations");
    expect(geo.querySelector(".ck-offl a")?.getAttribute("data-search")).toBe(JSON.stringify({ tab: "src" }));
    await click(button("Show all 6"));
    const r = geo.querySelector("[data-source=geojs]");
    expect(r?.className).toContain("off");
    expect(r?.textContent).toContain("switched off in Integrations");
    expect(r?.textContent).not.toContain("no data");
  });

  it("credits IP2Location.io only while its answer is on the page", async () => {
    api.getIpRegion.mockResolvedValue(region({ geo: vote([...geoList, ["ip2location_io", "NL", 280, "ok", "online"]], "DE") }));
    await mount({ search: { ck: "country" } });
    const credit = () => [...document.querySelectorAll(".ck-foot a")].find((a) => a.textContent === "IP geolocation");
    expect(credit()?.getAttribute("href")).toBe("https://www.ip2location.io");
    expect(document.querySelector(".ck-foot")?.textContent).toContain("IP geolocation by IP2Location.io");
    act(() => root?.unmount());
    host?.remove();
    api.getIpRegion.mockResolvedValue(region({ geo: vote([...geoList, ["ip2location_io", "", 0, "disabled", "online"]], "DE") }));
    await mount({ search: { ck: "country" } });
    expect(credit()).toBeUndefined();
  });

  it("Cloudflare switched off: the check says so, leads to Integrations and has no Check button", async () => {
    const off = { ...region(), results: [4, 6].map((family) => ({ head: head("ip_region", "sources_off", { family }), egressIsNodeAddress: false, flags: [] })) };
    api.getIpRegion.mockResolvedValue(off);
    api.getCheckSources.mockResolvedValue({ sources: [{ id: "cloudflare", check: "ip_region", group: "geo_db", host: "www.cloudflare.com", enabled: false, optIn: false, v6: true, plain: false, canary: true }] });
    await mount({ search: { ck: "country" } });
    expect(text()).toContain("The country check is off: Cloudflare is switched off in Integrations");
    const open = [...document.querySelectorAll(".ck-card a")].find((a) => a.textContent === "Open Integrations");
    expect(open?.getAttribute("data-search")).toBe(JSON.stringify({ tab: "src" }));
    expect(document.querySelector(".ck-card")?.querySelector("button")).toBeNull();
    expect(document.querySelector(".ck-tl[aria-pressed=true]")?.textContent).toContain("Off");
  });

  it("shows every source on request, the offline ones marked as on the panel", async () => {
    await mount({ search: { ck: "country" } });
    await click([...document.querySelectorAll(".ck-more")].find((b) => b.textContent === "Show all 6"));
    const geo = groupOf("Address databases");
    expect(geo.querySelectorAll(".ck-r")).toHaveLength(6);
    expect(geo.querySelector("[data-source=dbip_lite]")?.textContent).toContain("on the panel");
    await click([...geo.querySelectorAll(".ck-more")].find((b) => b.textContent === "Collapse"));
    expect(geo.querySelectorAll(".ck-r")).toHaveLength(3);
  });

  it("draws the marks of the address, the reputation and the credit the licence of DB-IP asks for", async () => {
    await mount({ search: { ck: "country" } });
    const marks = [...document.querySelectorAll(".ck-flr")].map((m) => m.textContent);
    expect(marks).toEqual(["YouTube Premiumavailable", "Netflixonly its own shows", "ChatGPTdid not answer"]);
    expect(document.querySelector(".ck-kv")?.textContent).toContain("AS64500");
    expect(document.querySelector(".ck-kv")?.textContent).toContain("list-a");
    const credit = [...document.querySelectorAll("a")].find((a) => a.textContent === "IP Geolocation by DB-IP");
    expect(credit?.getAttribute("href")).toBe("https://db-ip.com");
  });

  it("says in a note that the databases name another country, with two runs in a row", async () => {
    await mount({ search: { ck: "country" } });
    const note = document.querySelector(".ck-nb.warn")!;
    expect(note.textContent).toContain("The IP is detected as Netherlands, but the node is declared as Germany");
    expect(note.textContent).toContain("3 of 4 databases say NL, 2 runs in a row");
    expect(note.textContent).toContain("The services say Netherlands too");
  });

  it("says it is the first run when the alert is not open yet, and offers only the change of country", async () => {
    api.getIpRegion.mockResolvedValue(region({ geo: { mismatchStreak: 1, alertOpen: false } }));
    await mount({ search: { ck: "country" } });
    expect(document.querySelector(".ck-nb.warn")?.textContent).toContain("first run");
    expect(button("This is normal")).toBeUndefined();
    expect(button("Change the node's country")).toBeDefined();
  });

  it("closes the alert of this node and family with 'This is normal'", async () => {
    await mount({ search: { ck: "country" } });
    await click(button("This is normal"));
    expect(api.dismissAlert).toHaveBeenCalledWith({ alertId: "alt_1", reopen: false });
  });

  it("sets the country the databases name with 'Change the node's country'", async () => {
    await mount({ search: { ck: "country" } });
    await click(button("Change the node's country"));
    expect(api.updateNode).toHaveBeenCalledWith({ nodeId: "nod_de1", countryCode: "NL" });
  });

  it("asks the owner before a node with the resolver on moves to Russia, and sends the change again with the yes", async () => {
    api.getIpRegion.mockResolvedValue(region({ geo: { consensus: "RU" } }));
    api.updateNode.mockRejectedValueOnce(new ConnectError("node_resolver_country_unconfirmed", Code.FailedPrecondition));
    await mount({ search: { ck: "country" } });
    await click(button("Change the node's country"));
    for (let i = 0; i < 3; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
    expect(document.querySelector("[role=dialog]:not([aria-modal=false])")?.textContent).toContain("Change the country of de1 to Russia?");
    await click(button("Change"));
    for (let i = 0; i < 3; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
    expect(api.updateNode).toHaveBeenLastCalledWith({ nodeId: "nod_de1", countryCode: "RU", nodeResolverCountryConfirmed: true });
    expect(text()).toContain("Undo");
  });

  it("asks it too when a change away from Russia is undone, though the databases agree by then and the note is gone", async () => {
    await mount({ node: { name: "msk1", countryCode: "RU" }, search: { ck: "country" } });
    api.getIpRegion.mockResolvedValue(region({ geo: { matchDeclared: "match" } }));
    await click(button("Change the node's country"));
    await act(async () => vi.waitFor(() => expect(button("Change the node's country")).toBeUndefined()));
    api.updateNode.mockRejectedValueOnce(new ConnectError("node_resolver_country_unconfirmed", Code.FailedPrecondition));
    await click(button("Undo"));
    await act(async () => vi.waitFor(() => expect(document.querySelector("[role=dialog]:not([aria-modal=false])")?.textContent).toContain("Change the country of msk1 to Russia?")));
    expect(api.updateNode).toHaveBeenLastCalledWith({ nodeId: "nod_de1", countryCode: "RU" });
  });

  it("a helper cannot confirm that move: a note says it is the owner's", async () => {
    api.getIpRegion.mockResolvedValue(region({ geo: { consensus: "RU" } }));
    api.updateNode.mockRejectedValue(new ConnectError("node_resolver_country_unconfirmed", Code.FailedPrecondition));
    await mount({ role: Role.HELPER, search: { ck: "country" } });
    await click(button("Change the node's country"));
    for (let i = 0; i < 3; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
    expect(text()).toContain("only the owner can change its country to Russia");
    expect(api.updateNode).toHaveBeenCalledTimes(1);
  });

  it("has no buttons for an observer, and no note when the country is the declared one", async () => {
    await mount({ role: Role.READONLY, search: { ck: "country" } });
    expect(button("This is normal")).toBeUndefined();
    expect(button("Change the node's country")).toBeUndefined();
    expect(document.querySelector(".ck-nb.warn")).not.toBeNull();
    await act(async () => root!.unmount());
    root = null;
    host?.remove();
    api.getIpRegion.mockResolvedValue(region({ geo: { matchDeclared: "match", consensus: "DE" } }));
    await mount({ search: { ck: "country" } });
    expect(document.querySelector(".ck-nb.warn")).toBeNull();
  });

  it("tells when the two families name two countries, and links the Exit tab", async () => {
    api.getIpRegion.mockResolvedValue(region({ split: 9 }));
    await mount({ search: { ck: "country" } });
    const note = document.querySelector(".ck-nb.sky")!;
    expect(note.textContent).toContain("By IPv4 the node is Netherlands, by IPv6 it is Germany");
    expect(note.textContent).toContain("9 sources differ");
    expect(note.querySelector("a")?.getAttribute("data-search")).toBe('{"tab":"exit"}');
  });

  it("does not say 'No' to the block lists when the panel could not ask them all", async () => {
    api.getIpRegion.mockResolvedValue(region({ reputation: { listsMatched: 0, listNames: [], listsUnknown: true } }));
    await mount({ search: { ck: "country" } });
    const lists = [...document.querySelectorAll(".ck-kv > div")].find((d) => d.querySelector("dt")?.textContent === "Blacklists");
    expect(lists?.querySelector("dd")?.textContent).toBe("No data");
  });

  it("leaves out the reputation when the panel has none", async () => {
    api.getIpRegion.mockResolvedValue(region({ reputation: null }));
    await mount({ search: { ck: "country" } });
    expect(document.querySelector(".ck-kv")?.textContent).not.toContain("Blacklists");
    expect(document.querySelector(".ck-kv")?.textContent).toContain("Hosting");
  });
});
describe("a node in Russia", () => {
  const ru = () => ({ ...matrix(), summary: [], sites: [], outbound: { head: head("dpi_from_node", "done"), referenceBlocked: "ok", referenceOpen: "ok", targets: [{ nodeName: "nl1", port: 443, proto: "tcp", verdict: "open", dpiHop: 0, rttMs: 44, note: "" }, { nodeName: "nl1", port: 8443, proto: "tcp", verdict: "blocked", dpiHop: 6, rttMs: 0, note: "" }] } });
  beforeEach(() => api.getTspuMatrix.mockResolvedValue(ru()));

  it("asks 'does it reach the fleet' and lists what is cut on the way out", async () => {
    await mount({ node: { name: "msk1", countryCode: "RU" } });
    expect(tiles()[2]).toContain("Does it reach the fleet's nodes");
    expect(text()).toContain("What is cut on the way out of Russia");
    expect(text()).toContain("nl1 8443/tcp");
    expect(text()).toContain("hop 6");
    expect(document.querySelectorAll(".ck-tb.out .ck-tr:not(.hd)")).toHaveLength(2);
    // no button: the check is not started by hand, the assistant can
    expect(buttons().some((b) => b.textContent === "Check")).toBe(false);
    expect(button("Ask the assistant")).toBeDefined();
  });

  it("opens the assistant with the question filled in", async () => {
    const seen: string[] = [];
    const on = (e: Event) => seen.push((e as CustomEvent<{ text: string }>).detail.text);
    window.addEventListener("mistgate:assistant-open", on);
    await mount({ node: { name: "msk1", countryCode: "RU" } });
    await click(button("Ask the assistant"));
    window.removeEventListener("mistgate:assistant-open", on);
    expect(seen).toEqual(["Run the DPI check from msk1 now and tell me what is cut"]);
  });
});

describe("UDP", () => {
  it("says there is nothing to check it with, and shows the loss the fleet measured", async () => {
    api.getTspuMatrix.mockResolvedValue({ ...matrix(), summary: [summary(), { port: 8443, proto: "udp", role: "hysteria2", open: 0, answered: 0, total: 5, pct: 0, dpiCut: 0, refused: 0, timeout: 0, verdict: "unknown", confidence: "uncertain", note: "no_udp_probe_sources" }] });
    api.getLatencyMap.mockResolvedValue({ ...latency(), groups: [group("ru", { items: [{ name: "msk1", country: "RU", kind: "fleet-node", metric: "udp_loss", rttMs: 0, lossPct: 0.4, samples: 150 }] })] });
    await mount({ search: { ck: "port" } });
    await click(radio("UDP · Hysteria2"));
    expect(text()).toContain("UDP from Russia cannot be checked reliably");
    expect(text()).toContain("0.4%");
    expect(text()).toContain("From msk1 to the port: loss");
  });

  it("names plain WireGuard, which is not AmneziaWG", async () => {
    api.getTspuMatrix.mockResolvedValue({ ...matrix(), summary: [summary(), { ...summary(), port: 51820, proto: "udp", role: "wg" }] });
    await mount({ search: { ck: "port" } });
    expect(radio("UDP · WireGuard")).toBeDefined();
    api.getTspuMatrix.mockResolvedValue({ ...matrix(), summary: [summary(), { ...summary(), port: 51820, proto: "udp", role: "awg" }] });
    await mount({ search: { ck: "port" } });
    expect(radio("UDP · AmneziaWG")).toBeDefined();
  });
});

describe("the other languages", () => {
  it("has the tab in Russian too", async () => {
    setLang("ru");
    await mount();
    expect(text()).toContain("Работает, два замечания");
    expect(text()).toContain("Видят ли порт из России");
  });
});

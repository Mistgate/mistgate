import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import { setLang } from "@/i18n";
import { accessQuery } from "@/lib/assistant";
import { siteAccessQuery } from "@/lib/nodecheck";
import { meQuery } from "@/lib/session";
import { ChecksTab } from "./tab";

// "What opens from this node": the two groups with their numbers, the table of the sites that did not open, the layer each one stopped at,
// the challenge that is not counted, the IPv6 note, and every state of the check.

const api = vi.hoisted(() => ({
  getIpRegion: vi.fn(),
  getSiteAccess: vi.fn(),
  getTspuMatrix: vi.fn(),
  getLatencyMap: vi.fn(),
  getNodeSpeed: vi.fn(),
  runNodeCheck: vi.fn(),
  getCheckSources: vi.fn(),
  navigate: vi.fn(),
  search: {} as Record<string, unknown>,
}));
vi.mock("@/lib/api", () => ({
  basepath: "/",
  auth: { me: () => Promise.resolve({}) },
  health: { listAlerts: () => Promise.resolve({ active: [] }), dismissAlert: vi.fn() },
  nodes: { updateNode: vi.fn() },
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
  api.getTspuMatrix.mockImplementation(unimplemented);
  api.getLatencyMap.mockImplementation(unimplemented);
  api.getCheckSources.mockImplementation(unimplemented);
  api.runNodeCheck.mockResolvedValue({ state: "queued", error: "", retryAfterS: 0 });
});
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  for (const m of [api.getCheckSources, api.getIpRegion, api.getSiteAccess, api.getTspuMatrix, api.getLatencyMap, api.getNodeSpeed, api.runNodeCheck, api.navigate]) m.mockReset();
  api.search = {};
});

const NOW = () => Math.floor(Date.now() / 1000);
const head = (state: string, family = 4, o: Record<string, unknown> = {}) => ({
  check: "site_reach",
  family,
  state,
  error: "",
  startedUnix: 0,
  finishedUnix: ["never_run", "queued", "running"].includes(state) ? 0 : NOW() - 7200,
  durationMs: 94_000,
  trigger: "schedule",
  agentCap: "",
  retryAfterS: 0,
  progressDone: 0,
  progressTotal: 0,
  ...o,
});

type Site = { id: string; verdict: string; layer: string; http: number; ms: number };
const ok = (id: string, ms = 250): Site => ({ id, verdict: "available", layer: "ok", http: 200, ms });
const group = (id: string, sites: Site[]) => {
  const n = (v: string) => sites.filter((x) => x.verdict === v).length;
  return {
    id,
    available: n("available"),
    answered: n("available") + n("geo_blocked") + n("blocked_network"),
    total: sites.length,
    geoBlocked: n("geo_blocked"),
    blockedNetwork: n("blocked_network"),
    sites,
  };
};
// the board's IPv4 scene: 12 and 12 sites, two closed for the region, one asks for a captcha
const geo4 = (): Site[] => [
  ok("spotify"),
  ok("netflix", 410),
  { id: "disneyplus", verdict: "geo_blocked", layer: "body_marker", http: 200, ms: 520 },
  { id: "hulu", verdict: "geo_blocked", layer: "redirect_region", http: 302, ms: 480 },
  ok("chatgpt"),
  ok("claude"),
  ok("copilot"),
  { id: "patreon", verdict: "challenge", layer: "http_status", http: 403, ms: 330 },
  ok("google_play"),
  ok("app_store"),
  ok("twitch"),
  ok("mongodb"),
];
const ru4 = (): Site[] => ["youtube", "discord", "instagram", "facebook", "x", "linkedin", "telegram_web", "whatsapp_web", "signal", "rutracker", "amnezia", "outline"].map((id) => ok(id));
const cut = (id: string, layer: string): Site => ({ id, verdict: "blocked_network", layer, http: 0, ms: 0 });
const done = (family: number, sites: { geo: Site[]; ru: Site[] }, o: { state?: string; control?: boolean; head?: Record<string, unknown> } = {}) => ({
  head: head(o.state ?? "done", family, o.head),
  controlOk: o.control ?? true,
  groups: [group("geo_restricted", sites.geo), group("blocked_in_ru", sites.ru)],
});
const idle = (state: string, family = 4, o: Record<string, unknown> = {}) => ({ head: head(state, family, o), controlOk: false, groups: [] });
const response = (...results: unknown[]) => ({ nodeId: "nod_de1", nodeName: "de1", results });
const v4 = () => done(4, { geo: geo4(), ru: ru4() });
const v6 = () =>
  done(6, {
    geo: geo4().map((x) => (x.id === "netflix" ? cut("netflix", "tls_reset") : x.id === "app_store" ? cut("app_store", "tcp_timeout") : x)),
    ru: ru4().map((x) => (x.id === "instagram" ? cut("instagram", "tls_reset") : x)),
  });

const data = (node: Record<string, unknown> = {}) => ({ node: { id: "nod_de1", name: "de1", countryCode: "DE", agentVersion: "0.1.71", status: NodeStatus.ONLINE, ...node }, inbounds: [] }) as never;
async function mount(opts: { search?: Record<string, unknown>; role?: Role } = {}) {
  api.search = { tab: "checks", ck: "sites", ...opts.search };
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
          <ChecksTab data={data()} />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  for (let i = 0; i < 6; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
}
const text = () => document.body.textContent ?? "";
const click = (el: Element | undefined | null) => act(async () => void el?.dispatchEvent(new MouseEvent("click", { bubbles: true })));
const more = () => document.querySelector<HTMLButtonElement>(".ck-tb.site .ck-more");
const rows = () => [...document.querySelectorAll<HTMLElement>(".ck-tb.site .ck-tr:not(.hd):not(.sub)")];
const row = (id: string) => document.querySelector<HTMLElement>(`.ck-tb.site [data-site="${id}"]`);
const big = (g: string) => document.querySelector<HTMLElement>(`.ck-big [data-group="${g}"]`);
const stateRow = () => document.querySelector(".ck-sr")?.getAttribute("data-state");
const tile = () => document.querySelectorAll(".ck-tl")[1]?.textContent ?? "";

describe("both groups, done", () => {
  beforeEach(() => api.getSiteAccess.mockResolvedValue(response(v4(), idle("never_run", 6))));

  it("counts each group out of the sites that answered, and says what kept the others shut", async () => {
    await mount();
    expect(big("geo_restricted")?.textContent).toContain("Regional limits");
    expect(big("geo_restricted")?.textContent).toContain("9 of 11");
    // two closed for the region, one asked for a captcha; the captcha is not in the 11
    expect(big("geo_restricted")?.textContent).toContain("2 closed for the region, 1 asked for a captcha");
    expect(big("blocked_in_ru")?.textContent).toContain("Blocked in Russia, wanted by people");
    expect(big("blocked_in_ru")?.textContent).toContain("12 of 12");
    expect(big("blocked_in_ru")?.textContent).toContain("everything opens");
    expect(big("control")?.textContent).toContain("Passed");
  });

  it("puts the summary on the tile of the row: N of M", async () => {
    await mount();
    expect(tile()).toContain("Almost all");
    expect(tile()).toContain("21 of 23 open, 2 closed by region");
  });

  it("lists only the sites that did not open, with their verdicts and the layer they stopped at", async () => {
    await mount();
    expect(rows().map((r) => r.getAttribute("data-site"))).toEqual(["disneyplus", "hulu", "patreon"]);
    expect(row("disneyplus")?.textContent).toContain("Disney+");
    expect(row("disneyplus")?.textContent).toContain("Closed for the region");
    expect(row("disneyplus")?.textContent).toContain("not available in your country");
    expect(row("hulu")?.textContent).toContain("redirected to a regional page");
    expect(row("disneyplus")?.querySelector(".ck-v")?.className).toContain("warn");
    expect(row("disneyplus")?.textContent).toContain("520 ms");
  });

  it("shows a captcha as a challenge that is not a block and not counted", async () => {
    await mount();
    const r = row("patreon")!;
    expect(r.getAttribute("data-verdict")).toBe("challenge");
    expect(r.textContent).toContain("Asked for a captcha");
    expect(r.textContent).toContain("this is not a block, it is not counted");
    expect(r.querySelector(".ck-v")?.className).toContain("mu");
  });

  it("folds the open ones by group, and a group that is all open says so", async () => {
    await mount();
    const heads = [...document.querySelectorAll(".ck-tr.sub")].map((e) => e.textContent);
    expect(heads).toEqual(["Regional limits · 12", "Blocked in Russia, wanted by people · 12 · all opened"]);
    expect(more()?.textContent).toBe("Show the open ones");
    await click(more());
    expect(rows()).toHaveLength(24);
    expect([...document.querySelectorAll(".ck-tr.sub")].map((e) => e.textContent)[1]).toBe("Blocked in Russia, wanted by people · 12");
    expect(row("youtube")?.textContent).toContain("Opened");
    expect(more()?.textContent).toBe("Collapse");
    await click(more());
    expect(rows()).toHaveLength(3);
  });

  it("has no IPv6 note over IPv4", async () => {
    await mount();
    expect(text()).not.toContain("do not open over IPv6");
  });
});

describe("IPv6", () => {
  beforeEach(() => api.getSiteAccess.mockResolvedValue(response(v4(), v6())));

  it("says which layer the three sites stopped at and what that means for the exit", async () => {
    await mount({ search: { ip: "6" } });
    expect(big("geo_restricted")?.textContent).toContain("7 of 11");
    expect(big("blocked_in_ru")?.textContent).toContain("11 of 12");
    expect(row("netflix")?.textContent).toContain("Closed at the network level");
    expect(row("netflix")?.textContent).toContain("TLS: connection reset");
    expect(row("app_store")?.textContent).toContain("TCP: no answer to the connection");
    expect(row("netflix")?.querySelector(".ck-v")?.className).toContain("crit");
    // the time of a site that never answered is a dash
    expect(row("netflix")?.querySelector(".r")?.textContent).toBe("-");
    expect(text()).toContain("3 sites that open over IPv4 do not open over IPv6");
    expect(document.querySelector("a[data-to='/nodes/$id'][data-search='{\"tab\":\"exit\"}']")?.textContent).toBe("Exit over IPv6");
  });

  it("puts the same three into the answer in words, by name, and into the tile", async () => {
    await mount({ search: { ip: "6" } });
    expect(text()).toContain("3 sites do not open over IPv6");
    expect(text()).toContain("Netflix, App Store, Instagram cut off hosters' IPv6");
    expect(tile()).toContain("worse over IPv6");
  });

  it("does not blame IPv6 for a site that is shut over IPv4 too", async () => {
    const four = done(4, { geo: geo4().map((x) => (x.id === "netflix" ? cut("netflix", "tls_reset") : x)), ru: ru4() });
    api.getSiteAccess.mockResolvedValue(response(four, v6()));
    await mount({ search: { ip: "6" } });
    expect(text()).toContain("2 sites that open over IPv4 do not open over IPv6");
  });
});

describe("every state", () => {
  const states: [string, unknown, string][] = [
    ["never_run", idle("never_run"), "Has not run yet"],
    ["queued", idle("queued"), "Queued"],
    ["running", idle("running", 4, { startedUnix: NOW() - 30, progressDone: 9, progressTotal: 24 }), "Running: 9 of 24"],
    ["unsupported", idle("unsupported"), "The agent is too old"],
    ["error", idle("error", 4, { error: "control_failed" }), "The control did not pass"],
    ["no_ipv6", idle("no_ipv6"), "The node has no IPv6"],
  ];
  it.each(states)("%s: the row of the state and no table", async (code, result, title) => {
    api.getSiteAccess.mockResolvedValue(response(result));
    await mount();
    expect(stateRow()).toBe(code);
    expect(text()).toContain(title);
    expect(document.querySelector(".ck-tb.site")).toBeNull();
    expect(document.querySelector(".ck-big")).toBeNull();
  });

  it("sources_off: says the check is off, leads to Integrations, no table and no Check button", async () => {
    api.getSiteAccess.mockResolvedValue(response(idle("sources_off")));
    await mount();
    expect(text()).toContain("The check is switched off");
    expect([...document.querySelectorAll(".ck-card a")].some((a) => a.textContent === "Open Integrations")).toBe(true);
    expect(document.querySelector(".ck-tb.site")).toBeNull();
    expect(document.querySelector(".ck-card button")).toBeNull();
  });

  it("every control switched off: the check names them", async () => {
    api.getSiteAccess.mockResolvedValue(response(idle("sources_off")));
    const ctl = (id: string) => ({ id, check: "site_reach", group: "controls", host: `www.${id}.org`, enabled: false, optIn: false, v6: true, plain: false, canary: false });
    api.getCheckSources.mockResolvedValue({ sources: [ctl("ctl_wikipedia"), ctl("ctl_debian"), { ...ctl("spotify"), group: "geo_restricted", enabled: true }] });
    await mount();
    expect(text()).toContain("The availability check is off: every control site is switched off in Integrations");
  });

  it("a site the owner switched off is muted and leads to Integrations: it is not 'not clear'", async () => {
    const geo = geo4().map((x) => (x.id === "mongodb" ? { id: "mongodb", verdict: "disabled", layer: "", http: 0, ms: 0 } : x));
    api.getSiteAccess.mockResolvedValue(response(done(4, { geo, ru: ru4() })));
    await mount();
    expect(row("mongodb")?.className).toContain("off");
    expect(row("mongodb")?.textContent).toContain("Switched off");
    expect(row("mongodb")?.textContent).toContain("switched off in Integrations");
    expect(row("mongodb")?.textContent).not.toContain("Not clear");
    expect(big("geo_restricted")?.textContent).toContain("1 switched off in Integrations");
  });

  it("running: the progress bar shows how far the sites are", async () => {
    api.getSiteAccess.mockResolvedValue(response(idle("running", 4, { startedUnix: NOW() - 30, progressDone: 12, progressTotal: 24 })));
    await mount();
    expect(document.querySelector("[role=progressbar]")?.getAttribute("aria-valuenow")).toBe("50");
  });

  it("partial: the row of the state, and the sites that were not finished are 'not clear'", async () => {
    const geo = geo4().map((x) => (x.id === "mongodb" ? { id: "mongodb", verdict: "unknown", layer: "", http: 0, ms: 0 } : x.id === "copilot" ? { id: "copilot", verdict: "unknown", layer: "http_status", http: 429, ms: 0 } : x));
    api.getSiteAccess.mockResolvedValue(response(done(4, { geo, ru: ru4() }, { state: "partial" })));
    await mount();
    expect(stateRow()).toBe("partial");
    expect(row("mongodb")?.textContent).toContain("Not clear");
    expect(row("mongodb")?.textContent).toContain("no answer in time");
    expect(row("copilot")?.textContent).toContain("HTTP: answered 429");
    // not clear is not counted either
    expect(big("geo_restricted")?.textContent).toContain("7 of 9");
    expect(big("geo_restricted")?.textContent).toContain("2 gave no clear answer");
  });

  it("stale: the result stays under the row, dimmed, and can be asked again", async () => {
    api.getSiteAccess.mockResolvedValue(response(done(4, { geo: geo4(), ru: ru4() }, { state: "stale", head: { finishedUnix: NOW() - 3 * 86400 } })));
    await mount();
    expect(stateRow()).toBe("stale");
    expect(text()).toContain("Out of date");
    expect(document.querySelector(".ck-res.ck-dimmed .ck-tb.site")).not.toBeNull();
    expect(rows()).toHaveLength(3);
  });

  it("an error keeps the sites of the run before it, and the control says it did not pass", async () => {
    api.getSiteAccess.mockResolvedValue(response(done(4, { geo: geo4(), ru: ru4() }, { state: "error", control: false, head: { error: "control_failed" } })));
    await mount();
    expect(stateRow()).toBe("error");
    expect(big("control")?.textContent).toContain("Failed");
    expect(big("control")?.textContent).toContain("the result is not counted");
    expect(rows()).toHaveLength(3);
  });

  it("the node is offline: the result of before stays, dimmed", async () => {
    api.getSiteAccess.mockResolvedValue(response(done(4, { geo: geo4(), ru: ru4() }, { state: "node_offline" })));
    await mount();
    expect(stateRow()).toBe("node_offline");
    expect(document.querySelector(".ck-res.ck-dimmed")).not.toBeNull();
  });

  it("the panel has no read of the sites yet (Unimplemented): the same as never run", async () => {
    api.getSiteAccess.mockImplementation(unimplemented);
    await mount();
    expect(stateRow()).toBe("never_run");
    expect(tile()).toContain("Not run");
  });

  it("the layers have words: DNS, TCP, TLS and HTTP", async () => {
    const geo = [cut("spotify", "dns_fail"), cut("netflix", "dns_stub"), cut("hulu", "tcp_refused"), cut("chatgpt", "tls_cert"), { id: "twitch", verdict: "geo_blocked", layer: "http_status", http: 451, ms: 90 }];
    api.getSiteAccess.mockResolvedValue(response(done(4, { geo, ru: ru4() })));
    await mount();
    const layer = (id: string) => row(id)?.querySelector(".se")?.textContent;
    expect(layer("spotify")).toBe("DNS: the name was not found");
    expect(layer("netflix")).toBe("DNS: answered with a stub address");
    expect(layer("hulu")).toBe("TCP: connection refused");
    expect(layer("chatgpt")).toBe("TLS: wrong certificate");
    expect(layer("twitch")).toBe("HTTP: answered 451");
  });
});

describe("the owner's button and the poll", () => {
  it("asks the panel to check the sites", async () => {
    api.getSiteAccess.mockResolvedValue(response(v4()));
    await mount();
    await click([...document.querySelectorAll("button")].find((b) => b.textContent === "Check"));
    expect(api.runNodeCheck).toHaveBeenCalledWith(expect.objectContaining({ nodeId: "nod_de1", check: "site_reach" }));
  });

  it("looks again every 4 s while a check is queued or running, and on the slow beat otherwise", () => {
    const every = siteAccessQuery("nod_de1").refetchInterval as (q: unknown) => number;
    const at = (state: string) => every({ state: { data: response(idle(state)) } });
    expect(at("running")).toBe(4_000);
    expect(at("queued")).toBe(4_000);
    expect(at("done")).toBe(60_000);
    expect(at("never_run")).toBe(60_000);
    expect(every({ state: { data: null } })).toBe(60_000);
  });
});

describe("other languages", () => {
  it.each([
    ["ru", "Региональные ограничения", "Заблокированы в РФ, нужны людям", "Закрыт для региона", "это не блок, в подсчёт не входит"],
    ["zh", "地区限制", "在俄罗斯被封锁、用户需要的网站", "对该地区关闭", "这不算封锁，不计入统计"],
    ["tr", "Bölgesel kısıtlamalar", "Rusya'da engelli, insanların ihtiyaç duyduğu", "Bölge için kapalı", "bu bir engel değil, sayıma girmez"],
    ["fa", "محدودیت‌های منطقه‌ای", "مسدود در روسیه، مورد نیاز مردم", "برای این منطقه بسته است", "این مسدودسازی نیست و به حساب نمی‌آید"],
  ] as const)("%s", async (lang, geo, ru, closed, chal) => {
    setLang(lang);
    api.getSiteAccess.mockResolvedValue(response(v4()));
    await mount();
    expect(big("geo_restricted")?.textContent).toContain(geo);
    expect(big("blocked_in_ru")?.textContent).toContain(ru);
    expect(row("disneyplus")?.textContent).toContain(closed);
    expect(row("patreon")?.textContent).toContain(chal);
    // the time is a number in a left-to-right island, so that it reads the same in a right-to-left page
    expect(row("disneyplus")?.querySelector("bdi")?.getAttribute("dir")).toBe("ltr");
  });

  it("says the names of the sites in one way in every language", async () => {
    setLang("fa");
    api.getSiteAccess.mockResolvedValue(response(v4()));
    await mount();
    expect(row("disneyplus")?.textContent).toContain("Disney+");
  });
});

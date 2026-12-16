import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import { dictionaries, langs, plainText, setLang, type Lang } from "@/i18n";
import { accessQuery } from "@/lib/assistant";
import { nodeSpeedQuery } from "@/lib/nodecheck";
import { meQuery } from "@/lib/session";
import { ChecksTab } from "./tab";

// The speed to our node in Russia: the four numbers, the target by name, the weeks before, every state of the check, the owner's button with
// its question, the answer to a press that came too soon, and the five languages (Persian reads right to left).

const api = vi.hoisted(() => ({
  getIpRegion: vi.fn(),
  getSiteAccess: vi.fn(),
  getTspuMatrix: vi.fn(),
  getLatencyMap: vi.fn(),
  getNodeSpeed: vi.fn(),
  runNodeCheck: vi.fn(),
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
  api.getSiteAccess.mockImplementation(unimplemented);
  api.getTspuMatrix.mockImplementation(unimplemented);
  api.getLatencyMap.mockImplementation(unimplemented);
  api.runNodeCheck.mockResolvedValue({ state: "queued", error: "", retryAfterS: 0 });
});
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  for (const m of [api.getIpRegion, api.getSiteAccess, api.getTspuMatrix, api.getLatencyMap, api.getNodeSpeed, api.runNodeCheck, api.navigate]) m.mockReset();
  api.search = {};
});

const NOW = () => Math.floor(Date.now() / 1000);
const DAY = 86400;
const head = (state: string, o: Record<string, unknown> = {}) => ({
  check: "node_speed",
  family: 0,
  state,
  error: "",
  startedUnix: 0,
  finishedUnix: ["never_run", "queued", "running", "no_target"].includes(state) ? 0 : NOW() - 5 * DAY,
  durationMs: 142_000,
  trigger: "schedule",
  agentCap: "",
  retryAfterS: 0,
  progressDone: 0,
  progressTotal: 0,
  ...o,
});
// a run: the documentation of the contract, the node in Russia is msk1 (a name, never an address)
const run = (days: number, down: number, up: number, ping: number, jitter: number, o: Record<string, unknown> = {}) => ({
  atUnix: NOW() - days * DAY,
  state: "done",
  error: "",
  trigger: "schedule",
  targetName: "msk1",
  downMbitS: down,
  upMbitS: up,
  pingMs: ping,
  jitterMs: jitter,
  volumeMb: 904,
  durationMs: 142_000,
  ...o,
});
const failed = (days: number, error: string) => run(days, 0, 0, 0, 0, { state: "error", error, volumeMb: 0 });
const weeks = () => [run(5, 412.4, 380.1, 38, 2.4), run(12, 398.7, 371.9, 39, 3.1, { trigger: "button" }), failed(19, "timeout"), run(26, 421.3, 388.8, 38, 2.2), run(33, 276.5, 240.2, 47, 6.8), run(40, 405, 377.4, 38, 2.9), run(47, 410.2, 379.9, 39, 2.5), run(54, 388.6, 362.3, 41, 3.4)];
const speed = (state: string, o: Record<string, unknown> = {}, h: Record<string, unknown> = {}) => ({ nodeId: "nod_de1", nodeName: "de1", head: head(state, h), target: "ok", targetName: "msk1", last: undefined, history: [], ...o });
const done = (h: Record<string, unknown> = {}) => speed("done", { last: weeks()[0], history: weeks() }, h);

const data = () => ({ node: { id: "nod_de1", name: "de1", countryCode: "DE", agentVersion: "0.1.71", status: NodeStatus.ONLINE }, inbounds: [] }) as never;
async function mount(opts: { role?: Role } = {}) {
  api.search = { tab: "checks", ck: "speed" };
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
async function remount(opts: { role?: Role } = {}) {
  await act(async () => root!.unmount());
  root = null;
  host?.remove();
  await mount(opts);
}
const text = () => document.body.textContent ?? "";
const buttons = () => [...document.querySelectorAll("button")];
const button = (label: string) => buttons().find((b) => b.textContent?.trim() === label);
const click = (el: Element | undefined | null) => act(async () => void el?.dispatchEvent(new MouseEvent("click", { bubbles: true })));
const stateRow = () => document.querySelector(".ck-sr")?.getAttribute("data-state");
const metric = (id: string) => document.querySelector<HTMLElement>(`.ck-big [data-metric="${id}"]`)?.textContent ?? "";
const history = () => [...document.querySelectorAll<HTMLElement>(".ck-tb.spd .ck-tr:not(.hd)")];
const tile = () => document.querySelectorAll(".ck-tl")[3]?.textContent ?? "";
const checkButton = () => document.querySelector<HTMLButtonElement>(".ck-ch button");

describe("a finished run", () => {
  beforeEach(() => api.getNodeSpeed.mockResolvedValue(done()));

  it("shows download, upload, ping and jitter of the newest good run", async () => {
    await mount();
    expect(metric("down")).toContain("Download");
    expect(metric("down")).toContain("412");
    expect(metric("down")).toContain("Mbit/s");
    expect(metric("up")).toContain("380");
    expect(metric("ping")).toContain("38");
    expect(metric("ping")).toContain("ms");
    expect(metric("jitter")).toContain("2.4");
    expect(stateRow()).toBeUndefined();
    expect(api.getNodeSpeed).toHaveBeenCalledWith(expect.objectContaining({ nodeId: "nod_de1", weeks: 12 }), expect.anything());
  });

  it("names the target as our node in Russia, by its name, with the date and no address", async () => {
    await mount();
    expect(plainText(document.querySelector(".ck-sh h4")?.textContent ?? "")).toBe("To our node in Russia, msk1");
    expect(text()).toContain("of traffic");
    expect(text()).toMatch(/\d+ d ago/);
    expect(text()).toContain("once a week");
    expect(text()).not.toMatch(/\b\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}\b/);
  });

  it("draws the summary tile with the rate and where to", async () => {
    await mount();
    expect(tile()).toContain("Is the speed enough");
    expect(tile()).toContain("412 Mbit/s");
    expect(tile()).toContain("to msk1");
    expect(text()).toContain("Speed 412 Mbit/s to msk1");
  });

  it("lists the weeks before, newest first, a failed run with what went wrong, and folds the old ones", async () => {
    await mount();
    expect(document.querySelector(".ck-tb.spd")?.getAttribute("aria-label")).toBe("Weekly history");
    expect(history()).toHaveLength(6);
    expect(history()[0]!.textContent).toContain("412");
    expect(history()[1]!.textContent).toContain("by button");
    expect(history()[2]!.getAttribute("data-run")).toBe("error");
    expect(history()[2]!.textContent).toContain("did not finish in time");
    await click(document.querySelector(".ck-tb.spd .ck-more"));
    expect(history()).toHaveLength(8);
    await click(document.querySelector(".ck-tb.spd .ck-more"));
    expect(history()).toHaveLength(6);
  });

  it("does not repeat a single run as a history", async () => {
    api.getNodeSpeed.mockResolvedValue(speed("done", { last: weeks()[0], history: [weeks()[0]] }, {}));
    await mount();
    expect(history()).toHaveLength(0);
    expect(metric("down")).toContain("412");
  });
});

describe("every state of the speed", () => {
  const cases: [string, ReturnType<typeof speed>, string][] = [
    ["never_run", speed("never_run"), "Has not run yet"],
    ["queued", speed("queued"), "Queued"],
    ["running", speed("running", {}, { startedUnix: NOW() - 30 }), "Running"],
    ["stale", speed("stale", { last: weeks()[0], history: weeks() }, { finishedUnix: NOW() - 11 * DAY }), "Out of date"],
    ["error", speed("error", { last: weeks()[0], history: weeks() }, { error: "unreachable" }), "The check failed"],
    ["unsupported", speed("unsupported"), "The agent is too old"],
    ["node_offline", speed("node_offline", { last: weeks()[0], history: weeks() }), "The node is offline"],
    ["no_target", speed("no_target", { target: "no_target", targetName: "" }), "No measuring point"],
    ["target_offline", speed("never_run", { target: "target_offline" }), "Our node in Russia is offline"],
  ];
  it.each(cases)("%s", async (code, body, title) => {
    api.getNodeSpeed.mockResolvedValue(body);
    await mount();
    expect(stateRow()).toBe(code);
    expect(text()).toContain(title);
    // a result that is old or from before stays under the row; one that is not there is not drawn
    expect(document.querySelectorAll(".ck-big").length > 0).toBe(!!body.last);
  });

  it("keeps the old result dimmed while the check is out of date", async () => {
    api.getNodeSpeed.mockResolvedValue(cases[3]![1]);
    await mount();
    expect(document.querySelector(".ck-res")?.className).toContain("ck-dimmed");
    expect(tile()).toContain("out of date");
  });

  it("says in the tile what is running or queued, and 'not run' for a panel that has no read of it", async () => {
    api.getNodeSpeed.mockResolvedValue(speed("running", {}, { startedUnix: NOW() - 30 }));
    await mount();
    expect(tile()).toContain("Running");
    api.getNodeSpeed.mockImplementation(unimplemented);
    await remount();
    expect(tile()).toContain("Not run");
    expect(stateRow()).toBe("never_run");
  });

  it("suggests adding a node in Russia when there is no measuring point, and opens nothing else", async () => {
    api.getNodeSpeed.mockResolvedValue(speed("no_target", { target: "no_target", targetName: "" }));
    await mount();
    expect(text()).toContain("Add a node in Russia");
    expect(buttons().some((b) => b.textContent === "Add node")).toBe(true);
    expect(tile()).toContain("No point");
    expect(checkButton()?.disabled).toBe(true);
    expect(checkButton()?.title).toBe("There is no node in Russia to measure against right now");
  });

  it("names the node in Russia that is offline, and still shows the result of before", async () => {
    api.getNodeSpeed.mockResolvedValue({ ...done(), target: "target_offline" });
    await mount();
    expect(stateRow()).toBe("target_offline");
    expect(text()).toContain("msk1 is not connected");
    expect(metric("down")).toContain("412");
    expect(checkButton()?.disabled).toBe(true);
  });

  it("offers the Doctor when the run failed", async () => {
    api.getNodeSpeed.mockResolvedValue(cases[4]![1]);
    await mount();
    expect(document.querySelector("a[data-to='/nodes/$id']")?.getAttribute("data-search")).toBe('{"tab":"doctor"}');
  });
});

describe("polling while the check runs", () => {
  const poll = nodeSpeedQuery("nod_de1").refetchInterval as unknown as (q: { state: { data: unknown } }) => number;
  it("looks every 4 s at a check that is queued or running, and once a minute at a settled one", () => {
    expect(poll({ state: { data: speed("queued") } })).toBe(4_000);
    expect(poll({ state: { data: speed("running") } })).toBe(4_000);
    expect(poll({ state: { data: done() } })).toBe(60_000);
    expect(poll({ state: { data: null } })).toBe(60_000);
  });
});

describe("the owner's button", () => {
  beforeEach(() => api.getNodeSpeed.mockResolvedValue(done()));

  it("asks first what the run costs, then starts node_speed", async () => {
    await mount();
    await click(button("Check"));
    expect(api.runNodeCheck).not.toHaveBeenCalled();
    const ask = document.querySelector(".ck-ask")!;
    expect(ask.textContent).toContain("A run spends traffic.");
    expect(ask.textContent).toContain("The last one moved 904 MB in both directions");
    expect(ask.textContent).toContain("It took about 142 s");
    expect(ask.textContent).toContain("The next one on schedule is in 2 d");
    await click(button("Measure"));
    expect(api.runNodeCheck).toHaveBeenCalledWith({ nodeId: "nod_de1", check: "node_speed" });
    expect(document.querySelector(".ck-ask")).toBeNull();
  });

  it("can be cancelled", async () => {
    await mount();
    await click(button("Check"));
    await click(button("Cancel"));
    expect(document.querySelector(".ck-ask")).toBeNull();
    expect(api.runNodeCheck).not.toHaveBeenCalled();
  });

  it("is the owner's: a helper and an observer see no button and no question", async () => {
    for (const role of [Role.HELPER, Role.READONLY]) {
      await mount({ role });
      expect(button("Check")).toBeUndefined();
      expect(metric("down")).toContain("412");
      await act(async () => root!.unmount());
      root = null;
      host?.remove();
    }
    expect(api.runNodeCheck).not.toHaveBeenCalled();
  });

  it("answers a press that came too soon with the time until the next one, and waits", async () => {
    api.runNodeCheck.mockResolvedValue({ state: "", error: "too_soon", retryAfterS: 2340 });
    await mount();
    await click(button("Check"));
    await click(button("Measure"));
    expect(stateRow()).toBe("retry_after");
    expect(text()).toContain("It can be checked again in 39 min");
    expect(text()).toContain("next check in 39 min");
    expect(checkButton()?.disabled).toBe(true);
    // the result of before stays
    expect(metric("down")).toContain("412");
  });

  it("is paused for the hour the panel says, with the time beside the card's title", async () => {
    api.getNodeSpeed.mockResolvedValue(done({ retryAfterS: 2340 }));
    await mount();
    expect(checkButton()?.disabled).toBe(true);
    expect(checkButton()?.title).toBe("It can be checked again in 39 min");
    expect(document.querySelector(".ck-meta")?.textContent).toContain("next check in 39 min");
  });

  it("says why when the panel refuses: no node in Russia", async () => {
    api.runNodeCheck.mockResolvedValue({ state: "", error: "no_target", retryAfterS: 0 });
    await mount();
    await click(button("Check"));
    await click(button("Measure"));
    await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
    expect(text()).toContain("There is no node in Russia to measure against");
  });

  it("lets the first run be started from the row of a check that never ran", async () => {
    api.getNodeSpeed.mockResolvedValue(speed("never_run"));
    await mount();
    expect(stateRow()).toBe("never_run");
    await click(document.querySelector(".ck-sra button"));
    expect(document.querySelector(".ck-ask")).not.toBeNull();
    await click(button("Measure"));
    expect(api.runNodeCheck).toHaveBeenCalledWith({ nodeId: "nod_de1", check: "node_speed" });
  });
});

describe("the five languages", () => {
  it.each(langs)("%s has every word of the speed and mirrors for Persian", async (lang: Lang) => {
    setLang(lang);
    api.getNodeSpeed.mockResolvedValue(done());
    await mount();
    const d = dictionaries[lang];
    expect(document.querySelector(".ck-ch h3")?.textContent).toBe(d["ck.speed.title"]);
    expect(plainText(document.querySelector(".ck-sh h4")?.textContent ?? "")).toBe(d["ck.speed.to"].replace("{name}", "msk1"));
    expect(metric("down")).toContain(d["ck.speed.down"]);
    expect(document.documentElement.dir).toBe(lang === "fa" ? "rtl" : "ltr");
    // the numbers keep their order inside the sentence of any language
    expect([...document.querySelectorAll(".ck-big bdi")].every((b) => b.getAttribute("dir") === "ltr")).toBe(true);
  });
});

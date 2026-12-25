import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { CountryVerdict } from "@/gen/mistgate/admin/v1/health_pb";
import { setLang } from "@/i18n";
import { ToastProvider } from "@/components/ui/toast";
import { CountryPicker, SourceCards } from "./sources";

const getGlobalping = vi.fn();
const updateGlobalping = vi.fn();
const testGlobalping = vi.fn();
const disconnectGlobalping = vi.fn();
const getCountryReachability = vi.fn();
const getChecks = vi.fn();
const getBlocklist = vi.fn();
const updateBlocklist = vi.fn();
const testBlocklist = vi.fn();
const disconnectBlocklist = vi.fn();
const getTspuProbe = vi.fn();
const updateTspuProbe = vi.fn();
const testTspuProbe = vi.fn();
const disconnectTspuProbe = vi.fn();
const getClientProbe = vi.fn();
const updateClientProbe = vi.fn();
const disconnectClientProbe = vi.fn();
const getCheburcheck = vi.fn();
const updateCheburcheck = vi.fn();
const testCheburcheck = vi.fn();
const disconnectCheburcheck = vi.fn();
const getBsbord = vi.fn();
const updateBsbord = vi.fn();
const testBsbord = vi.fn();
const listBsbordUnits = vi.fn();
const previewBsbord = vi.fn();
const disconnectBsbord = vi.fn();
const getOwnProbe = vi.fn();
vi.mock("@/lib/api", () => ({
  cheburcheck: {
    getCheburcheck: (...a: unknown[]) => getCheburcheck(...a),
    updateCheburcheck: (...a: unknown[]) => updateCheburcheck(...a),
    testCheburcheck: (...a: unknown[]) => testCheburcheck(...a),
    disconnectCheburcheck: (...a: unknown[]) => disconnectCheburcheck(...a),
  },
  bsbord: {
    getBsbord: (...a: unknown[]) => getBsbord(...a),
    updateBsbord: (...a: unknown[]) => updateBsbord(...a),
    testBsbord: (...a: unknown[]) => testBsbord(...a),
    listBsbordUnits: (...a: unknown[]) => listBsbordUnits(...a),
    previewBsbord: (...a: unknown[]) => previewBsbord(...a),
    disconnectBsbord: (...a: unknown[]) => disconnectBsbord(...a),
  },
  ownProbe: { get: (...a: unknown[]) => getOwnProbe(...a) },
  clientProbe: {
    getClientProbe: (...a: unknown[]) => getClientProbe(...a),
    updateClientProbe: (...a: unknown[]) => updateClientProbe(...a),
    disconnectClientProbe: (...a: unknown[]) => disconnectClientProbe(...a),
  },
  nodes: { listNodes: () => Promise.resolve({ nodes: [{ id: "nod_1", name: "de1" }] }) },
  tspuProbe: {
    getTspuProbe: (...a: unknown[]) => getTspuProbe(...a),
    updateTspuProbe: (...a: unknown[]) => updateTspuProbe(...a),
    testTspuProbe: (...a: unknown[]) => testTspuProbe(...a),
    disconnectTspuProbe: (...a: unknown[]) => disconnectTspuProbe(...a),
  },
  blocklist: {
    getBlocklist: (...a: unknown[]) => getBlocklist(...a),
    updateBlocklist: (...a: unknown[]) => updateBlocklist(...a),
    testBlocklist: (...a: unknown[]) => testBlocklist(...a),
    disconnectBlocklist: (...a: unknown[]) => disconnectBlocklist(...a),
  },
  globalping: {
    getGlobalping: (...a: unknown[]) => getGlobalping(...a),
    updateGlobalping: (...a: unknown[]) => updateGlobalping(...a),
    testGlobalping: (...a: unknown[]) => testGlobalping(...a),
    disconnectGlobalping: (...a: unknown[]) => disconnectGlobalping(...a),
  },
  countryReach: {
    getCountryReachability: (...a: unknown[]) => getCountryReachability(...a),
    updateCountryReachability: () => Promise.resolve({ settings: { country: "KZ" } }),
  },
  health: { getChecks: (...a: unknown[]) => getChecks(...a) },
  auth: { me: () => Promise.resolve({ admin: { id: "adm_1", role: 1 } }) },
  isUnauthenticated: () => false,
  webauthnSupported: () => false,
}));
// the open source is `?source=` in the URL: navigate stores the new search and draws the page again, as the router would
let search: Record<string, unknown> = {};
const navigate = vi.fn();
vi.mock("@tanstack/react-router", () => ({
  useSearch: () => search,
  useNavigate: () => navigate,
  Link: ({ children, to, params, className }: { children?: ReactNode; to: string; params?: { id: string }; className?: string }) => (
    <a href={to} data-id={params?.id} className={className}>
      {children}
    </a>
  ),
}));
// the toasts are drawn only where a test asks for them (the notes would add to the text the others read)
let toasts = false;

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});

let root: Root | null = null;
let host: HTMLDivElement | null = null;
beforeEach(() => {
  getCountryReachability.mockResolvedValue({ settings: { country: "RU" } });
  getChecks.mockResolvedValue({ nowUnix: 0, intervalS: 300, columns: [], rows: [], countryChecks: [] });
  getBlocklist.mockResolvedValue({ settings: lists() });
  getTspuProbe.mockResolvedValue({ settings: tspu() });
  getClientProbe.mockResolvedValue({ settings: { enabled: false, reports: 0, lastUnix: 0 }, nodes: [], nowUnix: 0 });
  getOwnProbe.mockResolvedValue({ settings: { enabled: false, intervalMin: 60, fallbackUrl: "" }, probes: [] });
  getCheburcheck.mockResolvedValue({ settings: chebur() });
  getBsbord.mockResolvedValue({ settings: bsb() });
  listBsbordUnits.mockResolvedValue({ units: [], nUnits: 0, nProbeable: 0 });
});
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  search = {};
  toasts = false;
  navigate.mockReset();
  act(() => setLang("en"));
  for (const m of [getGlobalping, updateGlobalping, testGlobalping, disconnectGlobalping, getCountryReachability, getChecks, getBlocklist, updateBlocklist, testBlocklist, disconnectBlocklist]) m.mockReset();
  for (const m of [getTspuProbe, updateTspuProbe, testTspuProbe, disconnectTspuProbe, getClientProbe, updateClientProbe, disconnectClientProbe]) m.mockReset();
  for (const m of [getCheburcheck, updateCheburcheck, testCheburcheck, disconnectCheburcheck]) m.mockReset();
  for (const m of [getBsbord, updateBsbord, testBsbord, listBsbordUnits, previewBsbord, disconnectBsbord]) m.mockReset();
});

const settings = (over: Record<string, unknown> = {}) => ({ enabled: false, intervalMin: 15, hasToken: false, ...over });
const lists = (over: Record<string, unknown> = {}) => ({ enabled: false, available: true, checkedUnix: 0, listsUnix: 0, ...over });
const tspu = (over: Record<string, unknown> = {}) => ({ enabled: false, available: true, unavailableReason: "", probeNodeId: "", intervalMin: 120, nodes: [], ...over });
const chebur = (over: Record<string, unknown> = {}) => ({
  enabled: false, publicEnabled: true, hasToken: false, intervalMin: 180, ownIntervalMin: 60, status: "", holdUntilUnix: 0, lastRunUnix: 0, lastVerdict: "", unavailable: "", tokenUnknown: false, ...over,
});
const bsb = (over: Record<string, unknown> = {}) => ({
  enabled: false, hasKey: false, intervalMin: 1440, capCredits: 10000, units: [], spendMonth: "", spentCredits: 0, reservedCredits: 0, lastStatus: "", lastRunUnix: 0, holdUntilUnix: 0, pending: false, ...over,
});

async function mount(first: object) {
  getGlobalping.mockResolvedValue({ settings: first });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const draw = () =>
    root!.render(
      <QueryClientProvider client={qc}>
        {toasts ? (
          <ToastProvider>
            <CountryPicker />
            <SourceCards />
          </ToastProvider>
        ) : (
          <>
            <CountryPicker />
            <SourceCards />
          </>
        )}
      </QueryClientProvider>,
    );
  // called from a click, inside its act()
  navigate.mockImplementation((to: { search: Record<string, unknown> }) => {
    search = to.search;
    draw();
  });
  await act(async () => draw());
  for (let i = 0; i < 3; i++) await settle();
}
const settle = () => act(async () => void (await new Promise((r) => setTimeout(r, 0))));
const text = () => document.body.textContent ?? "";
/** The state line of a card as it reads: the source's own word, then its last line ("Works · 200 of 250 tests left this hour"). */
const statusOf = (scope: ParentNode | null | undefined) => {
  const el = scope?.querySelector<HTMLElement>(".rc-last[data-state]");
  return el ? { dataset: { state: el.dataset.state! }, textContent: `${el.dataset.word} · ${el.textContent}` } : undefined;
};
const state = () => statusOf(document);
/** What switches a source: "Switch on" while it is off, "Pause" while it is on. */
const ONOFF = "[data-act=enable],[data-act=pause]";
const button = (label: string) => [...document.querySelectorAll("button")].find((b) => b.textContent?.trim() === label);
const click = async (b: Element | undefined | null) => {
  await act(async () => void b?.dispatchEvent(new MouseEvent("click", { bubbles: true })));
  for (let i = 0; i < 3; i++) await settle();
};
const dialog = () => document.querySelector<HTMLElement>("[role=dialog]");
function type(input: Element | null, value: string) {
  const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
  return act(async () => {
    set.call(input, value);
    input?.dispatchEvent(new Event("input", { bubbles: true }));
  });
}

const tabs = () => [...document.querySelectorAll<HTMLElement>("[role=tab]")];
const tab = (name: string) => tabs().find((x) => x.textContent?.startsWith(name));
/** The titles of the sources shown: one, the open one; the others stay mounted and hidden. */
const shown = () => [...document.querySelectorAll<HTMLElement>("[role=tabpanel]")].filter((p) => !p.hidden).map((p) => p.querySelector("h3")?.textContent);
const keyDown = (k: string) => act(async () => void document.activeElement?.dispatchEvent(new KeyboardEvent("keydown", { key: k, bubbles: true })));

describe("the sources", () => {
  it("read the shared country from its own service for the picker, and start with the Globalping card", async () => {
    await mount(settings());
    expect(getCountryReachability).toHaveBeenCalledTimes(1);
    expect(document.querySelector("[aria-label=Country]")?.textContent).toContain("Russia");
    // every source is off: Globalping opens
    expect(shown()).toEqual(["Globalping"]);
    expect(tab("Globalping")?.getAttribute("aria-selected")).toBe("true");
  });

  it("list the seven in one place, each with what it is, where it looks from and its state in a word; the first one that is on opens", async () => {
    getBlocklist.mockResolvedValue({ settings: lists({ enabled: true, checkedUnix: Math.floor(Date.now() / 1000) - 2 * 3600 }) });
    getTspuProbe.mockResolvedValue({ settings: tspu({ enabled: true }) });
    getCheburcheck.mockResolvedValue({ settings: chebur({ enabled: true, hasToken: true, status: "token_unknown", tokenUnknown: true }) });
    await mount(settings());
    expect(tabs().map((x) => x.querySelector("b")?.textContent)).toEqual(["Globalping", "Block lists", "TSPU probe", "cheburcheck", "bsbord", "kl!ck users", "Own probes"]);
    expect(document.querySelector("[role=tablist]")?.getAttribute("aria-label")).toBe("Sources");
    expect(shown()).toEqual(["Block lists"]);
    expect(tabs().map((x) => x.getAttribute("aria-selected"))).toEqual(["false", "true", "false", "false", "false", "false", "false"]);
    // the row says what the source's own state line says, in a word and a few more
    // (the pill's glyph comes first: – off, × error, ~ waiting; a tick is drawn, not written)
    expect(tab("Globalping")?.textContent).toBe("GlobalpingOffFree · volunteer probesany country");
    expect(tab("Block lists")?.textContent).toBe("Block listsWorksFree · registry lists, on the panelRussia onlycompared 2 h ago");
    expect(tab("TSPU probe")?.textContent).toBe("TSPU probeNeeds setupFree · your own node in RussiaRussia onlypick a probe node; nothing runs until then");
    expect(tab("cheburcheck")?.textContent).toBe("cheburcheckErrorFree · cheburcheck.ru probesRussia onlyThe site does not know the probe token");
    expect(tab("bsbord")?.textContent).toContain("Paid · mobile SIM probes");
    // nothing in a row switches a source: the switch is the open source's own
    expect(document.querySelector("[role=tablist] button[data-act]")).toBeNull();
  });

  it("open the source in the URL, put the one clicked there, and show only that one", async () => {
    search = { source: "bsbord" };
    await mount(settings({ enabled: true }));
    expect(shown()).toEqual(["bsbord"]);
    await click(tab("cheburcheck"));
    expect(navigate).toHaveBeenLastCalledWith({ to: "/reachability", search: { source: "cheburcheck" }, replace: true, resetScroll: false });
    expect(shown()).toEqual(["cheburcheck"]);
    expect(tab("cheburcheck")?.getAttribute("aria-selected")).toBe("true");
    expect(tab("cheburcheck")?.getAttribute("aria-controls")).toBe(document.querySelector("[role=tabpanel]:not([hidden])")?.id);
  });

  it("keep what a source was doing while another one is looked at", async () => {
    testGlobalping.mockResolvedValue({ reachable: true, tokenUsed: false, limit: 250, remaining: 200, resetS: 1800, credits: 0 });
    await mount(settings({ enabled: true }));
    await click(button("Test"));
    await click(tab("bsbord"));
    expect(shown()).toEqual(["bsbord"]);
    await click(tab("Globalping"));
    expect(state()?.textContent).toBe("Works · 200 of 250 tests left this hour");
    expect(tab("Globalping")?.textContent).toContain("Works");
    expect(tab("Globalping")?.textContent).toContain("200 of 250 tests left this hour");
  });

  it("walk the list with the arrows, Home and End as one Tab stop; Enter and Space are the row's own click", async () => {
    await mount(settings());
    expect(tabs().map((x) => x.tabIndex)).toEqual([0, -1, -1, -1, -1, -1, -1]);
    act(() => tabs()[0]!.focus());
    const steps: [string, string][] = [
      ["ArrowDown", "Block lists"],
      ["ArrowRight", "TSPU probe"],
      ["ArrowUp", "Block lists"],
      ["End", "Own probes"],
      ["ArrowDown", "Globalping"],
      ["ArrowLeft", "Own probes"],
      ["Home", "Globalping"],
      ["ArrowDown", "Block lists"],
    ];
    for (const [k, name] of steps) {
      await keyDown(k);
      expect([k, document.activeElement]).toEqual([k, tab(name)]);
    }
    // moving opens nothing
    expect(navigate).not.toHaveBeenCalled();
    expect(shown()).toEqual(["Globalping"]);
    await click(document.activeElement);
    expect(shown()).toEqual(["Block lists"]);
    expect(tabs().map((x) => x.tabIndex)).toEqual([-1, 0, -1, -1, -1, -1, -1]);
  });
});

describe("the Globalping card", () => {
  it("is off by default: nothing runs, nothing to test, and it says what switching it on would send", async () => {
    await mount(settings());
    expect(state()?.dataset.state).toBe("off");
    expect(state()?.textContent).toBe("Off · Nothing runs and nothing is sent.");
    expect(document.querySelector<HTMLElement>(ONOFF)?.dataset.act).toBe("enable");
    expect(button("Test")).toBeUndefined();
    expect(button("Disconnect")).toBeUndefined();
    expect(section("Globalping")!.querySelector("input[type=password]")).toBeNull();
    expect(text()).toContain("Node addresses go to Globalping and its volunteer probes.");
    expect(getChecks).not.toHaveBeenCalled(); // off asks for no rounds either
  });

  it("switches on through UpdateGlobalping, then waits for a first test with the token field open", async () => {
    updateGlobalping.mockResolvedValue({ settings: settings({ enabled: true }) });
    await mount(settings());
    await click(document.querySelector(ONOFF));
    expect(updateGlobalping).toHaveBeenCalledTimes(1);
    expect(updateGlobalping).toHaveBeenCalledWith({ enabled: true });
    expect(state()?.dataset.state).toBe("untested");
    expect(state()?.textContent).toBe("On · not tested yet");
    expect(section("Globalping")!.querySelector("input[type=password]")).not.toBeNull();
    expect(button("Test")).toBeDefined();
  });

  it("switches off through UpdateGlobalping as well", async () => {
    updateGlobalping.mockResolvedValue({ settings: settings({ hasToken: true }) });
    await mount(settings({ enabled: true, hasToken: true }));
    await click(document.querySelector(ONOFF));
    expect(updateGlobalping).toHaveBeenCalledWith({ enabled: false });
    expect(state()?.dataset.state).toBe("off");
    // the token stays for switching back on: it can still be cleared
    expect(button("Disconnect")).toBeDefined();
  });

  it("checks IPv6 too while on, says what that costs, and switches it through UpdateGlobalping", async () => {
    const v6 = () => section("Globalping")!.querySelector("[role=switch][aria-label='Check over IPv6 too']");
    await mount(settings());
    expect(v6()).toBeNull(); // off: nothing to choose
    act(() => root?.unmount());
    host?.remove();
    updateGlobalping.mockResolvedValue({ settings: settings({ enabled: true, ipv6: false }) });
    await mount(settings({ enabled: true, ipv6: true }));
    expect(v6()?.getAttribute("aria-checked")).toBe("true");
    expect(text()).toContain("Nodes with working IPv6 are also checked by their IPv6 address, in a round of their own with its own control site.");
    await click(v6());
    expect(updateGlobalping).toHaveBeenCalledWith({ ipv6: false });
    expect(v6()?.getAttribute("aria-checked")).toBe("false");
  });

  it("shows only “set” for a stored token and sends a new one once, in the update and nowhere else", async () => {
    updateGlobalping.mockResolvedValue({ settings: settings({ enabled: true, hasToken: true }) });
    await mount(settings({ enabled: true }));
    await click(button("Save token"));
    expect(text()).toContain("This does not look like a Globalping token.");
    expect(updateGlobalping).not.toHaveBeenCalled();
    await type(section("Globalping")!.querySelector("input[type=password]"), " gp-token-0123456789 ");
    await click(button("Save token"));
    expect(updateGlobalping).toHaveBeenCalledWith({ token: "gp-token-0123456789" });
    expect(document.querySelector("[data-testid=gp-token]")?.textContent).toBe("set");
    expect(section("Globalping")!.querySelector("input[type=password]")).toBeNull();
    expect(document.body.innerHTML).not.toContain("gp-token-0123456789");
  });

  it("tests through TestGlobalping and says what is left of the hour", async () => {
    testGlobalping.mockResolvedValue({ reachable: true, tokenUsed: true, limit: 500, remaining: 412, resetS: 1800, credits: 0 });
    await mount(settings({ enabled: true, hasToken: true }));
    await click(button("Test"));
    expect(testGlobalping).toHaveBeenCalledTimes(1);
    expect(testGlobalping).toHaveBeenCalledWith({});
    expect(state()?.dataset.state).toBe("works");
    expect(state()?.textContent).toBe("Works · 412 of 500 tests left this hour · token accepted");
  });

  it("fails when the test fails, in words", async () => {
    testGlobalping.mockRejectedValue(new ConnectError("globalping_unauthorized", Code.FailedPrecondition));
    await mount(settings({ enabled: true, hasToken: true }));
    await click(button("Test"));
    expect(state()?.dataset.state).toBe("fails");
    expect(state()?.textContent).toBe("Does not work · Globalping refused the token. Paste a new one or disconnect.");
  });

  it("does not count a test asked for too soon as a failure", async () => {
    testGlobalping.mockRejectedValue(new ConnectError("too soon", Code.ResourceExhausted));
    await mount(settings({ enabled: true, hasToken: true }));
    await click(button("Test"));
    expect(state()?.dataset.state).toBe("untested");
  });

  it("works on the rounds alone, and has no data when the newest round failed on Globalping's side", async () => {
    const at = Math.floor(Date.now() / 1000) - 240;
    const probe = { network: "Rostelecom", asn: 1, city: "Moscow", icmpOk: true, icmpMs: 42, tcp: [], valid: true };
    const round = (verdict: number, reason = "") => ({ nodeId: "nod_1", country: "RU", verdict, atUnix: at, probes: reason ? [] : [probe], reason, eyeball: true, confidence: "", listedBy: [], cdnProvider: "", cdnRegion: "" });
    getChecks.mockResolvedValue({ nowUnix: at, intervalS: 300, columns: [], rows: [], countryChecks: [round(CountryVerdict.OK)] });
    await mount(settings({ enabled: true, hasToken: true }));
    expect(state()?.textContent).toBe("Works · last round 4 min ago");
    act(() => root?.unmount());
    host?.remove();
    getChecks.mockResolvedValue({ nowUnix: at, intervalS: 300, columns: [], rows: [], countryChecks: [round(CountryVerdict.UNKNOWN, "rate_limited")] });
    await mount(settings({ enabled: true, hasToken: true }));
    expect(state()?.dataset.state).toBe("noData");
    expect(state()?.textContent).toBe("On, but no data · Globalping’s hourly limit is used up · last round 4 min ago");
  });

  it("disconnects only after a confirmation, through DisconnectGlobalping, which clears the token", async () => {
    disconnectGlobalping.mockResolvedValue({ settings: settings() });
    await mount(settings({ enabled: true, hasToken: true }));
    await click(button("Disconnect"));
    expect(disconnectGlobalping).not.toHaveBeenCalled();
    expect(dialog()?.textContent).toContain("Disconnect Globalping?");
    expect(dialog()?.textContent).toContain("the token is deleted, and the results leave Health and the node pages");
    await click([...dialog()!.querySelectorAll("button")].find((b) => b.textContent === "Disconnect"));
    expect(disconnectGlobalping).toHaveBeenCalledTimes(1);
    expect(disconnectGlobalping).toHaveBeenCalledWith({});
    expect(updateGlobalping).not.toHaveBeenCalled();
    expect(state()?.dataset.state).toBe("off");
    expect(button("Disconnect")).toBeUndefined();
  });

  it("speaks Russian and Chinese", async () => {
    act(() => setLang("ru"));
    await mount(settings());
    expect(document.querySelector("[aria-label=Страна]")?.textContent).toContain("Россия");
    expect(state()?.textContent).toBe("Выключено · Ничего не запускается и никуда не отправляется.");
    expect(text()).toContain("Адреса нод уходят в Globalping и на его волонтёрские зонды.");
    act(() => root?.unmount());
    host?.remove();
    act(() => setLang("zh"));
    await mount(settings({ enabled: true, hasToken: true }));
    expect(document.querySelector("[aria-label=国家]")?.textContent).toContain("俄罗斯");
    expect(document.querySelector("[data-testid=gp-token]")?.textContent).toBe("已设置");
    expect(text()).toContain("节点地址会发送给 Globalping 及其志愿者探测点。");
    expect(button("测试")).toBeDefined();
    expect(button("断开连接")).toBeDefined();
  });
});

describe("the block-list card", () => {
  // the card of its own, next to Globalping's: its state line, its buttons
  const card = (title = "Block lists") => [...document.querySelectorAll("section")].find((s) => s.querySelector("h3")?.textContent === title);
  const listsState = (title?: string) => statusOf(card(title));
  const listsButton = (label: string, title?: string) => [...(card(title)?.querySelectorAll("button") ?? [])].find((b) => b.textContent?.trim() === label);
  const listsSwitch = () => card()?.querySelector(ONOFF);
  const at = Math.floor(Date.now() / 1000) - 240;
  const listsAt = Math.floor(new Date(new Date().getFullYear(), 9, 14, 18, 5).getTime() / 1000); // of this year: the date of another one is written with its year

  it("comes after the Globalping card, off by default: nothing downloaded, nothing to test, the privacy line", async () => {
    await mount(settings());
    expect([...document.querySelectorAll("[role=tabpanel] h3")].map((h) => h.textContent)).toEqual(["Globalping", "Block lists", "TSPU probe", "cheburcheck", "bsbord", "kl!ck users", "Own probes"]);
    expect(listsState()?.dataset.state).toBe("off");
    expect(listsState()?.textContent).toBe("Off · Nothing is downloaded.");
    expect((listsSwitch() as HTMLElement | null)?.dataset.act).toBe("enable");
    expect(listsButton("Test")).toBeUndefined();
    expect(listsButton("Disconnect")).toBeUndefined();
    expect(card()?.textContent).toContain("The lists are downloaded to the panel and compared here: no node address leaves the panel.");
    expect(testBlocklist).not.toHaveBeenCalled();
  });

  it("switches on and off through UpdateBlocklist, then waits for a first test", async () => {
    updateBlocklist.mockResolvedValue({ settings: lists({ enabled: true }) });
    await mount(settings());
    await click(listsSwitch());
    expect(updateBlocklist).toHaveBeenCalledWith({ enabled: true });
    expect(updateGlobalping).not.toHaveBeenCalled();
    expect(listsState()?.dataset.state).toBe("untested");
    expect(listsState()?.textContent).toBe("On · not tested yet");
    expect(listsButton("Test")).toBeDefined();
    expect(listsButton("Disconnect")).toBeDefined();
    updateBlocklist.mockResolvedValue({ settings: lists() });
    await click(listsSwitch());
    expect(updateBlocklist).toHaveBeenLastCalledWith({ enabled: false });
    expect(listsState()?.dataset.state).toBe("off");
  });

  it("says only for Russia when the country is another one, and offers no test", async () => {
    getBlocklist.mockResolvedValue({ settings: lists({ enabled: true, available: false }) });
    await mount(settings());
    expect(listsState()?.dataset.state).toBe("unavailable");
    expect(listsState()?.textContent).toBe("Not available · only for Russia; nothing is downloaded");
    expect(listsButton("Test")).toBeUndefined();
    expect(listsButton("Disconnect")).toBeDefined();
  });

  it("works on the stored check: the date of the lists and when they were compared", async () => {
    getBlocklist.mockResolvedValue({ settings: lists({ enabled: true, checkedUnix: at, listsUnix: listsAt }) });
    await mount(settings());
    expect(listsState()?.dataset.state).toBe("works");
    expect(listsState()?.textContent).toBe("Works · lists of Oct 14, 18:05 · compared 4 min ago");
  });

  it("tests through TestBlocklist and says what it found: prefixes, CDN ranges, nodes listed, the mirror", async () => {
    getBlocklist.mockResolvedValue({ settings: lists({ enabled: true }) });
    testBlocklist.mockResolvedValue({ listsUnix: listsAt, prefixes: 20580, cdnRanges: 1234, nodesChecked: 4, nodesListed: 1, mirrorUsed: true });
    await mount(settings());
    await click(listsButton("Test"));
    expect(testBlocklist).toHaveBeenCalledTimes(1);
    expect(testBlocklist).toHaveBeenCalledWith({});
    expect(testGlobalping).not.toHaveBeenCalled();
    expect(listsState()?.dataset.state).toBe("works");
    expect(listsState()?.textContent).toBe("Works · lists of Oct 14, 18:05 · 20,580 prefixes · 1,234 CDN ranges · 1 of 4 nodes listed · main list from the mirror");
  });

  it("fails when the test fails, in words, and does not count a test asked for too soon", async () => {
    getBlocklist.mockResolvedValue({ settings: lists({ enabled: true }) });
    testBlocklist.mockRejectedValue(new ConnectError("blocklist_unreachable", Code.Unavailable));
    await mount(settings());
    await click(listsButton("Test"));
    expect(listsState()?.dataset.state).toBe("fails");
    expect(listsState()?.textContent).toBe("Does not work · Could not download the lists, and the panel holds no earlier copy.");
    testBlocklist.mockRejectedValue(new ConnectError("tested a moment ago", Code.ResourceExhausted));
    await click(listsButton("Test"));
    expect(listsState()?.dataset.state).toBe("fails"); // still the last real answer, the toast says to wait
  });

  it("disconnects only after a confirmation, through DisconnectBlocklist, which also deletes the results", async () => {
    getBlocklist.mockResolvedValue({ settings: lists({ enabled: true, checkedUnix: at, listsUnix: listsAt }) });
    disconnectBlocklist.mockResolvedValue({ settings: lists() });
    await mount(settings());
    await click(listsButton("Disconnect"));
    expect(disconnectBlocklist).not.toHaveBeenCalled();
    expect(dialog()?.textContent).toContain("Disconnect the block lists?");
    expect(dialog()?.textContent).toContain("the downloaded lists and every stored result are deleted");
    await click([...dialog()!.querySelectorAll("button")].find((b) => b.textContent === "Disconnect"));
    expect(disconnectBlocklist).toHaveBeenCalledTimes(1);
    expect(disconnectBlocklist).toHaveBeenCalledWith({});
    expect(updateBlocklist).not.toHaveBeenCalled();
    expect(disconnectGlobalping).not.toHaveBeenCalled();
    expect(listsState()?.dataset.state).toBe("off");
    expect(listsButton("Disconnect")).toBeUndefined();
  });

  it("speaks Russian and Chinese", async () => {
    act(() => setLang("ru"));
    getBlocklist.mockResolvedValue({ settings: lists({ enabled: true, available: false }) });
    await mount(settings());
    expect(listsState("Списки блокировок")?.textContent).toBe("Недоступно · только для России, ничего не скачивается");
    expect(card("Списки блокировок")?.textContent).toContain("Списки скачиваются на панель и сверяются здесь же: адреса нод не покидают панель.");
    expect(listsButton("Отключить", "Списки блокировок")).toBeDefined();
    act(() => root?.unmount());
    host?.remove();
    getBlocklist.mockResolvedValue({ settings: lists({ enabled: true }) });
    testBlocklist.mockResolvedValue({ listsUnix: listsAt, prefixes: 20581, cdnRanges: 2, nodesChecked: 1, nodesListed: 1, mirrorUsed: false });
    await mount(settings());
    await click(listsButton("Проверить", "Списки блокировок"));
    expect(listsState("Списки блокировок")?.textContent).toBe(`Работает · списки от 14 окт., 18:05 · ${(20581).toLocaleString("ru-RU")} префикс · 2 диапазона CDN · в реестре 1 из 1 ноды`);
    act(() => root?.unmount());
    host?.remove();
    act(() => setLang("zh"));
    getBlocklist.mockResolvedValue({ settings: lists() });
    await mount(settings());
    expect(listsState("封锁名单")?.textContent).toBe("已关闭 · 不会下载任何内容。");
    expect(card("封锁名单")?.textContent).toContain("名单会下载到面板，并在面板上比对：节点地址不会离开面板。");
  });
});

describe("the TSPU probe card", () => {
  // the card of its own, third in the group: its state line, its buttons, its picker
  const card = (title = "TSPU probe") => [...document.querySelectorAll("section")].find((s) => s.querySelector("h3")?.textContent === title);
  const probeState = (title?: string) => statusOf(card(title));
  const probeButton = (label: string, title?: string) => [...(card(title)?.querySelectorAll("button") ?? [])].find((b) => b.textContent?.trim() === label);
  const probeSwitch = () => card()?.querySelector(ONOFF);
  const ago12 = Math.floor(Date.now() / 1000) - 12 * 60;
  const run = (over: Record<string, unknown> = {}) => ({ status: "ok", atUnix: ago12, nodeId: "nod_probe1", dpiHop: 6, blockedRef: "31.13.72.36", nodesChecked: 3, detail: "", reason: "", ...over });
  const nodes = [
    { id: "nod_probe1", name: "probe1", countryCode: "RU", inCountry: true, declares: true, online: true },
    { id: "nod_ru2", name: "ru2", countryCode: "RU", inCountry: true, declares: false, online: true },
    { id: "nod_ru3", name: "ru3", countryCode: "RU", inCountry: true, declares: true, online: false },
    { id: "nod_de1", name: "de1", countryCode: "DE", inCountry: false, declares: true, online: true },
  ];
  const on = (over: Record<string, unknown> = {}) => tspu({ enabled: true, probeNodeId: "nod_probe1", nodes, ...over });
  const found = {
    run: run({ atUnix: Math.floor(Date.now() / 1000) }),
    nodes: [
      { nodeId: "nod_nl1", name: "nl1", verdict: "blocked", ports: [{ port: 443, verdict: "blocked" }, { port: 8443, verdict: "blocked" }] },
      { nodeId: "nod_de1", name: "de1", verdict: "open", ports: [{ port: 443, verdict: "open" }] },
      { nodeId: "nod_fi1", name: "fi1", verdict: "partial", ports: [{ port: 443, verdict: "blocked" }, { port: 8443, verdict: "refused" }] },
    ],
  };
  /** Base UI opens a Select on the press and takes an option on the release. */
  const press = async (el: Element) => {
    await act(async () => {
      for (const ev of ["pointerdown", "mousedown", "pointerup", "mouseup", "click"]) el.dispatchEvent(new MouseEvent(ev, { bubbles: true, button: 0 }));
    });
    for (let i = 0; i < 3; i++) await settle();
  };
  async function openPicker() {
    await press(card()!.querySelector("[aria-label='Probe node']")!);
    // the popup opens asynchronously
    for (let i = 0; i < 100 && !document.querySelector("[role=option]"); i++) await act(async () => void (await new Promise((r) => setTimeout(r, 20))));
    return [...document.querySelectorAll<HTMLElement>("[role=option]")];
  }

  it("is the third card of the group, off by default: nothing sent, nothing to test, the privacy line", async () => {
    await mount(settings());
    expect(probeState()?.dataset.state).toBe("off");
    expect(probeState()?.textContent).toBe("Off · Nothing runs and nothing is sent.");
    expect((probeSwitch() as HTMLElement | null)?.dataset.act).toBe("enable");
    expect(card()?.textContent).toContain("One of your nodes in Russia finds the filtering box (TSPU) on its path and checks whether connections to each node die there.");
    expect(card()?.textContent).toContain("Node addresses go only to your own probe node and nowhere else.");
    expect(probeButton("Test")).toBeUndefined();
    expect(probeButton("Disconnect")).toBeUndefined();
    expect(card()?.querySelector("[aria-label='Probe node']")).toBeNull();
    expect(testTspuProbe).not.toHaveBeenCalled();
  });

  it("switches on and off through UpdateTspuProbe, and asks for a probe node first", async () => {
    updateTspuProbe.mockResolvedValue({ settings: on({ probeNodeId: "" }) });
    await mount(settings());
    await click(probeSwitch());
    expect(updateTspuProbe).toHaveBeenCalledTimes(1);
    expect(updateTspuProbe).toHaveBeenCalledWith({ enabled: true });
    expect(updateGlobalping).not.toHaveBeenCalled();
    expect(probeState()?.dataset.state).toBe("noNode");
    expect(probeState()?.textContent).toBe("On · pick a probe node; nothing runs until then");
    expect(card()?.querySelector("[aria-label='Probe node']")?.textContent).toContain("not chosen");
    expect(card()?.querySelector("[aria-label='How often']")?.textContent).toContain("every 2 h");
    expect(probeButton("Test")).toBeUndefined(); // nothing to run it on
    expect(probeButton("Disconnect")).toBeDefined();
    updateTspuProbe.mockResolvedValue({ settings: tspu() });
    await click(probeSwitch());
    expect(updateTspuProbe).toHaveBeenLastCalledWith({ enabled: false });
    expect(probeState()?.dataset.state).toBe("off");
  });

  it("greys out a node with an old agent and an offline one in the picker, and saves the one picked", async () => {
    getTspuProbe.mockResolvedValue({ settings: on({ probeNodeId: "" }) });
    updateTspuProbe.mockResolvedValue({ settings: on() });
    await mount(settings());
    const options = await openPicker();
    const row = (name: string) => options.find((o) => o.textContent?.startsWith(name))!;
    // in-country first, as the server sends them; the reason before the country
    expect(options.map((o) => o.textContent)).toEqual(["not chosen", "probe1Russia", "ru2update the agent · Russia", "ru3offline · Russia", "de1Germany"]);
    expect(row("ru2").hasAttribute("data-disabled")).toBe(true);
    expect(row("ru3").hasAttribute("data-disabled")).toBe(true);
    expect(row("probe1").hasAttribute("data-disabled")).toBe(false);
    expect(row("de1").hasAttribute("data-disabled")).toBe(false);
    await press(row("ru2"));
    expect(updateTspuProbe).not.toHaveBeenCalled();
    await press(row("probe1"));
    expect(updateTspuProbe).toHaveBeenCalledWith({ probeNodeId: "nod_probe1" });
    expect(probeState()?.dataset.state).toBe("untested");
  });

  it("says only for Russia when the country is another one, and that the Cloudflare edition has no probe, without a switch", async () => {
    getTspuProbe.mockResolvedValue({ settings: on({ available: false, unavailableReason: "country" }) });
    await mount(settings());
    expect(probeState()?.dataset.state).toBe("unavailable");
    expect(probeState()?.textContent).toBe("Not available · only for Russia; nothing is sent");
    expect(probeButton("Test")).toBeUndefined();
    expect(probeButton("Disconnect")).toBeDefined();
    expect(card()?.querySelector("[aria-label='Probe node']")).toBeNull();
    act(() => root?.unmount());
    host?.remove();
    getTspuProbe.mockResolvedValue({ settings: tspu({ available: false, unavailableReason: "edition" }) });
    await mount(settings());
    expect(probeState()?.textContent).toBe("Not available · not in the Cloudflare edition yet; nothing is sent");
    expect(probeSwitch()).toBeNull();
  });

  it("shows the stored run: the time, the hop of the box, the reference that worked; and the limits of the method in words", async () => {
    getTspuProbe.mockResolvedValue({ settings: on({ lastRun: run() }) });
    await mount(settings());
    expect(probeState()?.dataset.state).toBe("run-ok");
    expect(probeState()?.textContent).toBe("Works · last run 12 min ago · TSPU after hop 6 · reference 31.13.72.36 · 3 nodes checked");
    act(() => root?.unmount());
    host?.remove();
    getTspuProbe.mockResolvedValue({ settings: on({ lastRun: run({ status: "control_failed", dpiHop: 0, nodesChecked: 0 }) }) });
    await mount(settings());
    expect(probeState()?.dataset.state).toBe("run-control_failed");
    expect(probeState()?.textContent).toBe("The method does not work on this network · even the control address is cut behind the TSPU, so there are no verdicts · last run 12 min ago");
    act(() => root?.unmount());
    host?.remove();
    getTspuProbe.mockResolvedValue({ settings: on({ lastRun: run({ status: "no_dpi_hop" }) }) });
    await mount(settings());
    expect(probeState()?.textContent).toMatch(/^Could not find the TSPU on the path · no reference address placed it/);
    act(() => root?.unmount());
    host?.remove();
    getTspuProbe.mockResolvedValue({ settings: on({ lastRun: run({ status: "no_dpi_hop", reason: "refs_pass" }) }) });
    await mount(settings());
    expect(probeState()?.textContent).toBe(
      "No TSPU on the probe node’s path · blocked addresses open from it, so it cannot test anything: the probe needs a node whose provider filters · last run 12 min ago",
    );
    act(() => root?.unmount());
    host?.remove();
    getTspuProbe.mockResolvedValue({ settings: on({ lastRun: run({ status: "no_dpi_hop", reason: "no_hops" }) }) });
    await mount(settings());
    expect(probeState()?.textContent).toBe("Routers on the path do not answer · the route from the probe node is hidden, so the TSPU cannot be placed · last run 12 min ago");
    act(() => root?.unmount());
    host?.remove();
    getTspuProbe.mockResolvedValue({ settings: on({ lastRun: run({ status: "failed", detail: "unreachable" }) }) });
    await mount(settings());
    expect(probeState()?.textContent).toBe("Does not work · the probe node did not answer · last run 12 min ago");
  });

  it("tests through TestTspuProbe with no deadline: a spinner while it runs for minutes, then the result per node", async () => {
    getTspuProbe.mockResolvedValue({ settings: on({ lastRun: run() }) });
    let finish!: (v: unknown) => void;
    testTspuProbe.mockImplementation(() => new Promise((r) => (finish = r)));
    await mount(settings());
    await click(probeButton("Test"));
    expect(testTspuProbe).toHaveBeenCalledTimes(1);
    // the request alone: no call options, so no timeoutMs and no signal that could cut a run of several minutes
    expect(testTspuProbe.mock.calls[0]).toEqual([{}]);
    expect(probeState()?.dataset.state).toBe("running");
    expect(probeState()?.textContent).toBe("Testing… · a run can take a few minutes");
    expect(card()?.querySelector(".pp-sh .rw-gl.busy")).not.toBeNull();
    expect(probeButton("Testing…")?.disabled).toBe(true);
    for (let i = 0; i < 5; i++) await settle();
    expect(probeState()?.dataset.state).toBe("running"); // still waiting, nothing gave up
    await act(async () => finish(found));
    for (let i = 0; i < 3; i++) await settle();
    expect(probeState()?.dataset.state).toBe("run-ok");
    expect(probeState()?.textContent).toBe("Works · last run just now · TSPU after hop 6 · reference 31.13.72.36 · 3 nodes checked");
    const rows = [...card()!.querySelectorAll("[data-testid=tspu-node]")].map((r) => r.textContent);
    expect(rows).toEqual(["nl1TCP blockedTCP 443, 8443: blocked", "de1reachableTCP 443: open", "fi1partly blockedTCP 443: blocked · 8443: refused"]);
    expect(card()?.querySelector("ul[aria-label='Result per node']")).not.toBeNull();
    expect(probeButton("Test")?.disabled).toBe(false);
    // the stored run is read again after the test: Health and the Get follow
    expect(getTspuProbe.mock.calls.length).toBeGreaterThan(1);
  });

  it("fails on a test the server refused, in words; a second test within the minute and a run already going are not failures", async () => {
    getTspuProbe.mockResolvedValue({ settings: on({ lastRun: run() }) });
    testTspuProbe.mockRejectedValue(new ConnectError("tested a moment ago: try again in 42 s", Code.ResourceExhausted));
    await mount(settings());
    await click(probeButton("Test"));
    expect(probeState()?.dataset.state).toBe("run-ok");
    testTspuProbe.mockRejectedValue(new ConnectError("tspu_run_in_progress", Code.FailedPrecondition));
    await click(probeButton("Test"));
    expect(probeState()?.dataset.state).toBe("run-ok");
    testTspuProbe.mockRejectedValue(new ConnectError("tspu_probe_node_unfit", Code.FailedPrecondition));
    await click(probeButton("Test"));
    expect(probeState()?.dataset.state).toBe("fails");
    expect(probeState()?.textContent).toBe("Does not work · The probe node is offline or its agent is too old.");
  });

  it("shows the run stored after a test whose answer was lost on the way", async () => {
    getTspuProbe.mockResolvedValueOnce({ settings: on({ lastRun: run() }) });
    getTspuProbe.mockResolvedValue({ settings: on({ lastRun: run({ atUnix: Math.floor(Date.now() / 1000) + 5, status: "no_dpi_hop" }) }) });
    testTspuProbe.mockRejectedValue(new ConnectError("Failed to fetch", Code.Unavailable));
    await mount(settings());
    await click(probeButton("Test"));
    expect(probeState()?.dataset.state).toBe("run-no_dpi_hop");
  });

  it("disconnects only after a confirmation, through DisconnectTspuProbe, which also deletes the results and settings", async () => {
    getTspuProbe.mockResolvedValue({ settings: on({ lastRun: run() }) });
    disconnectTspuProbe.mockResolvedValue({ settings: tspu() });
    await mount(settings());
    await click(probeButton("Disconnect"));
    expect(disconnectTspuProbe).not.toHaveBeenCalled();
    expect(dialog()?.textContent).toContain("Disconnect the TSPU probe?");
    expect(dialog()?.textContent).toContain("its stored results and settings (probe node, interval, last run) are deleted");
    await click([...dialog()!.querySelectorAll("button")].find((b) => b.textContent === "Disconnect"));
    expect(disconnectTspuProbe).toHaveBeenCalledTimes(1);
    expect(disconnectTspuProbe).toHaveBeenCalledWith({});
    expect(updateTspuProbe).not.toHaveBeenCalled();
    expect(disconnectBlocklist).not.toHaveBeenCalled();
    expect(probeState()?.dataset.state).toBe("off");
    expect(probeButton("Disconnect")).toBeUndefined();
  });

  it("speaks Russian and Chinese", async () => {
    act(() => setLang("ru"));
    getTspuProbe.mockResolvedValue({ settings: on({ lastRun: run({ status: "control_failed" }) }) });
    await mount(settings());
    const ru = "ТСПУ-зонд";
    expect(probeState(ru)?.textContent).toBe("Метод не работает в этой сети · за ТСПУ режут даже контрольный адрес, поэтому вердиктов нет · последний запуск 12 мин назад");
    expect(card(ru)?.textContent).toContain("Адреса нод уходят только на твою ноду-зонд и больше никуда.");
    expect(card(ru)?.querySelector("[aria-label='Как часто']")?.textContent).toContain("раз в 2 ч");
    expect(probeButton("Проверить", ru)).toBeDefined();
    expect(probeButton("Отключить", ru)).toBeDefined();
    act(() => root?.unmount());
    host?.remove();
    getTspuProbe.mockResolvedValue({ settings: on({ lastRun: run() }) });
    await mount(settings());
    expect(probeState(ru)?.textContent).toBe("Работает · последний запуск 12 мин назад · ТСПУ за 6-м хопом · опорный адрес 31.13.72.36 · проверены 3 ноды");
    act(() => root?.unmount());
    host?.remove();
    act(() => setLang("zh"));
    getTspuProbe.mockResolvedValue({ settings: tspu() });
    await mount(settings());
    expect(probeState("TSPU 探测")?.textContent).toBe("已关闭 · 不会运行任何检测，也不会发送任何数据。");
    expect(card("TSPU 探测")?.textContent).toContain("节点地址只会发送到你自己的探测节点，不会发往其他任何地方。");
  });
});

describe("the kl!ck card", () => {
  const card = (title = "kl!ck users") => [...document.querySelectorAll("section")].find((s) => s.querySelector("h3")?.textContent === title);
  const klickState = (title?: string) => statusOf(card(title));
  const klickButton = (label: string) => [...(card()?.querySelectorAll("button") ?? [])].find((b) => b.textContent?.trim() === label);
  const ago = Math.floor(Date.now() / 1000) - 300;
  const tally = (over: Record<string, number> = {}) => ({ reports: 0, ok: 0, freeze: 0, tcpBlocked: 0, handshakeFailed: 0, noAnswer: 0, lastUnix: ago, ...over });
  const withReports = {
    settings: { enabled: true, reports: 6, lastUnix: ago },
    nowUnix: ago + 300,
    nodes: [
      {
        nodeId: "nod_1",
        tally: tally({ reports: 5, ok: 2, freeze: 3 }),
        operators: [
          { name: "MTS PJSC", tally: tally({ reports: 4, ok: 1, freeze: 3 }) },
          { name: "", tally: tally({ reports: 1, ok: 1 }) },
        ],
        regions: [{ name: "RU · Moscow", tally: tally({ reports: 5, ok: 2, freeze: 3 }) }],
      },
      { nodeId: "nod_gone", tally: tally({ reports: 1, ok: 1 }), operators: [], regions: [] },
    ],
  };

  it("is off by default and switches on through UpdateClientProbe", async () => {
    updateClientProbe.mockResolvedValue({ settings: { enabled: true, reports: 0, lastUnix: 0 } });
    await mount(settings());
    expect(klickState()?.dataset.state).toBe("off");
    expect(klickState()?.textContent).toBe("Off · The subscription does not offer it, and the app sends nothing.");
    expect(card()?.textContent).toContain("never the person's address");
    expect(klickButton("Disconnect")).toBeUndefined();
    getClientProbe.mockResolvedValue({ settings: { enabled: true, reports: 0, lastUnix: 0 }, nodes: [], nowUnix: 0 });
    await click(card()?.querySelector(ONOFF));
    expect(updateClientProbe).toHaveBeenCalledWith({ enabled: true });
    expect(klickState()?.dataset.state).toBe("waiting");
  });

  it("shows per node what went wrong, from which operators and regions, and how fresh", async () => {
    getClientProbe.mockResolvedValue(withReports);
    await mount(settings());
    expect(klickState()?.textContent).toBe("Works · 6 reports in 7 days · the last 5 min ago");
    const rows = [...card()!.querySelectorAll("[data-testid=klick-node]")].map((r) => r.textContent);
    expect(rows).toEqual([
      "de1freeze 35 reports · 5 min agoOperators: MTS PJSC (4): freeze 3; unknown (1): okRegions: RU · Moscow (5): freeze 3",
      "nod_goneok in every report1 report · 5 min ago",
    ]);
  });

  it("disconnects after asking, and speaks Russian", async () => {
    getClientProbe.mockResolvedValue(withReports);
    disconnectClientProbe.mockResolvedValue({ settings: { enabled: false, reports: 0, lastUnix: 0 } });
    await mount(settings());
    await click(klickButton("Disconnect"));
    expect(dialog()?.textContent).toContain("every stored report is deleted");
    getClientProbe.mockResolvedValue({ settings: { enabled: false, reports: 0, lastUnix: 0 }, nodes: [], nowUnix: 0 });
    await click([...dialog()!.querySelectorAll("button")].find((b) => b.textContent === "Disconnect"));
    expect(disconnectClientProbe).toHaveBeenCalledWith({});
    expect(klickState()?.dataset.state).toBe("off");
    act(() => root?.unmount());
    host?.remove();
    act(() => setLang("ru"));
    getClientProbe.mockResolvedValue(withReports);
    await mount(settings());
    const ru = "Пользователи kl!ck";
    expect(klickState(ru)?.textContent).toBe("Работает · 6 отчётов за 7 дней · последний 5 мин назад");
    expect(card(ru)?.textContent).toContain("Операторы: MTS PJSC (4): заморозка 3; неизвестно (1): в порядке");
  });
});

// ---------------------------------------------------------------------------------------------------
// cheburcheck and bsbord: consent first, then the step-up; write-only secrets; the price before the first paid round

const section = (title: string) => [...document.querySelectorAll("section")].find((x) => x.querySelector("h3")?.textContent === title);
const stateOf = (title: string) => statusOf(section(title));
const buttonIn = (el: Element | null | undefined, label: string) => [...(el?.querySelectorAll("button") ?? [])].find((b) => b.textContent?.trim() === label);
const nowS = () => Math.floor(Date.now() / 1000);

describe("the cheburcheck card", () => {
  const ccState = () => stateOf("cheburcheck");
  const cc = () => section("cheburcheck");

  it("is off by default and says what switching it on would send, to whom, and that Test sends no address", async () => {
    await mount(settings());
    expect(ccState()?.textContent).toBe("Off · Nothing runs and nothing is sent.");
    const sw = cc()?.querySelector(ONOFF);
    expect(sw?.getAttribute("data-act")).toBe("enable");
    expect(cc()?.textContent).toContain("Node IPv4 addresses go to cheburcheck.ru, which keeps every query with the panel’s IP and User-Agent (it names Mistgate). Test sends no address.");
    expect(buttonIn(cc(), "Test")).toBeUndefined();
  });

  it("asks for consent before switching on: the address, the site keeping it with the IP and User-Agent; Cancel sends nothing", async () => {
    updateCheburcheck.mockResolvedValue({ settings: chebur({ enabled: true }) });
    await mount(settings());
    await click(cc()?.querySelector(ONOFF));
    expect(dialog()?.textContent).toContain("Switch cheburcheck on?");
    for (const l of ["sends each node’s IPv4 address to cheburcheck.ru", "keeps every query with the caller’s IP and User-Agent", "names Mistgate", "a shared Cloudflare address"])
      expect(dialog()?.textContent).toContain(l);
    await click(buttonIn(dialog(), "Cancel"));
    expect(updateCheburcheck).not.toHaveBeenCalled();
    await click(cc()?.querySelector(ONOFF));
    await click(buttonIn(dialog(), "Switch on"));
    expect(updateCheburcheck).toHaveBeenCalledWith({ enabled: true });
    expect(ccState()?.textContent).toBe("On · no run yet: the first one comes within minutes");
    // on: the public probes, their interval, the own-probe token
    expect(cc()?.querySelector("[aria-label='Use the public probes']")?.getAttribute("aria-checked")).toBe("true");
    expect(cc()?.querySelector("[aria-label='How often']")?.textContent).toContain("every 3 h");
    expect(cc()?.querySelector("input[type=password]")).not.toBeNull();
    // off asks nothing
    updateCheburcheck.mockResolvedValue({ settings: chebur() });
    await click(cc()?.querySelector(ONOFF));
    expect(updateCheburcheck).toHaveBeenLastCalledWith({ enabled: false });
    expect(dialog()).toBeNull();
  });

  it("shows the last run and what it said, switches the public probes, and tests without sending an address", async () => {
    getCheburcheck.mockResolvedValue({ settings: chebur({ enabled: true, lastRunUnix: nowS() - 2 * 3600, lastVerdict: "partial" }) });
    updateCheburcheck.mockResolvedValue({ settings: chebur({ enabled: true, publicEnabled: false, lastRunUnix: nowS() - 2 * 3600 }) });
    testCheburcheck.mockResolvedValue({ reachable: true, version: "1.4", lastUpdate: "", domainCount: 0, v4Count: 0 });
    await mount(settings());
    expect(ccState()?.textContent).toBe("Works · last run 2 h ago · said: blocked on some networks");
    await click(cc()?.querySelector("[aria-label='Use the public probes']"));
    expect(updateCheburcheck).toHaveBeenCalledWith({ publicEnabled: false });
    expect(cc()?.querySelector("[aria-label='How often']")).toBeNull(); // no public interval while they are off
    await click(buttonIn(cc(), "Test"));
    expect(testCheburcheck).toHaveBeenCalledWith({});
    expect(ccState()?.textContent).toBe("Works · the site answers; the test sent no address");
  });

  it("says what the site answered: an unknown token, address checks paused until a time, another country", async () => {
    getCheburcheck.mockResolvedValue({ settings: chebur({ enabled: true, hasToken: true, status: "token_unknown", tokenUnknown: true }) });
    await mount(settings());
    expect(ccState()?.dataset.state).toBe("status-token_unknown");
    expect(ccState()?.textContent).toBe("The site does not know the probe token · own-probe runs stopped: save a new token");
    act(() => root?.unmount());
    host?.remove();
    getCheburcheck.mockResolvedValue({ settings: chebur({ enabled: true, status: "ip_probes_off", holdUntilUnix: nowS() + 6 * 3600 }) });
    await mount(settings());
    expect(ccState()?.textContent).toMatch(/^The site paused address checks · next try /);
    act(() => root?.unmount());
    host?.remove();
    getCheburcheck.mockResolvedValue({ settings: chebur({ enabled: true, unavailable: "country" }) });
    await mount(settings());
    expect(ccState()?.textContent).toBe("Not available · only for Russia; nothing is sent");
    expect(buttonIn(cc(), "Test")).toBeUndefined();
    expect(cc()?.querySelector("input[type=password]")).toBeNull();
  });

  it("removes a stored token, sets the own probe's interval, and disconnects after asking", async () => {
    getCheburcheck.mockResolvedValue({ settings: chebur({ enabled: true, hasToken: true }) });
    updateCheburcheck.mockResolvedValue({ settings: chebur({ enabled: true }) });
    disconnectCheburcheck.mockResolvedValue({ settings: chebur() });
    await mount(settings());
    expect(cc()?.querySelector("[aria-label='Own probe, how often']")?.textContent).toContain("every 1 h");
    await click(buttonIn(cc(), "Remove"));
    expect(updateCheburcheck).toHaveBeenCalledWith({ token: "" });
    await click(buttonIn(cc(), "Disconnect"));
    expect(dialog()?.textContent).toContain("the own-probe token and every stored result are deleted");
    await click(buttonIn(dialog(), "Disconnect"));
    expect(disconnectCheburcheck).toHaveBeenCalledWith({});
    expect(ccState()?.dataset.state).toBe("off");
  });

  it("speaks Russian and Chinese", async () => {
    act(() => setLang("ru"));
    await mount(settings());
    expect(stateOf("cheburcheck")?.textContent).toBe("Выключено · Ничего не запускается и никуда не отправляется.");
    await click(cc()?.querySelector(ONOFF));
    expect(dialog()?.textContent).toContain("Включить cheburcheck?");
    expect(dialog()?.textContent).toContain("Сайт хранит каждый запрос с IP и User-Agent отправителя");
    await click(buttonIn(dialog(), "Отмена"));
    act(() => root?.unmount());
    host?.remove();
    act(() => setLang("zh"));
    await mount(settings());
    expect(cc()?.textContent).toContain("「测试」不发送任何地址。");
  });
});

describe("the bsbord card", () => {
  const bb = () => section("bsbord");
  const bbState = () => stateOf("bsbord");
  const unit = (opKey: string, operator: string, region: string, regionCode: string, dpi = "off", over: Record<string, unknown> = {}) => ({
    opKey, operator, name: "", region, regionCode, dpi, channelState: "ok", probeable: true, selected: regionCode === "krym", ...over,
  });
  const units = [
    unit("mts|msk|off", "MTS", "Москва", "msk"),
    unit("megafon|msk|on", "MegaFon", "Москва", "msk", "on"),
    unit("megafon|msk|off", "MegaFon", "Москва", "msk"),
    unit("beeline|msk|off", "Beeline", "Москва", "msk", "off", { probeable: false }),
    unit("mts|krym|off", "MTS", "Крым", "krym"),
    unit("mts|krym|on", "MTS", "Крым", "krym", "on"),
    unit("volna|krym|off", "Volna", "Крым", "krym"),
  ];
  const ready = (over: Record<string, unknown> = {}) => bsb({ hasKey: true, units: ["mts|krym|off", "volna|krym|off"], ...over });
  const preview = (over: Record<string, unknown> = {}) => ({ costCredits: 160, monthlyCredits: 4800, targetCount: 3, unitCount: 4, capReached: false, ...over });

  it("says only for Russia, without a switch, when the server says so", async () => {
    getBsbord.mockRejectedValue(new ConnectError("bsbord_country_unavailable", Code.Unavailable));
    await mount(settings());
    expect(bbState()?.textContent).toBe("Not available · only for Russia; nothing is sent");
    expect(bb()?.querySelector(ONOFF)).toBeNull();
    expect(getBsbord).toHaveBeenCalledTimes(1); // an answer, not a dropped connection: not asked again
  });

  it("waits for the key and the units before it can be switched on, and says so", async () => {
    await mount(settings());
    expect(bbState()?.textContent).toBe("Off · save the key and pick units, then switch it on");
    expect(bb()?.querySelector(ONOFF)?.hasAttribute("data-disabled")).toBe(true);
    expect(bb()?.textContent).toContain("Node IP:port go to bsbord. Each round is paid; the key is your bsbord account. Test sends no address.");
    await click(buttonIn(bb(), "Save key"));
    expect(bb()?.textContent).toContain("This does not look like a bsbord key (bsk_live_…).");
    expect(updateBsbord).not.toHaveBeenCalled();
    expect(listBsbordUnits).not.toHaveBeenCalled(); // no key, no list
  });

  it("lists the units by district, Crimea first and picked by default, the white list marked; presets add, Save sends the keys", async () => {
    getBsbord.mockResolvedValue({ settings: bsb({ hasKey: true }) });
    listBsbordUnits.mockResolvedValue({ units, nUnits: 7, nProbeable: 6 });
    updateBsbord.mockResolvedValue({ settings: bsb({ hasKey: true, units: ["megafon|msk|off", "mts|krym|off", "mts|krym|on", "mts|msk|off"] }) });
    await mount(settings());
    const picker = bb()!.querySelector(".rc-un")!;
    expect(picker.querySelector(".rc-unh .mono")?.textContent).toBe("3 picked");
    const district = (name: string) => [...picker.querySelectorAll("details.rc-ud")].find((d) => d.querySelector(".rc-udn")?.textContent === name)!;
    expect([...picker.querySelectorAll("details.rc-ud .rc-udn")].map((x) => x.textContent)).toEqual(["Крым", "Москва"]);
    const box = (opKey: string) => {
      const u = units.find((x) => x.opKey === opKey)!;
      return [...district(u.region).querySelectorAll<HTMLButtonElement>("button[role=checkbox]")].find((l) => l.textContent?.startsWith(u.operator) && (u.dpi === "on") === l.textContent.includes("white list"))!;
    };
    expect(box("mts|krym|on").textContent).toBe("MTSwhite list");
    expect(box("beeline|msk|off").disabled).toBe(true);
    expect(box("beeline|msk|off").textContent).toBe("Beelinecannot probe now");
    // one per operator in Moscow: each operator's first unit there without the white list, the one that cannot probe left out
    await click(buttonIn(district("Москва"), "One per operator"));
    await click(box("volna|krym|off"));
    expect(picker.querySelector(".rc-unh .mono")?.textContent).toBe("4 picked");
    await click(buttonIn(picker, "Save units"));
    expect(updateBsbord).toHaveBeenCalledWith({ units: { opKeys: ["megafon|msk|off", "mts|krym|off", "mts|krym|on", "mts|msk|off"] } });
    // the Crimea preset puts the Crimean units back
    await click(box("mts|krym|off"));
    await click(buttonIn(picker, "All of Crimea"));
    expect(box("mts|krym|off").getAttribute("aria-checked")).toBe("true");
    expect(box("volna|krym|off").getAttribute("aria-checked")).toBe("true");
  });

  it("keeps a monthly cap in roubles, 100 ₽ by default, and saves it in kopecks", async () => {
    getBsbord.mockResolvedValue({ settings: ready() });
    updateBsbord.mockResolvedValue({ settings: ready({ capCredits: 25050 }) });
    await mount(settings());
    const cap = bb()!.querySelector<HTMLInputElement>("input[inputmode=decimal]")!;
    expect(cap.value).toBe("100");
    expect(buttonIn(bb(), "Save cap")?.disabled).toBe(true);
    await type(cap, "0");
    expect(bb()?.textContent).toContain("The cap is from 1 to 10,000,000 ₽.");
    await type(cap, "250,5");
    await click(buttonIn(bb(), "Save cap"));
    expect(updateBsbord).toHaveBeenCalledWith({ capCredits: 25050n });
  });

  it("switches on only after the consent and the price: what goes to bsbord, that it is paid, what a round and a month cost", async () => {
    getBsbord.mockResolvedValue({ settings: ready() });
    previewBsbord.mockResolvedValue(preview());
    updateBsbord.mockResolvedValue({ settings: ready({ enabled: true }) });
    await mount(settings());
    await click(bb()?.querySelector(ONOFF));
    const d = dialog()!;
    expect(d.textContent).toContain("Switch bsbord on?");
    for (const l of ["each node’s IP address and one TCP port to bsbord", "paid from your bsbord balance, up to the monthly cap", "The key is your bsbord account"]) expect(d.textContent).toContain(l);
    expect(d.textContent).toContain("Asking the price is free, but it already sends the node addresses to bsbord.");
    // no way to switch on before the price
    expect(buttonIn(d, "Switch on")).toBeUndefined();
    expect(previewBsbord).not.toHaveBeenCalled();
    await click(buttonIn(d, "Check the price"));
    expect(previewBsbord).toHaveBeenCalledWith({});
    expect(dialog()?.querySelector("[data-testid=bsbord-price]")?.textContent).toBe("A round costs 1.60\u00a0₽: 3 nodes × 4 units · about 48\u00a0₽ a month, every 24 h");
    expect(dialog()?.textContent).not.toContain("more than the monthly cap");
    expect(updateBsbord).not.toHaveBeenCalled();
    await click(buttonIn(dialog(), "Switch on"));
    expect(updateBsbord).toHaveBeenCalledWith({ enabled: true });
    expect(bbState()?.textContent).toBe("On · no round yet: the first one comes within a minute");
    // the price stays on the card
    expect(bb()?.querySelector("[data-testid=bsbord-price]")).not.toBeNull();
  });

  it("warns before switching on when a month would pass the cap, and says why the price failed", async () => {
    getBsbord.mockResolvedValue({ settings: ready() });
    previewBsbord.mockRejectedValueOnce(new ConnectError("bsbord_no_targets", Code.FailedPrecondition)).mockResolvedValue(preview({ monthlyCredits: 48000 }));
    await mount(settings());
    await click(bb()?.querySelector(ONOFF));
    await click(buttonIn(dialog(), "Check the price"));
    expect(dialog()?.textContent).toContain("No node has an IPv4 address and a TCP port to check.");
    expect(buttonIn(dialog(), "Switch on")).toBeUndefined();
    await click(buttonIn(dialog(), "Check the price"));
    expect(dialog()?.textContent).toContain("That is more than the monthly cap of 100\u00a0₽: rounds stop for the month once the spend reaches it.");
    await click(buttonIn(dialog(), "Cancel"));
    expect(updateBsbord).not.toHaveBeenCalled();
  });

  it("shows the month's spend against the cap, and stops at the cap in words", async () => {
    const hold = nowS() + 4 * 86400;
    getBsbord.mockResolvedValue({ settings: ready({ enabled: true, spendMonth: "2026-10", spentCredits: 10000, lastStatus: "cap_reached", lastRunUnix: nowS() - 3600, holdUntilUnix: hold }) });
    await mount(settings());
    expect(bbState()?.dataset.state).toBe("status-cap_reached");
    expect(bbState()?.textContent).toMatch(/^Monthly cap reached · rounds resume next month or when you raise the cap · next try .+ · last round 1 h ago$/);
    const spend = bb()!.querySelector("[data-testid=bsbord-spend]")!;
    expect(spend.textContent).toBe("This month100\u00a0₽ of 100\u00a0₽0\u00a0₽ left");
    const meter = spend.querySelector("[role=meter]")!;
    expect(["aria-valuenow", "aria-valuemax", "aria-valuetext"].map((a) => meter.getAttribute(a))).toEqual(["10000", "10000", "100\u00a0₽ of 100\u00a0₽"]);
    expect(meter.className).toContain("warn");
  });

  it("puts every status in plain words, holds back what a round under way reserves, and shows the balance from Test", async () => {
    const words: [string, string][] = [
      ["pending", "A round is under way · bsbord can take a few minutes to answer"],
      ["no_balance", "The bsbord balance is empty · top it up at bsbord"],
      ["tier_too_low", "Your bsbord plan does not allow this · change the plan, then save any setting here"],
      ["lost", "A paid round got no answer · the panel gave up after 23 hours; its cost stays counted"],
      ["unauthorized", "bsbord refused the key · save a new key"],
      ["no_targets", "No node to check · a node needs an IPv4 address and a TCP port"],
    ];
    for (const [status, line] of words) {
      // a hold "until never" (a refused key, a plan too low) has no time to show
      getBsbord.mockResolvedValue({ settings: ready({ enabled: true, lastStatus: status, holdUntilUnix: status === "unauthorized" ? 2 ** 62 : 0, reservedCredits: status === "pending" ? 160 : 0 }) });
      await mount(settings());
      expect(bbState()?.textContent, status).toBe(line);
      act(() => root?.unmount());
      host?.remove();
    }
    getBsbord.mockResolvedValue({ settings: ready({ enabled: true, lastStatus: "pending", reservedCredits: 160, spentCredits: 2340 }) });
    testBsbord.mockResolvedValue({ reachable: true, tier: "pro", balanceCredits: 47340, bonusCredits: 5000, balanceTotal: 52340, nUnits: 400, nProbeable: 312, minIntervalSec: 60, apiVersion: "1" });
    await mount(settings());
    await click(buttonIn(bb(), "Test"));
    expect(testBsbord).toHaveBeenCalledWith({});
    expect(bbState()?.textContent).toBe("Works · balance 523.40\u00a0₽ · bonus 50\u00a0₽ · plan pro · 312 units can probe");
    expect(bb()?.querySelector("[data-testid=bsbord-spend]")?.textContent).toBe(
      "This month23.40\u00a0₽ of 100\u00a0₽75\u00a0₽ left1.60\u00a0₽ held for a round under way · balance 523.40\u00a0₽ · bonus 50\u00a0₽",
    );
  });

  it("disconnects after asking: the key and the units go, the month's spend stays", async () => {
    getBsbord.mockResolvedValue({ settings: ready({ enabled: true }) });
    disconnectBsbord.mockResolvedValue({ settings: bsb() });
    await mount(settings());
    await click(buttonIn(bb(), "Disconnect"));
    expect(dialog()?.textContent).toContain("the key and the units are deleted");
    expect(dialog()?.textContent).toContain("This month’s spend stays counted.");
    await click(buttonIn(dialog(), "Disconnect"));
    expect(disconnectBsbord).toHaveBeenCalledWith({});
    expect(bbState()?.textContent).toBe("Off · save the key and pick units, then switch it on");
  });

  it("speaks Russian and Chinese", async () => {
    act(() => setLang("ru"));
    getBsbord.mockResolvedValue({ settings: ready({ enabled: true, spentCredits: 2340, lastStatus: "cap_reached" }) });
    await mount(settings());
    expect(stateOf("bsbord")?.textContent).toBe("Месячный лимит исчерпан · круги продолжатся в следующем месяце или когда поднимешь лимит");
    expect(bb()?.querySelector("[data-testid=bsbord-spend]")?.textContent).toBe("В этом месяце23,40\u00a0₽ из 100\u00a0₽осталось 76,60\u00a0₽");
    act(() => root?.unmount());
    host?.remove();
    act(() => setLang("zh"));
    getBsbord.mockResolvedValue({ settings: ready() });
    previewBsbord.mockResolvedValue(preview());
    await mount(settings());
    await click(bb()?.querySelector(ONOFF));
    expect(dialog()?.textContent).toContain("开启 bsbord？");
    await click(buttonIn(dialog(), "查看价格"));
    expect(dialog()?.querySelector("[data-testid=bsbord-price]")?.textContent).toBe("每轮 1.60\u00a0₽：3 个节点 × 4 个单元 · 按每 24 小时计，每月约 48\u00a0₽");
  });
});

describe("the secrets of the source cards", () => {
  it("never come back into the page: the bsbord key and the cheburcheck token go up once, and the cards say only “set”", async () => {
    const key = "bsk_live_TEST0123456789abcdef";
    const token = "cheburprobe-TEST-0123456789";
    getCheburcheck.mockResolvedValue({ settings: chebur({ enabled: true }) });
    updateBsbord.mockResolvedValue({ settings: bsb({ hasKey: true }) });
    updateCheburcheck.mockResolvedValue({ settings: chebur({ enabled: true, hasToken: true }) });
    await mount(settings());
    await type(section("bsbord")!.querySelector("input[type=password]"), ` ${key} `);
    await click(buttonIn(section("bsbord"), "Save key"));
    await type(section("cheburcheck")!.querySelector("input[type=password]"), token);
    await click(buttonIn(section("cheburcheck"), "Save token"));
    expect(updateBsbord).toHaveBeenCalledWith({ key });
    expect(updateCheburcheck).toHaveBeenCalledWith({ token });
    expect([...document.querySelectorAll("[data-testid=bb-key], [data-testid=cc-token]")].map((x) => x.textContent)).toEqual(["set", "set"]);
    const page = document.body.innerHTML + [...document.querySelectorAll("input")].map((i) => i.value).join("|");
    expect(page).not.toContain(key);
    expect(page).not.toContain(token);
    expect(page).not.toContain("TEST0123456789");
  });
});

describe("the open source in the board's frame", () => {
  const buttonOf = (title: string, what: string) => section(title)?.querySelector<HTMLElement>(`[data-act=${what}]`);
  const ready = (over: Record<string, unknown> = {}) => bsb({ hasKey: true, units: ["mts|krym|off", "volna|krym|off"], ...over });

  it("has a pill in its head, its last line under the text, and the foot the state asks for: Switch on while off, Pause and Disconnect while on", async () => {
    await mount(settings());
    expect(section("Globalping")!.querySelector(".pp-sh .pv-pill")?.textContent).toBe("Off");
    expect(section("Globalping")!.querySelector(".rc-scope")?.textContent).toBe("any country");
    expect(buttonOf("Globalping", "enable")?.textContent).toBe("Switch on");
    expect(buttonOf("Globalping", "pause")).toBeNull();
    act(() => root?.unmount());
    host?.remove();
    await mount(settings({ enabled: true, hasToken: true }));
    expect(section("Globalping")!.querySelector(".pp-sh .pv-pill")?.className).toContain("busy");
    expect(buttonOf("Globalping", "pause")?.textContent).toBe("Pause");
    expect(buttonOf("Globalping", "disconnect")?.textContent).toBe("Disconnect");
    expect(buttonOf("Globalping", "enable")).toBeNull();
  });

  it("pauses without forgetting: the checks stop, the toast says so and takes it back", async () => {
    toasts = true;
    updateGlobalping.mockResolvedValue({ settings: settings({ hasToken: true }) });
    await mount(settings({ enabled: true, hasToken: true }));
    await click(buttonOf("Globalping", "pause"));
    expect(updateGlobalping).toHaveBeenLastCalledWith({ enabled: false });
    expect(disconnectGlobalping).not.toHaveBeenCalled();
    expect(text()).toContain("Globalping is off");
    updateGlobalping.mockResolvedValue({ settings: settings({ enabled: true, hasToken: true }) });
    await click([...document.querySelectorAll("button")].find((b) => b.textContent === "Undo"));
    expect(updateGlobalping).toHaveBeenLastCalledWith({ enabled: true });
  });

  it("tells a refused token as a problem of the source, with the way to mend it: the token field opens", async () => {
    testGlobalping.mockRejectedValue(new ConnectError("globalping_unauthorized", Code.FailedPrecondition));
    await mount(settings({ enabled: true, hasToken: true }));
    await click(button("Test"));
    const box = section("Globalping")!.querySelector<HTMLElement>("[data-testid=source-problem]")!;
    expect(box.className).toContain("bad");
    // the board's title says what is wrong in a few words; the state's line under the head has the panel's own
    expect(box.querySelector("b")?.textContent).toBe("Globalping did not accept the token");
    expect(section("Globalping")!.querySelector(".rc-last")?.textContent).toContain("Globalping refused the token. Paste a new one or disconnect.");
    expect(box.textContent).toContain("In-country checks are stopped. Replace the token and the rounds resume by themselves.");
    expect(section("Globalping")!.querySelector("input[type=password]")).toBeNull();
    await click([...box.querySelectorAll("button")].find((b) => b.textContent === "Replace the token"));
    expect(section("Globalping")!.querySelector("input[type=password]")).not.toBeNull();
    // the list says it too, in the pill
    expect(tab("Globalping")?.querySelector(".pv-pill")?.className).toContain("bad");
    expect(tab("Globalping")?.textContent).toContain("Error");
  });

  it("says the hourly limit and the spent month as problems, each with what it means", async () => {
    const at = Math.floor(Date.now() / 1000) - 240;
    getChecks.mockResolvedValue({
      nowUnix: at, intervalS: 300, columns: [], rows: [],
      countryChecks: [{ nodeId: "nod_1", country: "RU", verdict: CountryVerdict.UNKNOWN, atUnix: at, probes: [], reason: "rate_limited", eyeball: true, confidence: "", listedBy: [], cdnProvider: "", cdnRegion: "" }],
    });
    getBsbord.mockResolvedValue({ settings: ready({ enabled: true, spentCredits: 10000, lastStatus: "cap_reached" }) });
    await mount(settings({ enabled: true, hasToken: true }));
    expect(section("Globalping")!.querySelector("[data-testid=source-problem]")?.className).toContain("part");
    expect(section("Globalping")!.querySelector("[data-testid=source-problem] b")?.textContent).toBe("The hourly test limit is used up");
    expect(tab("Globalping")?.querySelector(".pv-pill")?.textContent).toBe("Limit");
    expect(section("Globalping")!.querySelector("[data-testid=source-problem]")?.textContent).toContain("The next round goes when the limit renews.");
    expect(section("bsbord")!.querySelector("[data-testid=source-problem] b")?.textContent).toBe("Spending has reached the limit");
    expect(tab("bsbord")?.querySelector(".pv-pill")?.textContent).toBe("Stopped");
    expect(section("bsbord")!.querySelector("[data-testid=source-problem]")?.textContent).toContain("Rounds are stopped until the end of the month. Raise the limit to continue sooner.");
    expect(section("bsbord")!.querySelector(".rc-bud .rw-pg")?.className).toContain("warn");
  });

  it("says the probe node is not in touch, and leads to it", async () => {
    getTspuProbe.mockResolvedValue({ settings: tspu({ enabled: true, probeNodeId: "nod_probe", nodes: [{ id: "nod_probe", name: "msk1", online: false, declares: true, countryCode: "RU" }] }) });
    await mount(settings());
    const box = section("TSPU probe")!.querySelector<HTMLElement>("[data-testid=source-problem]")!;
    expect(box.querySelector("b")?.textContent).toBe("The probe node msk1 is not in touch");
    expect(tab("TSPU probe")?.querySelector(".pv-pill")?.textContent).toBe("No link");
    expect(box.textContent).toContain("The probe starts by itself when the node is back.");
    expect(section("TSPU probe")!.querySelector(".rc-last")?.textContent).toBe("the probe node msk1 is not in touch");
    expect(box.querySelector("a")?.textContent).toBe("Open the node");
    expect(box.querySelector("a")?.getAttribute("data-id")).toBe("nod_probe");
  });
});

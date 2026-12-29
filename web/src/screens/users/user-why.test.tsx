import { readFileSync } from "node:fs";
import { create } from "@bufbuild/protobuf";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { AlertKind, AlertSeverity, ListAlertsResponseSchema } from "@/gen/mistgate/admin/v1/health_pb";
import { LinkDeviceLimit } from "@/gen/mistgate/admin/v1/subscription_pb";
import { NodeCardSchema } from "@/gen/mistgate/admin/v1/fleet_pb";
import { GetUserCauseResponseSchema, GetUserResponseSchema } from "@/gen/mistgate/admin/v1/user_pb";
import { setLang, type Lang } from "@/i18n";
import { hideForTest, hideMessage } from "@/lib/private";
import { plain } from "@/lib/plain";
import { kindOf } from "@/lib/private-fields";
import { detailOf } from "../dev-kit-user";
import { whyScenes } from "../dev-kit-why-scenes";
import { detailN, type DetailN } from "./model";
import { UserDetail } from "./user-detail";
import { WhyView } from "./user-why";
import { causeWords, type Cause, type Gap, type Item } from "./user-why-words";

const getUserCause = vi.fn();
const listAlerts = vi.fn();
const settings = vi.fn();
const me = vi.fn();
const navigate = vi.fn();
vi.mock("@/lib/api", () => ({
  basepath: "/",
  auth: { me: () => me() },
  users: { getUserCause: (...a: unknown[]) => getUserCause(...a) },
  health: { listAlerts: () => listAlerts(), getChecks: () => Promise.resolve({ countryChecks: [] }) },
  userNotify: {}, devices: {}, instance: {}, groups: {}, profiles: {}, dns: {}, subscriptions: { getSubscriptionSettings: () => settings() }, subMirror: {}, clientApi: {}, nodes: {}, ops: {},
}));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, params, search, className }: { children?: ReactNode; to: string; params?: object; search?: object; className?: string }) => (
    <a href={to} data-to={JSON.stringify({ to, params, search })} className={className}>
      {children}
    </a>
  ),
  useBlocker: () => ({ status: "idle" }),
  useSearch: () => ({}),
  useParams: () => ({}),
  useNavigate: () => navigate,
}));

const NOW = Math.floor(Date.now() / 1000);
const node = (name: string, over: object = {}) => ({ nodeId: `nod_${name}`, nodeName: name, sinceUnix: 0, country: "", ...over });
const item = (code: string, nodes: Item["nodes"] = [], over: Partial<Item> = {}): Item => ({ code, nodes, nodesTotal: nodes.length, deviceIds: [], count: 0, value: 0, ...over });
const gap = (what: string, reason: string, name = ""): Gap => ({ what, reason, nodeId: name && `nod_${name}`, nodeName: name });
const answer = (over: Partial<Cause> = {}): Cause => ({ cause: undefined, certain: false, because: [], also: [], notChecked: [], noCause: over.cause ? "" : "no_sign", nowUnix: NOW, ...over });
const alert = (over: object = {}) => ({
  id: "alt_1", severity: AlertSeverity.WARNING, kind: AlertKind.USER_CONNECTION, nodeId: "", nodeName: "", subject: "dev_ph", titleKey: "health.alert.user_connection.title", whyKey: "health.alert.user_connection.why.stale_key",
  params: { user_name: "alice", user_id: "usr_alice" }, firstSeenUnix: NOW - 7200, openedUnix: NOW - 3600, lastSeenUnix: NOW, resolvedAtUnix: 0, resolution: "", mutedUntilUnix: 0, actions: [], ...over,
});
const alertTitle = "Someone may not be able to connect";

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});
let root: Root | null = null;
let host: HTMLDivElement;
beforeEach(() => {
  setLang("en");
  listAlerts.mockResolvedValue({ nowUnix: NOW, active: [], history: [] });
  settings.mockResolvedValue({ settings: { linkDeviceLimit: LinkDeviceLimit.ENFORCE }, serverNames: [] });
});
const clear = () => {
  act(() => root?.unmount());
  host?.remove();
  root = null;
};
afterEach(() => {
  clear();
  hideForTest(false);
  for (const m of [getUserCause, listAlerts, settings, me, navigate]) m.mockReset();
  setLang("en");
});
const settle = async () => {
  for (let i = 0; i < 6; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
};
async function draw(ui: ReactNode, role = Role.OWNER, edition = "") {
  me.mockResolvedValue({ admin: { id: "adm_1", role }, edition });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>{ui}</ToastProvider>
      </QueryClientProvider>,
    ),
  );
  await settle();
}
/** The person's page on its Overview: the state of dev-kit-user.tsx names who it is about. */
const page = (state = "ok", role = Role.OWNER) => draw(<UserDetail data={detailOf(state)} scene={{ tab: "overview" }} />, role);
/** The card alone on an answer. */
const card = (state: Cause, { role = Role.OWNER, data = detailOf("ok"), edition = "", alerts = [], onTab = () => {} }: { role?: Role; data?: DetailN; edition?: string; alerts?: object[]; onTab?: (tab: string) => void } = {}) =>
  draw(<WhyView state={state} alerts={alerts as never} data={data} onTab={onTab} onCheck={() => {}} />, role, edition);
const why = () => host.querySelector<HTMLElement>("[data-testid=why]");
const text = () => why()?.textContent ?? "";
const opened = () => !!why()?.querySelector("h3");
const buttons = () => [...why()!.querySelectorAll<HTMLElement>("button, a")].map((b) => b.getAttribute("aria-label") ?? b.textContent);
const lines = (kind: string) => [...host.querySelectorAll(`.wy-l.${kind} li`)].map((li) => li.firstChild!.textContent);
const press = async (label: string) => {
  const b = [...host.querySelectorAll<HTMLElement>("button")].find((x) => (x.getAttribute("aria-label") ?? x.textContent) === label);
  expect(b, label).toBeTruthy();
  await act(async () => b!.click());
};

describe("why it does not work: when the card opens", () => {
  it("is one quiet line until the answer and when there is nothing to say", async () => {
    let done: (c: Cause) => void = () => {};
    getUserCause.mockReturnValue(new Promise<Cause>((r) => (done = r)));
    await page();
    expect(text()).toBe("Says it doesn’t work?Check");
    await act(async () => done(answer()));
    await settle();
    expect(text()).toBe("Says it doesn’t work?Check");
    expect(getUserCause).toHaveBeenCalledTimes(1);
  });

  it("opens by itself with a cause, and asks no second time when the window is focused", async () => {
    getUserCause.mockResolvedValue(answer({ cause: item("node_down", [node("de1")]) }));
    await page();
    expect(text()).toContain("Node de1 isn’t responding");
    await act(async () => void window.dispatchEvent(new Event("visibilitychange")));
    await settle();
    expect(getUserCause).toHaveBeenCalledTimes(1);
  });

  it("opens with an open alert about the person, first in the list and explained; nobody else's and no node's", async () => {
    listAlerts.mockResolvedValue({ nowUnix: NOW, history: [], active: [
      alert({ id: "alt_i", severity: AlertSeverity.INFO, kind: AlertKind.TORRENT, titleKey: "health.alert.torrent.title", whyKey: "health.alert.torrent.why", params: { user_name: "alice", user_id: "usr_alice", nodes: "de1", count: "3", evidence: "dht_query", ports: "6881" } }),
      alert(),
      alert({ id: "alt_o", params: { user_name: "Other", user_id: "usr_2" } }),
      alert({ id: "alt_n", kind: AlertKind.USERS_IMPACTED, nodeId: "nod_de1", nodeName: "de1", params: {}, titleKey: "health.alert.users_impacted.title", whyKey: "" }),
    ] });
    getUserCause.mockResolvedValue(answer({ also: [item("node_problem", [node("fi1")])] }));
    await page();
    expect(lines("al")).toEqual([alertTitle, "Torrent attempts", "Node fi1 has a problem"]);
    expect(text()).toContain("AmneziaWG key is older than the last profile change");
    expect(text()).toContain("alice is trying to use torrents on de1");
    expect(text()).not.toContain("Other");
  });

  it("keeps the alerts when the question fails, with a way to ask again; a failure alone stays quiet", async () => {
    getUserCause.mockRejectedValue(new Error("down"));
    await page();
    expect(text()).toBe("Says it doesn’t work?Check");
    clear();
    listAlerts.mockResolvedValue({ nowUnix: NOW, history: [], active: [alert()] });
    await page();
    expect(text()).toContain("Couldn’t check");
    expect(lines("al")).toEqual([alertTitle]);
    getUserCause.mockResolvedValue(answer({ cause: item("node_down", [node("de1")]) }));
    await press("Try again");
    await settle();
    expect(text()).toContain("Node de1 isn’t responding");
    expect(lines("al")).toEqual([alertTitle]);
  });

  it("shows an open alert before the answer, and while a check runs", async () => {
    listAlerts.mockResolvedValue({ nowUnix: NOW, history: [], active: [alert()] });
    let done: (c: Cause) => void = () => {};
    getUserCause.mockReturnValue(new Promise<Cause>((r) => (done = r)));
    await page();
    expect(why()!.getAttribute("aria-busy")).toBe("true");
    expect(lines("al")).toEqual([alertTitle]);
    expect(text()).not.toContain("Couldn’t check");
    await act(async () => done(answer()));
    await settle();
    expect(why()!.getAttribute("aria-busy")).toBe("false");
    getUserCause.mockReturnValue(new Promise(() => {}));
    await press("Check again");
    expect(lines("al")).toEqual([alertTitle]);
  });

  it("says that an idle device may not connect only where the limit refuses", async () => {
    const idle = () => lines("al").filter((x) => x!.includes("hasn’t connected for a long time"));
    getUserCause.mockResolvedValue(answer({ cause: item("node_down", [node("de1")]), also: [item("device_idle", [], { deviceIds: ["dev_px"] }), item("node_problem", [node("fi1")])] }));
    for (const [limit, n] of [[LinkDeviceLimit.ENFORCE, 1], [LinkDeviceLimit.STRICT, 1], [LinkDeviceLimit.TRACK, 0], [LinkDeviceLimit.UNSPECIFIED, 0]] as const) {
      settings.mockResolvedValue({ settings: { linkDeviceLimit: limit }, serverNames: [] });
      await page();
      expect(idle(), LinkDeviceLimit[limit]).toHaveLength(n);
      expect(lines("al")).toContain("Node fi1 has a problem");
      clear();
    }
  });

  it("shows no older answer while a new one is on its way, nor when that fails", async () => {
    getUserCause.mockResolvedValue(answer({ cause: item("node_down", [node("de1")]) }));
    await page();
    let fail = () => {};
    getUserCause.mockReturnValue(new Promise((_, no) => (fail = () => no(new Error("down")))));
    await press("Check again");
    expect(why()!.getAttribute("aria-busy")).toBe("true");
    expect(why()!.querySelector(".wy-c.load")).toBeTruthy();
    expect(text()).toBe("Why it doesn’t work");
    expect(document.activeElement).toBe(why()!.querySelector("h3"));
    await act(async () => fail());
    await settle();
    expect(why()!.getAttribute("aria-busy")).toBe("false");
    expect(text()).toBe("Why it doesn’t workCouldn’t checkTry again");
  });
});

describe("why it does not work: next to the banner", () => {
  it.each([["off", "disabled"], ["exp", "expired"], ["over", "over_quota"]])("%s: the banner names the cause and goes on, no card is drawn", async (state, code) => {
    getUserCause.mockResolvedValue(answer({ cause: item(code), certain: true, because: ["keys_paused"] }));
    listAlerts.mockResolvedValue({ nowUnix: NOW, history: [], active: [alert()] });
    await page(state);
    expect(why()).toBeNull();
    expect(host.querySelector(".up-ban .wy-l.so")!.textContent).toBe("Because of thisKeys are paused");
    expect(lines("al")).toEqual([alertTitle]); // the person's alerts have no card of their own then
  });

  it("the banner goes on only on the Overview", async () => {
    getUserCause.mockResolvedValue(answer({ cause: item("disabled"), certain: true, because: ["keys_paused"] }));
    await draw(<UserDetail data={detailOf("off")} scene={{ tab: "settings" }} />);
    expect(host.querySelector(".up-ban")).toBeTruthy();
    expect(host.querySelector(".wy-bn")).toBeNull();
  });

  it("every place taken: the banner says it, so neither that cause nor its alert opens the card; asked, it answers", async () => {
    getUserCause.mockResolvedValue(answer({ cause: item("device_limit_reached") }));
    listAlerts.mockResolvedValue({ nowUnix: NOW, history: [], active: [alert({ kind: AlertKind.DEVICE_LIMIT })] });
    await page("full");
    expect(opened()).toBe(false);
    await press("Check");
    await settle();
    expect(text()).toContain("This looks like the cause");
    clear();
    getUserCause.mockResolvedValue(answer({ cause: item("node_down", [node("de1")]) }));
    await page("full");
    expect(opened()).toBe(true);
  });

  it("never connected: quiet under the banner; asked, it says that nothing came and has one button", async () => {
    getUserCause.mockResolvedValue(answer({ noCause: "never_connected" }));
    await page("new");
    expect(opened()).toBe(false);
    await press("Check");
    await settle();
    expect(text()).toContain("No attempt reached the nodes in 24 hours");
    expect(buttons()).toEqual(["Check again"]);
  });
});

describe("why it does not work: the answer in words", () => {
  it("is the cause in red only when the panel is certain, else it looks like one, in amber", async () => {
    await card(answer({ cause: item("node_unreachable", [node("de1")]), certain: true }));
    expect(why()!.querySelector(".wy-c.crit .l")?.textContent).toBe("Cause");
    clear();
    await card(answer({ cause: item("node_unreachable", [node("de1")]) }));
    expect(why()!.querySelector(".wy-c.warn .l")?.textContent).toBe("This looks like the cause");
    expect(why()!.querySelector(".wy-c.crit")).toBeNull();
  });

  it("has words for every code the panel can send", () => {
    const go = ["why.go", "cause.go"].map((f) => readFileSync(`${process.cwd()}/../internal/panel/cause/${f}`, "utf8")).join("\n");
    const list = (name: string) => [...new RegExp(`\\b${name}\\s*=\\s*\\[\\]string\\{([^}]*)\\}`).exec(go)![1]!.matchAll(/"([a-z0-9_]+)"/g)].map((m) => m[1]!);
    const causes = [...list("certainCodes"), ...list("likelyCodes")];
    expect(causes.length).toBeGreaterThan(15);
    for (const code of causes) expect(causeWords[code]?.say, code).toBeTypeOf("function");
    // what else can be an item: the findings, but for the three that why.go turns into no_cause and not_checked, and what it puts itself
    const found = list("Order").filter((code) => !["never_connected", "no_attempts_in_window", "no_counters"].includes(code));
    const put = [...go.matchAll(/\bput\("([a-z0-9_]+)"/g)].map((m) => m[1]!);
    expect(put).toContain("device_idle");
    for (const code of [...found, ...put]) expect(causeWords[code], code).toBeDefined();
  });

  it.each(["en", "ru", "zh", "fa", "tr"] as Lang[])("draws every state in %s with no bare key, code or empty name", async (lang) => {
    setLang(lang);
    await draw(
      Object.entries(whyScenes).map(([id, s]) => (
        <div key={id} data-id={id}>
          <WhyView state={s.state} alerts={s.alerts ?? []} data={detailOf(s.base ?? "ok")} onTab={() => {}} onCheck={() => {}} />
        </div>
      )),
    );
    for (const el of host.querySelectorAll<HTMLElement>("[data-id]")) expect(el.textContent, el.dataset.id).not.toMatch(/undefined|NaN|[{}]|\bup\.|some_new|[a-z]+_[a-z]+|nod_|dev_/);
  });

  it("never shows a code it does not know: no cause in sight, and the line is left out", async () => {
    await card(answer({ cause: item("new_code", [node("de1")]), certain: true, because: ["new_because"], also: [item("new_also", [node("de1")]), item("toString")], notChecked: [gap("new_source", "stale", "de1"), gap("checks", "new_reason", "de1"), gap("counters", "new_reason", "fi1")] }));
    expect(why()!.querySelector(".wy-c.none b")!.textContent).toBe("No cause in sight");
    expect(text()).not.toMatch(/new_|toString/);
    expect(lines("so")).toEqual([]);
    expect(lines("al")).toEqual([]);
    expect(lines("ms")).toEqual(["Checks of de1: no result"]);
    clear();
    await card(answer({ noCause: "new_reason" }));
    expect(why()!.querySelector(".wy-c")!.textContent).toBe("No cause in sight");
  });

  it("leaves out a device the page does not know rather than show its id", async () => {
    await card(answer({ also: [item("device_idle", [], { deviceIds: ["dev_gone", "dev_px"] })] }));
    expect(lines("al")).toEqual(["“Pixel 8” hasn’t connected for a long time and all places are taken. It may not connect"]);
  });

  it("folds what else was seen after three lines", async () => {
    await card(answer({ also: ["a1", "b1", "c1", "d1", "e1"].map((n) => item("node_problem", [node(n)])) }));
    expect(lines("al")).toHaveLength(3);
    await press("Show 2 more");
    expect(lines("al")).toHaveLength(5);
    expect(document.activeElement!.textContent).toBe("Node d1 has a problem");
  });

  it("counts in the right form", async () => {
    setLang("ru");
    for (const [n, words] of [[1, "За сутки: 1 раз"], [2, "За сутки: 2 раза"], [5, "За сутки: 5 раз"]] as const) {
      await card(answer({ cause: item("freezes", [node("de1")], { count: n }), also: [item("rejects_auth", [node("nl1")], { count: n })] }));
      expect(why()!.querySelector(".wy-c p")!.textContent).toBe(words);
      expect(lines("al")[0]).toBe(`nl1 отклоняла ключ: ${words.slice(10)} за сутки`);
      clear();
    }
  });

  it("says the loss in percent, the nodes by number and by name", async () => {
    for (const [value, words] of [[40, "4%"], [87, "8.7%"], [234, "23%"]] as const) {
      await card(answer({ cause: item("high_loss", [node("de1")], { value }) }));
      expect(text()).toContain(`Poor connection: ${words} loss`);
      clear();
    }
    const three = ["de1", "fi1", "nl1"].map((n) => node(n));
    await card(answer({ cause: item("node_down", three, { nodesTotal: 5 }) }));
    expect(text()).toContain("3 of 5 nodes aren’t responding");
    expect(text()).toContain("de1, fi1 and 1 more. Ask them");
    clear();
    await card(answer({ cause: item("node_down", three) }));
    expect(text()).toContain("None of the person’s nodes is responding");
    clear();
    await card(answer({ cause: item("node_unreachable", three, { nodesTotal: 5 }) }));
    expect(text()).toContain("Can’t connect to 3 of 5 nodes");
    clear();
    await card(answer({ cause: item("node_unreachable", three) }));
    expect(text()).toContain("Can’t connect to any of the person’s nodes");
  });

  it("sends to another server only a person who has one, and says since when only if it is known", async () => {
    const down = (sinceUnix: number, nodesTotal: number) => card(answer({ cause: item("node_down", [node("de1", { sinceUnix })], { nodesTotal }) }));
    await down(NOW - 60, 1);
    expect(text()).toMatch(/Offline since .+\. The panel can’t check right now whether VPN works on it/);
    clear();
    await down(NOW - 60, 2);
    expect(text()).toMatch(/Offline since .+\. Ask them to pick another server/);
    clear();
    await down(0, 2);
    expect(text()).toContain("Offline. Ask them to pick another server");
  });
});

describe("why it does not work: what an admin is offered", () => {
  const offer = async (cause: Cause, role: Role, data?: DetailN, edition?: string) => {
    await card(cause, { role, data, edition });
    const b = buttons().filter((x) => x !== "Check again");
    clear();
    return b;
  };
  it("a read-only admin gets no action, only the check", async () => {
    for (const code of Object.keys(causeWords)) {
      const data = detailOf("logs");
      expect(await offer(answer({ cause: item(code, [node("de1", { country: "RU" })]) }), Role.READONLY, data), code).toEqual([]);
    }
    expect(await offer(answer(), Role.READONLY, detailOf("logs"))).toEqual([]);
    await card(answer({ noCause: "no_attempts" }), { role: Role.READONLY });
    expect(buttons()).toEqual(["Check again"]);
  });

  it("a helper gets what they may do: not the profiles, not the logs", async () => {
    const cause = (code: string) => answer({ cause: item(code, [node("de1", { country: "RU" })]) });
    for (const code of ["nothing_deployed", "tcp_freeze_16k"]) {
      expect(await offer(cause(code), Role.HELPER), code).toEqual([]);
      expect(await offer(cause(code), Role.OWNER), code).toEqual(["Open profiles"]);
    }
    expect(await offer(cause("node_blocked_in_country"), Role.HELPER)).toEqual(["Choose other nodes"]);
    expect(await offer(cause("no_profiles"), Role.HELPER)).toEqual(["Open the group"]);
    expect(await offer(answer(), Role.HELPER, detailOf("logs"))).toEqual([]);
    await card(answer({ notChecked: [gap("counters", "agent_old", "de1")] }), { role: Role.HELPER, data: detailOf("logs") });
    expect(text()).toContain("Ask which site or app doesn’t open");
    expect(lines("ms")).toEqual(["Counters on de1: the agent is old"]);
  });

  it("the owner is sent to the logs only with an app of ours on an edition that has them", async () => {
    expect(await offer(answer(), Role.OWNER, detailOf("logs"))).toEqual(["Open logs"]);
    expect(await offer(answer(), Role.OWNER)).toEqual([]);
    expect(await offer(answer(), Role.OWNER, detailOf("logs"), "edge")).toEqual([]);
    const onTab = vi.fn();
    await card(answer(), { data: detailOf("logs"), onTab });
    await press("Open logs");
    expect(onTab).toHaveBeenCalledWith("logs");
  });

  it("opens the node, or the list when there are several", async () => {
    await card(answer({ cause: item("node_down", [node("de1")]) }));
    expect(why()!.querySelector("a")!.dataset.to).toBe(JSON.stringify({ to: "/nodes/$id", params: { id: "nod_de1" } }));
    clear();
    await card(answer({ cause: item("node_down", [node("de1"), node("fi1")]) }));
    expect(why()!.querySelector("a")!.dataset.to).toBe(JSON.stringify({ to: "/nodes" }));
  });
});

describe("why it does not work: no cause in sight", () => {
  const works = "Access is open, nodes work, connections go through. ";
  const ask = "Ask which site or app doesn’t open";
  const line = () => why()!.querySelector(".wy-c p")!.textContent;
  it("says that all works only when there is no alert, nothing noticed and nothing unchecked", async () => {
    await card(answer());
    expect(line()).toBe(works + ask);
    clear();
    await card(answer(), { data: detailOf("logs") });
    expect(line()).toBe(`${works}Ask for a report from the app`);
  });
  it.each<[string, Partial<Cause>, object[]]>([
    ["an open alert", {}, [alert()]],
    ["something noticed", { also: [item("rejects_auth", [node("nl1")], { count: 2 })] }, []],
    ["something not checked", { notChecked: [gap("checks", "client_unsupported", "nl1")] }, []],
    ["something not checked that has no words here", { notChecked: [gap("some_new_source", "some_new_reason", "nl1")] }, []],
  ])("with %s it only asks", async (_, over, alerts) => {
    await card(answer(over), { alerts });
    expect(text()).toContain("No cause in sight");
    expect(line()).toBe(ask);
    clear();
    await card(answer(over), { alerts, data: detailOf("logs") });
    expect(line()).toBe("Ask for a report from the app");
    expect(buttons()).toContain("Open logs");
  });
  it("names the one node whose status is not known, and speaks of all only when it means all", async () => {
    await card(answer({ noCause: "incomplete", notChecked: [gap("node_status", "unavailable", "fi1")] }));
    expect(lines("ms")).toEqual(["Status of fi1: couldn’t get it"]);
    clear();
    await card(answer({ noCause: "incomplete", notChecked: [{ ...gap("node_status", "unavailable", "fi1"), nodeName: "" }] }));
    expect(text()).not.toContain("tatus");
    clear();
    await card(answer({ noCause: "incomplete", notChecked: [gap("node_status", "unavailable")] }));
    expect(lines("ms")).toEqual(["Node status: couldn’t get it"]);
  });
});

describe("why it does not work: with personal data hidden", () => {
  // a card for each cause, with every other line there can be, all its phrases apart; the names go the way of the panel's answers
  const cities = { "frankfurt-one": "DE", "helsinki-two": "FI", "amsterdam-three": "NL" };
  const codes = Object.keys(causeWords).filter((c) => causeWords[c]!.say);
  const phrases = async (hide: boolean, countries = true) => {
    hideForTest(hide);
    if (hide && countries) for (const [name, countryCode] of Object.entries(cities)) hideMessage(NodeCardSchema, create(NodeCardSchema, { name, countryCode }) as never);
    const through = (d: typeof GetUserCauseResponseSchema | typeof ListAlertsResponseSchema, m: object) => {
      if (hide) hideMessage(d, m as never);
      return plain(m);
    };
    const nodes = Object.keys(cities).map((n, i) => ({ nodeId: `nod_${i + 1}`, nodeName: n, country: "RU", sinceUnix: BigInt(NOW - 7200) }));
    const gaps = [["counters", "node_offline"], ["counters", "agent_old"], ["node_status", "unavailable"], ["country", "stale"], ...["node_offline", "stale", "confirming", "not_yet", "other"].map((r) => ["checks", r])];
    const answers = codes.map((code) =>
      through(GetUserCauseResponseSchema, create(GetUserCauseResponseSchema, {
        cause: { code, nodes: ["node_down", "node_unreachable"].includes(code) ? nodes : nodes.slice(0, 1), nodesTotal: 4, count: 2, value: 412 }, nowUnix: BigInt(NOW), also: Object.keys(causeWords).map((x) => ({ code: x, nodes: nodes.slice(1, 2), nodesTotal: 3, count: 2, value: 412 })),
        notChecked: gaps.map(([what, reason]) => ({ what, reason, nodeId: "nod_3", nodeName: "amsterdam-three" })),
      })) as Cause,
    );
    const torrent = { id: "alt_2", kind: AlertKind.TORRENT, titleKey: "health.alert.torrent.title", whyKey: "health.alert.torrent.why", params: { user_name: "alice", user_id: "usr_alice", nodes: "frankfurt-one, helsinki-two", count: "3", evidence: "dht_query", ports: "6881" } };
    const { active } = through(ListAlertsResponseSchema, create(ListAlertsResponseSchema, { active: [torrent] })) as { active: never[] };
    await draw(<>{answers.map((a, i) => <WhyView key={codes[i]} state={a} alerts={active} data={detailOf("ok")} onTab={() => {}} onCheck={() => {}} />)}</>);
    await act(async () => host.querySelectorAll<HTMLElement>(".wy-more").forEach((b) => b.click()));
    if (hide) expect(host.innerHTML).not.toMatch(/frankfurt|helsinki|amsterdam/);
    const out = [...host.querySelectorAll(".wy-c b, .wy-c p, .wy-l li > p, .wy-l li")].map((e) => (e.tagName === "LI" ? e.firstChild : e)!.textContent!.replace(/[\u2060-\u2064]/g, "").replaceAll("\u00a0", " "));
    clear();
    return out;
  };

  it.each<Lang>(["en", "ru", "zh", "fa", "tr"])("names a node shortly inside a phrase, and says what it says without hiding: %s", async (lang) => {
    setLang(lang);
    const person = { en: "Person 1", ru: "Человек 1", zh: "用户 1", fa: "کاربر 1", tr: "Kişi 1" }[lang as "en"];
    const open = await phrases(false);
    expect(open.length).toBeGreaterThan(20 * codes.length);
    const short = open.map((s) => Object.entries(cities).reduce((x, [name, cc]) => x.replaceAll(name, `${cc} 1`), s).replaceAll("alice", person));
    expect(await phrases(true)).toEqual(short);
  });

  it.each<Lang>(["en", "ru", "zh", "fa", "tr"])("does not say the word twice in a row for a node of no known country either: %s", async (lang) => {
    setLang(lang);
    const word = "(?:node|нод|节点|نود|düğüm)\\p{L}*";
    const all = (await phrases(true, false)).map((s) => s.replace(/[\u2066-\u2069]/g, ""));
    for (const s of all) expect(s).not.toMatch(new RegExp(`${word}(?: \\d+)? ${word}`, "iu"));
    // a bare number stands only beside the word: in a phrase without it the name is whole
    const whole = { en: "Node 2 isn’t responding", ru: "Нода 2 не отвечает", zh: "节点 2 没有响应", fa: "نود 2 پاسخ نمی‌دهد", tr: "Düğüm 2 yanıt vermiyor" };
    expect(all).toContain(whole[lang as "en"]);
  });

  it("shows no name of a node, a device or a group", async () => {
    hideForTest(true);
    const cause = (code: string, name: string) =>
      create(GetUserCauseResponseSchema, { cause: { code, nodes: [{ nodeId: "nod_1", nodeName: name }], nodesTotal: 1 }, nowUnix: BigInt(NOW), also: [{ code: "node_problem", nodes: [{ nodeId: "nod_2", nodeName: "helsinki-two" }] }, { code: "device_idle", deviceIds: ["dev_1"] }, { code: "device_blocked" }], notChecked: [{ what: "checks", reason: "stale", nodeId: "nod_1", nodeName: name }] });
    const person = create(GetUserResponseSchema, { user: { id: "usr_1", name: "alice", groupId: "grp_1", groupName: "the-smiths" }, devices: [{ id: "dev_1", kind: 1, model: "Bedroom laptop" }], blockedDevices: [{ id: "dev_2", model: "Kitchen tablet" }] });
    hideMessage(GetUserResponseSchema, person as never);
    for (const code of ["node_down", "no_profiles"]) {
      const c = cause(code, "frankfurt-one");
      hideMessage(GetUserCauseResponseSchema, c as never);
      await card(plain(c) as Cause, { data: detailN(person) });
      expect(text()).not.toMatch(/frankfurt|helsinki|smiths|Bedroom|Kitchen/);
      expect(lines("al")).toHaveLength(3);
      clear();
    }
  });

  it("hides a field that is new to this page", () => {
    for (const type of ["CauseItem", "CauseNode", "CauseGap", "GetUserCauseResponse"]) expect(kindOf(`mistgate.admin.v1.${type}`, "ownerNote"), type).toBe("text");
  });
});

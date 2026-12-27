import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { StepUpCancelled } from "@/components/step-up";
import { ToastProvider } from "@/components/ui/toast";
import { setLang } from "@/i18n";
import { en } from "@/i18n/en";
import { routerLoginBlocks } from "@/lib/errors";
import { RouterLogin } from "./router-login";

// The card of the remote sign-in on the page of a router: one state at a time, and a link that stands there only while it is known to be good.

const api = vi.hoisted(() => ({ getRouterLogin: vi.fn(), openRouterLogin: vi.fn(), closeRouterLogin: vi.fn() }));
const stepUp = vi.hoisted(() => ({ ask: vi.fn<(what?: string) => Promise<void>>() }));
vi.mock("@/lib/api", async (orig) => ({ ...(await orig<object>()), routerGate: api, routers: { getRouter: async () => ({ commands: [] }) } }));
vi.mock("@/components/step-up", async (orig) => ({
  ...(await orig<object>()),
  useStepUp: () => async (call: () => Promise<unknown>, what?: string) => {
    await stepUp.ask(what);
    return call();
  },
}));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, params }: { children?: ReactNode; to: string; params?: object }) => (
    <a href={to} data-params={JSON.stringify(params)}>
      {children}
    </a>
  ),
  useNavigate: () => vi.fn(),
}));

const NOON = new Date(2026, 11, 27, 14, 24);
const now = Math.floor(NOON.getTime() / 1000);
const LINK = "https://k3v9q0x7.r.example.com/e/secret-part";
const RECORD = 'r.example.com. CAA 0 issue "letsencrypt.org"';
const EXTRA = ['issue "ca.example.net"', 'issuewild "<b>x</b>"'];

const login = (state: string, over: object = {}) => ({ id: "rln_1", state, code: "", createdUnix: now - 100, readyUnix: 0, closedUnix: 0, url: "", caaPresent: true, ...over });
const ready = (over: object = {}) => login("ready", { readyUnix: now - 40, url: LINK, ...over });
const closed = (code: string, over: object = {}) => login("closed", { code, readyUnix: now - 900, closedUnix: now - 60, ...over });
/** What the panel answers from now on: a sign-in, or what stands in the way of one. */
const answer = (l?: { state: string }, blocked: string[] = []) =>
  api.getRouterLogin.mockImplementation(async () => ({
    blocked: l && l.state !== "closed" ? ["open"] : blocked,
    login: l,
    caaRecord: blocked.includes("needs_caa") ? RECORD : "",
    caaExtra: blocked.includes("caa_extra") ? EXTRA : [],
  }));
const down = () => api.getRouterLogin.mockImplementation(() => Promise.reject(new ConnectError("no", Code.Unavailable)));

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});
beforeEach(() => {
  vi.useFakeTimers({ now: NOON });
  api.getRouterLogin.mockReset();
  api.openRouterLogin.mockReset().mockResolvedValue({});
  api.closeRouterLogin.mockReset().mockResolvedValue({});
  stepUp.ask.mockReset().mockResolvedValue(undefined);
});

let root: Root | null = null;
let host: HTMLDivElement | null = null;
let qc: QueryClient;
afterEach(() => {
  act(() => root?.unmount());
  document.body.innerHTML = "";
  root = host = null;
  setLang("en");
  localStorage.clear();
  vi.restoreAllMocks();
  vi.useRealTimers();
});

const wait = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));
async function draw(level = "consent") {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  qc = new QueryClient();
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <RouterLogin deviceId="dev_rt" name="Granny" level={level} />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  await wait(20);
}
const text = () => host!.textContent!;
const button = (label: string) => [...host!.querySelectorAll("button")].find((b) => b.textContent!.startsWith(label));
const press = async (label: string) => {
  await act(async () => button(label)!.click());
  await wait(20);
};
const link = () => host!.querySelector<HTMLAnchorElement>("a[target=_blank]");
/** The secret anywhere a person, a screen reader or a script could find it. */
const leaked = () => document.documentElement.outerHTML.includes("secret-part") || location.href.includes("secret-part") || JSON.stringify([{ ...localStorage }, { ...sessionStorage }]).includes("secret-part");
const steps = () => [...host!.querySelectorAll("ol > li")].map((li) => `${li.textContent}${li.className ? `:${li.className}` : ""}`);

describe("opening a sign-in", () => {
  it("can be ended again at once when the request failed and the panel hangs", async () => {
    answer(login("asking"));
    await draw();
    api.closeRouterLogin.mockRejectedValue(new ConnectError("gone", Code.Unavailable));
    api.getRouterLogin.mockImplementation(() => new Promise(() => {}));
    const end = () => act(async () => button(en["rtr.login.finish"])!.click());
    await end();
    await wait(20);
    await end();
    expect(api.closeRouterLogin).toHaveBeenCalledTimes(2);
  });

  it("asks for a step-up, sends the request once whatever the hurry, and shows what goes on", async () => {
    answer();
    await draw();
    expect(text()).toContain(en["rtr.login.can.consent"]);
    let done: (v: object) => void = () => {};
    api.openRouterLogin.mockImplementation(() => new Promise((r) => (done = r)));
    const open = button(en["rtr.login.can.btn"])!;
    open.focus();
    await act(async () => {
      open.click();
      open.click();
    });
    await wait(20);
    await act(async () => open.click());
    expect(stepUp.ask.mock.calls).toEqual([["Open the page of the router Granny"]]);
    expect(api.openRouterLogin.mock.calls).toEqual([[{ deviceId: "dev_rt" }]]);
    answer(login("preparing"));
    await act(async () => done({}));
    await wait(20);
    expect(text()).toContain(en["rtr.login.at.preparing.t"]);
    expect(button(en["rtr.login.can.btn"])).toBeUndefined();
    expect(document.activeElement).toBe(host!.querySelector("h2")); // not lost with the button
  });

  it("at full access says that nobody at home is asked", async () => {
    answer();
    await draw("full");
    expect(text()).toContain(en["rtr.login.can.full"]);
    expect(text()).not.toContain(en["rtr.login.can.consent"]);
  });

  it("a refusal reads as the card does, and what is there now is read again", async () => {
    answer();
    await draw();
    api.openRouterLogin.mockRejectedValue(new ConnectError("router_login_level", Code.FailedPrecondition));
    answer(undefined, ["level"]);
    await press(en["rtr.login.can.btn"]);
    expect(document.body.textContent).toContain(`${en["rtr.login.no.level.t"]}. ${en["rtr.login.no.level.b"]}`); // the toast
    expect(host!.querySelector(".rt-cmd")!.textContent).toBe(en["rtr.login.no.level.t"] + en["rtr.login.no.level.b"]);
  });

  it("a closed step-up is not an error", async () => {
    answer();
    await draw();
    stepUp.ask.mockRejectedValue(new StepUpCancelled());
    await press(en["rtr.login.can.btn"]);
    expect(api.openRouterLogin).not.toHaveBeenCalled();
    expect(document.body.textContent).not.toContain(en["err.generic"]);
    expect(button(en["rtr.login.can.btn"])!.getAttribute("aria-disabled")).not.toBe("true");
  });
});

describe("what stands in the way", () => {
  it.each(routerLoginBlocks.filter((c) => c !== "open"))("%s: only the first reason, and no way to open", async (code) => {
    answer(undefined, [code, "caa_unknown", "offline"]);
    await draw();
    expect(host!.querySelectorAll(".rt-cmd")).toHaveLength(1);
    expect(host!.querySelector(".rt-cmd b")!.textContent).toBe(en[`rtr.login.no.${code}.t`]);
    expect(text()).toContain(en[`rtr.login.no.${code}.b`]);
    expect(button(en["rtr.login.can.btn"])).toBeUndefined();
    expect(host!.querySelector("a")?.dataset.params).toBe(code === "not_set_up" || code === "gate_down" ? '{"section":"domains"}' : undefined);
    expect(!!button(en["set.domains.mirror.checkAgain"])).toBe(["needs_caa", "caa_extra", "caa_unknown"].includes(code));
    expect([...host!.querySelectorAll("code")].map((c) => c.textContent)).toEqual(code === "needs_caa" ? [RECORD] : code === "caa_extra" ? EXTRA : []);
  });

  it("the record to add and those to remove are on one screen, as text, each to be copied", async () => {
    answer(undefined, ["needs_caa", "caa_extra"]);
    await draw();
    const lists = [...host!.querySelectorAll(".rt-login-recs")].map((l) => [l.querySelector("b")!.textContent, [...l.querySelectorAll("code")].map((c) => [c.textContent, c.dir]), l.querySelectorAll("button").length]);
    expect(lists).toEqual([
      ["Add", [[RECORD, "ltr"]], 1],
      ["Remove", EXTRA.map((x) => [x, "ltr"]), 2],
    ]);
    expect(host!.querySelector("code b")).toBeNull(); // somebody else's text is never markup
    expect(text()).toContain(en["rtr.login.no.caa_extra.b"]);
  });

  it("a code it does not know is named", async () => {
    answer(undefined, ["brand_new"]);
    await draw();
    expect(text()).toContain("The panel named a reason this page doesn’t know: brand_new");
  });

  it("checks the record again at once", async () => {
    answer(undefined, ["needs_caa"]);
    await draw();
    answer();
    await press(en["set.domains.mirror.checkAgain"]);
    expect(button(en["rtr.login.can.btn"])).toBeDefined();
  });
});

describe("a sign-in in progress", () => {
  it.each(["preparing", "asking", "waiting_consent", "connecting", "certificate", "ready", "active", "brand_new"])("%s can be ended without a step-up", async (state) => {
    answer(state === "ready" ? ready() : login(state, { readyUnix: state === "active" ? now - 60 : 0 }));
    await draw();
    answer(closed("ended_panel"));
    await press(en["rtr.login.finish"]);
    expect(api.closeRouterLogin.mock.calls).toEqual([[{ deviceId: "dev_rt", loginId: "rln_1" }]]);
    expect(stepUp.ask).not.toHaveBeenCalled();
    expect(text()).toContain(en["rtr.login.end.ended_panel"]);
    expect(button(en["rtr.login.can.btn"])).toBeDefined();
  });

  it("shows whom it waits for, step by step", async () => {
    answer(login("waiting_consent"));
    await draw();
    expect(steps()).toEqual(["node:on", "router:on", "consent:hold", "connection", "certificate", "ready"]);
    answer(login("certificate"));
    await wait(3000);
    expect(steps()).toEqual(["node:on", "router:on", "consent:on", "connection:on", "certificate:run", "ready"]);
  });

  it("at full access has no step of consent", async () => {
    answer(login("asking"));
    await draw("full");
    expect(steps()).toEqual(["node:on", "router:run", "connection", "certificate", "ready"]);
  });

  it("a connection that broke is not a first one", async () => {
    answer(login("connecting", { readyUnix: now - 600 }));
    await draw();
    expect(text()).toContain(en["rtr.login.at.again.b"]);
    expect(steps()).toEqual([]);
  });

  it("is followed every 3 s, and rarely when there is none", async () => {
    answer(login("asking"));
    await draw();
    api.getRouterLogin.mockClear();
    await wait(9100);
    expect(api.getRouterLogin).toHaveBeenCalledTimes(3);
    answer(closed("idle"));
    await wait(3000);
    api.getRouterLogin.mockClear();
    await wait(25_000);
    expect(api.getRouterLogin).not.toHaveBeenCalled();
    await wait(6000);
    expect(api.getRouterLogin).toHaveBeenCalledTimes(1);
  });

  it("warns that the CAA records did not protect it only when they did not", async () => {
    answer(ready());
    await draw();
    expect(text()).not.toContain(en["rtr.login.noCaa"]);
    answer(ready({ caaPresent: false }));
    await wait(3000);
    expect(text()).toContain(en["rtr.login.noCaa"]);
  });
});

describe("the link", () => {
  it("opens a tab of its own, with its time", async () => {
    answer(ready());
    await draw();
    expect([link()!.href, link()!.target, link()!.rel]).toEqual([LINK, "_blank", "noopener noreferrer"]);
    expect(text()).toContain("4:20 left");
    await wait(3000);
    expect(text()).toContain("4:17 left");
  });

  it("is in the button alone: not in the text, the address, the storage or the log", async () => {
    const log = (["log", "info", "warn", "error", "debug"] as const).map((m) => vi.spyOn(console, m).mockImplementation(() => {}));
    answer(ready());
    await draw();
    link()!.removeAttribute("href");
    expect(leaked()).toBe(false);
    expect(JSON.stringify(log.flatMap((s) => s.mock.calls))).not.toContain("secret-part");
  });

  it.each(["preparing", "asking", "waiting_consent", "connecting", "certificate", "active", "closed", "brand_new"])("is not there in the state %s, even if the panel sent one", async (state) => {
    answer(login(state, { url: LINK, readyUnix: now - 40 }));
    await draw();
    expect(leaked()).toBe(false);
  });

  it("goes the moment the panel takes it away", async () => {
    answer(ready());
    await draw();
    expect(leaked()).toBe(true);
    answer(ready({ url: "" }));
    await wait(3000);
    expect(leaked()).toBe(false);
    expect(text()).toContain(en["rtr.login.link.gone"]);
  });

  it("goes when a poll fails, the rest stays with a word that it is old, and comes back with the panel", async () => {
    answer(ready());
    await draw();
    down();
    await wait(3000);
    expect(leaked()).toBe(false);
    expect(text()).toContain(en["rtr.login.link.hidden"]);
    expect(text()).toContain(en["rtr.login.stale"]);
    expect(button(en["rtr.login.finish"])).toBeDefined();
    answer(ready());
    await wait(3100);
    expect(link()).not.toBeNull();
    expect(text()).not.toContain(en["rtr.login.stale"]);
  });

  it("goes when the panel hangs", async () => {
    answer(ready());
    await draw();
    api.getRouterLogin.mockImplementation(() => new Promise(() => {}));
    await wait(12_000);
    expect(link()).not.toBeNull();
    await wait(5000);
    expect(leaked()).toBe(false);
    expect(text()).toContain(en["rtr.login.link.check"]);
  });

  it("goes when its five minutes are over, before the panel says so", async () => {
    answer(ready({ readyUnix: now - 298 }));
    await draw();
    expect(link()).not.toBeNull();
    await wait(2500);
    expect(leaked()).toBe(false);
  });

  it("is not counted by a clock that disagrees with the panel's", async () => {
    answer(ready({ readyUnix: now + 3600 }));
    await draw();
    expect(link()).not.toBeNull();
    expect(text()).toContain(en["rtr.login.link.once"]);
  });

  it("is not kept when the page is left", async () => {
    answer(ready());
    await draw();
    act(() => root!.unmount());
    await wait(10);
    expect(JSON.stringify(qc.getQueryCache().getAll().map((q) => q.state))).not.toContain("secret-part");
  });
});

describe("how it ended", () => {
  const end = () => host!.querySelector(".rt-login-end")!;
  it("says so beside the way to open a new one", async () => {
    answer(closed("refused", { readyUnix: 0 }));
    await draw();
    expect(end().textContent).toBe(`${en["rtr.login.unopened"]}14:23${en["rtr.login.end.refused"]}`);
    expect(button(en["rtr.login.can.btn"])).toBeDefined();
  });

  it("tells an end from a break, and names a code it does not know", async () => {
    answer(closed("idle"));
    await draw();
    expect([end().className, end().querySelector("b")!.textContent]).toEqual(["rt-login-end", en["rtr.login.ended"]]);
    answer(closed("brand_new"), ["offline"]);
    await wait(30_100);
    expect([end().className, end().querySelector("b")!.textContent]).toEqual(["rt-login-end warn", en["rtr.login.broke"]]);
    expect(end().textContent).toContain("Unknown reason: brand_new");
    expect(text()).toContain(en["rtr.login.no.offline.t"]);
  });
});

describe("the state itself", () => {
  it("does not come: says so and asks again", async () => {
    down();
    await draw();
    expect(text()).toContain(en["rtr.login.failed"]);
    answer();
    await press(en["common.retry"]);
    expect(button(en["rtr.login.can.btn"])).toBeDefined();
  });

  it("is on its way", async () => {
    api.getRouterLogin.mockImplementation(() => new Promise(() => {}));
    await draw();
    expect(host!.querySelector("[aria-busy=true]")).not.toBeNull();
    expect(host!.querySelector("button")).toBeNull();
  });
});

import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { DeviceKind } from "@/gen/mistgate/admin/v1/user_pb";
import { setLang } from "@/i18n";
import { en } from "@/i18n/en";
import { meQuery } from "@/lib/session";
import { RouterCards } from "./router-card";
import { RouterScreen } from "./router-page";

const api = vi.hoisted(() => ({ getUser: vi.fn(), getRouter: vi.fn(), getRouterLogin: vi.fn() }));
vi.mock("@/lib/api", async (orig) => ({ ...(await orig<object>()), users: { getUser: api.getUser }, routers: { getRouter: api.getRouter }, routerGate: { getRouterLogin: api.getRouterLogin } }));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, params, search, className }: { children?: ReactNode; to: string; params?: object; search?: object; className?: string }) => (
    <a href={to} data-params={JSON.stringify(params)} data-search={JSON.stringify(search)} className={className}>
      {children}
    </a>
  ),
  useNavigate: () => vi.fn(),
  useParams: () => ({ id: "usr_bob", device: "dev_rt" }),
}));

const NOON = new Date(2026, 11, 27, 14, 24);
const now = Math.floor(NOON.getTime() / 1000);
const D = 86_400;

const device = (over: object = {}) => ({
  id: "dev_rt", kind: DeviceKind.LINK, model: "Granny", platform: "linux", client: "Mistgate/0.3.1", osVersion: "KeeneticOS 5.1.8", enrolled: true, enrolLinkStale: false, idle: false, idleSinceUnix: 0,
  online: true, onlineNodeIds: ["nod_nl1"], awgProfileId: "", fingerprint: "c41f07", firstSeenUnix: now - 30 * D, lastSeenUnix: now - 24 * 60, lastHandshakeUnix: 0, lastOnlineUnix: now - 60, usedBytes: 0, leftOut: [], ...over,
});
const person = (devices: object[] = [device()]) => ({ user: { id: "usr_bob", name: "Bob" }, devices, nodeAccess: [{ nodeId: "nod_nl1", nodeName: "nl1", countryCode: "NL" }], dailyTraffic: [], nodeTraffic: [], profiles: [], blockedDevices: [] });
const state = (over: object = {}) => ({
  model: "Keenetic KN-1012", os: "KeeneticOS 5.1.8", app: "0.3.2", acts: [], startedUnix: now - 120 - 12 * D - 6 * 3600, cpu: 23, memMb: 512, memFreeMb: 230,
  vpn: "connected", nodeId: "nod_nl1", protocol: "awg", killSwitch: true, via: "vpn", refreshedUnix: now - 44 * 60, check: { ok: true, code: "", atUnix: now - 4 * 60 }, ...over,
});
const status = (over: object = {}, st: object | null = state()) => ({ seenUnix: st ? now : now - 120, online: true, trusted: true, level: "full", remoteLogin: false, stateUnix: st ? now : 0, state: st ?? undefined, ...over });
const little = state({ startedUnix: 0, cpu: undefined, memMb: 0, memFreeMb: 0, vpn: "", nodeId: "", protocol: "", killSwitch: undefined, via: "", check: undefined });

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});
beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"], now: NOON });
  api.getUser.mockReset().mockImplementation(() => Promise.resolve(person()));
  api.getRouterLogin.mockReset().mockImplementation(() => Promise.resolve({ blocked: ["not_set_up"], caaRecord: "", caaExtra: [] }));
  api.getRouter.mockReset().mockImplementation(() => Promise.resolve({ router: status(), commands: [] }));
});

let root: Root | null = null;
let host: HTMLDivElement | null = null;
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  setLang("en");
  vi.useRealTimers();
});

const settle = async () => {
  for (let i = 0; i < 6; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
};
async function draw(node: ReactNode = <RouterScreen />, role = Role.HELPER) {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 5_000 } } });
  qc.setQueryData(meQuery.queryKey, { admin: { id: "a", role } } as never);
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>{node}</ToastProvider>
      </QueryClientProvider>,
    ),
  );
  await settle();
}
const page = async (router: object | undefined, dev?: object) => {
  if (dev) api.getUser.mockImplementation(() => Promise.resolve(person([device(dev)])));
  api.getRouter.mockImplementation(() => Promise.resolve({ router, commands: [] }));
  await draw();
};
const pills = () => [...host!.querySelectorAll(".up-pill")].map((p) => p.textContent);
/** The tiles by their labels: "value|line under it". */
const tiles = () => Object.fromEntries([...host!.querySelectorAll(".rt-st dl > div")].map((x) => [x.querySelector("dt")!.textContent, [...x.querySelectorAll("dd")].map((d) => d.textContent).join("|")]));
const asOf = () => host!.querySelector(".rt-st .up-chd p")?.textContent;
const note = () => host!.querySelector("[role=status].rt-note")?.textContent;

describe("the page of a router", () => {
  it("shows what the router said: the link, the access, what it is, and a tile for each thing it told", async () => {
    await page(status());
    expect(api.getRouter.mock.calls[0]![0]).toEqual({ deviceId: "dev_rt" });
    expect(host!.querySelector("h1")!.textContent).toBe("Granny");
    expect(pills()).toEqual(["Online through VPN, nl1", "Full access"]);
    expect([...host!.querySelector(".up-meta")!.children].map((x) => x.textContent)).toEqual(["Keenetic KN-1012", "KeeneticOS 5.1.8", "Mistgate 0.3.2", "was online just now"]);
    expect(asOf()).toBe("data as of 14:24");
    expect(tiles()).toEqual({
      Server: "nl1|AmneziaWG",
      CPU: "23%|up 12 d 6 h",
      Memory: "282 MB|of 512 MB",
      Check: "Connection works|14:20",
      "Without VPN": "Block the internet",
      "Subscription updated": "today at 14:00",
    });
    expect(note()).toBeUndefined();
    const back = host!.querySelector<HTMLElement>(".up-back")!;
    expect([back.textContent, back.getAttribute("href"), back.dataset.params, back.dataset.search]).toEqual(["Bob, devices", "/users/$id", '{"id":"usr_bob"}', '{"tab":"devices"}']);
  });

  it("takes zero percent of the processor for a figure, and no figure for none", async () => {
    await page(status({}, state({ cpu: 0 })));
    expect(tiles().CPU).toBe("0%|up 12 d 6 h");
    act(() => root!.unmount());
    await page(status({}, state({ cpu: undefined })));
    expect(tiles().CPU).toBe("didn’t say|up 12 d 6 h");
  });

  it("has no tile for what was not told, and invents no zeros", async () => {
    await page(status({}, state({ cpu: undefined, startedUnix: 0, memMb: 0, memFreeMb: 0, killSwitch: undefined, check: undefined })));
    expect(Object.keys(tiles())).toEqual(["Server", "Subscription updated"]);
  });

  it("gives the memory in total when the router did not say how much is free", async () => {
    await page(status({}, state({ memFreeMb: 0 })));
    expect(tiles().Memory).toBe("512 MB|in total, didn’t say how much is used");
  });

  it("says what happens to the internet without the VPN, both ways", async () => {
    await page(status({}, state({ killSwitch: false })));
    expect(tiles()["Without VPN"]).toBe("Let it go directly");
  });

  it.each([
    ["full", "Full access"],
    ["consent", "By consent"],
    ["subscription", "Subscription only"],
    ["unset", "Access not chosen"],
  ])("shows the level %s and offers no way to change it", async (level, label) => {
    await page(status({ level }));
    expect(pills()[1]).toBe(label);
    expect(host!.querySelectorAll("button.up-pill, .up-pill button")).toHaveLength(0);
  });

  it.each([
    ["subscription", en["rtr.fewSubscription"]],
    ["unset", en["rtr.fewUnset"]],
  ])("at the level %s says why there is little, and takes the server from the nodes", async (level, why) => {
    await page(status({ level }, little));
    expect(pills()[0]).toBe("Online");
    expect(host!.querySelector(".rt-few")!.textContent).toBe(why);
    expect(tiles()).toEqual({ Server: "nl1|as the nodes see it", "Subscription updated": "today at 14:00" });
  });

  it("does not explain the level where the router says everything", async () => {
    await page(status({ level: "consent" }));
    expect(host!.querySelector(".rt-few")).toBeNull();
  });

  it("not reached: since when, and that the data are the last ones", async () => {
    await page(status({ online: false, seenUnix: now - 22 * 60, stateUnix: now - 22 * 60 }), { online: false, onlineNodeIds: [] });
    expect(pills()[0]).toBe("Offline since 14:02");
    expect(asOf()).toBe("last data, 14:02");
    expect(host!.querySelector(".rt-st")!.classList).toContain("old");
    expect(host!.textContent).not.toContain("was online");
    // it is not known to have gone on running since
    expect(tiles().CPU).toBe("23%|up 12 d 5 h");
  });

  it("not reached since another day: the day is said too", async () => {
    await page(status({ online: false, seenUnix: now - 3 * D, stateUnix: now - 3 * D }), { online: false, onlineNodeIds: [] });
    expect(pills()[0]).toMatch(/^Offline since .*24.*14:24$/);
  });

  it("is waiting to be told whether to trust the panel", async () => {
    await page(status({ trusted: false }));
    expect(note()).toBe(en["rtr.trust.t"] + en["rtr.trust.b"]);
    expect(tiles().Server).toBe("nl1|AmneziaWG");
  });

  it("has never talked to the panel: says so and shows what the subscription knows", async () => {
    await page(undefined);
    expect(note()).toBe(en["rtr.none.t"] + en["rtr.none.b"]);
    expect(pills()).toEqual(["Online through VPN, nl1"]);
    expect([...host!.querySelector(".up-meta")!.children].map((x) => x.textContent)).toEqual(["KeeneticOS 5.1.8", "Mistgate 0.3.1"]);
    expect(asOf()).toBeUndefined();
    expect(tiles()).toEqual({ Server: "nl1|as the nodes see it", "Subscription updated": "today at 14:00" });
  });

  it("has never talked to the panel and is off: no pill makes up a state", async () => {
    await page(undefined, { online: false, onlineNodeIds: [] });
    expect(pills()).toEqual([]);
    expect(tiles().Server).toBe("not connected|as the nodes see it");
  });

  it("is known, but its state has not come", async () => {
    await page(status({ level: "consent" }, null));
    expect(note()).toBe(en["rtr.wait.t"] + en["rtr.wait.b"]);
    expect(pills()).toEqual(["Online", "By consent"]);
    expect(asOf()).toBeUndefined();
    expect(tiles()).toEqual({ Server: "nl1|as the nodes see it", "Subscription updated": "today at 14:00" });
  });

  it("only gave its key: it has not been online yet, and nothing is said of an access it has not told", async () => {
    await page(status({ online: false, seenUnix: 0, level: "unset" }, null), { online: false, onlineNodeIds: [] });
    expect(pills()).toEqual(["Not online yet"]);
    expect(host!.textContent).not.toContain(en["rtr.fewUnset"]);
  });

  it("does not say by which way it is reached when the last request brought no state", async () => {
    await page(status({ seenUnix: now, stateUnix: now - 600 }));
    expect(pills()[0]).toBe("Online");
  });

  it("stopped asking the panel, but the nodes see it: that is no lost router", async () => {
    await page(status({ online: false, seenUnix: now - 86_400, stateUnix: now - 86_400 }), { online: true, onlineNodeIds: ["nod_nl1"] });
    expect(pills()[0]).toBe("Online through VPN, nl1");
  });

  it("takes the later time of the subscription: the state may be an hour old", async () => {
    await page(status({}, state({ refreshedUnix: now - 7200 })));
    expect(tiles()["Subscription updated"]).toBe("today at 14:00");
  });

  it.each([
    ["off", false, { VPN: "Off" }],
    ["off", true, { VPN: "Off" }],
    ["connecting", false, { VPN: "Connecting" }],
    ["error", false, { VPN: "Didn’t connect" }],
    ["blocked", undefined, { VPN: "Not connected" }],
    ["other_subscription", false, { Subscription: "Another one|not from this panel" }],
    ["half_open", false, { VPN: "Unknown state|half_open" }],
  ])("the VPN is %s (blocked without it: %s)", async (vpn, killSwitch, tile) => {
    await page(status({}, state({ vpn, killSwitch, nodeId: "", protocol: "", via: "direct" })));
    expect(pills()[0]).toBe("Online, directly");
    expect(tiles()).toMatchObject(tile);
    expect(tiles()).not.toHaveProperty("Server");
  });

  it.each(["off", "blocked", "connecting", "error"])("the VPN is %s: that the devices have no internet is said only when the router said so", async (vpn) => {
    const line = `|${en["rtr.netClosed"]}`;
    for (const [netClosed, killSwitch, says] of [
      [true, false, true],
      [false, true, false],
      [undefined, true, false],
    ] as const) {
      await page(status({}, state({ vpn, killSwitch, netClosed, nodeId: "", protocol: "" })));
      expect(tiles().VPN!.endsWith(line)).toBe(says);
      expect(!!host!.querySelector(".rt-st dl > div:first-child .g.crit")).toBe(says || vpn === "error" || vpn === "blocked");
      act(() => root!.unmount());
      host!.remove();
    }
  });

  it("is connected and the devices have no internet: the server and the protocol stay, the line comes under them", async () => {
    await page(status({}, state({ netClosed: true })));
    expect(tiles().Server).toBe(`nl1|AmneziaWG|${en["rtr.netClosed"]}`);
  });

  it("did not say how the VPN is, but that the devices have no internet: the line stands by the server the nodes see", async () => {
    await page(status({}, state({ vpn: "", netClosed: true })));
    expect(tiles().Server).toBe(`nl1|as the nodes see it|${en["rtr.netClosed"]}`);
  });

  it("is connected through a node that is not here: the VPN is on, no id is shown as a name", async () => {
    await page(status({}, state({ nodeId: "nod_gone" })));
    expect(pills()[0]).toBe("Online through VPN");
    expect(tiles().VPN).toBe("On|AmneziaWG");
    expect(host!.textContent).not.toContain("nod_gone");
  });

  it.each([
    ["no_server_answers", "no server answers, 14:20"],
    ["strange_new_code", "unknown reason: strange_new_code, 14:20"],
    ["", "didn’t say why, 14:20"],
  ])("the check failed with the code %j", async (code, line) => {
    await page(status({}, state({ check: { ok: false, code, atUnix: now - 4 * 60 } })));
    expect(tiles().Check).toBe(`No connection|${line}`);
  });

  it("keeps what a machine said left to right in Persian", async () => {
    setLang("fa");
    await page(status({}, state({ check: { ok: false, code: "strange_new_code", atUnix: now } })));
    const ltr = [...host!.querySelectorAll("[dir=ltr]")].map((x) => x.textContent);
    for (const x of ["KeeneticOS 5.1.8", "Mistgate 0.3.2", "nl1", "23%", "strange_new_code"]) expect(ltr).toContain(x);
  });

  it("is the same for an observer, with the menu of the card", async () => {
    await draw(<RouterScreen />, Role.OWNER);
    // all but the cards of commands and of the remote sign-in: an observer has none to give
    for (const id of ["rt-cmds", "rt-login"]) host!.querySelector(`[aria-labelledby=${id}]`)!.remove();
    const text = host!.textContent;
    host!.remove();
    await draw(<RouterScreen />, Role.READONLY);
    expect(host!.textContent).toBe(text);
    expect(host!.querySelector("button[aria-label='Actions for Granny']")).not.toBeNull();
  });

  it("asks of the remote sign-in for the owner alone, and only of a router the panel knows", async () => {
    await draw(<RouterScreen />, Role.HELPER);
    expect(host!.querySelector(".rt-login")).toBeNull();
    host!.remove();
    api.getRouter.mockImplementation(() => Promise.resolve({ router: undefined, commands: [] }));
    await draw(<RouterScreen />, Role.OWNER);
    expect(host!.querySelector(".rt-login")).toBeNull();
    expect(api.getRouterLogin).not.toHaveBeenCalled();
    host!.remove();
    api.getRouter.mockImplementation(() => Promise.resolve({ router: status(), commands: [] }));
    await draw(<RouterScreen />, Role.OWNER);
    expect(host!.querySelector(".rt-login")!.textContent).toContain(en["rtr.login.no.not_set_up.t"]);
  });

  it("while the router's answer is on its way: the head is there, no state is made up", async () => {
    api.getRouter.mockImplementation(() => new Promise(() => {}));
    await draw();
    expect(host!.querySelector("h1")!.textContent).toBe("Granny");
    expect(pills()).toEqual([]);
    expect(host!.querySelector(".rt-st, .rt-note")).toBeNull();
  });

  it("the answer did not come: an error, and Retry asks again", async () => {
    api.getRouter.mockImplementation(() => Promise.reject(new ConnectError("no", Code.Internal)));
    await draw();
    expect(host!.querySelector(".rt-st, .rt-note")).toBeNull();
    const retry = [...host!.querySelectorAll("button")].find((b) => b.textContent === en["common.retry"])!;
    api.getRouter.mockImplementation(() => Promise.resolve({ router: status(), commands: [] }));
    await act(async () => retry.click());
    await settle();
    expect(tiles().Server).toBe("nl1|AmneziaWG");
  });

  it.each([
    ["no such device", []],
    ["a device that is not a router", [device({ osVersion: "Windows 11" })]],
  ])("%s with this person: says so, leads to their devices and asks nothing of it", async (_, devices) => {
    api.getUser.mockImplementation(() => Promise.resolve(person(devices)));
    await draw();
    expect(host!.textContent).toContain(en["rtr.gone"]);
    const a = host!.querySelector("a")!;
    expect([a.textContent, a.getAttribute("href"), a.dataset.search]).toEqual(["To devices", "/users/$id", '{"tab":"devices"}']);
    expect(api.getRouter).not.toHaveBeenCalled();
  });

  it("no such person", async () => {
    api.getUser.mockImplementation(() => Promise.reject(new ConnectError("no", Code.NotFound)));
    await draw();
    expect(host!.textContent).toContain(en["users.notFound"]);
  });

  it("asks again every 30 seconds while the tab is seen, and not while it is hidden", async () => {
    vi.useRealTimers();
    vi.useFakeTimers({ now: NOON });
    const wait = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));
    const seen = vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    await act(async () =>
      root!.render(
        <QueryClientProvider client={qc}>
          <ToastProvider>
            <RouterScreen />
          </ToastProvider>
        </QueryClientProvider>,
      ),
    );
    await wait(100);
    expect(api.getRouter).toHaveBeenCalledTimes(1);
    await wait(25_000);
    expect(api.getRouter).toHaveBeenCalledTimes(1);
    await wait(6_000);
    expect(api.getRouter).toHaveBeenCalledTimes(2);
    seen.mockReturnValue("hidden");
    await wait(65_000);
    expect(api.getRouter).toHaveBeenCalledTimes(2);
    // the panel stops answering: the last state stays, "online" does not
    expect(pills()[0]).toBe("Online through VPN, nl1");
    api.getRouter.mockImplementation(() => Promise.reject(new ConnectError("no", Code.Unavailable)));
    seen.mockReturnValue("visible");
    await wait(31_000);
    expect(pills()).toEqual(["Full access"]);
    expect(tiles().Server).toBe("nl1|AmneziaWG");
    // the router is told of again, but not the person: what the nodes see may be over
    api.getRouter.mockImplementation(() => Promise.resolve({ router: status({ seenUnix: now + 200, stateUnix: now + 200 }), commands: [] }));
    api.getUser.mockImplementation(() => Promise.reject(new ConnectError("no", Code.Unavailable)));
    await act(async () => void (await qc.refetchQueries({ queryKey: ["users"] })));
    await wait(31_000);
    expect(pills()).toEqual(["Full access"]);
    api.getUser.mockImplementation(() => Promise.resolve(person()));
    await act(async () => void (await qc.refetchQueries({ queryKey: ["users"] })));
    await wait(31_000);
    expect(pills()[0]).toBe("Online through VPN, nl1");
    seen.mockRestore();
  });
});

it("the name on a person's router card leads to the page", async () => {
  await draw(<RouterCards userId="usr_bob" devices={[device()] as never} nodeName={() => "nl1"} nodeCountry={() => "NL"} now={now} onChanged={() => Promise.resolve()} />);
  const a = host!.querySelector<HTMLElement>("h3 a")!;
  expect([a.textContent, a.getAttribute("href"), a.dataset.params]).toEqual(["Granny", "/users/$id/routers/$device", '{"id":"usr_bob","device":"dev_rt"}']);
  expect(host!.querySelector("button[aria-label='Actions for Granny']")).not.toBeNull();
});

import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { setLang } from "@/i18n";
import { en } from "@/i18n/en";
import { meQuery } from "@/lib/session";
import { RouterCommands } from "./router-commands";
import { routerQuery } from "./rpc";

const api = vi.hoisted(() => ({ getRouter: vi.fn(), sendRouterCommand: vi.fn(), cancelRouterCommand: vi.fn() }));
vi.mock("@/lib/api", async (orig) => ({ ...(await orig<object>()), routers: api }));
vi.mock("@tanstack/react-router", () => ({ Link: () => null, useNavigate: () => vi.fn() }));

const NOON = new Date(2026, 11, 27, 14, 24);
const now = Math.floor(NOON.getTime() / 1000);

const status = (over: object = {}) => ({ seenUnix: now, online: true, trusted: true, level: "full", remoteLogin: false, stateUnix: now, state: { acts: ["subs.refresh"] }, ...over });
const command = (state: string, over: object = {}) => ({ id: "rcm_1", act: "subs.refresh", state, code: "", createdUnix: now - 600, takenUnix: 0, closedUnix: 0, ...over });
const ended = (state: string, code = "") => command(state, { code, takenUnix: now - 420, closedUnix: now - 360 });

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});
beforeEach(() => {
  vi.useFakeTimers({ now: NOON });
  api.sendRouterCommand.mockReset().mockResolvedValue({});
  api.cancelRouterCommand.mockReset().mockResolvedValue({});
  api.getRouter.mockReset();
});

let root: Root | null = null;
let host: HTMLDivElement | null = null;
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  setLang("en");
  vi.restoreAllMocks();
  vi.useRealTimers();
});

const wait = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));
/** What the panel answers from now on. */
const answer = (router: object | undefined, commands: object[] = []) => api.getRouter.mockImplementation(() => Promise.resolve({ router, commands }));

function Page() {
  const q = useQuery(routerQuery("dev_rt"));
  return q.data ? <RouterCommands deviceId="dev_rt" router={q.data.router} commands={q.data.commands} stale={q.isError} /> : null;
}
async function draw(router: object | undefined, commands: object[] = [], role = Role.OWNER) {
  answer(router, commands);
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryDefaults(meQuery.queryKey, { staleTime: Infinity });
  qc.setQueryData(meQuery.queryKey, { admin: { id: "a", role } } as never);
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <Page />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  await wait(50);
}
const button = (text: string) => [...host!.querySelectorAll("button")].find((b) => b.textContent === text);
const refresh = () => button("Refresh")!;
const off = () => refresh().getAttribute("aria-disabled") === "true";
/** The reason beside the button, which the button names as its description. */
const why = () => document.getElementById(refresh().getAttribute("aria-describedby") ?? "")?.textContent;
const eta = () => host!.querySelector(".up-chd p")?.textContent;
/** The sent commands: the steps that were reached, then the line under them. */
const sent = () =>
  [...host!.querySelectorAll(".rt-sent > ul > li")].map((li) => [
    li.querySelector("b")!.textContent,
    [...li.querySelectorAll("ol > li:not([aria-hidden])")].map((s) => `${s.className}: ${[...s.childNodes].map((n) => n.textContent).join(" ")}`),
    li.querySelector("p")?.textContent,
  ]);

describe("the commands of a router", () => {
  it("sends the refresh, says so and shows it in the list", async () => {
    await draw(status());
    expect([off(), why(), eta()]).toEqual([false, undefined, en["rtr.eta"]]);
    expect(host!.textContent).toContain(en["rtr.empty"]);
    answer(status(), [command("queued", { createdUnix: now })]);
    await act(async () => refresh().click());
    await wait(50);
    expect(api.sendRouterCommand.mock.calls).toEqual([[{ deviceId: "dev_rt", act: "subs.refresh" }]]);
    expect(document.body.textContent).toContain("Command sent");
    expect(sent()).toEqual([["Refresh the subscription", ["on: sent 14:24", "run: in the queue"], en["rtr.line.queued"]]]);
    expect([off(), why()]).toEqual([true, en["err.router_command_open"]]);
  });

  it("a double press sends one command", async () => {
    let done!: (v: object) => void;
    api.sendRouterCommand.mockImplementation(() => new Promise((r) => (done = r)));
    await draw(status());
    const b = refresh();
    await act(async () => {
      b.click();
      b.click();
    });
    await act(async () => b.click());
    expect(off()).toBe(true);
    await act(async () => done({}));
    await wait(50);
    expect(api.sendRouterCommand).toHaveBeenCalledTimes(1);
    expect(off()).toBe(false);
  });

  it("a refusal of the server is said in its words, and the page is read anew", async () => {
    api.sendRouterCommand.mockRejectedValue(new ConnectError("router_untrusted", Code.FailedPrecondition));
    await draw(status());
    answer(status({ trusted: false }));
    await act(async () => refresh().click());
    await wait(50);
    expect(document.querySelector("[data-toast-viewport]")!.textContent).toContain(en["err.router_untrusted"]);
    expect([off(), why()]).toEqual([true, en["err.router_untrusted"]]);
  });

  it.each([
    ["is not linked", undefined, [], "err.router_not_linked"],
    ["only gave its key", status({ online: false, seenUnix: 0, level: "unset", state: undefined }), [], "err.router_not_linked"],
    ["does not trust the key", status({ trusted: false }), [], "err.router_untrusted"],
    ["is at the level of the subscription", status({ level: "subscription" }), [], "err.router_level"],
    ["has no level chosen", status({ level: "unset" }), [], "err.router_level"],
    ["does not know the command", status({ state: { acts: ["vpn.off"] } }), [], "err.router_unsupported"],
    ["has the same command in the queue", status(), [command("queued")], "err.router_command_open"],
    ["asks at home about the same command", status(), [command("waiting", { takenUnix: now })], "err.router_command_open"],
  ] as const)("the router %s: the button is off and the reason stands beside it", async (_, router, commands, reason) => {
    await draw(router, [...commands]);
    expect([off(), why()]).toEqual([true, en[reason]]);
    await act(async () => refresh().click());
    expect(api.sendRouterCommand).not.toHaveBeenCalled();
  });

  it.each([
    ["by consent", status({ level: "consent" }), []],
    ["without a state yet", status({ state: undefined, stateUnix: 0 }), []],
    ["whose state names no commands", status({ state: { acts: [] } }), []],
    ["whose last command is finished", status(), [ended("done")]],
  ])("a router %s takes a command", async (_, router, commands) => {
    await draw(router, commands);
    expect([off(), why()]).toEqual([false, undefined]);
  });

  it("not online: the button works, and it says how long the command waits", async () => {
    await draw(status({ online: false }));
    expect([off(), why(), eta()]).toEqual([false, en["rtr.offline"], undefined]);
    await act(async () => refresh().click());
    expect(api.sendRouterCommand).toHaveBeenCalledTimes(1);
  });

  it.each([
    [command("queued"), "hold: in the queue", en["rtr.offline"]],
    [command("waiting", { takenUnix: now - 420 }), "hold: waiting for an answer at home", en["rtr.line.stale"]],
    [command("started", { takenUnix: now - 420 }), "hold: in progress", en["rtr.line.stale"]],
  ])("not online: $state is what is known, not what goes on now", async (c, step, line) => {
    await draw(status({ online: false }), [c]);
    expect(sent()[0]![1]!.at(-1)).toBe(step);
    expect(sent()[0]![2]).toBe(line);
  });

  it("does not trust the panel's key: a queued command waits for that, not for the next request", async () => {
    await draw(status({ trusted: false }), [command("queued")]);
    expect(sent()[0]![1]!.at(-1)).toBe("hold: in the queue");
    expect(sent()[0]![2]).toBe(en["err.router_untrusted"]);
  });

  it.each([true, false])("the panel stopped answering: nothing is said of the router's pace (it was online: %s)", async (online) => {
    await draw(status({ online }));
    api.getRouter.mockRejectedValue(new ConnectError("no", Code.Unavailable));
    await wait(31_000);
    expect([off(), why(), eta()]).toEqual([false, undefined, undefined]);
  });

  it.each([
    [command("given"), ["on: sent 14:14", "run: handed over"], en["rtr.line.given"]],
    [command("waiting", { takenUnix: now - 420 }), ["on: sent 14:14", "on: delivered 14:17", "hold: waiting for an answer at home"], en["rtr.line.waiting"]],
    [command("started", { takenUnix: now - 420 }), ["on: sent 14:14", "on: delivered 14:17", "run: in progress"], undefined],
    [ended("done"), ["on: sent 14:14", "on: delivered 14:17", "on: done 14:18"], undefined],
    [ended("failed", "refused"), ["on: sent 14:14", "on: delivered 14:17", "bad: failed 14:18"], en["rtr.fail.refused"]],
    [ended("failed"), ["on: sent 14:14", "on: delivered 14:17", "bad: failed 14:18"], en["rtr.fail.failed"]],
    [ended("failed", "strange_new_code"), ["on: sent 14:14", "on: delivered 14:17", "bad: failed 14:18"], "The router gave an unknown reason: strange_new_code"],
    [ended("failed", "interrupted"), ["on: sent 14:14", "on: delivered 14:17", "warn: result unknown 14:18"], en["rtr.line.interrupted"]],
    [ended("unknown"), ["on: sent 14:14", "on: delivered 14:17", "warn: result unknown 14:18"], en["rtr.line.unknown"]],
    [command("expired", { closedUnix: now }), ["on: sent 14:14", "off: expired 14:24"], en["rtr.line.expired"]],
    [command("cancelled", { closedUnix: now }), ["on: sent 14:14", "off: cancelled 14:24"], undefined],
    [ended("paused"), ["on: sent 14:14", "on: delivered 14:17", "warn: paused 14:18"], en["rtr.line.newState"]],
  ])("tells the story of a command: $state $code", async (c, steps, line) => {
    await draw(status(), [c]);
    expect(sent()).toEqual([["Refresh the subscription", steps, line]]);
    expect(button("Cancel")).toBeUndefined();
  });

  it("shows a command it does not know by its code", async () => {
    await draw(status(), [{ ...ended("done"), act: "strange.act" }]);
    expect(sent()[0]![0]).toBe("strange.act");
  });

  it("the commands of a sign-in have their names and reasons, and are ended from its own card", async () => {
    const of = (name: string, c: object, id: string) => ({ ...c, act: name, id });
    await draw(status({ online: false }), [of("login.open", command("queued"), "a"), of("login.open", ended("failed", "busy"), "b"), of("login.open", ended("failed", "not_allowed"), "c"), of("login.close", ended("done"), "d")]);
    expect(sent().map(([name, , line]) => [name, line])).toEqual([
      [en["rtr.act.login.open"], en["rtr.login.cmdOffline"]],
      [en["rtr.act.login.open"], en["rtr.login.end.busy"]],
      [en["rtr.act.login.open"], en["rtr.login.end.not_allowed"]],
      [en["rtr.act.login.close"], undefined],
    ]);
    expect(button("Cancel")).toBeUndefined(); // the panel would refuse
  });

  it("cancels a command in the queue, once", async () => {
    await draw(status(), [command("queued")]);
    answer(status(), [command("cancelled", { closedUnix: now })]);
    const b = button("Cancel")!;
    await act(async () => {
      b.click();
      b.click();
    });
    await wait(50);
    expect(api.cancelRouterCommand.mock.calls).toEqual([[{ deviceId: "dev_rt", commandId: "rcm_1" }]]);
    expect(document.body.textContent).toContain("Command cancelled");
    expect(sent()[0]![1]).toContain("off: cancelled 14:24");
    expect(off()).toBe(false);
  });

  it("too late to cancel: says so and shows where the command is now", async () => {
    api.cancelRouterCommand.mockRejectedValue(new ConnectError("router_command_given", Code.FailedPrecondition));
    await draw(status(), [command("queued")]);
    answer(status(), [command("given")]);
    await act(async () => button("Cancel")!.click());
    await wait(50);
    expect(document.querySelector("[data-toast-viewport]")!.textContent).toContain(en["err.router_command_given"]);
    expect(sent()[0]![1]).toContain("run: handed over");
  });

  it("an observer has the list and no buttons", async () => {
    await draw(status(), [command("queued")], Role.READONLY);
    expect(sent()).toHaveLength(1);
    expect(host!.querySelectorAll("button")).toHaveLength(0);
    expect(host!.textContent).not.toContain(en["rtr.cmds"]);
  });

  it("shows the newest five, and the rest on demand", async () => {
    await draw(status(), Array.from({ length: 7 }, (_, i) => ({ ...ended("done"), id: `rcm_${i}` })));
    expect(sent()).toHaveLength(5);
    await act(async () => button("Show all")!.click());
    expect(sent()).toHaveLength(7);
    expect(button("Show all")).toBeUndefined();
  });

  it("asks every 10 seconds while a command is not finished, every 30 after, and never in a hidden tab", async () => {
    const seen = vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
    await draw(status(), [command("given")]);
    const asked = () => api.getRouter.mock.calls.length;
    expect(asked()).toBe(1);
    await wait(10_000);
    expect(asked()).toBe(2);
    seen.mockReturnValue("hidden");
    await wait(60_000);
    expect(asked()).toBe(2);
    seen.mockReturnValue("visible");
    answer(status(), [ended("done")]);
    await wait(10_000);
    expect(asked()).toBe(3);
    await wait(25_000);
    expect(asked()).toBe(3);
    await wait(6_000);
    expect(asked()).toBe(4);
  });
});

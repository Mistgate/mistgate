import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, expect, it, vi } from "vitest";
import { UserStatus } from "@/gen/mistgate/admin/v1/user_pb";
import { useTx } from "@/screens/users/t";
import { DoneStep } from "./wizard-done";
import type { RunNode, RunState } from "./wizard-run";

// The last step alone, given a run as it stands: what it says of the nodes, and whom it offers a key of plain WireGuard.

const listUsers = vi.fn();
vi.mock("@/lib/api", async (orig) => ({ ...(await orig<object>()), users: { listUsers: (...a: unknown[]) => listUsers(...a) } }));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, params, search, className, ...rest }: { children?: ReactNode; to: string; params?: { id: string }; search?: Record<string, string>; className?: string }) => (
    <a href={to.replace("$id", params?.id ?? "") + (search ? `?${new URLSearchParams(search)}` : "")} className={className} {...rest}>
      {children}
    </a>
  ),
}));

const person = (name: string, over: object = {}) => ({ id: `usr_${name}`, name, devicesUsed: 1, deviceLimit: 3, status: UserStatus.ACTIVE, apps: { amnezia: true }, ...over });
const page = (users: unknown[], all = users.length) => ({ users, counts: { all }, nextPageToken: "" });
const node = (name: string, over: Partial<RunNode> = {}): RunNode => ({ id: `nod_${name}`, name, phase: "ok", text: "", fix: {}, mend: "", since: 0, ...over });
const friends = { id: "grp_f", name: "friends", color: "sky" };
const family = { id: "grp_h", name: "family", color: "sand" };
const runOf = (over: Partial<RunState> = {}): RunState => ({ profile: { phase: "ok", text: "", id: "prf_new" }, groups: { phase: "ok", list: [friends], text: "" }, nodes: [node("de1"), node("nl1")], ...over });

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});
let root: Root;
let host: HTMLDivElement;
const onRetry = vi.fn();
const onFix = vi.fn();
beforeEach(() => {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  listUsers.mockResolvedValue(page([person("alice")]));
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  for (const m of [listUsers, onRetry, onFix]) m.mockReset();
});

function Step({ run, proto }: { run: RunState; proto: string }) {
  return <DoneStep t={useTx()} proto={proto} glyph="" tone="wr" name="WireGuard" port="51842" net="udp" run={run} ccOf={() => ""} deliv="How people get it" onRetry={onRetry} onFix={onFix} onDone={() => {}} />;
}
async function show(run: RunState, proto = "wg") {
  await act(async () =>
    root.render(
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
        <Step run={run} proto={proto} />
      </QueryClientProvider>,
    ),
  );
  for (let i = 0; i < 4; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
}
const find = (label: string) => [...host.querySelectorAll<HTMLElement>("button, a")].find((b) => (b.getAttribute("aria-label") ?? b.textContent) === label);
const click = (el?: HTMLElement) => act(async () => void el!.dispatchEvent(new MouseEvent("click", { bubbles: true })));
const people = () => [...host.querySelectorAll(".pw-dk-l li")].map((li) => li.querySelector("p > b")!.textContent);

it("offers the key once to each person of the groups, those with no place left last and with no button, and nobody the server refuses", async () => {
  listUsers.mockImplementation(({ groupId }: { groupId: string }) =>
    Promise.resolve(
      groupId === "grp_f"
        ? page([person("alice", { devicesUsed: 3 }), person("bob"), person("off", { status: UserStatus.DISABLED }), person("happ", { apps: { amnezia: false } })])
        : page([person("bob"), person("carol", { devicesUsed: 7, deviceLimit: 0 })]),
    ),
  );
  await show(runOf({ groups: { phase: "ok", list: [friends, family], text: "" } }));
  expect(listUsers.mock.calls.map((c) => c[0])).toEqual([expect.objectContaining({ groupId: "grp_f", pageSize: 200 }), expect.objectContaining({ groupId: "grp_h", pageSize: 200 })]);
  expect(people()).toEqual(["bob", "carol", "alice"]);
  expect(host.querySelector(".pw-dk-l li:last-child")?.textContent).toContain("3 of 3 devices");
  expect(find("Issue key: alice")).toBeUndefined();
  expect(find("Issue key: bob")?.getAttribute("href")).toBe("/users/usr_bob?tab=devices");
  expect(find("To users")?.getAttribute("href")).toBe("/users");
  expect(host.querySelector(".pw-dk-m")).toBeNull();
});

it("names four people and counts the rest, those past the first page too", async () => {
  listUsers.mockResolvedValue(page(["a", "b", "c", "d", "e", "f"].map((n) => person(n)), 230));
  await show(runOf());
  expect(people()).toEqual(["a", "b", "c", "d"]);
  expect(host.querySelector(".pw-dk-m")?.textContent).toBe("32 more people");
  expect(host.querySelector(".pw-dk-m")?.getAttribute("href")).toBe("/users");
});

it("asks for nobody while the run goes on, with no running node, with no group, or for another protocol", async () => {
  await show(runOf({ nodes: [node("de1"), node("nl1", { phase: "apply" })] }));
  await show(runOf({ nodes: [node("de1", { phase: "off" })] }));
  expect(host.textContent).toContain("One step left: issue a key"); // it starts when it is back
  await show(runOf({ groups: { phase: "bad", list: [friends], text: "the panel did not answer" } }));
  expect(host.querySelector(".pw-dn-b .bad")?.textContent).toContain("the panel did not answer");
  await show(runOf(), "awg");
  expect(host.textContent).toContain("issue a key on the person’s card, or they can get it themselves on their own page");
  expect(listUsers).not.toHaveBeenCalled();
});

it.each(["wg", "hysteria2", "awg"])("says nothing of what comes next when nobody gets the server, and is closed with Done (%s)", async (proto) => {
  await show(runOf(), proto);
  expect(host.querySelector(".pw-dk")).not.toBeNull();
  expect(!!find("Done")).toBe(proto !== "wg"); // there the next step is the people
  for (const over of [
    { groups: { phase: "none", list: [], text: "" } },
    { groups: { phase: "bad", list: [friends], text: "the panel did not answer" } },
    { nodes: [] },
    { nodes: [node("de1", { phase: "bad", text: "Port taken" })] },
  ] satisfies Partial<RunState>[]) {
    await show(runOf(over), proto);
    expect(host.querySelector(".pw-dk")).toBeNull();
    expect(find("Done")).toBeTruthy();
    expect(find("Open profile")).toBeTruthy();
  }
  expect(host.textContent).toContain("Runs on 0 nodes of 1: de1 — failed");
});

it("leaves the list out when the people cannot be read", async () => {
  listUsers.mockRejectedValue(new Error("no"));
  await show(runOf());
  expect(host.querySelector(".pw-dk-l")).toBeNull();
  expect(find("To users")).toBeTruthy();
});

it("mends a node in its row, and keeps the notes of one that runs", async () => {
  await show(runOf({ nodes: [node("de1", { notes: ["TCP 443 gave way"] }), node("nl1", { phase: "bad", text: "Port 443 loses packets", mend: "port", free: "2053", lossy: "443" }), node("fi1", { phase: "bad", text: "No domain", mend: "domain" })] }));
  expect([...host.querySelectorAll(".pw-dn-n b")].map((x) => x.textContent)).toEqual(["de1"]);
  expect([...host.querySelectorAll(".pw-dn-b li")].map((x) => x.querySelector("b")!.textContent)).toEqual(["de1", "nl1", "fi1"]);
  expect(host.querySelector(".pw-dn-b li")?.textContent).toContain("TCP 443 gave way");
  await click(find("Retry: nl1"));
  expect(onRetry).toHaveBeenLastCalledWith("nod_nl1", { port: "2053", anyway: false });
  await click([...host.querySelectorAll("button")].find((b) => b.textContent?.endsWith("· 443")));
  await click(find("Retry: nl1"));
  expect(onRetry).toHaveBeenLastCalledWith("nod_nl1", { port: "443", anyway: true });
  const sni = host.querySelector<HTMLInputElement>("input[placeholder='vpn.example.com']")!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(sni, "fi1.example.com");
    sni.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await click(find("Retry: fi1"));
  expect(onRetry).toHaveBeenLastCalledWith("nod_fi1", { sni: "fi1.example.com" });
});

it("a refused profile gives the reason and the way to mend it, and nothing of what comes next", async () => {
  await show({ profile: { phase: "bad", text: "The name is taken", id: "", fields: true }, groups: { phase: "none", list: [friends], text: "" }, nodes: [] });
  expect(host.querySelector("[role=status]")?.textContent).toContain("The name is taken");
  expect(host.querySelector(".pw-dk")).toBeNull();
  expect(find("Open profile")).toBeUndefined();
  await click(find("Fix"));
  expect(onFix).toHaveBeenCalled();
});

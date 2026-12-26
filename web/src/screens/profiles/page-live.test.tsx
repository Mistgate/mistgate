import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { AddNodeProvider } from "@/components/add-node";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { InboundState, NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import type { QueryKey } from "@tanstack/react-query";
import { pageDataOf, seeded } from "@/screens/dev-kit-profile";
import { nodeRows, type Versions } from "@/screens/dev-kit-profiles-data";
import { protocolsQuery } from "@/screens/users/rpc";
import { ProfileEditorScreen } from "./page";
import { profileDetailQuery } from "./profiles-data";

// The page asks the panel again and again while a form is open on it: the versions and the servers follow, what was typed stays.

const getProfile = vi.fn();
const navigate = vi.fn();
let search: Record<string, unknown> = {};
vi.mock("@/lib/api", () => ({ basepath: "/", auth: { me: () => Promise.resolve({}) }, profiles: {}, awg: {}, groups: {}, users: {}, nodes: {}, health: {}, relays: {} }));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, className }: { children?: ReactNode; className?: string }) => <a className={className}>{children}</a>,
  useBlocker: () => ({ status: "idle" }),
  useParams: () => ({ id: "prf_hy1" }),
  useSearch: () => search,
  useNavigate: () => navigate,
}));

let root: Root;
let host: HTMLDivElement;
let qc: QueryClient;
let version = 1;
let versions: Versions = "mix";
let without = ""; // a node the profile is not on yet
let starts: Record<string, InboundState> = {}; // how the server of a node is, when not running
let down: string[] = []; // the nodes out of touch
const answer = () => {
  const d = pageDataOf("hy1", versions);
  return { profile: { ...d.profile, version }, settingsJson: d.initial.settingsJson, inbounds: d.inbounds.filter((i) => i.nodeName !== without).map((i) => ({ ...i, state: starts[i.nodeName] ?? i.state })) };
};
const settle = async (n = 10) => {
  for (let i = 0; i < n; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
};
const poll = async () => {
  await act(async () => void (await qc.refetchQueries({ queryKey: profileDetailQuery("prf_hy1").queryKey as QueryKey })));
  await settle();
};
const nameBox = () => document.querySelector<HTMLInputElement>("[data-k=name] input, input[data-f=name]") ?? [...document.querySelectorAll<HTMLInputElement>("input")].find((i) => i.value.startsWith("Main"))!;

beforeEach(async () => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  version = 1;
  versions = "mix";
  without = "";
  starts = {};
  down = [];
  search = {};
  qc = seeded("hy1.settings.mix", Role.OWNER);
  getProfile.mockImplementation(async () => answer());
  const api = (await import("@/lib/api")) as unknown as { profiles: Record<string, unknown>; nodes: Record<string, unknown> };
  api.profiles.getProfile = getProfile;
  api.nodes.listNodes = async () => ({ nodes: nodeRows({ versions }).map((n) => (down.includes(n.name) ? { ...n, status: NodeStatus.DOWN } : n)) });
  qc.setQueryData(protocolsQuery.queryKey, [pageDataOf("hy1").info]);
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  getProfile.mockReset();
  navigate.mockReset();
});
async function mount() {
  await act(async () =>
    root.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <AddNodeProvider>
            <ProfileEditorScreen />
          </AddNodeProvider>
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  await settle();
}
async function rename(value: string) {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(nameBox(), value);
    nameBox().dispatchEvent(new Event("input", { bubbles: true }));
  });
  await settle();
}
const words = () => document.querySelector(".pp-h .vr-w")!.textContent;

it("takes the versions from the last answer under a half-typed form, and keeps what was typed", async () => {
  await mount();
  expect(words()).toBe("Hysteria2 · different versions · UDP 443 · Salamander · Let's Encrypt");
  await rename("Main · half");
  // the nodes were updated meanwhile
  versions = "";
  await poll();
  expect(words()).toBe("Hysteria2 2.14.1 · UDP 443 · Salamander · Let's Encrypt");
  expect(nameBox().value).toBe("Main · half");
  // the settings were changed elsewhere: that waits behind Reload, the versions do not
  version = 2;
  versions = "mix";
  await poll();
  expect(words()).toContain("different versions");
  expect(nameBox().value).toBe("Main · half");
  expect(document.body.textContent).toContain("The profile was changed elsewhere");
});

it("keeps an open window when the profile is saved elsewhere, and takes the new version once it is shut", async () => {
  search = { tab: "servers", put: true };
  await mount();
  const dialog = () => document.querySelector("[role=dialog]");
  const box = dialog()!.querySelector<HTMLElement>("[role=checkbox], input[type=checkbox]")!;
  await act(async () => box.click());
  version = 2;
  await poll();
  expect(document.contains(box)).toBe(true);
  await act(async () => dialog()!.querySelector<HTMLButtonElement>("header button")!.click());
  await settle();
  expect(document.body.textContent).not.toContain("The profile was changed elsewhere");
});

it("keeps a server's half-typed port when the profile is saved elsewhere", async () => {
  search = { tab: "servers" };
  await mount();
  await act(async () => document.querySelector<HTMLButtonElement>("button.up-dots")!.click());
  await settle();
  await act(async () => [...document.querySelectorAll<HTMLElement>("[role=menuitem]")].find((x) => x.textContent!.startsWith("Change port"))!.click());
  await settle();
  const port = [...document.querySelectorAll<HTMLInputElement>("input")].find((i) => i.closest(".pp-ed") !== null)!;
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(port, "8443");
    port.dispatchEvent(new Event("input", { bubbles: true }));
  });
  version = 2;
  await poll();
  expect(document.contains(port)).toBe(true);
  expect(port.value).toBe("8443");
});

it("keeps the page and what was typed when one answer does not come", async () => {
  await mount();
  await rename("Main · half");
  getProfile.mockRejectedValue(new ConnectError("away", Code.Unavailable));
  await poll();
  expect(nameBox().value).toBe("Main · half");
  expect(document.body.textContent).not.toContain("The profile did not load");
});

it("opens Put on nodes when the address asks for it, and takes that out of the address with the window", async () => {
  search = { tab: "servers", put: true };
  await mount();
  const dialog = () => document.querySelector("[role=dialog]");
  expect(dialog()).not.toBeNull();
  await act(async () => dialog()!.querySelector<HTMLButtonElement>("header button")!.click());
  await settle();
  expect(navigate).toHaveBeenCalledWith(expect.objectContaining({ search: { tab: "servers" }, replace: true }));
});

it("does not tick a node that got the profile while the Delete window was open", async () => {
  const last = pageDataOf("hy1", versions).inbounds.at(-1)!.nodeName;
  without = last;
  await mount();
  await act(async () => document.querySelector<HTMLButtonElement>(".pp-h [aria-haspopup=menu]")!.click());
  await settle();
  await act(async () => [...document.querySelectorAll<HTMLElement>("[role=menuitem]")].find((x) => x.textContent!.startsWith("Delete"))!.click());
  await settle();
  const ticks = () => [...document.querySelectorAll<HTMLElement>("[role=dialog] [role=checkbox], [role=dialog] input[type=checkbox]")].map((x) => (x instanceof HTMLInputElement ? x.checked : x.getAttribute("aria-checked") === "true"));
  const before = ticks();
  expect(before.length).toBeGreaterThan(1);
  expect(before.every(Boolean)).toBe(true);
  without = "";
  await poll();
  expect(ticks()).toHaveLength(before.length + 1);
  expect(ticks().filter((x) => !x)).toHaveLength(1);
});

// the course of an apply: the headline is about every node, so one that failed or went out of touch takes it away
const { PENDING, ACTIVE, FAILED, DISABLED } = InboundState;
const headline = () => document.querySelector(".pp-apply .pp-aph b")?.textContent;
const course = () => [...document.querySelectorAll(".pp-apply > div:not(.pp-aph)")].map((r) => [...r.querySelectorAll("span:not([class*=gl])")].map((x) => x.textContent).join(" "));
const now = async (states: Record<string, InboundState>, out: string[] = []) => {
  starts = states;
  down = out;
  await act(async () => void (await qc.refetchQueries({ queryKey: ["nodes"] })));
  await poll();
};
const saved = async () => {
  without = "nl3"; // the made-up fleet has it out of touch
  search = { tab: "servers" };
  starts = { de1: PENDING, de2: PENDING };
  await mount();
  await now(starts);
  expect(headline()).toBe("Applying on 2 nodes · 0 of 2");
};

it("says 'Applied on all nodes' once every node runs what was saved", async () => {
  await saved();
  await now({ de1: ACTIVE, de2: PENDING });
  expect(headline()).toBe("Applying on 2 nodes · 1 of 2");
  await now({});
  expect(headline()).toBe("Applied on all nodes");
  expect(course()).toEqual(["de1 applied", "de2 applied"]);
});

it.each([
  ["fails before the other has applied", { de1: FAILED, de2: PENDING }, "Applying on 2 nodes · 0 of 2"],
  ["fails after the other has applied", { de1: PENDING, de2: ACTIVE }, "Applying on 2 nodes · 1 of 2"],
])("a node that %s: no 'Applied on all nodes', and the node says it did not start", async (_name, between, meanwhile) => {
  await saved();
  await now(between);
  expect(headline()).toBe(meanwhile);
  await now({ de1: FAILED });
  expect(headline()).toBeUndefined();
  expect(course()).toEqual(["de1 Failed to start", "de2 applied"]);
});

it.each([
  ["before the other has applied", { de1: PENDING, de2: PENDING }, ["de1"]],
  ["after the other has applied", { de1: PENDING, de2: ACTIVE }, []],
])("a node that goes out of touch %s: no 'Applied on all nodes', and no 'applied' on it", async (_name, between, out) => {
  await saved();
  await now(between, out);
  expect(headline()).toMatch(/^Applying on 2 nodes/);
  await now({ de1: PENDING }, ["de1"]);
  expect(headline()).toBeUndefined();
  expect(course()).toEqual(["de2 applied", "de1 Node out of touch"]);
  // it comes back and starts the server: the course goes on and may end well
  await now({ de1: PENDING });
  expect(headline()).toBe("Applying on 2 nodes · 1 of 2");
  await now({});
  expect(headline()).toBe("Applied on all nodes");
});

it("a node that was out of touch before the save: no 'Applied on all nodes', and the course does not wait for it", async () => {
  without = "nl3";
  search = { tab: "servers" };
  down = ["de1"];
  await mount();
  await now({}, ["de1"]);
  expect(document.querySelector(".pp-apply")).toBeNull();
  await now({ de1: PENDING, de2: PENDING }, ["de1"]);
  expect(headline()).toBe("Applying on 2 nodes · 0 of 2");
  await now({ de1: PENDING }, ["de1"]);
  expect(headline()).toBeUndefined();
  expect(course()).toEqual(["de2 applied", "de1 Node out of touch"]);
});

it.each([
  ["that failed earlier", { de1: FAILED }, []],
  ["out of touch, running when last seen", {}, ["de1"]],
])("a node %s and is not of this course: no 'Applied on all nodes'", async (_name, before, out) => {
  without = "nl3";
  search = { tab: "servers" };
  starts = before;
  down = out;
  await mount();
  await now({ ...before, de2: PENDING }, out);
  expect(headline()).toBe("Applying on 1 node · 0 of 1");
  await now(before, out);
  expect(headline()).toBeUndefined();
  expect(course()).toEqual(["de2 applied"]);
});

it("a node that fails or is switched off while 'Applied on all nodes' is shown takes it away", async () => {
  await saved();
  await now({});
  expect(headline()).toBe("Applied on all nodes");
  await now({ de2: FAILED });
  expect(headline()).toBeUndefined();
  await now({ de2: DISABLED });
  expect(headline()).toBeUndefined();
  expect(course()).toEqual(["de1 applied", "de2 Off"]);
});

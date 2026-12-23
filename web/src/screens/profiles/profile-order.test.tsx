import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type AnchorHTMLAttributes } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { ListProfilesResponseSchema, ProfileSummarySchema, type SetProfileOrderRequest } from "@/gen/mistgate/admin/v1/profile_pb";
import { setLang } from "@/i18n";
import { en } from "@/i18n/en";
import { meQuery } from "@/lib/session";
import { ProfilesScreen } from "./list";
import { profileSnapshotQuery } from "./profiles-data";
import type { ProfilesSearch } from "./search";

const api = vi.hoisted(() => ({ listProfiles: vi.fn(), setProfileOrder: vi.fn() }));
vi.mock("@/lib/api", async (orig) => ({
  ...(await orig<object>()),
  profiles: { ...api, listProtocols: async () => ({ protocols: [{ id: "vless", displayName: "VLESS" }] }) },
  health: { getChecks: async () => ({ columns: [], rows: [], countryChecks: [] }) },
  nodes: { getFleetConnections: async () => ({ nodes: [] }) },
  relays: { listRelays: async () => ({ relays: [] }) },
  users: { listUsers: async () => ({ users: [], counts: { all: 2 } }) },
  groups: { listGroups: async () => ({ groups: [] }) },
}));
const navigate = vi.fn<(...args: unknown[]) => Promise<void>>();
let search: ProfilesSearch;
vi.mock("@tanstack/react-router", () => ({
  Link: ({ to, params: _params, ...props }: AnchorHTMLAttributes<HTMLAnchorElement> & { to: string; params?: unknown }) => <a href={to} {...props} />,
  useSearch: () => search,
  useNavigate: () => navigate,
}));

const profile = (id: string, name: string, protocol: string, nodeCount = 1) => create(ProfileSummarySchema, { id, name, protocol, nodeCount });
// The RPC returns name order; the automatic Profiles view groups by protocol before retaining that order.
const awg = profile("prf_awg", "AWG", "awg");
const hy = profile("prf_hy", "HY2", "hysteria2");
const tcpA = profile("prf_a", "TCP A", "vless");
const tcpB = profile("prf_b", "TCP B", "vless", 0);
const response = (savedProfileOrder: string[] = [], profiles = [awg, hy, tcpA, tcpB]) => create(ListProfilesResponseSchema, { profiles, savedProfileOrder });
const baseline = ["HY2", "TCP A", "TCP B", "AWG"];
let server: ReturnType<typeof response>;
let qc: QueryClient;
let root: Root;
let host: HTMLDivElement;

beforeAll(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
});
beforeEach(() => {
  setLang("en");
  search = {};
  server = response();
  api.listProfiles.mockImplementation(async () => server);
  api.setProfileOrder.mockImplementation(async ({ previousProfileIds, profileIds }: SetProfileOrderRequest) => {
    const current = new Set(server.profiles.map((p) => p.id));
    if (JSON.stringify(previousProfileIds) !== JSON.stringify(server.savedProfileOrder) ||
        (profileIds.length && (profileIds.length !== current.size || !profileIds.every((id) => current.delete(id))))) {
      throw new ConnectError("stale", Code.Aborted);
    }
    server = response(profileIds, server.profiles);
    return {};
  });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
});
afterEach(() => {
  act(() => root.unmount());
  qc.clear();
  host.remove();
  api.listProfiles.mockReset();
  api.setProfileOrder.mockReset();
  navigate.mockReset();
  vi.unstubAllGlobals();
  localStorage.clear();
});

async function settle() {
  for (let i = 0; i < 3; i++) await act(async () => void (await new Promise((resolve) => setTimeout(resolve, 0))));
}

async function mount(role = Role.OWNER) {
  qc.setQueryData(meQuery.queryKey, { admin: { id: "adm_1", role } } as never);
  await act(async () => root.render(<QueryClientProvider client={qc}><ProfilesScreen /></QueryClientProvider>));
  await settle();
}

const button = (label: string) => [...host.querySelectorAll("button")].find((b) => (b.getAttribute("aria-label") ?? b.textContent) === label);
const click = (label: string) => act(async () => button(label)!.click());
const names = () => [...host.querySelectorAll('[role="listitem"] .pv-n b')].map((el) => el.textContent);
const matrixNames = () => [...host.querySelectorAll(".pv-mr .pv-n b")].map((el) => el.textContent);
const edit = en["pf.order.edit"];
const cancel = en["common.cancel"];
const save = en["common.save"];
const reset = en["nv.order.reset"];
const reload = en["nv.order.reload"];

async function dragTo(grip: HTMLButtonElement, y: number) {
  for (const [i, row] of [...host.querySelectorAll("[data-order-row]")].entries()) {
    row.getBoundingClientRect = () => new DOMRect(0, i * 48, 400, 48);
  }
  grip.setPointerCapture = () => {};
  const send = (type: string, clientY: number) => grip.dispatchEvent(new PointerEvent(type, { bubbles: true, pointerId: 1, button: 0, pointerType: "mouse", clientY }));
  const source = grip.closest("[data-order-row]")!.getBoundingClientRect();
  await act(async () => void send("pointerdown", source.top + source.height / 2));
  const before = names();
  await act(async () => void send("pointermove", y));
  expect(names()).toEqual(before);
  await act(async () => void send("pointerup", y));
}

describe("saved profile order", () => {
  it("edits the existing rows without filters, preserves move focus and cancels back to the filtered list", async () => {
    search = { protocol: "vless", state: "idle", q: "TCP" };
    await mount();
    expect(names()).toEqual(["TCP B"]);
    const row = host.querySelector('[role="listitem"]');
    await click(edit);
    expect(host.querySelector('[data-order-row="prf_b"]')).toBe(row);
    expect(document.activeElement?.textContent).toBe(en["pf.order.title"]);
    expect(host.querySelector("input[type=search], .vp-p, .pq-at, .pv-seg, .pq-lnk, .pq-x")).toBeNull();
    expect(names()).toEqual(baseline);
    expect(button(save)?.disabled).toBe(true);

    const grip = button("Reorder TCP B")!;
    await dragTo(grip, 8);
    expect(names()).toEqual(["TCP B", "HY2", "TCP A", "AWG"]);
    expect(document.activeElement).toBe(grip);
    await act(async () => void grip.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true })));
    expect(names()).toEqual(["HY2", "TCP B", "TCP A", "AWG"]);
    expect(document.activeElement).toBe(grip);
    expect(host.querySelector('[role="status"]')?.textContent).toBe("TCP B moved to position 2 of 4");
    await click("Move TCP B up");
    expect(document.activeElement).toBe(grip); // the Up button reached the first row and became disabled
    expect(row?.textContent).toContain("Was 3");

    await click(cancel);
    expect(names()).toEqual(["TCP B"]);
    expect(host.querySelector('[role="listitem"]')).toBe(row);
    expect(host.querySelector<HTMLInputElement>("input[type=search]")?.value).toBe("TCP");
    expect(host.querySelector('.vp-p [aria-pressed="true"]')?.textContent).toContain("VLESS");
    expect(host.querySelector('.pq-st [aria-checked="true"]')?.textContent).toContain(en["pf.state.none"]);
    expect(document.activeElement).toBe(button(edit));
    expect(navigate).not.toHaveBeenCalled();
    expect(api.setProfileOrder).not.toHaveBeenCalled();
  });

  it("settles a middle-to-last drop from the visible preview when row heights change", async () => {
    server = response([], [hy, tcpA, tcpB]);
    await mount();
    await click(edit);
    const rows = [...host.querySelectorAll<HTMLElement>("[data-order-row]")];
    const preview = new Map([[rows[1], 46], [rows[2], -20]]);
    const animations = rows.map((row) => {
      const animate = vi.fn();
      row.animate = animate;
      row.getBoundingClientRect = () => {
        const ordered = [...row.parentElement!.children];
        const height = (el: Element) => el.textContent?.includes("Was ") ? 58 : 48;
        const top = ordered.slice(0, ordered.indexOf(row)).reduce((y, el) => y + height(el), 0);
        // The neighboring row may still be sliding when the pointer is released.
        return new DOMRect(0, top + (row.style.translate ? preview.get(row) ?? 0 : 0), 400, height(row));
      };
      return animate;
    });
    const grip = button("Reorder TCP A")!;
    grip.setPointerCapture = () => {};
    const send = (type: string, clientY: number) => grip.dispatchEvent(new PointerEvent(type, { bubbles: true, pointerId: 1, button: 0, clientY }));
    await act(async () => void send("pointerdown", 72));
    await act(async () => void send("pointermove", 122));
    expect(names()).toEqual(["HY2", "TCP A", "TCP B"]);
    await act(async () => void send("pointerup", 122));
    expect(names()).toEqual(["HY2", "TCP B", "TCP A"]);
    expect(rows.map((row) => row.style.translate)).toEqual(["", "", ""]);
    // TCP B was at y=76; its new layout starts at y=48, so settle down from +28, never above y=48.
    expect(animations[2]).toHaveBeenCalledWith([expect.objectContaining({ transform: "translateY(28px)" }), expect.anything()], expect.anything());
    expect(document.activeElement).toBe(grip);
  });

  it("enters from the matrix, saves individual IDs and restores the matrix with the saved order", async () => {
    search = { view: "where", protocol: "vless", q: "TCP", state: "idle" };
    server = response([tcpB.id]);
    await mount();
    expect(matrixNames()).toEqual(["TCP B", "TCP A"]);
    await click(edit);
    expect(host.querySelector(".pv-mx")).toBeNull();
    expect(names()).toEqual(["TCP B", "HY2", "TCP A", "AWG"]);
    await click("Move TCP A up");
    await click("Move TCP A up");
    await click(save);
    await settle();
    expect(api.setProfileOrder).toHaveBeenCalledExactlyOnceWith({ previousProfileIds: [tcpB.id], profileIds: [tcpA.id, tcpB.id, hy.id, awg.id] });
    expect(matrixNames()).toEqual(["TCP A", "TCP B"]);
    expect(document.activeElement).toBe(button(edit));
    expect(navigate).not.toHaveBeenCalled();
  });

  it("stages an accessible phone reset independently of cancel and clears the raw order only on save", async () => {
    vi.stubGlobal("matchMedia", (media: string) => ({ matches: media.includes("max-width"), addEventListener() {}, removeEventListener() {} }));
    const previous = [tcpB.id, "prf_deleted"];
    server = response(previous);
    await mount();
    expect(names()).toEqual(["TCP B", "HY2", "TCP A", "AWG"]);
    await click(edit);
    expect(button(reset)?.textContent).toBe(en["nv.order.resetShort"]);
    await click(reset);
    expect(names()).toEqual(baseline);
    expect(host.textContent).toContain(en["nv.order.resetPending"]);
    await click(cancel);
    expect(names()).toEqual(["TCP B", "HY2", "TCP A", "AWG"]);
    expect(api.setProfileOrder).not.toHaveBeenCalled();
    await click(edit);
    await click(reset);
    await click(save);
    await settle();
    expect(api.setProfileOrder).toHaveBeenCalledExactlyOnceWith({ previousProfileIds: previous, profileIds: [] });
    expect(names()).toEqual(baseline);
  });

  it("keeps the raw snapshot through polling and a stale save until explicit reload succeeds", async () => {
    const previous = [tcpB.id, "prf_deleted"];
    server = response(previous);
    await mount();
    await click(edit);
    await click("Move AWG up");
    const draft = ["TCP B", "HY2", "AWG", "TCP A"];
    const extra = profile("prf_extra", "Extra", "trusttunnel");
    server = response([hy.id], [awg, extra, hy, { ...tcpA, name: "TCP A renamed" }]);
    await act(async () => qc.refetchQueries({ queryKey: profileSnapshotQuery.queryKey }));
    await settle();
    expect(names()).toEqual(draft);
    await click(save);
    await settle();
    expect(api.setProfileOrder).toHaveBeenCalledExactlyOnceWith({ previousProfileIds: previous, profileIds: [tcpB.id, hy.id, awg.id, tcpA.id] });
    expect(host.querySelector('[role="alert"]')?.textContent).toBe(en["pf.order.conflict"]);
    expect(document.activeElement).toBe(button(reload));
    expect(button(save)).toBeUndefined();
    expect(button("Move AWG up")?.disabled).toBe(true);

    api.listProfiles.mockRejectedValueOnce(new ConnectError("offline", Code.Unavailable));
    await click(reload);
    await settle();
    expect(names()).toEqual(draft);
    expect(button(reload)?.disabled).toBe(false);
    await click(reload);
    await settle();
    expect(names()).toEqual(["HY2", "TCP A renamed", "AWG", "Extra"]);
    expect(document.activeElement?.textContent).toBe(en["pf.order.title"]);
    expect(host.querySelector('[role="alert"]')).toBeNull();
    expect(button(save)?.disabled).toBe(true);
    await click("Move Extra up");
    await click(save);
    await settle();
    expect(api.setProfileOrder).toHaveBeenNthCalledWith(2, { previousProfileIds: [hy.id], profileIds: [hy.id, tcpA.id, extra.id, awg.id] });
  });

  it("keeps name-only changes out of the frozen draft but saves the same IDs and displays the updated name", async () => {
    await mount();
    await click(edit);
    await click("Move TCP B up");
    server = response([], [awg, hy, tcpA, { ...tcpB, name: "TCP B renamed" }]);
    await act(async () => qc.invalidateQueries({ queryKey: ["profiles"] }));
    await settle();
    expect(names()).toEqual(["HY2", "TCP B", "TCP A", "AWG"]);
    await click(save);
    await settle();
    expect(names()).toEqual(["HY2", "TCP B renamed", "TCP A", "AWG"]);
  });

  it.each([Role.READONLY, Role.HELPER])("shows saved ranks but not editing controls to nonowners (%s)", async (role) => {
    server = response([awg.id, tcpB.id]);
    await mount(role);
    expect(names()).toEqual(["AWG", "TCP B", "HY2", "TCP A"]);
    expect(button(edit)).toBeUndefined();
  });

  it("does not offer editing for an empty fleet even with old saved IDs", async () => {
    server = response(["prf_deleted"], []);
    await mount();
    expect(host.textContent).toContain(en["pf.empty.title"]);
    expect(button(edit)).toBeUndefined();
  });
});

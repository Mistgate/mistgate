import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import { setLang } from "@/i18n";
import { en } from "@/i18n/en";
import { nodesQuery } from "@/lib/queries";
import { meQuery } from "@/lib/session";
import { updatesQuery } from "@/lib/updates";
import { NodesScreen, type NodesDemo } from "./nodes";

const api = vi.hoisted(() => ({ listNodes: vi.fn(), setNodeOrder: vi.fn() }));
vi.mock("@/lib/api", () => ({ basepath: "/", auth: { me: () => Promise.resolve({}) }, nodes: api }));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, className }: { children?: ReactNode; className?: string }) => <a className={className}>{children}</a>,
  useBlocker: () => ({ status: "idle" }),
  useSearch: () => ({}),
  useNavigate: () => vi.fn(),
}));
vi.mock("@/components/add-node", () => ({ useAddNode: () => vi.fn() }));
vi.mock("./nodes-load", () => ({ FleetLoad: () => <div>Fleet load</div> }));

const node = (name: string, status = NodeStatus.ONLINE) => ({
  id: `nod_${name}`, name, countryCode: "DE", location: "", provider: "", address: `${name}.example.net`, status,
  protocols: [], online: [], trafficTodayBytes: 0, hasMetrics: false, cpuPct: 0, uptimeS: 0, agentVersion: "0.3.1",
});
const fleet = [node("A"), node("B"), node("C", NodeStatus.DOWN), node("D")];
const response = (savedNodeOrder: string[] = [], nodes = fleet) => ({ nodes, savedNodeOrder, expectedAgentVersion: "0.3.1" });
let server = response();
let root: Root;
let host: HTMLDivElement;
let qc: QueryClient;

beforeAll(() => {
  Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
});
beforeEach(() => {
  setLang("en");
  server = response();
  api.listNodes.mockImplementation(async () => server);
  api.setNodeOrder.mockImplementation(async ({ nodeIds }: { nodeIds: string[] }) => {
    server = { ...server, savedNodeOrder: nodeIds };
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
  api.listNodes.mockReset();
  api.setNodeOrder.mockReset();
  localStorage.clear();
});

async function settle() {
  for (let i = 0; i < 3; i++) await act(async () => {
    await new Promise<void>((resolve) => window.setTimeout(resolve, 0));
  });
}

async function mount(role = Role.OWNER, demo?: NodesDemo) {
  qc.setQueryData(meQuery.queryKey, { admin: { id: "adm_1", role } } as never);
  qc.setQueryData(updatesQuery.queryKey, { nodes: [] } as never);
  qc.setQueryData(nodesQuery.queryKey, server as never);
  await act(async () => root.render(
    <QueryClientProvider client={qc}>
      <ToastProvider><NodesScreen demo={demo} /></ToastProvider>
    </QueryClientProvider>,
  ));
  await settle();
}

const button = (label: string) => [...host.querySelectorAll("button")].find((b) => (b.getAttribute("aria-label") ?? b.textContent) === label);
const click = (label: string) => act(async () => button(label)!.click());
const heading = (label: string) => [...host.querySelectorAll('[role="columnheader"]')].find((h) => h.textContent === label)!;
const clickHeading = (label: string) => act(async () => heading(label).querySelector("button")!.click());
const table = () => host.querySelector("section[data-select]")!;
const listNames = () => [...table().querySelectorAll("b.font-mono")].map((el) => el.textContent);
const press = (el: HTMLElement, key: string) => act(async () => void el.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true })));

async function dragTo(handle: HTMLButtonElement, y: number, cancel = false) {
  const rows = [...table().querySelectorAll("[data-order-row]")];
  for (const [i, row] of rows.entries()) row.getBoundingClientRect = () => new DOMRect(0, i * 48, 320, 48);
  // jsdom delivers the events directly to the grip instead of routing them via pointer capture.
  handle.setPointerCapture = () => {};
  const send = (type: string, clientY: number) => handle.dispatchEvent(new PointerEvent(type, { bubbles: true, pointerId: 1, pointerType: "mouse", button: 0, clientY }));
  const start = rows.indexOf(handle.closest("[data-order-row]")!) * 48 + 24;
  await act(async () => void send("pointerdown", start));
  await act(async () => void send("pointermove", y));
  await act(async () => void send(cancel ? "pointercancel" : "pointerup", y));
}

describe("saved node order", () => {
  it("keeps a temporary column sort separate from the saved order and restores it without writing", async () => {
    server = response(["nod_D", "nod_retired", "nod_B"], [fleet[2]!, fleet[3]!, fleet[0]!, fleet[1]!]);
    await mount();
    expect(listNames()).toEqual(["D", "B", "A", "C"]);
    expect(heading(en["nv.col.state"]).getAttribute("aria-sort")).toBe("none");
    await clickHeading(en["nodes.col.node"]);
    expect(listNames()).toEqual(["A", "B", "C", "D"]);
    expect(heading(en["nodes.col.node"]).getAttribute("aria-sort")).toBe("ascending");
    await click(en["nv.order.restoreView"]);
    expect(listNames()).toEqual(["D", "B", "A", "C"]);
    expect(api.setNodeOrder).not.toHaveBeenCalled();
  });

  it("edits the full fleet from a filtered list, supports drag and keyboard, and cancels without saving", async () => {
    await mount(Role.OWNER, { find: "B.example", view: "list" });
    expect(listNames()).toEqual(["B"]);
    const originalTable = table();
    const originalRow = table().querySelector('[data-order-row="nod_B"]');
    const stateHeader = heading(en["nv.col.state"]);
    await click(en["nv.order.edit"]);
    expect(table()).toBe(originalTable);
    expect(table().querySelector('[data-order-row="nod_B"]')).toBe(originalRow);
    expect(heading(en["nv.col.state"])).toBe(stateHeader);
    expect(stateHeader.querySelector("button")).toBeNull();
    expect(button(en["nv.select"])?.closest("[inert]")).not.toBeNull();
    expect(listNames()).toEqual(["C", "A", "B", "D"]);
    await dragTo(button("Reorder B")!, 60, true);
    expect(listNames()).toEqual(["C", "A", "B", "D"]);
    await dragTo(button("Reorder B")!, 60);
    expect(listNames()).toEqual(["C", "B", "A", "D"]);
    const grip = button("Reorder D")!;
    grip.focus();
    await press(grip, "ArrowUp");
    expect(listNames()).toEqual(["C", "B", "D", "A"]);
    expect(document.activeElement).toBe(button("Reorder D"));
    expect(host.querySelector("[role=status]")?.textContent).toBe("D moved to position 3 of 4");
    await click(en["common.cancel"]);
    expect(table()).toBe(originalTable);
    expect(listNames()).toEqual(["B"]);
    expect(document.activeElement).toBe(button(en["nv.order.edit"]));
    expect(api.setNodeOrder).not.toHaveBeenCalled();
    await click(en["nv.order.edit"]);
    expect(listNames()).toEqual(["C", "A", "B", "D"]);
  });

  it("saves a new order and only resets the saved order after an explicit save", async () => {
    await mount();
    await clickHeading(en["nodes.col.node"]);
    await click(en["nv.order.edit"]);
    await click("Move A up");
    await click(en["common.save"]);
    await settle();
    expect(api.setNodeOrder).toHaveBeenNthCalledWith(1, { nodeIds: ["nod_A", "nod_C", "nod_B", "nod_D"], previousNodeIds: [] });
    expect(listNames()).toEqual(["A", "C", "B", "D"]);
    expect(api.listNodes).toHaveBeenCalled();

    await click(en["nv.order.edit"]);
    await click(en["nv.order.reset"]);
    expect(listNames()).toEqual(["C", "A", "B", "D"]);
    expect(api.setNodeOrder).toHaveBeenCalledTimes(1);
    await click(en["common.cancel"]);
    expect(listNames()).toEqual(["A", "C", "B", "D"]);
    await click(en["nv.order.edit"]);
    await click(en["nv.order.reset"]);
    await click(en["common.save"]);
    await settle();
    expect(api.setNodeOrder).toHaveBeenNthCalledWith(2, { nodeIds: [], previousNodeIds: ["nod_A", "nod_C", "nod_B", "nod_D"] });
    expect(listNames()).toEqual(["C", "A", "B", "D"]);
    expect(heading(en["nv.col.state"]).getAttribute("aria-sort")).toBe("descending");
  });

  it("keeps the raw previous order and the full draft through polling and conflict until a successful explicit reload", async () => {
    server = response(["nod_B", "nod_retired", "nod_D"]);
    await mount();
    await click(en["nv.order.edit"]);
    await click("Move A up");
    server = response(["nod_C"], [node("E"), ...fleet]);
    await act(async () => qc.refetchQueries({ queryKey: nodesQuery.queryKey }));
    await settle();
    expect(listNames()).toEqual(["B", "A", "D", "C"]);
    api.setNodeOrder.mockRejectedValueOnce(new ConnectError("stale", Code.Aborted));
    await click(en["common.save"]);
    await settle();
    expect(api.setNodeOrder).toHaveBeenCalledExactlyOnceWith({ nodeIds: ["nod_B", "nod_A", "nod_D", "nod_C"], previousNodeIds: ["nod_B", "nod_retired", "nod_D"] });
    expect(host.querySelector("[role=alert]")?.textContent).toBe(en["nv.order.conflict"]);
    expect(listNames()).toEqual(["B", "A", "D", "C"]);
    expect(button(en["common.save"])).toBeUndefined();

    api.listNodes.mockRejectedValueOnce(new ConnectError("offline", Code.Unavailable));
    await click(en["nv.order.reload"]);
    await settle();
    expect(listNames()).toEqual(["B", "A", "D", "C"]);
    expect(button(en["nv.order.reload"])).toBeDefined();
    await click(en["nv.order.reload"]);
    await settle();
    expect(listNames()).toEqual(["C", "A", "B", "D", "E"]);
    expect(host.querySelector("[role=alert]")).toBeNull();
    await click("Move E up");
    await click(en["common.save"]);
    await settle();
    expect(api.setNodeOrder).toHaveBeenNthCalledWith(2, { nodeIds: ["nod_C", "nod_A", "nod_B", "nod_E", "nod_D"], previousNodeIds: ["nod_C"] });
  });

  it("leaves a draft editable and retryable after a non-conflict error", async () => {
    await mount();
    await click(en["nv.order.edit"]);
    await click("Move C down");
    api.setNodeOrder.mockRejectedValueOnce(new ConnectError("offline", Code.Unavailable));
    await click(en["common.save"]);
    await settle();
    expect(host.querySelector("[role=alert]")).not.toBeNull();
    expect(listNames()).toEqual(["A", "C", "B", "D"]);
    expect(button(en["nv.order.reload"])).toBeUndefined();
    await click("Move B up");
    await click(en["common.save"]);
    await settle();
    expect(api.setNodeOrder).toHaveBeenNthCalledWith(2, { nodeIds: ["nod_A", "nod_B", "nod_C", "nod_D"], previousNodeIds: [] });
    expect(listNames()).toEqual(["A", "B", "C", "D"]);
  });

  it("shows the saved order to helpers but does not let them edit it", async () => {
    server = response(["nod_D", "nod_B"]);
    await mount(Role.HELPER);
    expect(listNames()).toEqual(["D", "B", "A", "C"]);
    expect(button(en["nv.order.edit"])).toBeUndefined();
  });

  it("offers no order editor outside the list view", async () => {
    await mount(Role.OWNER, { view: "load" });
    expect(host.textContent).toContain("Fleet load");
    expect(button(en["nv.order.edit"])).toBeUndefined();
  });
});

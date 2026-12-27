import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { StepUpCancelled } from "@/components/step-up";
import type * as StepUpModule from "@/components/step-up";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { SubscriptionHostState } from "@/gen/mistgate/subhost/v1/subhost_pb";
import { en } from "@/i18n/en";
import { DomainsPage } from "./domains";

// Settings -> Domains: the subscription host card in each of its four states (design/adr/0018-panel-behind-nat.md).

const auth = vi.hoisted(() => ({ me: vi.fn() }));
const instance = vi.hoisted(() => ({ getInstance: vi.fn() }));
const nodes = vi.hoisted(() => ({ listNodes: vi.fn() }));
const stepUp = vi.hoisted(() => ({ beforeCall: vi.fn<() => Promise<void>>() }));
const subHost = vi.hoisted(() => ({
  getSubscriptionHost: vi.fn(),
  setSubscriptionHost: vi.fn(),
  startSubscriptionHostMove: vi.fn(),
  recoverSubscriptionHostNode: vi.fn(),
  finishSubscriptionHostChange: vi.fn(),
  cancelSubscriptionHostChange: vi.fn(),
  disableSubscriptionHost: vi.fn(),
  waiveSubscriptionHostCAA: vi.fn(),
  checkSubscriptionHostDomain: vi.fn(),
}));
vi.mock("@/lib/api", async (orig) => ({ ...(await orig<typeof import("@/lib/api")>()), auth, instance, nodes, subHost, subMirror: { listSubscriptionMirrors: async () => ({ mirrors: [], max: 8 }) }, routerGate: { getRouterGate: async () => ({}) } }));
vi.mock("@/components/step-up", async () => {
  const actual = await vi.importActual<typeof StepUpModule>("@/components/step-up");
  return {
    ...actual,
    useStepUp: () => {
      const guard = actual.useStepUp();
      return async <T,>(call: () => Promise<T>, what?: string) => {
        await stepUp.beforeCall();
        return guard(call, what);
      };
    },
  };
});
// the select as a native one: what matters here is what a pick does
vi.mock("@/components/ui/select", () => ({
  Select: ({ value, onValueChange, options, disabled, ...rest }: { value: string; onValueChange: (v: string) => void; options: { value: string; label: string }[]; disabled?: boolean; "aria-label": string }) => (
    <select aria-label={rest["aria-label"]} value={value} disabled={disabled} onChange={(e) => onValueChange(e.target.value)}>
      {options.map((o) => (
        <option key={o.value} value={o.value}>
          {o.label}
        </option>
      ))}
    </select>
  ),
}));

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});

let root: Root | null = null;
let host: HTMLDivElement | null = null;
const base = {
  domain: "", nodeId: "", nextNodeId: "", publicUrl: "", bridges: [], pending: [], caaRecord: "", caaStatus: "", lackingLink: [], siteName: "",
  ready: false, notReady: [] as string[], caaWaived: false, changeId: "", recovery: false, recoveryCleanupPending: false, nextSiteName: "",
  previousHostLost: false,
};
const withState = (state: SubscriptionHostState, more: object = {}) => subHost.getSubscriptionHost.mockResolvedValue({ host: { ...base, state, ...more } });

const oldBridge = { nodeId: "nod_a", up: false, sinceUnix: 0, downReason: "unreachable" };
const active = { domain: "sub.example.com", nodeId: "nod_a", bridges: [oldBridge], changeId: "active-host", ready: true };
const preparing = { ...active, changeId: "emergency-move", recovery: true, previousHostLost: true, nextNodeId: "nod_b", nextSiteName: "site.example.com" };
const offline = new ConnectError("sub_host_node_unfit: reason=offline", Code.FailedPrecondition);
const dnsMismatch = new ConnectError("sub_host_dns_mismatch: expected=203.0.113.1&found=198.51.100.9", Code.FailedPrecondition);
const matchingDns = { matches: true, found: ["203.0.113.2"], expected: ["203.0.113.2"] };

beforeEach(() => {
  stepUp.beforeCall.mockResolvedValue(undefined);
  auth.me.mockResolvedValue({ admin: { id: "adm_1", displayName: "Alice", role: Role.OWNER }, unavailable: [] });
  instance.getInstance.mockResolvedValue({ instance: { adminUrl: "https://admin.example/x/", subscriptionBase: "https://sub.example.com/s/" } });
  nodes.listNodes.mockResolvedValue({
    nodes: [
      { id: "nod_a", name: "de1", address: "203.0.113.1" },
      { id: "nod_b", name: "nl1", address: "203.0.113.2" },
      { id: "nod_c", name: "fi1", address: "fi1.example.com" },
    ],
  });
  subHost.checkSubscriptionHostDomain.mockResolvedValue({ matches: false, found: ["198.51.100.9"], expected: ["203.0.113.2"] });
});
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  for (const m of [auth, instance, nodes, subHost, stepUp]) Object.values(m).forEach((f) => f.mockReset());
});

const settle = () => act(async () => void (await new Promise((r) => setTimeout(r, 0))));
async function mount() {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <DomainsPage />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  for (let i = 0; i < 5; i++) await settle();
  return qc;
}
type HostLabel<K = keyof typeof en> = K extends `set.domains.subHost.${infer Key}` ? Key : never;
const label = (key: HostLabel) => en[`set.domains.subHost.${key}`];
const text = () => host?.textContent ?? "";
const dialog = () => document.querySelector<HTMLElement>("[role=dialog]");
const dialogText = () => dialog()?.textContent ?? "";
const byLabel = (scope: ParentNode | null, caption: string) =>
  [...(scope?.querySelectorAll<HTMLButtonElement>("button") ?? [])].find((b) => b.textContent?.trim() === caption);
const button = (caption: string) => byLabel(host, caption);
const action = (key: HostLabel) => byLabel(dialog(), label(key));
const closeX = () => dialog()?.querySelector<HTMLButtonElement>(`button[aria-label="${en["common.close"]}"]`) ?? undefined;
const field = (placeholder: string) => dialog()!.querySelector<HTMLInputElement>(`input[placeholder="${placeholder}"]`)!;
const select = (key: "node" | "moveTo") => dialog()!.querySelector<HTMLSelectElement>(`select[aria-label="${label(key)}"]`)!;
const flush = async () => {
  for (let i = 0; i < 3; i++) await settle();
};
async function click(b: HTMLButtonElement | undefined) {
  expect(b).toBeDefined();
  expect(b!.disabled).toBe(false);
  await act(async () => b!.click());
  await flush();
}
async function open(key: "wizard.configure" | "wizard.move" | "wizard.continueMove" | "wizard.continueDisable" | "turnOff") {
  const opener = button(label(key));
  opener?.focus();
  await click(opener);
  expect(dialog()).not.toBeNull();
  return opener!;
}
async function pick(id: string, key: "node" | "moveTo" = "moveTo") {
  const el = select(key);
  await act(async () => {
    el.value = id;
    el.dispatchEvent(new Event("change", { bubbles: true }));
  });
}
async function type(placeholder: string, value: string) {
  const el = field(placeholder);
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(el, value);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  });
}
async function refresh(qc: QueryClient, key: "host" | "record") {
  await act(async () => void (await qc.invalidateQueries(key === "host"
    ? { queryKey: ["subhost"], exact: true } : { queryKey: ["subhost", "record"] })));
  await flush();
}
const alert = () => dialog()?.querySelector<HTMLElement>("[role=alert]");
const enabled = (key: HostLabel) => action(key)?.disabled === false;

describe("Settings → Domains → subscription host", () => {
  it("off: opens the configuration form on demand", async () => {
    withState(SubscriptionHostState.OFF);
    await mount();
    expect(text()).toContain(label("title"));
    expect(text()).not.toContain(label("via"));
    expect(host!.querySelector('input[placeholder="sub.example.com"]')).toBeNull();
    await open("wizard.configure");
    expect(field("sub.example.com")).not.toBeNull();
    expect(select("node")).not.toBeNull();
    expect(action("enable")?.disabled).toBe(true);
    expect(action("saveAnyway")).toBeUndefined();
  });

  it("on and ready: the domain, the node, its bridge, the CAA record, move and turn off", async () => {
    withState(SubscriptionHostState.ON, {
      domain: "sub.example.com", nodeId: "nod_a", siteName: "www.example.com", ready: true,
      bridges: [{ nodeId: "nod_a", up: true, sinceUnix: 0 }], caaRecord: '0 issue "letsencrypt.org"', caaStatus: "absent",
    });
    await mount();
    expect(text()).toContain("sub.example.com");
    expect(text()).toContain("www.example.com");
    expect(text()).toContain(label("onNode").replace("{node}", "de1"));
    expect(text()).toContain(label("readyYes"));
    expect(text()).toContain(label("via"));
    const diagnostics = host!.querySelector<HTMLDetailsElement>("[data-card=subhost] details");
    expect(diagnostics?.open).toBe(false);
    expect(diagnostics?.textContent).toContain("www.example.com");
    expect(diagnostics?.textContent).toContain(label("caa.absent"));
    expect(button(label("wizard.move"))).toBeDefined();
    expect(button(label("turnOff"))).toBeDefined();
  });

  it("shows a readable connection failure, not a ready banner, when the active bridge is down", async () => {
    withState(SubscriptionHostState.ON, { ...active, ready: true, bridges: [{ ...oldBridge, downReason: "connect" }] });
    await mount();
    expect(host!.querySelector("[data-card=subhost] [role=alert]")?.textContent).toContain(label("bridge.connect"));
    expect(text()).not.toContain(label("readyYes"));
    await open("wizard.move");
    expect(dialogText()).toContain(label("bridge.connect"));
  });

  it("on, not ready: the steps still missing, the bridge's reason, and the old address kept", async () => {
    withState(SubscriptionHostState.ON, {
      domain: "sub.example.com", nodeId: "nod_a", notReady: ["bridge", "panel_cert"],
      bridges: [{ nodeId: "nod_a", up: false, sinceUnix: 0, downReason: "pin_mismatch" }],
      lackingLink: [{ nodeId: "nod_c", name: "fi1" }],
    });
    await mount();
    expect(text()).toContain(en["set.domains.subHost.readyNo"]);
    expect(text()).toContain(label("wizard.missing"));
    expect(text()).toContain(label("step.panel_cert"));
    expect(text()).not.toContain(label("step.host_offline"));
    expect(text()).toContain(en["set.domains.subHost.bridge.pin_mismatch"]);
    expect(text()).toContain(en["set.domains.subHost.updateAgent"].replace("{node}", "fi1"));
    expect(text()).not.toContain(en["set.domains.subHost.via"]);
  });

  it("turning off without an address asks first and continues in the same window", async () => {
    withState(SubscriptionHostState.ON, active);
    subHost.disableSubscriptionHost.mockResolvedValue({ host: { ...base, state: SubscriptionHostState.LEAVING } });
    await mount();
    await open("turnOff");
    const window = dialog();
    expect(dialogText()).not.toContain(label("noAddressAsk"));
    await click(action("turnOff"));
    expect(subHost.disableSubscriptionHost).not.toHaveBeenCalled();
    expect(dialogText()).toContain(label("noAddressAsk"));
    await click(action("noAddressYes"));
    expect(subHost.disableSubscriptionHost).toHaveBeenLastCalledWith({ publicUrl: "", force: true, expectedChangeId: active.changeId });
    expect(dialog()).toBe(window);
    expect(dialogText()).toContain(label("wizard.leavingNoUrl"));
    expect(dialogText()).not.toContain(label("pendingNone"));
  });

  it("turning off with a return address does not require force", async () => {
    withState(SubscriptionHostState.ON, active);
    const publicUrl = "https://panel.example.com";
    subHost.disableSubscriptionHost.mockResolvedValue({ host: { ...base, ...active, state: SubscriptionHostState.LEAVING, publicUrl } });
    await mount();
    await open("turnOff");
    await type(publicUrl, publicUrl);
    await click(action("turnOff"));
    expect(subHost.disableSubscriptionHost).toHaveBeenCalledWith({ publicUrl, force: false, expectedChangeId: active.changeId });
    expect(dialogText()).not.toContain(label("noAddressAsk"));
    expect(action("finish")).toBeDefined();
  });

  it("moving: opens DNS on demand, then receipts once DNS matches", async () => {
    withState(SubscriptionHostState.MOVING, {
      ...active, nextNodeId: "nod_b", pending: [{ nodeId: "nod_c", name: "fi1" }],
    });
    await mount();
    expect(text()).toContain(label("moving").replace("{from}", "de1").replace("{to}", "nl1"));
    expect(text()).not.toContain(label("pendingMove"));
    expect(subHost.checkSubscriptionHostDomain).not.toHaveBeenCalled();
    await open("wizard.continueMove");
    const rail = dialog()?.querySelector(`[aria-label="${label("wizard.steps")}"]`);
    expect([...rail!.querySelectorAll("button")].map((step) => step.getAttribute("aria-label"))).toEqual(
      [label("wizard.target"), label("wizard.preparation"), label("wizard.dns"), label("wizard.receipts")],
    );
    expect(rail?.querySelector('[aria-current="step"]')?.getAttribute("aria-label")).toBe(label("wizard.dns"));
    expect(dialogText()).toContain("198.51.100.9");
    expect(dialogText()).toContain("203.0.113.2");
    expect(dialogText()).not.toContain(label("pendingMove"));
    expect(subHost.checkSubscriptionHostDomain).toHaveBeenCalledWith({ nodeId: "nod_b", domain: active.domain }, { signal: expect.any(AbortSignal) });
    expect(action("wizard.cancelMove")).toBeDefined();

    subHost.checkSubscriptionHostDomain.mockResolvedValue(matchingDns);
    await click(action("wizard.checkDns"));
    expect(rail?.querySelector('[aria-current="step"]')?.getAttribute("aria-label")).toBe(label("wizard.receipts"));
    expect(dialogText()).toContain(label("pendingMove"));
    expect(dialogText()).toContain("fi1");
    expect(action("finish")).toBeDefined();
  });

  it("lists editable DNS records and keeps Check DNS available during a background refresh", async () => {
    const expected = ["203.0.113.2", "2001:db8::2"];
    const mismatch = { matches: false, found: [], expected };
    withState(SubscriptionHostState.MOVING, {
      ...preparing, bridges: [oldBridge, { nodeId: "nod_b", up: true, sinceUnix: 0 }],
    });
    subHost.checkSubscriptionHostDomain.mockResolvedValue(mismatch);
    const qc = await mount();
    await open("wizard.continueMove");
    const rows = [...dialog()!.querySelectorAll<HTMLTableRowElement>("table tbody tr")].map((row) => [...row.cells].map((cell) => cell.textContent));
    expect(rows).toEqual([
      ["A", preparing.domain, expected[0]], ["AAAA", preparing.domain, expected[1]],
      ["A", preparing.nextSiteName, expected[0]], ["AAAA", preparing.nextSiteName, expected[1]],
    ]);
    expect(dialogText()).toContain(label("wizard.dnsProvider"));
    expect(dialogText()).toContain(label("wizard.noDnsAddresses"));
    expect(dialogText()).toMatch(/Remove any A or AAAA value not listed.*Leave CAA records/);

    let rejectCheck!: (error: ConnectError) => void;
    subHost.checkSubscriptionHostDomain.mockImplementationOnce(() => new Promise((_, reject) => { rejectCheck = reject; }));
    await act(async () => { void qc.refetchQueries({ queryKey: ["subhost", "record"] }); });
    await flush();
    expect(subHost.checkSubscriptionHostDomain).toHaveBeenCalledTimes(2);
    expect(enabled("wizard.checkDns")).toBe(true);
    expect(dialogText()).toContain(label("wizard.noDnsAddresses"));
    expect(action("wizard.checkingDns")).toBeUndefined();

    await click(action("wizard.checkDns"));
    expect(action("wizard.checkingDns")?.disabled).toBe(true);
    expect(subHost.checkSubscriptionHostDomain).toHaveBeenCalledTimes(2);
    await act(async () => rejectCheck(new ConnectError("DNS unavailable", Code.Unavailable)));
    await flush();
    expect(alert()?.textContent).toContain(label("wizard.failure"));
    expect(alert()?.parentElement).toBe(document.activeElement);
    expect(enabled("wizard.checkDns")).toBe(true);
    expect(dialog()!.querySelector("table")).not.toBeNull();
  });

  it("lets a normal move ask the server to finish despite mismatched DNS, without forcing the first request", async () => {
    withState(SubscriptionHostState.MOVING, { ...active, nextNodeId: "nod_b" });
    subHost.finishSubscriptionHostChange
      .mockRejectedValueOnce(dnsMismatch)
      .mockResolvedValueOnce({ host: { ...base, state: SubscriptionHostState.ON, domain: active.domain, nodeId: "nod_b" } });
    await mount();
    await open("wizard.continueMove");
    expect(action("forceYes")).toBeUndefined();
    await click(action("wizard.tryFinish"));
    expect(subHost.finishSubscriptionHostChange).not.toHaveBeenCalled();
    await click(action("finish"));
    expect(subHost.finishSubscriptionHostChange).toHaveBeenNthCalledWith(1, { force: false, expectedChangeId: active.changeId });
    expect(alert()?.textContent).toContain(label("wizard.failure"));
    expect(action("finish")?.type).toBe("submit");
    expect(action("forceYes")?.type).toBe("button");
    expect(dialogText()).not.toContain(label("forceAsk"));
    await click(action("forceYes"));
    expect(subHost.finishSubscriptionHostChange).toHaveBeenCalledTimes(1);
    expect(dialogText()).toContain(label("forceAsk"));
    await click(action("forceYes"));
    expect(subHost.finishSubscriptionHostChange).toHaveBeenNthCalledWith(2, { force: true, expectedChangeId: active.changeId });
    expect(dialog()).toBeNull();
  });

  it("withdraws Finish anyway when DNS starts matching after a checked refusal", async () => {
    withState(SubscriptionHostState.MOVING, { ...active, nextNodeId: "nod_b" });
    subHost.finishSubscriptionHostChange.mockRejectedValueOnce(dnsMismatch);
    const qc = await mount();
    await open("wizard.continueMove");
    await click(action("wizard.tryFinish"));
    await click(action("finish"));
    expect(enabled("forceYes")).toBe(true);

    subHost.checkSubscriptionHostDomain.mockResolvedValue(matchingDns);
    await refresh(qc, "record");
    expect(alert()).toBeNull();
    expect(action("forceYes")).toBeUndefined();
    expect(action("finish")?.type).toBe("submit");
    subHost.finishSubscriptionHostChange.mockResolvedValueOnce({ host: { ...base, state: SubscriptionHostState.ON } });
    await click(action("finish"));
    expect(subHost.finishSubscriptionHostChange).toHaveBeenNthCalledWith(2, { force: false, expectedChangeId: active.changeId });
  });

  it.each([
    { state: SubscriptionHostState.MOVING, opener: "wizard.continueMove" },
    { state: SubscriptionHostState.LEAVING, opener: "wizard.continueDisable" },
  ] as const)("uses checked Finish after polling clears pending receipts ($opener)", async ({ state, opener }) => {
    const saved = { ...active, nextNodeId: "nod_b", publicUrl: "https://panel.example.com" };
    withState(state, { ...saved, pending: [{ nodeId: "nod_c", name: "fi1" }] });
    subHost.checkSubscriptionHostDomain.mockResolvedValue(matchingDns);
    subHost.finishSubscriptionHostChange
      .mockRejectedValueOnce(new ConnectError("sub_host_nodes_pending: nodes=nod_c", Code.FailedPrecondition))
      .mockResolvedValueOnce({ host: { ...base, state: state === SubscriptionHostState.MOVING ? SubscriptionHostState.ON : SubscriptionHostState.OFF } });
    const qc = await mount();
    await open(opener);
    await click(action("finish"));
    expect(action("finish")?.type).toBe("submit");
    await click(action("forceYes"));
    expect(dialogText()).toContain(label("forceAsk"));
    expect(subHost.finishSubscriptionHostChange).toHaveBeenCalledTimes(1);

    withState(state, saved);
    await refresh(qc, "host");
    expect(alert()).toBeNull();
    expect(action("forceYes")).toBeUndefined();
    expect(dialogText()).toContain(label("pendingNone"));
    expect(action("finish")?.type).toBe("submit");
    await click(action("finish"));
    expect(subHost.finishSubscriptionHostChange).toHaveBeenNthCalledWith(2, { force: false, expectedChangeId: active.changeId });
  });

  it("advises replacing a never-activated host without offering initial SSH preparation", async () => {
    withState(SubscriptionHostState.ON, { ...active, ready: false });
    subHost.startSubscriptionHostMove.mockRejectedValueOnce(offline);
    await mount();
    await open("wizard.move");
    await pick("nod_b");
    await click(action("move"));
    expect(alert()?.textContent).toContain(en["subhost.unfit.offline"]);
    expect(dialogText()).toContain(en["subhost.recovery.host_never_ready"]);
    expect(action("recoveryPrepare")).toBeUndefined();
    expect(action("wizard.prepareConfirm")).toBeUndefined();
    expect(enabled("move")).toBe(true);
    expect(subHost.startSubscriptionHostMove).toHaveBeenCalledExactlyOnceWith({ nodeId: "nod_b", siteName: "", expectedChangeId: active.changeId });

    await click(action("wizard.close"));
    await open("turnOff");
    expect(field("https://panel.example.com")).toBeNull();
    await click(action("turnOff"));
    expect(dialogText()).toContain(label("wizard.disableUnactivated"));
    expect(dialogText()).not.toContain(label("noAddressAsk"));
    expect(subHost.disableSubscriptionHost).not.toHaveBeenCalled();
    subHost.disableSubscriptionHost.mockResolvedValueOnce({ host: { ...base, state: SubscriptionHostState.OFF } });
    await click(action("turnOff"));
    expect(subHost.disableSubscriptionHost).toHaveBeenCalledExactlyOnceWith({ publicUrl: "", force: false, expectedChangeId: active.changeId });
    expect(dialog()).toBeNull();
    expect(button(label("wizard.configure"))).toBeDefined();
  });

  it("shows the offline refusal beside the SSH action and invalidates consent when editing the target", async () => {
    withState(SubscriptionHostState.ON, active);
    subHost.startSubscriptionHostMove.mockRejectedValue(offline);
    await mount();
    await open("wizard.move");
    await pick("nod_b");
    await type("www.example.com", "site.example.com");
    await click(action("move"));

    expect(subHost.startSubscriptionHostMove).toHaveBeenCalledExactlyOnceWith({
      nodeId: "nod_b", siteName: "site.example.com", expectedChangeId: active.changeId,
    });
    const failure = alert();
    expect(failure?.textContent).toContain(label("wizard.failure"));
    expect(failure?.textContent).toContain(en["err.sub_host_node_unfit"].replace("{reason}", en["subhost.unfit.offline"]));
    expect(failure?.parentElement).toBe(document.activeElement);
    expect(action("recoveryPrepare")).toBeDefined();
    expect(action("wizard.prepareConfirm")).toBeUndefined();

    await click(action("recoveryPrepare"));
    expect(subHost.startSubscriptionHostMove).toHaveBeenCalledTimes(1);
    expect(dialogText()).toContain(label("recoveryPrepareAsk").replace("{node}", "nl1"));
    await click(action("recoveryBack"));
    await click(action("wizard.editNode"));
    expect(select("moveTo").value).toBe("nod_b");
    expect(field("www.example.com").value).toBe("site.example.com");
    await pick("nod_c");
    expect(action("wizard.prepareConfirm")).toBeUndefined();
    expect(action("recoveryPrepare")).toBeUndefined();

    await click(action("move"));
    expect(subHost.startSubscriptionHostMove).toHaveBeenNthCalledWith(2, {
      nodeId: "nod_c", siteName: "site.example.com", expectedChangeId: active.changeId,
    });
    await click(action("recoveryPrepare"));
    expect(dialogText()).toContain(label("recoveryPrepareAsk").replace("{node}", "fi1"));
    expect(subHost.startSubscriptionHostMove).toHaveBeenCalledTimes(2);
  });

  it("after an SSH timeout, asks for new consent and retries only the saved target with its new ID", async () => {
    withState(SubscriptionHostState.ON, active);
    subHost.startSubscriptionHostMove
      .mockRejectedValueOnce(offline)
      .mockImplementationOnce(async () => {
        withState(SubscriptionHostState.MOVING, preparing);
        throw new ConnectError("sub_host_recovery_failed: reason=ssh_connection_timeout", Code.DeadlineExceeded);
      })
      .mockResolvedValueOnce({ host: { ...base, ...preparing, state: SubscriptionHostState.MOVING } });
    await mount();
    await open("wizard.move");
    await pick("nod_b");
    await type("www.example.com", `${preparing.nextSiteName.toUpperCase()}.`);

    await click(action("move"));
    await click(action("recoveryPrepare"));
    const confirm = action("wizard.prepareConfirm");
    const description = confirm?.getAttribute("aria-describedby");
    expect(description && document.getElementById(description)?.textContent).toContain(label("recoveryPrepareAsk").replace("{node}", "nl1"));
    await click(action("wizard.prepareConfirm"));
    expect(subHost.startSubscriptionHostMove).toHaveBeenNthCalledWith(2, {
      nodeId: preparing.nextNodeId, siteName: `${preparing.nextSiteName.toUpperCase()}.`, expectedChangeId: active.changeId, recoverViaSsh: true,
    });
    expect(alert()?.textContent).toContain(en["subhost.recovery.ssh_connection_timeout"]);
    expect(dialogText()).toContain(label("recoveryWaiting").replace("{node}", "nl1"));
    expect(subHost.checkSubscriptionHostDomain).not.toHaveBeenCalled();
    expect(action("recoveryRepair")).toBeUndefined();
    expect(action("wizard.prepareConfirm")).toBeUndefined();
    expect(action("wizard.editNode")).toBeUndefined();

    await click(action("recoveryRetry"));
    expect(subHost.startSubscriptionHostMove).toHaveBeenCalledTimes(2);
    await click(action("wizard.prepareConfirm"));
    expect(subHost.startSubscriptionHostMove).toHaveBeenNthCalledWith(3, {
      nodeId: preparing.nextNodeId, siteName: preparing.nextSiteName, expectedChangeId: preparing.changeId, recoverViaSsh: true,
    });
  });

  it("diagnoses the successor bridge separately and retires an obsolete preparation refusal", async () => {
    const successorBridge = { nodeId: "nod_b", up: false, downReason: "pin_mismatch", sinceUnix: 0 };
    const down = { ...preparing, bridges: [oldBridge, successorBridge] };
    const up = { ...preparing, bridges: [oldBridge, { ...successorBridge, up: true }] };
    withState(SubscriptionHostState.MOVING, down);
    subHost.startSubscriptionHostMove.mockImplementationOnce(async () => {
      subHost.getSubscriptionHost.mockRejectedValue(new ConnectError("network unavailable", Code.Unavailable));
      throw new ConnectError("sub_host_recovery_failed: reason=ssh_connection_timeout", Code.DeadlineExceeded);
    });
    const qc = await mount();
    await open("wizard.continueMove");
    expect(dialogText()).toContain(label("bridge.unreachable"));
    expect(dialogText()).toContain(label("wizard.successorBridgeDown").replace("{node}", "nl1").replace("{reason}", label("bridge.pin_mismatch")));
    expect(dialogText()).toContain(label("recoveryWaiting").replace("{node}", "nl1"));
    expect(dialogText()).toContain(label("wizard.preparationSiteDns").replace("{site}", preparing.nextSiteName));
    expect(dialogText()).not.toContain(label("wizard.dnsProvider"));
    expect(subHost.checkSubscriptionHostDomain).not.toHaveBeenCalled();
    await click(action("recoveryRetry"));
    await click(action("wizard.prepareConfirm"));
    expect(alert()?.textContent).toContain(en["subhost.recovery.ssh_connection_timeout"]);
    expect(enabled("wizard.refresh")).toBe(true);
    expect(action("wizard.checkDns")).toBeUndefined();

    withState(SubscriptionHostState.MOVING, up);
    await refresh(qc, "host");
    expect(alert()).toBeNull();
    expect(enabled("wizard.checkDns")).toBe(true);
    withState(SubscriptionHostState.MOVING, down);
    await refresh(qc, "host");
    expect(enabled("recoveryRetry")).toBe(true);
    expect(alert()).toBeNull();
  });

  it("closing and reopening a saved recovery does not cancel it or retry SSH", async () => {
    withState(SubscriptionHostState.MOVING, preparing);
    const qc = await mount();
    const opener = await open("wizard.continueMove");
    await click(action("recoveryRetry"));
    expect(action("wizard.prepareConfirm")).toBeDefined();
    await click(closeX());
    expect(dialog()).toBeNull();
    expect(document.activeElement).toBe(opener);
    await refresh(qc, "host");
    expect(dialog()).toBeNull();
    await open("wizard.continueMove");
    expect(dialogText()).toContain(label("recoveryWaiting").replace("{node}", "nl1"));
    expect(action("recoveryRetry")).toBeDefined();
    expect(action("wizard.prepareConfirm")).toBeUndefined();
    expect(subHost.cancelSubscriptionHostChange).not.toHaveBeenCalled();
    expect(subHost.startSubscriptionHostMove).not.toHaveBeenCalled();
    expect(subHost.checkSubscriptionHostDomain).not.toHaveBeenCalled();
  });

  it("requires matching DNS and receipts for recovery and only skips the explicitly confirmed previous host", async () => {
    const previous = { nodeId: "nod_a", name: "de1" };
    const pending = { nodeId: "nod_c", name: "fi1" };
    const successor = { nodeId: "nod_b", name: "nl1" };
    const moving = {
      domain: "sub.example.com", nextSiteName: "site.example.com", nodeId: previous.nodeId, nextNodeId: "nod_b", recovery: true,
      changeId: "emergency-move", previousHostLost: true,
      bridges: [{ nodeId: previous.nodeId, up: false, sinceUnix: 0 }, { nodeId: "nod_b", up: true, sinceUnix: 0 }],
      pending: [previous, successor, pending],
    };
    withState(SubscriptionHostState.MOVING, moving);
    const qc = await mount();
    await open("wizard.continueMove");
    expect(subHost.checkSubscriptionHostDomain).toHaveBeenCalledWith(
      { nodeId: "nod_b", domain: moving.domain, siteName: moving.nextSiteName },
      { signal: expect.any(AbortSignal) },
    );
    expect(action("recoveryRepair")).toBeUndefined();
    expect(action("recoverySkipPrevious")).toBeUndefined();
    expect(enabled("finish")).toBe(false);
    expect(action("wizard.tryFinish")).toBeUndefined();

    subHost.checkSubscriptionHostDomain.mockResolvedValue(matchingDns);
    await refresh(qc, "record");
    expect(dialog()!.querySelector("#subhost-pending-ssh")?.textContent).toBe(label("wizard.manualRecovery"));
    expect(dialog()!.querySelector("#subhost-pending-waiting")?.textContent).toBe(label("pendingMove"));
    expect(dialog()!.querySelector("#subhost-pending-unavailable")?.textContent).toBe(label("wizard.hostUnavailable"));
    expect(action("finish")).toBeUndefined();
    const rows = [...dialog()!.querySelectorAll("section ul li")];
    expect(rows.find((row) => row.textContent?.includes(previous.name))?.textContent).toContain(label("wizard.previousHost"));
    expect(rows.find((row) => row.textContent?.includes(successor.name))?.textContent).toContain(label("wizard.nextHost"));
    expect(rows.filter((row) => row.querySelector("button")).map((row) => row.querySelector("b")?.textContent)).toEqual([pending.name]);
    expect(action("recoverySkipPrevious")).toBeUndefined();
    await click(action("recoveryRepair"));
    expect(subHost.recoverSubscriptionHostNode).not.toHaveBeenCalled();
    expect(dialogText()).toContain(label("recoveryRepairAsk").replace("{node}", "fi1"));
    subHost.recoverSubscriptionHostNode.mockRejectedValueOnce(new ConnectError("sub_host_recovery_failed: reason=ssh_access_missing", Code.FailedPrecondition));
    await click(action("recoveryConfirm"));
    expect(subHost.recoverSubscriptionHostNode).toHaveBeenCalledWith({ nodeId: pending.nodeId, expectedChangeId: moving.changeId });
    expect(alert()?.textContent).toContain(en["subhost.recovery.ssh_access_missing"]);
    expect(action("recoverySkipPrevious")).toBeUndefined();
    const retry = label("wizard.retryRepair").replace("{node}", "fi1");
    await click(byLabel(dialog(), retry));
    expect(subHost.recoverSubscriptionHostNode).toHaveBeenCalledTimes(1);
    expect(dialogText()).toContain(label("recoveryRepairAsk").replace("{node}", "fi1"));
    subHost.recoverSubscriptionHostNode.mockImplementationOnce(async () => {
      const updated = { ...moving, pending: [previous] };
      withState(SubscriptionHostState.MOVING, updated);
      return { host: { ...base, ...updated, state: SubscriptionHostState.MOVING } };
    });
    await click(action("recoveryConfirm"));
    expect(subHost.recoverSubscriptionHostNode).toHaveBeenNthCalledWith(2, { nodeId: pending.nodeId, expectedChangeId: moving.changeId });

    await click(action("recoverySkipPrevious"));
    expect(subHost.finishSubscriptionHostChange).not.toHaveBeenCalled();
    expect(dialogText()).toContain(label("recoverySkipPreviousAsk").replace("{node}", "de1"));

    subHost.checkSubscriptionHostDomain.mockResolvedValueOnce({ ...matchingDns, matches: false });
    await refresh(qc, "record");
    expect(action("recoveryConfirm")).toBeUndefined();
    expect(action("recoverySkipPrevious")).toBeUndefined();
    expect(enabled("finish")).toBe(false);
    await refresh(qc, "record");
    expect(action("recoveryConfirm")).toBeUndefined();

    subHost.finishSubscriptionHostChange.mockRejectedValueOnce(new ConnectError("sub_host_next_not_ready: not_ready=site_cert%2Ccaa", Code.FailedPrecondition));
    await click(action("recoverySkipPrevious"));
    await click(action("recoveryConfirm"));
    expect(subHost.finishSubscriptionHostChange).toHaveBeenCalledExactlyOnceWith({ skipPreviousHost: true, expectedChangeId: moving.changeId });
    expect(alert()?.textContent).toContain("The move can’t be completed yet. What’s blocking it: The node’s site has no public certificate; The panel couldn’t confirm a DNS CAA record that restricts certificate issuance to its Let’s Encrypt account.");
    expect(action("forceYes")).toBeUndefined();
    expect(action("recoverySkipPrevious")).toBeDefined();
  });

  it("retires only the repaired node’s refusal after a background receipt arrives", async () => {
    const repaired = { nodeId: "nod_c", name: "fi1" };
    const other = { nodeId: "nod_d", name: "se1" };
    const moving = { ...preparing, bridges: [oldBridge, { nodeId: "nod_b", up: true, sinceUnix: 0 }] };
    withState(SubscriptionHostState.MOVING, { ...moving, pending: [repaired, other] });
    subHost.checkSubscriptionHostDomain.mockResolvedValue(matchingDns);
    subHost.recoverSubscriptionHostNode.mockRejectedValueOnce(
      new ConnectError("sub_host_recovery_failed: reason=ssh_access_missing", Code.FailedPrecondition),
    );
    const qc = await mount();
    await open("wizard.continueMove");
    await click(action("recoveryRepair"));
    await click(action("recoveryConfirm"));
    expect(alert()?.textContent).toContain(en["subhost.recovery.ssh_access_missing"]);
    expect(byLabel(dialog(), label("wizard.retryRepair").replace("{node}", repaired.name))).toBeDefined();

    withState(SubscriptionHostState.MOVING, { ...moving, pending: [other] });
    await refresh(qc, "host");
    expect(alert()).toBeNull();
    expect(dialogText()).not.toContain(repaired.name);
    expect(dialogText()).toContain(other.name);
    expect(action("recoveryRepair")?.type).toBe("button");
    expect(subHost.recoverSubscriptionHostNode).toHaveBeenCalledExactlyOnceWith({ nodeId: repaired.nodeId, expectedChangeId: moving.changeId });
  });

  it("moves nodes with unsupported agents out of the SSH actions until the operator has updated them", async () => {
    const previous = { nodeId: "nod_a", name: "de1" };
    const blocked = { nodeId: "nod_c", name: "fi1" };
    const other = { nodeId: "nod_d", name: "se1" };
    const moving = {
      ...preparing, bridges: [oldBridge, { nodeId: "nod_b", up: true, sinceUnix: 0 }],
      pending: [previous, blocked, other],
    };
    withState(SubscriptionHostState.MOVING, moving);
    subHost.checkSubscriptionHostDomain.mockResolvedValue(matchingDns);
    subHost.recoverSubscriptionHostNode.mockRejectedValueOnce(new ConnectError("sub_host_recovery_failed: reason=node_agent_version_unsupported", Code.FailedPrecondition));
    await mount();
    await open("wizard.continueMove");
    const blockedRow = () => dialog()!.querySelector("#subhost-node-nod_c")?.closest("li");
    await click(byLabel(blockedRow() ?? null, label("recoveryRepair")));
    await click(action("recoveryConfirm"));
    expect(alert()?.textContent).toContain(en["subhost.recovery.node_agent_version_unsupported"]);
    expect(blockedRow()?.closest("section")?.querySelector("h3")?.textContent).toBe(label("wizard.agentNeedsUpdate"));
    const guide = blockedRow()?.closest("section")?.querySelector("a");
    expect(guide?.textContent).toBe(label("wizard.manualUpdateGuide"));
    expect(guide?.getAttribute("href")).toBe("https://mistgate.app/operations/updates/#old-agents-update-by-hand-once");
    expect(guide?.getAttribute("target")).toBe("_blank");
    expect(byLabel(blockedRow() ?? null, label("recoveryRepair"))).toBeUndefined();
    expect(action("finish")).toBeUndefined();
    expect(dialogText()).not.toContain(label("pendingMove"));
    expect(enabled("recoveryRepair")).toBe(true);
    expect(byLabel(dialog(), label("wizard.retryRepair").replace("{node}", blocked.name))).toBeUndefined();

    await click(action("wizard.retryAfterUpdate"));
    expect(subHost.recoverSubscriptionHostNode).toHaveBeenCalledTimes(1);
    expect(dialogText()).toContain(label("recoveryRepairAsk").replace("{node}", blocked.name));
    subHost.recoverSubscriptionHostNode.mockResolvedValueOnce({ host: { ...base, ...moving, state: SubscriptionHostState.MOVING, pending: [previous] } });
    await click(action("recoveryConfirm"));
    expect(subHost.recoverSubscriptionHostNode).toHaveBeenNthCalledWith(2, { nodeId: blocked.nodeId, expectedChangeId: moving.changeId });
    expect(enabled("recoverySkipPrevious")).toBe(true);
    expect(dialogText()).not.toContain(label("pendingMove"));
  });

  it("finishes recovery without force or skip after matching DNS and all receipts", async () => {
    withState(SubscriptionHostState.MOVING, {
      ...preparing, ready: false, bridges: [oldBridge, { nodeId: "nod_b", up: true, sinceUnix: 0 }],
    });
    subHost.checkSubscriptionHostDomain.mockResolvedValue(matchingDns);
    subHost.finishSubscriptionHostChange.mockResolvedValue({ host: { ...base, state: SubscriptionHostState.ON, domain: preparing.domain, nodeId: "nod_b" } });
    await mount();
    await open("wizard.continueMove");
    expect(dialogText()).toContain(label("pendingNone"));
    await click(action("finish"));
    expect(subHost.finishSubscriptionHostChange).toHaveBeenCalledExactlyOnceWith({ expectedChangeId: preparing.changeId });
    expect(dialog()).toBeNull();
    expect(text()).toContain(label("onNode").replace("{node}", "nl1"));
  });

  it("requires fresh DNS after reopening and seeing the successor bridge return", async () => {
    const bridge = { nodeId: "nod_b", up: true, sinceUnix: 0 };
    const moving = { ...preparing, bridges: [oldBridge, bridge], pending: [{ nodeId: "nod_a", name: "de1" }] };
    withState(SubscriptionHostState.MOVING, moving);
    subHost.checkSubscriptionHostDomain.mockResolvedValue(matchingDns);
    const qc = await mount();
    await open("wizard.continueMove");
    expect(enabled("recoverySkipPrevious")).toBe(true);
    await click(action("wizard.close"));

    withState(SubscriptionHostState.MOVING, { ...moving, bridges: [oldBridge, { ...bridge, up: false }] });
    await refresh(qc, "host");
    await open("wizard.continueMove");
    expect(action("recoverySkipPrevious")).toBeUndefined();
    let reply!: (result: typeof matchingDns) => void;
    subHost.checkSubscriptionHostDomain.mockImplementationOnce(() => new Promise((resolve) => { reply = resolve; }));
    withState(SubscriptionHostState.MOVING, moving);
    await refresh(qc, "host");
    expect(subHost.checkSubscriptionHostDomain).toHaveBeenCalledTimes(2);
    expect(action("recoverySkipPrevious")).toBeUndefined();
    expect(enabled("finish")).toBe(false);
    await act(async () => reply(matchingDns));
    await flush();
    expect(enabled("recoverySkipPrevious")).toBe(true);
  });

  it("withdraws skip consent when the old agent reconnects even if its bridge is still down", async () => {
    const moving = {
      ...preparing, bridges: [oldBridge, { nodeId: "nod_b", up: true, sinceUnix: 0 }],
      pending: [{ nodeId: "nod_a", name: "de1" }],
    };
    withState(SubscriptionHostState.MOVING, moving);
    subHost.checkSubscriptionHostDomain.mockResolvedValue(matchingDns);
    const qc = await mount();
    await open("wizard.continueMove");
    await click(action("recoverySkipPrevious"));
    expect(action("recoveryConfirm")).toBeDefined();
    withState(SubscriptionHostState.MOVING, { ...moving, previousHostLost: false });
    await refresh(qc, "host");
    expect(action("recoveryConfirm")).toBeUndefined();
    expect(action("recoverySkipPrevious")).toBeUndefined();
    expect(dialog()!.querySelector("#subhost-pending-unavailable")).toBeNull();
    expect(dialog()!.querySelector("#subhost-node-nod_a")?.closest("section")?.querySelector("h3")?.textContent).toBe(label("pendingMove"));
    expect(subHost.finishSubscriptionHostChange).not.toHaveBeenCalled();
  });

  it("recognizes saved cancellation cleanup on reopening and requires fresh consent to retry it", async () => {
    withState(SubscriptionHostState.MOVING, preparing);
    subHost.cancelSubscriptionHostChange
      .mockImplementationOnce(async () => {
        withState(SubscriptionHostState.MOVING, { ...preparing, recoveryCleanupPending: true });
        throw new ConnectError("sub_host_recovery_failed: reason=ssh_connection_failed", Code.FailedPrecondition);
      })
      .mockResolvedValueOnce({ host: { ...base, ...active, state: SubscriptionHostState.ON } });
    await mount();
    await open("wizard.continueMove");
    expect(action("wizard.skipCleanup")).toBeUndefined();
    await click(action("wizard.cancelMove"));
    expect(dialogText()).toContain(label("wizard.recoveryCancelRisk"));
    expect(dialogText()).not.toContain(label("wizard.cancelMoveAsk"));
    expect(subHost.cancelSubscriptionHostChange).not.toHaveBeenCalled();
    await click(action("wizard.cancelMove"));
    expect(subHost.cancelSubscriptionHostChange).toHaveBeenNthCalledWith(1, { expectedChangeId: preparing.changeId });
    expect(dialogText()).toContain(label("recoveryCleanup").replace("{node}", "nl1"));
    expect(alert()?.textContent).toContain(en["subhost.recovery.ssh_connection_failed"]);

    await click(action("wizard.close"));
    expect(text()).toContain(label("recoveryCleanup").replace("{node}", "nl1"));
    await open("wizard.continueMove");
    expect(dialogText()).toContain(label("recoveryCleanup").replace("{node}", "nl1"));
    expect(action("recoveryRetry")).toBeUndefined();
    expect(action("wizard.checkDns")).toBeUndefined();
    expect(enabled("finish")).toBe(false);
    expect(subHost.checkSubscriptionHostDomain).not.toHaveBeenCalled();
    await click(action("recoveryRetryCleanup"));
    expect(dialogText()).toContain(label("wizard.recoveryCancelRisk"));
    expect(subHost.cancelSubscriptionHostChange).toHaveBeenCalledTimes(1);
    await click(action("recoveryRetryCleanup"));
    expect(subHost.cancelSubscriptionHostChange).toHaveBeenNthCalledWith(2, { expectedChangeId: preparing.changeId });
    expect(dialog()).toBeNull();
    expect(text()).toContain(label("onNode").replace("{node}", "de1"));
    expect(document.activeElement?.textContent).toBe(label("title"));
  });

  it("can end cleanup without contacting the successor only after a separate confirmation", async () => {
    withState(SubscriptionHostState.MOVING, { ...preparing, recoveryCleanupPending: true });
    subHost.cancelSubscriptionHostChange.mockResolvedValue({ host: { ...base, ...active, state: SubscriptionHostState.ON } });
    await mount();
    await open("wizard.continueMove");
    await click(action("wizard.skipCleanup"));
    expect(dialogText()).toContain(label("wizard.skipCleanupAsk").replace("{node}", "nl1"));
    expect(subHost.cancelSubscriptionHostChange).not.toHaveBeenCalled();
    await click(action("recoveryBack"));
    expect(action("wizard.skipCleanupConfirm")).toBeUndefined();
    expect(action("recoveryRetryCleanup")).toBeDefined();
    await click(action("wizard.skipCleanup"));
    await click(action("wizard.skipCleanupConfirm"));
    expect(subHost.cancelSubscriptionHostChange.mock.calls).toEqual([[{ expectedChangeId: preparing.changeId, skipSshCleanup: true }]]);
    expect(dialog()).toBeNull();
    expect(text()).toContain(label("onNode").replace("{node}", "de1"));
  });

  it("leaving: the nodes still on the old address, and a forced finish only after the panel says they are pending", async () => {
    const publicUrl = "https://panel.example.com";
    withState(SubscriptionHostState.LEAVING, { ...active, publicUrl, pending: [{ nodeId: "nod_b", name: "nl1" }] });
    subHost.finishSubscriptionHostChange
      .mockRejectedValueOnce(dnsMismatch)
      .mockRejectedValueOnce(new ConnectError("sub_host_nodes_pending: nodes=nod_b", Code.FailedPrecondition))
      .mockResolvedValueOnce({ host: { ...base, state: SubscriptionHostState.OFF } });
    await mount();
    expect(text()).toContain(label("leaving").replace("{url}", publicUrl));
    await open("wizard.continueDisable");
    expect(dialogText()).toContain("nl1");
    expect(action("forceYes")).toBeUndefined();
    await click(action("finish"));
    expect(action("forceYes")).toBeUndefined();
    await click(action("finish"));
    expect(subHost.finishSubscriptionHostChange.mock.calls).toEqual([
      [{ force: false, expectedChangeId: active.changeId }],
      [{ force: false, expectedChangeId: active.changeId }],
    ]);
    expect(action("finish")?.type).toBe("submit");
    await click(action("forceYes"));
    expect(dialogText()).toContain(label("forceAsk"));
    expect(subHost.finishSubscriptionHostChange).toHaveBeenCalledTimes(2);
    await click(action("forceYes"));
    expect(subHost.finishSubscriptionHostChange).toHaveBeenLastCalledWith({ force: true, expectedChangeId: active.changeId });
  });

  it("offers Enable anyway only for the fields the panel refused", async () => {
    withState(SubscriptionHostState.OFF);
    await mount();
    await open("wizard.configure");
    await type("sub.example.com", "sub.example.com");
    await pick("nod_a", "node");
    subHost.setSubscriptionHost.mockRejectedValueOnce(dnsMismatch).mockRejectedValueOnce(dnsMismatch);
    await click(action("enable"));
    expect(action("saveAnyway")).toBeDefined();

    await type("sub.example.com", "subs.example.com");
    expect(action("saveAnyway")).toBeUndefined();
    expect(dialogText()).not.toContain("198.51.100.9");
    await click(action("enable"));
    expect(subHost.setSubscriptionHost).toHaveBeenNthCalledWith(2, { nodeId: "nod_a", domain: "subs.example.com", siteName: "", skipDnsCheck: false });
    subHost.setSubscriptionHost.mockResolvedValue({ host: { ...base, state: SubscriptionHostState.ON, domain: "subs.example.com", nodeId: "nod_a" } });
    await click(action("saveAnyway"));
    expect(subHost.setSubscriptionHost).toHaveBeenLastCalledWith({ nodeId: "nod_a", domain: "subs.example.com", siteName: "", skipDnsCheck: true });
    expect(dialog()).toBeNull();
    expect(text()).toContain(label("readyNo"));
  });

  it("returns to normal enable after fixing a refused DNS record", async () => {
    withState(SubscriptionHostState.OFF);
    subHost.setSubscriptionHost.mockRejectedValueOnce(dnsMismatch);
    await mount();
    await open("wizard.configure");
    await pick("nod_a", "node");
    await type("sub.example.com", "sub.example.com");
    await click(action("enable"));
    expect(enabled("saveAnyway")).toBe(true);
    subHost.checkSubscriptionHostDomain.mockResolvedValueOnce(matchingDns);
    await click(action("check"));
    expect(alert()).toBeNull();
    expect(dialogText()).toContain(label("matches"));
    expect(action("saveAnyway")).toBeUndefined();
    subHost.setSubscriptionHost.mockResolvedValueOnce({ host: { ...base, state: SubscriptionHostState.ON } });
    await click(action("enable"));
    expect(subHost.setSubscriptionHost).toHaveBeenLastCalledWith({ nodeId: "nod_a", domain: "sub.example.com", siteName: "", skipDnsCheck: false });
  });

  it("disarms SSH when the previous bridge comes back, and does not carry the draft into an incompatible state", async () => {
    withState(SubscriptionHostState.ON, active);
    subHost.startSubscriptionHostMove.mockRejectedValueOnce(offline);
    const qc = await mount();
    await open("wizard.move");
    await pick("nod_b");
    await click(action("move"));
    await click(action("recoveryPrepare"));

    withState(SubscriptionHostState.ON, { ...active, bridges: [{ ...oldBridge, up: true }] });
    await refresh(qc, "host");
    expect(action("recoveryPrepare")).toBeUndefined();
    expect(action("wizard.prepareConfirm")).toBeUndefined();
    expect(enabled("move")).toBe(true);

    withState(SubscriptionHostState.OFF);
    await refresh(qc, "host");
    expect(dialogText()).toContain(label("wizard.changed"));
    expect(action("move")).toBeUndefined();
    expect(action("wizard.close")).toBeDefined();
    expect(subHost.startSubscriptionHostMove).toHaveBeenCalledTimes(1);
  });

  it("blocks further mutations after a timeout until host state can be read again", async () => {
    withState(SubscriptionHostState.ON, active);
    subHost.startSubscriptionHostMove
      .mockRejectedValueOnce(offline)
      .mockImplementationOnce(async () => {
        subHost.getSubscriptionHost.mockRejectedValue(new ConnectError("network unavailable", Code.Unavailable));
        throw new ConnectError("sub_host_recovery_failed: reason=ssh_connection_timeout", Code.DeadlineExceeded);
      });
    await mount();
    await open("wizard.move");
    await pick("nod_b");
    await type("www.example.com", preparing.nextSiteName);
    await click(action("move"));
    await click(action("recoveryPrepare"));
    await click(action("wizard.prepareConfirm"));
    expect(alert()?.textContent).toContain(en["subhost.recovery.ssh_connection_timeout"]);
    expect(enabled("move")).toBe(false);
    expect(enabled("recoveryRetry")).toBe(false);
    expect(enabled("wizard.cancelMove")).toBe(false);

    withState(SubscriptionHostState.MOVING, preparing);
    await click(action("wizard.refresh"));
    expect(dialogText()).toContain(label("recoveryWaiting").replace("{node}", "nl1"));
    expect(action("wizard.refresh")).toBeUndefined();
    expect(action("recoveryRetry")).toBeDefined();
    expect(action("wizard.prepareConfirm")).toBeUndefined();
    expect(subHost.startSubscriptionHostMove).toHaveBeenCalledTimes(2);
  });

  it("cancelling step-up keeps the wizard and draft open, but requires fresh SSH consent", async () => {
    withState(SubscriptionHostState.ON, active);
    subHost.startSubscriptionHostMove.mockRejectedValueOnce(offline);
    await mount();
    await open("wizard.move");
    await pick("nod_b");
    await type("www.example.com", preparing.nextSiteName);
    await click(action("move"));
    await click(action("recoveryPrepare"));
    const previousFailure = alert()?.textContent;
    stepUp.beforeCall.mockRejectedValueOnce(new StepUpCancelled());
    await click(action("wizard.prepareConfirm"));
    expect(subHost.startSubscriptionHostMove).toHaveBeenCalledTimes(1);
    expect(dialog()).not.toBeNull();
    if (alert()) expect(alert()?.textContent).toBe(previousFailure);
    expect(action("wizard.prepareConfirm")).toBeUndefined();
    await click(action("wizard.editNode"));
    expect(select("moveTo").value).toBe("nod_b");
    expect(field("www.example.com").value).toBe(preparing.nextSiteName);
  });

  it("ignores a second Enter before render and prevents the window from closing while step-up is pending", async () => {
    withState(SubscriptionHostState.ON, active);
    let approve!: () => void;
    stepUp.beforeCall.mockReturnValueOnce(new Promise<void>((resolve) => { approve = resolve; }));
    subHost.startSubscriptionHostMove.mockResolvedValue({
      host: { ...base, ...active, state: SubscriptionHostState.MOVING, nextNodeId: "nod_b" },
    });
    await mount();
    await open("wizard.move");
    await pick("nod_b");
    const start = action("move")!;
    expect(start.disabled).toBe(false);
    start.focus();
    // jsdom does not synthesize the native button clicks from Enter. Keyboard activation emits detail=0.
    await act(async () => {
      start.click();
      start.click();
    });
    expect(subHost.startSubscriptionHostMove).not.toHaveBeenCalled();
    expect(action("wizard.close")?.disabled).toBe(true);
    expect(closeX()?.disabled).toBe(true);
    await act(async () => {
      dialog()?.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    });
    expect(dialog()).not.toBeNull();
    await act(async () => approve());
    await flush();
    expect(subHost.startSubscriptionHostMove).toHaveBeenCalledExactlyOnceWith({
      nodeId: "nod_b", siteName: "", expectedChangeId: active.changeId,
    });
    expect(dialog()).not.toBeNull();
  });

  it("caa: Proceed without CAA asks first, then waives; a waiver is shown", async () => {
    const value = "letsencrypt.org; accounturi=https://acme.example.com/acct/42; validationmethods=tls-alpn-01";
    const changeId = "host-caa";
    withState(SubscriptionHostState.ON, { domain: "sub.example.com", nodeId: "nod_a", changeId, notReady: ["caa"], caaStatus: "absent", caaRecord: `sub.example.com. CAA 0 issue "${value}"` });
    const response = { host: { ...base, state: SubscriptionHostState.ON, domain: "sub.example.com", nodeId: "nod_a", changeId, ready: true, caaWaived: true } };
    let approve!: (result: typeof response) => void;
    subHost.waiveSubscriptionHostCAA.mockImplementationOnce(() => new Promise((resolve) => { approve = resolve; }));
    await mount();
    const caaRow = [...document.querySelectorAll("[data-card=subhost] .pp-row")].find((row) => row.querySelector("b")?.textContent === en["set.domains.subHost.caa"]);
    expect(caaRow?.querySelector("code")?.textContent).toBe(value);
    expect(text()).toContain("sub.example.com with flag 0 and tag issue");
    await click(button(en["set.domains.subHost.caaWaive"]));
    expect(subHost.waiveSubscriptionHostCAA).not.toHaveBeenCalled();
    expect(text()).toContain(en["set.domains.subHost.caaWaiveAsk"]);
    await click(button(en["set.domains.subHost.caaWaive"]));
    expect(subHost.waiveSubscriptionHostCAA).toHaveBeenCalledExactlyOnceWith({ expectedChangeId: changeId });
    expect(button(label("wizard.move"))?.disabled).toBe(true);
    expect(button(label("turnOff"))?.disabled).toBe(true);
    await act(async () => approve(response));
    await flush();
    expect(button(label("wizard.move"))?.disabled).toBe(false);
    expect(text()).toContain(en["set.domains.subHost.caaWaived"]);
  });

  it("caa: nothing to waive while the panel has no ACME account", async () => {
    withState(SubscriptionHostState.ON, { domain: "sub.example.com", nodeId: "nod_a", notReady: ["panel_cert", "caa"], caaStatus: "account_pending" });
    await mount();
    expect(button(en["set.domains.subHost.caaWaive"])).toBeUndefined();
  });
  it("off: a host-name address fills in the site name until the owner types one (#55)", async () => {
    withState(SubscriptionHostState.OFF);
    await mount();
    await open("wizard.configure");
    const site = () => field("www.example.com").value;
    await pick("nod_c", "node");
    expect(site()).toBe("fi1.example.com");
    await pick("nod_a", "node");
    expect(site()).toBe(""); // an IP address is no site name
    await type("www.example.com", "custom.example.com");
    await pick("nod_c", "node");
    expect(site()).toBe("custom.example.com");
  });
});

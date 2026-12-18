import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { DoctorStatus } from "@/gen/mistgate/admin/v1/health_pb";
import { setLang } from "@/i18n";
import { setEffectsEnabled } from "@/lib/effects";
import { closedBy, firewallKey, FirewallState, rowErrors, type FwRow, type FwStatus } from "@/lib/firewall";
import { doctorQuery } from "@/lib/health";
import { meQuery } from "@/lib/session";
import { GuardCard } from "./guard";

// Node -> Server -> Protection: what the card makes of the doctor's host_firewall and ssh_guard items, and the firewall the owner
// closes the server with from it (offer -> plan -> enable -> waiting -> confirm, the owner's own ports, the refusals and errors).

const api = vi.hoisted(() => ({
  checkFirewall: vi.fn(),
  planFirewall: vi.fn(),
  enableFirewall: vi.fn(),
  confirmFirewall: vi.fn(),
  setFirewallExceptions: vi.fn(),
  disableFirewall: vi.fn(),
  runDoctor: vi.fn(),
}));
vi.mock("@/lib/api", async (original) => ({
  ...(await original<typeof import("@/lib/api")>()),
  firewall: {
    checkFirewall: (...a: unknown[]) => api.checkFirewall(...a),
    planFirewall: (...a: unknown[]) => api.planFirewall(...a),
    enableFirewall: (...a: unknown[]) => api.enableFirewall(...a),
    confirmFirewall: (...a: unknown[]) => api.confirmFirewall(...a),
    setFirewallExceptions: (...a: unknown[]) => api.setFirewallExceptions(...a),
    disableFirewall: (...a: unknown[]) => api.disableFirewall(...a),
  },
  health: { runDoctor: (...a: unknown[]) => api.runDoctor(...a) },
}));
vi.mock("@/components/step-up", () => ({
  useStepUp: () => async <T,>(call: () => Promise<T>) => call(),
  isStepUpCancelled: () => false,
}));

const now = 1_800_000_000;
const item = (id: string, status: DoctorStatus, code: string, params: Record<string, string> = {}, over: Record<string, unknown> = {}) => ({
  id, status, titleKey: `doctor.${id}.title`, detail: code, params, whyKey: status === DoctorStatus.WARN ? `health.doctor.${id}.why${params.hint ? `.${params.hint}` : ""}` : "",
  fixId: "", measuredUnix: now - 60, detailCode: `${id}.${code}`, acceptedUnix: 0, acceptedBy: "", acceptedByName: "", ...over,
});
const sshOn = item("ssh_guard", DoctorStatus.OK, "on", { ports: "22,2222" });
const ports = "443/tcp,8443/udp";
const off = item("host_firewall", DoctorStatus.OK, "off", { ports, ufw: "1" });
const managed = item("host_firewall", DoctorStatus.OK, "managed", { policy: "deny", ours: "5", foreign: "1", ports, managed: "1", exceptions_json: '[{"protocol":"tcp","from":8080,"to":8080,"note":"web"}]' });

const st = (state: FirewallState, over: Partial<FwStatus> = {}): FwStatus => ({ state, armedUntilUnix: 0, rolledBackUnix: 0, sshProbe: "", sshReachable: false, confirmed: false, sshError: "", exceptions: [], ...over });
const plan = {
  refusal: "", ufwEnabled: false, policy: "allow", ssh: [22, 2222], tcp: ["443"], udp: ["8443", "20000:30000"], web80: true,
  foreign: ["allow 51820/udp", "deny 25/tcp"], conflicts: [] as string[], forward: [] as string[], exceptions: [] as unknown[], sshProbe: "203.0.113.7:22,2222", sshReachable: true,
};
const web = { protocol: "tcp", from: 8080, to: 8080, note: "web" };

let root: Root | null = null;
let host: HTMLDivElement | null = null;
beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  setEffectsEnabled(false);
});
beforeEach(() => {
  setLang("en");
  localStorage.clear();
  for (const f of Object.values(api)) f.mockReset();
  api.checkFirewall.mockResolvedValue({ status: st(FirewallState.OFF) });
  api.runDoctor.mockReturnValue(new Promise(() => {}));
});
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
});

/** `status`: the node's word already in the cache (nothing is asked); without it the card asks CheckFirewall itself. */
async function mount(items: unknown[], opts: { node?: Record<string, unknown>; role?: Role; status?: FwStatus } = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity, refetchInterval: false } } });
  qc.setQueryData(meQuery.queryKey, { admin: { id: "adm_1", role: opts.role ?? Role.OWNER } } as never);
  qc.setQueryData(doctorQuery("nod_de1").queryKey, {
    nowUnix: now,
    nodes: [{ nodeId: "nod_de1", nodeName: "de1", agentSupported: true, hasReport: true, receivedUnix: now - 60, ageS: 60, stale: false, items, agentVersion: "", lastSeenUnix: now, ...opts.node }],
  } as never);
  if (opts.status) qc.setQueryData(firewallKey("nod_de1"), opts.status);
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <GuardCard nodeId="nod_de1" nodeName="de1" />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  await settle();
}
const settle = () => act(async () => void (await new Promise((r) => setTimeout(r, 0))));
const text = () => host!.textContent ?? "";
const card = () => host!.querySelector(".sv-guard")!;
const title = () => card().querySelector("h3")!.textContent;
const plates = (within: ParentNode = host!) => [...within.querySelectorAll(".fw-pt")].map((e) => e.textContent);
const button = (label: string, within: ParentNode = document.body) => [...within.querySelectorAll<HTMLElement>("button, a")].find((b) => b.textContent === label);
async function click(label: string) {
  const b = button(label);
  expect(b, `the button "${label}"`).toBeTruthy();
  await act(async () => b!.click());
  await settle();
}
async function type(el: Element, value: string) {
  const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
  await act(async () => {
    set.call(el, value);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  });
}
const refuses = (message: string) => new ConnectError(message, Code.FailedPrecondition);

describe("the Protection card", () => {
  it("says the server is protected with UFW and the guard, with the rules counted and the guarded ports", async () => {
    await mount([item("host_firewall", DoctorStatus.OK, "ufw", { policy: "deny", ours: "3", foreign: "2", ports }), sshOn]);
    expect(card().className).toContain("ok");
    expect(title()).toBe("The server is protected");
    expect(text()).toContain("Incoming connections no rule allows are dropped");
    expect(plates()).toEqual(["443/tcp", "8443/udp"]);
    expect(text()).toContain("SSH ports: ⁦22, 2222⁩");
    // closed already: nothing for Mistgate to take over, and the card says so instead of offering
    expect(text()).toContain("There is nothing to close, it is closed already");
    expect(button("Close extra ports…")).toBeUndefined();
  });

  it("warns and names the profile ports UFW keeps people from", async () => {
    await mount([item("host_firewall", DoctorStatus.WARN, "ufw_blocks", { policy: "deny", ours: "1", foreign: "1", ports, denied: "8443/udp", blocked: "8443/udp" }), sshOn]);
    expect(card().className).toContain("warn");
    expect(title()).toBe("The firewall keeps people from profile ports");
    expect(host!.querySelector(".sv-facts dd.warn")!.textContent).toBe("8443/udp");
  });

  it("gives firewalld the command that opens the profile ports, since Mistgate does not edit it", async () => {
    await mount([item("host_firewall", DoctorStatus.OK, "firewalld", { ports: "443/tcp,20000-30000/udp" }), sshOn]);
    expect(host!.querySelector(".sv-code code")!.textContent).toBe("firewall-cmd --permanent --add-port=443/tcp --add-port=20000-30000/udp && firewall-cmd --reload");
    expect(button("Close extra ports…")).toBeUndefined();
  });

  it("offers the owner the fix that sets the SSH guard up again, and only says the state to a helper", async () => {
    const guardOff = item("ssh_guard", DoctorStatus.WARN, "off", {}, { fixId: "apply_baseline" });
    const fw = item("host_firewall", DoctorStatus.OK, "off", { ports: "443/tcp" });
    await mount([fw, guardOff]);
    expect(title()).toBe("The SSH guard is not working");
    expect(button("Restore the base settings", host!)).toBeTruthy();
    act(() => root?.unmount());
    host?.remove();
    await mount([fw, guardOff], { role: Role.HELPER });
    expect(button("Restore the base settings", host!)).toBeUndefined();
  });

  it("says when the agent predates the checks", async () => {
    await mount([item("disk_space", DoctorStatus.OK, "ok")]);
    expect(title()).toBe("The agent does not report protection yet");
    expect(text()).toContain("update the agent");
    expect(api.checkFirewall).not.toHaveBeenCalled();
  });

  it("does not call UFW that lets everything in protection, and offers to close with it", async () => {
    await mount([item("host_firewall", DoctorStatus.OK, "ufw", { policy: "allow", ours: "0", foreign: "1", ports }), sshOn]);
    expect(title()).toBe("SSH is guarded, the firewall closes nothing");
    expect(text()).toContain("Lets everything in");
    expect(button("Close extra ports…")).toBeTruthy();
  });
});

describe("closing the server from the card", () => {
  it("goes from the offer through the plan and the enable to the countdown, and the owner's confirm keeps it", async () => {
    await mount([off, sshOn]);
    expect(title()).toBe("SSH is guarded, the firewall is off");
    expect(api.checkFirewall).toHaveBeenCalledWith({ nodeId: "nod_de1", confirmIfReachable: true }, expect.anything());

    // the plan changes nothing: what stays open, what the panel will check, the rules it leaves alone
    api.planFirewall.mockResolvedValue({ plan });
    await click("Close extra ports…");
    expect(api.planFirewall).toHaveBeenCalledWith({ nodeId: "nod_de1" });
    const planBox = host!.querySelector(".fw-plan")!;
    expect(planBox.textContent).toContain("What will change");
    expect(planBox.textContent).not.toContain("Forwarded traffic stays allowed"); // this node forwards nothing
    expect(plates(planBox)).toEqual(["22/tcp", "2222/tcp", "443/tcp", "8443/udp", "20000-30000/udp", "80/tcp", "203.0.113.7:22,2222"]);
    expect(planBox.textContent).toContain("There are 2 of them, Mistgate leaves them alone");
    expect(planBox.textContent).not.toContain("deny 25/tcp");
    await click("Show the rules");
    expect([...planBox.querySelectorAll(".fw-fr code")].map((c) => c.textContent)).toEqual(["allow 51820/udp", "deny 25/tcp"]);
    expect(planBox.textContent).toContain("SSH answers now");
    expect(api.enableFirewall).not.toHaveBeenCalled();

    // an own port, a longer rollback, then the enable with both
    await click("Add a port");
    const row = planBox.querySelector(".fw-exr")!;
    expect(button("Enable the firewall")!.hasAttribute("disabled")).toBe(true); // an empty row is not a port yet
    await type(row.querySelector('input[aria-label="Port or range"]')!, "5000-5010");
    await type(row.querySelector('input[aria-label="Note"]')!, "game");
    await click("Edit");
    await act(async () => [...planBox.querySelectorAll<HTMLElement>('[role="radio"]')].find((r) => r.textContent === "5 min")!.click());
    const armed = Math.floor(Date.now() / 1000) + 300;
    const waiting = st(FirewallState.WAITING, { armedUntilUnix: armed, sshProbe: plan.sshProbe });
    api.enableFirewall.mockResolvedValue({ plan, status: waiting });
    api.checkFirewall.mockResolvedValue({ status: waiting });
    await click("Enable the firewall");
    expect(api.enableFirewall).toHaveBeenCalledWith({ nodeId: "nod_de1", exceptions: [{ protocol: "tcp", from: 5000, to: 5010, note: "game" }], rollbackS: 300 });

    // waiting: the countdown is the node's deadline, the outside check runs at once, the owner can always confirm
    expect(title()).toBe("Ports closed, waiting for SSH to answer");
    expect(host!.querySelector('[role="timer"] b')!.textContent).toMatch(/^(5:00|4:5\d)$/);
    expect(text()).toContain("203.0.113.7:22,2222");
    expect(text()).toContain("Keep this tab open");
    expect(api.checkFirewall).toHaveBeenCalledTimes(2);
    expect(api.runDoctor).toHaveBeenCalledTimes(1); // the report is behind: the doctor looks again

    api.confirmFirewall.mockResolvedValue({ status: st(FirewallState.MANAGED, { confirmed: true, exceptions: [{ protocol: "tcp", from: 5000, to: 5010, note: "game" }] }) });
    await click("SSH works, keep it");
    expect(api.confirmFirewall).toHaveBeenCalledWith({ nodeId: "nod_de1", armedUntilUnix: BigInt(armed) });
    expect(title()).toBe("Done, the firewall is on");
    expect(text()).toContain("The rollback is cancelled. From now on Mistgate manages UFW");
  });

  it("tells in the plan that forwarded traffic stays allowed, and for what", async () => {
    await mount([off, sshOn]);
    api.planFirewall.mockResolvedValue({ plan: { ...plan, forward: ["awg", "relay", "warp"] } });
    await click("Close extra ports…");
    const planBox = host!.querySelector(".fw-plan")!;
    expect(planBox.textContent).toContain("Forwarded traffic stays allowed");
    expect(planBox.textContent).toContain("AmneziaWG client traffic, relay forwards, WARP");
  });

  it("takes the countdown from the node after a reload, and makes the owner's confirm the main button when nothing can check from outside", async () => {
    const armed = Math.floor(Date.now() / 1000) + 95;
    await mount([managed, sshOn], { status: st(FirewallState.WAITING, { armedUntilUnix: armed, sshProbe: "203.0.113.7:22", sshError: "no_checker" }) });
    expect(title()).toBe("Ports closed, confirm that SSH works");
    expect(host!.querySelector('[role="timer"] b')!.textContent).toMatch(/^1:3[45]$/);
    expect(text()).toContain("nothing to check it from outside");
    expect(text()).not.toContain("Keep this tab open");
    expect(button("SSH works, keep it")!.className).toContain("bg-accent");
    // a reader is not asked to confirm anything
    act(() => root?.unmount());
    host?.remove();
    await mount([item("host_firewall", DoctorStatus.OK, "managed", { policy: "deny", ours: "5", foreign: "1", ports, managed: "1", armed_until: String(armed) }), sshOn], { role: Role.READONLY });
    expect(text()).toContain("Waiting for confirmation");
    expect(button("SSH works, keep it")).toBeUndefined();
    expect(api.checkFirewall).not.toHaveBeenCalled();
  });

  it("says a confirm came too late, and that another enable started meanwhile", async () => {
    const waiting = st(FirewallState.WAITING, { armedUntilUnix: Math.floor(Date.now() / 1000) + 60 });
    await mount([managed, sshOn], { status: waiting });
    api.confirmFirewall.mockRejectedValueOnce(refuses("stale"));
    await click("SSH works, keep it");
    expect(text()).toContain("Another enable started while you were looking");
    api.checkFirewall.mockResolvedValue({ status: waiting });
    await click("Refresh");
    expect(host!.querySelector('[role="timer"]')).toBeTruthy();
    api.confirmFirewall.mockResolvedValueOnce({ status: st(FirewallState.ROLLED_BACK, { rolledBackUnix: now }) });
    await click("SSH works, keep it");
    expect(text()).toContain("Mistgate no longer manages the firewall");
  });

  it("shows a managed firewall with the owner's ports, saves an edit that closes one, and stops managing", async () => {
    api.planFirewall.mockResolvedValue({ plan: { ...plan, refusal: "managed" } });
    await mount([managed, sshOn], { status: st(FirewallState.MANAGED, { exceptions: [web] }) });
    expect(title()).toBe("The server is protected");
    expect(text()).toContain("managed by Mistgate");
    expect(text()).toContain("1 of 32");
    expect(plates(host!.querySelector(".fw-exl")!)).toEqual(["8080/tcp"]);
    expect(plates(host!.querySelector(".sv-facts")!)).toEqual(["22/tcp", "2222/tcp", "443/tcp", "8443/udp", "80/tcp"]);

    await click("Edit");
    expect(button("Save")!.hasAttribute("disabled")).toBe(true); // nothing changed yet
    await act(async () => host!.querySelector<HTMLElement>('button[aria-label="Delete"]')!.click());
    expect(text()).toContain("Port ⁦8080/tcp⁩ closes as soon as you save");
    expect(host!.querySelector('button[aria-label="Bring back"]')).toBeTruthy();
    api.setFirewallExceptions.mockResolvedValue({});
    await click("Save");
    expect(api.setFirewallExceptions).toHaveBeenCalledWith({ nodeId: "nod_de1", exceptions: [] });
    expect(text()).toContain("0 of 32");

    await click("Stop managing");
    expect(document.body.textContent).toContain("UFW goes back to what it was before enabling");
    api.disableFirewall.mockResolvedValue({});
    api.checkFirewall.mockResolvedValue({ status: st(FirewallState.OFF) });
    await act(async () => [...document.querySelectorAll<HTMLElement>('[role="dialog"] button')].find((b) => b.textContent === "Stop managing")!.click());
    await settle();
    expect(api.disableFirewall).toHaveBeenCalledWith({ nodeId: "nod_de1" });
    expect(text()).not.toContain("managed by Mistgate");
  });

  it("shows a reader a managed firewall from the report, with no way to change it", async () => {
    await mount([managed, sshOn], { role: Role.READONLY });
    expect(plates(host!.querySelector(".fw-exl")!)).toEqual(["8080/tcp"]);
    expect(text()).toContain("Only the owner can change the firewall");
    expect(button("Edit")).toBeUndefined();
    expect(button("Stop managing")).toBeUndefined();
    act(() => root?.unmount());
    host?.remove();
    await mount([off, sshOn], { role: Role.READONLY });
    expect(text()).toContain("Only the owner can enable it");
    expect(button("Close extra ports…")).toBeUndefined();
    expect(api.checkFirewall).not.toHaveBeenCalled();
  });

  it("explains a rollback that ran and offers another try", async () => {
    await mount([off, sshOn], { status: st(FirewallState.ROLLED_BACK, { rolledBackUnix: now }) });
    expect(text()).toContain("The firewall is not on: the rollback ran");
    api.planFirewall.mockResolvedValue({ plan });
    await click("Try again");
    expect(text()).toContain("What will change");
    await click("Cancel");
    await click("Hide");
    expect(text()).not.toContain("the rollback ran");
    expect(button("Close extra ports…")).toBeTruthy();
  });

  it("says why the node refuses: no UFW in the report, and what only the plan finds", async () => {
    await mount([item("host_firewall", DoctorStatus.OK, "off", { ports }), sshOn]);
    expect(text()).toContain("There is no UFW on the server");
    expect(button("Close extra ports…")).toBeUndefined();
    act(() => root?.unmount());
    host?.remove();
    await mount([off, sshOn]);
    api.planFirewall.mockResolvedValue({ plan: { ...plan, refusal: "ssh_denied", conflicts: ["deny 22/tcp"] } });
    await click("Close extra ports…");
    expect(text()).toContain("One of the UFW rules denies SSH");
    expect(plates(host!.querySelector(".fw-body")!)).toEqual(["deny 22/tcp"]);
    expect(text()).not.toContain("What will change");
  });

  it("keeps the offer but not the button while the node is offline, and sends an old agent to its update", async () => {
    api.checkFirewall.mockRejectedValue(refuses("node_offline"));
    await mount([off, sshOn]);
    expect(text()).toContain("The node is offline. You can change the firewall when it’s back");
    expect(button("Close extra ports…")!.hasAttribute("disabled")).toBe(true);
    act(() => root?.unmount());
    host?.remove();
    api.checkFirewall.mockRejectedValue(refuses("agent too old"));
    // an agent that old does not say whether UFW is installed either: not "no UFW"
    await mount([item("host_firewall", DoctorStatus.OK, "off", { ports }), sshOn]);
    expect(text()).toContain("The node’s agent predates this feature");
    expect(button("Update the agent")!.getAttribute("href")).toContain("updates");
    expect(text()).not.toContain("There is no UFW");
  });
});

describe("the owner's own ports", () => {
  const row = (over: Partial<FwRow>): FwRow => ({ id: 0, protocol: "tcp", port: "8080", note: "", ...over });

  it("checks each row: the range's order, 1-65535, a repeat, a note over 60 bytes", () => {
    const rows = [
      row({ id: 0 }),
      row({ id: 1, protocol: "udp", port: "5010-5000" }),
      row({ id: 2, port: "70000" }),
      row({ id: 3, port: "0" }),
      row({ id: 4, port: "ssh" }),
      row({ id: 5 }), // 8080/tcp again
      row({ id: 6, protocol: "udp" }), // the same number over udp is another port
      row({ id: 7, port: "9000", note: "я".repeat(31) }), // 62 bytes in 31 letters
      row({ id: 8, port: "9001", note: "я".repeat(30) }),
      row({ id: 9, port: " 6000 - 6010 " }),
      row({ id: 10, port: "" }),
      row({ id: 11, port: "nonsense", orig: "25/tcp", del: true }), // a removed row is not checked
    ];
    expect(rowErrors(rows)).toEqual([null, "order", "port", "port", "port", "duplicate", null, "note", null, null, "empty", null]);
  });

  it("names the saved ports an edit closes: a removed one and a changed one", () => {
    expect(closedBy([row({ orig: "8080/tcp", del: true }), row({ id: 1, port: "9001", orig: "9000/tcp" }), row({ id: 2, port: "53", protocol: "udp", orig: "53/udp" }), row({ id: 3, port: "22" })])).toEqual(["8080/tcp", "9000/tcp"]);
  });

  it("takes no more than 32", async () => {
    api.planFirewall.mockResolvedValue({ plan: { ...plan, exceptions: Array.from({ length: 32 }, (_, i) => ({ protocol: "tcp", from: 9000 + i, to: 9000 + i, note: "" })) } });
    await mount([off, sshOn]);
    await click("Close extra ports…");
    expect(text()).toContain("32 of 32");
    expect(button("Add a port")!.hasAttribute("disabled")).toBe(true);
    expect(button("Enable the firewall")!.hasAttribute("disabled")).toBe(false);
  });
});

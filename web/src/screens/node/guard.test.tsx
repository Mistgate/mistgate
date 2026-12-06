import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { DoctorStatus } from "@/gen/mistgate/admin/v1/health_pb";
import { setLang } from "@/i18n";
import { setEffectsEnabled } from "@/lib/effects";
import { doctorQuery } from "@/lib/health";
import { meQuery } from "@/lib/session";
import { GuardCard } from "./guard";

// Node -> Server -> Protection: what the card makes of the doctor's host_firewall and ssh_guard items.

const now = 1_800_000_000;
const item = (id: string, status: DoctorStatus, code: string, params: Record<string, string> = {}, over: Record<string, unknown> = {}) => ({
  id, status, titleKey: `doctor.${id}.title`, detail: code, params, whyKey: status === DoctorStatus.WARN ? `health.doctor.${id}.why${params.hint ? `.${params.hint}` : ""}` : "",
  fixId: "", measuredUnix: now - 60, detailCode: `${id}.${code}`, acceptedUnix: 0, acceptedBy: "", acceptedByName: "", ...over,
});
const sshOn = item("ssh_guard", DoctorStatus.OK, "on", { ports: "22,2222" });

let root: Root | null = null;
let host: HTMLDivElement | null = null;
beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  setEffectsEnabled(false);
});
beforeEach(() => setLang("en"));
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
});

async function mount(items: unknown[], node: Record<string, unknown> = {}, role = Role.OWNER) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity, refetchInterval: false } } });
  qc.setQueryData(meQuery.queryKey, { admin: { id: "adm_1", role } } as never);
  qc.setQueryData(doctorQuery("nod_de1").queryKey, {
    nowUnix: now,
    nodes: [{ nodeId: "nod_de1", nodeName: "de1", agentSupported: true, hasReport: true, receivedUnix: now - 60, ageS: 60, stale: false, items, agentVersion: "", lastSeenUnix: now, ...node }],
  } as never);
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
}
const text = () => host!.textContent ?? "";
const card = () => host!.querySelector(".sv-guard")!;

describe("the Protection card", () => {
  it("says the server is protected with UFW and the guard, with the rules counted and the guarded ports", async () => {
    await mount([item("host_firewall", DoctorStatus.OK, "ufw", { policy: "deny", ours: "3", foreign: "2", ports: "443/tcp,8443/udp" }), sshOn]);
    expect(card().className).toContain("ok");
    expect(card().querySelector("h3")!.textContent).toBe("The server is protected");
    expect(text()).toContain("Incoming connections no rule allows are dropped");
    expect(text()).toContain("443/tcp, 8443/udp");
    expect(text()).toContain("SSH ports: ⁦22, 2222⁩");
  });

  it("warns and names the profile ports UFW keeps people from", async () => {
    await mount([
      item("host_firewall", DoctorStatus.WARN, "ufw_blocks", { policy: "deny", ours: "1", foreign: "1", ports: "443/tcp,8443/udp", denied: "8443/udp", blocked: "8443/udp" }),
      sshOn,
    ]);
    expect(card().className).toContain("warn");
    expect(card().querySelector("h3")!.textContent).toBe("The firewall keeps people from profile ports");
    expect(host!.querySelector(".sv-facts dd.warn")!.textContent).toBe("8443/udp");
  });

  it("gives firewalld the command that opens the profile ports, since Mistgate does not edit it", async () => {
    await mount([item("host_firewall", DoctorStatus.OK, "firewalld", { ports: "443/tcp,20000-30000/udp" }), sshOn]);
    expect(host!.querySelector(".sv-code code")!.textContent).toBe("firewall-cmd --permanent --add-port=443/tcp --add-port=20000-30000/udp && firewall-cmd --reload");
  });

  it("offers the owner the fix that sets the SSH guard up again, and only says the state to a helper", async () => {
    const off = item("ssh_guard", DoctorStatus.WARN, "off", {}, { fixId: "apply_baseline" });
    const fw = item("host_firewall", DoctorStatus.OK, "off", { ports: "443/tcp" });
    await mount([fw, off]);
    expect(card().querySelector("h3")!.textContent).toBe("The SSH guard is not working");
    expect([...host!.querySelectorAll("button")].some((b) => b.textContent === "Restore the base settings")).toBe(true);
    act(() => root?.unmount());
    host?.remove();
    await mount([fw, off], {}, Role.HELPER);
    expect([...host!.querySelectorAll("button")].some((b) => b.textContent === "Restore the base settings")).toBe(false);
  });

  it("says when the agent predates the checks", async () => {
    await mount([item("disk_space", DoctorStatus.OK, "ok")]);
    expect(card().querySelector("h3")!.textContent).toBe("The agent does not report protection yet");
    expect(text()).toContain("update the agent");
  });
});

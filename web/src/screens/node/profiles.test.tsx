import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { InboundState } from "@/gen/mistgate/admin/v1/common_pb";
import { NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import { DoctorStatus } from "@/gen/mistgate/admin/v1/health_pb";
import { PrepareAwgOutcome } from "@/gen/mistgate/admin/v1/node_pb";
import { ProfilesTab } from "./profiles";

let role = 1; // Role.OWNER
const getNodeConnections = vi.fn();
const listProfiles = vi.fn();
const createInbound = vi.fn();
const updateInbound = vi.fn();
const deleteInbound = vi.fn();
const createProfile = vi.fn();
const updateProfile = vi.fn();
const updateNode = vi.fn();
const prepareAwgKernel = vi.fn();
const restartInbounds = vi.fn();
const getDoctor = vi.fn();
const listGroups = vi.fn();
const updateGroup = vi.fn();
const listRelays = vi.fn();
vi.mock("@/lib/api", () => ({
  profiles: {
    listProfiles: (...a: unknown[]) => listProfiles(...a),
    createInbound: (...a: unknown[]) => createInbound(...a),
    updateInbound: (...a: unknown[]) => updateInbound(...a),
    deleteInbound: (...a: unknown[]) => deleteInbound(...a),
    createProfile: (...a: unknown[]) => createProfile(...a),
    updateProfile: (...a: unknown[]) => updateProfile(...a),
  },
  nodes: {
    updateNode: (...a: unknown[]) => updateNode(...a),
    prepareAwgKernel: (...a: unknown[]) => prepareAwgKernel(...a),
    restartInbounds: (...a: unknown[]) => restartInbounds(...a),
    getNodeConnections: (...a: unknown[]) => getNodeConnections(...a),
  },
  groups: { listGroups: (...a: unknown[]) => listGroups(...a), updateGroup: (...a: unknown[]) => updateGroup(...a) },
  relays: { listRelays: (...a: unknown[]) => listRelays(...a) },
  health: { getDoctor: (...a: unknown[]) => getDoctor(...a) },
  auth: { me: () => Promise.resolve({ admin: { id: "adm_1", role } }) },
  fleet: {},
  users: {},
  assetUrl: (p: string) => p,
  isUnauthenticated: () => false,
}));
// no router in the test: a link is an anchor that carries its target
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, params, search, hash, className, onClick }: { children?: ReactNode; to: string; params?: object; search?: object; hash?: string; className?: string; onClick?: () => void }) => (
    <a href={to + (hash ? `#${hash}` : "")} data-params={JSON.stringify(params ?? {})} data-search={JSON.stringify(search ?? {})} className={className} onClick={onClick}>
      {children}
    </a>
  ),
}));

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});

let root: Root | null = null;
let host: HTMLDivElement | null = null;
beforeEach(() => {
  role = 1;
  updateNode.mockResolvedValue({});
  createInbound.mockResolvedValue({});
  updateInbound.mockResolvedValue({});
  deleteInbound.mockResolvedValue({});
  restartInbounds.mockResolvedValue({ restarted: 1 });
  listGroups.mockResolvedValue({ groups: [] });
  updateGroup.mockResolvedValue({});
  getDoctor.mockResolvedValue({ nowUnix: 1n, nodes: [] });
});
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  for (const m of [listProfiles, createInbound, updateInbound, deleteInbound, createProfile, updateProfile, updateNode, prepareAwgKernel, restartInbounds, getDoctor, listGroups, updateGroup, getNodeConnections, listRelays]) m.mockReset();
});

const node = (over: Record<string, unknown> = {}) => ({
  id: "nod_1",
  name: "de1",
  address: "de1.example.com",
  status: NodeStatus.ONLINE,
  awgBackend: "auto",
  online: [],
  ...over,
});
const data = (over: Record<string, unknown> = {}) =>
  ({ node: node(), inbounds: [], facts: { virt: "kvm" }, ...over }) as never;

async function mount(d: never, props: { addProfile?: string; onAddClosed?: () => void } = {}) {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <ProfilesTab data={d} {...props} />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  await settle(); // the signed-in admin's role arrives: the actions are the owner's
}
const settle = async () => {
  for (let i = 0; i < 4; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
};
/** The check before the click waits 300 ms after the last change. */
const checked = async () => {
  await act(async () => void (await new Promise((r) => setTimeout(r, 350))));
  await settle();
};
const text = () => document.body.textContent ?? "";
const button = (label: string) => [...document.querySelectorAll("button")].find((b) => b.textContent?.trim() === label || b.textContent?.trim() === `+ ${label}` || b.getAttribute("aria-label") === label);
const click = (b: Element | undefined | null) => act(async () => void b?.dispatchEvent(new MouseEvent("click", { bubbles: true })));
/** "Add profile" opens the list of what can be put; the form of the first profile is one "Set up…" away. */
const openAdd = async () => {
  await click(button("Add profile"));
  await settle();
  await click(button("Set up…"));
};
const radio = (label: string) => [...document.querySelectorAll("[role=radio]")].find((r) => r.textContent?.trim() === label);
const submit = () => click(document.querySelector("[role=dialog] button[type=submit]"));
const input = (label: string) => [...document.querySelectorAll<HTMLInputElement>("[role=dialog] input")].find((i) => i.labels?.[0]?.textContent === label);
async function type(el: HTMLInputElement | undefined, value: string) {
  await act(async () => {
    const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
    set.call(el, value);
    el!.dispatchEvent(new Event("input", { bubbles: true }));
  });
}
/** The real calls, not the checks before the click. */
const adds = () => createInbound.mock.calls.filter(([r]) => !(r as { validateOnly?: boolean }).validateOnly);
const refuse = (msg: string, code = Code.InvalidArgument) => new ConnectError(msg, code);

const doctorWith = (detailCode: string, params: Record<string, string> = {}) => ({
  nowUnix: 1n,
  nodes: [
    {
      nodeId: "nod_1",
      nodeName: "de1",
      nodeStatus: NodeStatus.ONLINE,
      agentSupported: true,
      hasReport: true,
      receivedUnix: 1n,
      ageS: 1,
      stale: false,
      items: [{ id: "kernel_headers", status: DoctorStatus.OK, titleKey: "", detail: "", params, whyKey: "", fixId: "", measuredUnix: 1n, detailCode }],
    },
  ],
});

describe("adding a profile to a node", () => {
  it("asks which AmneziaWG backend to use, right in the dialog, when the profile is AmneziaWG", async () => {
    listProfiles.mockResolvedValue({ profiles: [{ id: "prf_awg", name: "Amnezia 3.1 test", protocol: "awg" }] });
    getDoctor.mockResolvedValue(doctorWith("kernel_headers.no_awg"));
    await mount(data());
    await openAdd();
    await settle();

    expect(text()).toContain("AmneziaWG on this node");
    expect([...document.querySelectorAll("[role=radio]")].map((r) => r.textContent?.trim())).toEqual(["Auto", "Kernel module", "Userspace"]);
    expect(text()).toContain("nothing yet"); // what runs now: no AmneziaWG on the node
    expect(text()).toContain("Not checked yet"); // the doctor skips the kernel check until the node serves AmneziaWG
    expect(text()).not.toContain("mistgate-node awg prepare-kernel");
    // no domain for a protocol without TLS
    expect(input("Domain (SNI)")).toBeUndefined();

    await click(radio("Kernel module"));
    expect(text()).toContain("mistgate-node awg prepare-kernel"); // the command that makes the kernel mode possible

    await submit();
    await settle();
    expect(updateNode).toHaveBeenCalledWith({ nodeId: "nod_1", awgBackend: "kernel" });
    expect(adds()).toHaveLength(1);
    const add = createInbound.mock.calls.findIndex(([r]) => !(r as { validateOnly?: boolean }).validateOnly);
    expect(updateNode.mock.invocationCallOrder[0]).toBeLessThan(createInbound.mock.invocationCallOrder[add]!); // the backend first
  });

  it("does not touch the node's backend when it was left as it is, and says what runs now and whether the kernel is ready", async () => {
    listProfiles.mockResolvedValue({ profiles: [{ id: "prf_awg", name: "Amnezia 3.1 test", protocol: "awg" }] });
    getDoctor.mockResolvedValue(doctorWith("kernel_headers.userspace", { missing: "headers,dkms" }));
    const inbounds = [{ id: "inb_9", profileId: "prf_other", profileName: "other", protocol: "awg", state: InboundState.ACTIVE, port: 51820, awg: { backend: "userspace", backendVersion: "amneziawg-go v3.1", peers: 3, peersOnline: 1 } }];
    await mount(data({ inbounds }));
    await openAdd();
    await settle();

    expect(text()).toContain("userspace · amneziawg-go v3.1");
    expect(text()).toContain("Not ready: missing headers, dkms");
    await submit();
    await settle();
    expect(updateNode).not.toHaveBeenCalled();
    expect(adds()).toHaveLength(1);
  });

  // A node whose agent builds the module itself: the dialog never saves "kernel" for a module that is not there, and never
  // adds the profile with a mode that would stop it.
  const capable = (over: Record<string, unknown> = {}) =>
    data({ node: node({ awgPrepare: { supported: true, state: 0, sinceUnix: 0, reasonCode: "", reason: "" }, ...over }) });

  it("on a node that prepares the module itself, choosing the kernel with no module ready adds nothing and says what to do", async () => {
    listProfiles.mockResolvedValue({ profiles: [{ id: "prf_awg", name: "Amnezia 3.1 test", protocol: "awg" }] });
    getDoctor.mockResolvedValue(doctorWith("kernel_headers.userspace", { missing: "headers,dkms" }));
    prepareAwgKernel.mockResolvedValue({ outcome: PrepareAwgOutcome.NEEDS_PREPARE });
    await mount(capable());
    await openAdd();
    await settle();
    await click(radio("Kernel module"));
    expect(text()).not.toContain("Run the command first"); // the command is not what this node needs
    expect(text()).toContain("Prepare it first on the node’s Server tab");
    await submit();
    await settle();
    expect(prepareAwgKernel).toHaveBeenCalledWith({ nodeId: "nod_1", confirm: false });
    expect(updateNode).not.toHaveBeenCalled();
    expect(adds()).toHaveLength(0);
    // the refusal stays in the open dialog, above its buttons
    expect(document.querySelector("[role=dialog] [role=alert]")?.textContent).toContain("The kernel module is not ready on this node");
  });

  it("on a node that prepares the module itself, the kernel is saved with the profile when the module is ready", async () => {
    listProfiles.mockResolvedValue({ profiles: [{ id: "prf_awg", name: "Amnezia 3.1 test", protocol: "awg" }] });
    getDoctor.mockResolvedValue(doctorWith("kernel_headers.ready"));
    prepareAwgKernel.mockResolvedValue({ outcome: PrepareAwgOutcome.READY });
    await mount(capable());
    await openAdd();
    await settle();
    await click(radio("Kernel module"));
    await submit();
    await settle();
    expect(updateNode).toHaveBeenCalledWith({ nodeId: "nod_1", awgBackend: "kernel" });
    expect(adds()).toHaveLength(1);
  });

  it("opens with the profile the profile page sent us for, and tells when the dialog closes", async () => {
    listProfiles.mockResolvedValue({
      profiles: [
        { id: "prf_a", name: "first", protocol: "hysteria2" },
        { id: "prf_awg", name: "Amnezia 3.1 test", protocol: "awg" },
      ],
    });
    getDoctor.mockResolvedValue(doctorWith("kernel_headers.userspace"));
    const onAddClosed = vi.fn();
    await mount(data(), { addProfile: "prf_awg", onAddClosed });
    await settle();
    expect(document.querySelector("[role=dialog]")).not.toBeNull();
    expect(text()).toContain("AmneziaWG on this node"); // the second profile is the chosen one, not the first in the list

    await submit();
    await settle();
    expect(createInbound).toHaveBeenCalledWith(expect.objectContaining({ profileId: "prf_awg", nodeId: "nod_1" }));
    expect(onAddClosed).toHaveBeenCalled();
  });

  it("names the field Domain (SNI), says what it is, and shows the name the node will really use", async () => {
    listProfiles.mockResolvedValue({ profiles: [{ id: "prf_hy", name: "test", protocol: "hysteria2", summary: "UDP 443 · Salamander · Let's Encrypt · WARP" }] });
    createInbound.mockResolvedValue({ inbound: { port: 443, tlsServerName: "de1.example.com", nodeName: "de1" }, warnings: [], freePort: 8443 });
    await mount(data());
    await openAdd();
    await settle();
    expect(text()).not.toContain("AmneziaWG on this node");
    expect(getDoctor).not.toHaveBeenCalled();
    // the line that tells profiles apart, in words
    expect(text()).toContain("Hysteria2 · UDP 443 · Salamander · Let's Encrypt · exit via WARP");
    const sni = input("Domain (SNI)");
    expect(sni?.placeholder).toBe("de1.example.com");
    expect(text()).toContain("The server name in the certificate, the one the app sees");
    expect(input("Port")?.placeholder).toBe("443 — as in the profile");
    // the check before the click asked, and wrote nothing
    expect(createInbound).toHaveBeenCalledWith(expect.objectContaining({ profileId: "prf_hy", nodeId: "nod_1", validateOnly: true }), expect.anything());
    expect(adds()).toHaveLength(0);
  });
});

describe("the check before the click", () => {
  const hy = (over: Record<string, unknown> = {}) => ({ id: "prf_hy", name: "Main", protocol: "hysteria2", summary: "UDP 443 · Salamander · Let's Encrypt", nodeCount: 0, version: 3, ...over });
  const ipNode = data({ node: node({ name: "ip1", address: "203.0.113.10" }) });

  it("says before the click that Let's Encrypt needs a domain on an IP node, and offers the self-signed certificate honestly", async () => {
    listProfiles.mockResolvedValue({ profiles: [hy()] });
    createInbound.mockImplementation((r: { validateOnly?: boolean; tlsServerNameOverride: string }) =>
      r.tlsServerNameOverride ? Promise.resolve({ inbound: { port: 443, tlsServerName: r.tlsServerNameOverride }, warnings: [] }) : Promise.reject(refuse("acme_needs_domain: address=203.0.113.10&node=ip1")),
    );
    updateProfile.mockResolvedValue({});
    await mount(ipNode);
    await openAdd();
    await settle();

    expect(text()).toContain("Let’s Encrypt will not issue a certificate for an IP");
    expect(text()).toContain("The address of ip1 is the IP 203.0.113.10");
    expect(document.activeElement).toBe(input("Domain (SNI)")); // the place where it gets fixed
    expect(text()).toContain("Happ is not verified yet: check it on your phone");
    expect((document.querySelector("[role=dialog] button[type=submit]") as HTMLButtonElement).disabled).toBe(true);

    // the profile runs nowhere yet: it can switch itself
    await click(button("Switch “Main” to self-signed"));
    await settle();
    expect(updateProfile).toHaveBeenCalledWith({ profileId: "prf_hy", settingsJson: JSON.stringify({ tls_mode: "self_signed" }), expectedVersion: 3 });

    // or a domain: the check passes and the button works
    await type(input("Domain (SNI)"), "vpn.example.com");
    await checked();
    expect(text()).not.toContain("will not issue a certificate");
    await submit();
    await settle();
    expect(adds()[0]?.[0]).toMatchObject({ profileId: "prf_hy", tlsServerNameOverride: "vpn.example.com" });
  });

  it("asks for a domain when the node's own site behind REALITY lands on an IP node, and has no self-signed way out", async () => {
    listProfiles.mockResolvedValue({ profiles: [{ id: "prf_vl", name: "VLESS", protocol: "vless", summary: "XHTTP 443 · REALITY", nodeCount: 0, version: 1 }] });
    createInbound.mockImplementation((r: { validateOnly?: boolean; tlsServerNameOverride: string }) =>
      r.tlsServerNameOverride ? Promise.resolve({ inbound: { port: 443, tlsServerName: r.tlsServerNameOverride }, warnings: [] }) : Promise.reject(refuse("reality_needs_domain: address=203.0.113.10&node=ip1")),
    );
    await mount(ipNode);
    await openAdd();
    await settle();

    // the field a VLESS profile does not have otherwise is there now, with the sentence of the refusal
    expect(text()).toContain("This node’s site needs a Let’s Encrypt certificate, which is issued for domains only, and the address of ip1 is the IP 203.0.113.10.");
    expect(text()).not.toContain("self-signed");
    expect(document.activeElement).toBe(input("Domain (SNI)"));
    expect((document.querySelector("[role=dialog] button[type=submit]") as HTMLButtonElement).disabled).toBe(true);

    await type(input("Domain (SNI)"), "vpn.example.com");
    await checked();
    expect(text()).not.toContain("needs a Let’s Encrypt certificate");
    expect(input("Domain (SNI)")).not.toBeNull(); // the field stays once it was asked for
    await submit();
    await settle();
    expect(adds()[0]?.[0]).toMatchObject({ profileId: "prf_vl", tlsServerNameOverride: "vpn.example.com" });
  });

  it("on a profile that already runs elsewhere, offers a self-signed profile for this node instead of switching it", async () => {
    listProfiles.mockResolvedValue({ profiles: [hy({ nodeCount: 2 })] });
    createInbound.mockRejectedValue(refuse("acme_needs_domain: address=203.0.113.10&node=ip1"));
    await mount(ipNode);
    await openAdd();
    await settle();
    expect(button("Switch “Main” to self-signed")).toBeUndefined();
    expect(text()).toContain("“Main” stays with Let’s Encrypt on the nodes it already runs on.");
    await click(button("Create a self-signed profile for ip1"));
    await settle();
    // the maker opens on the self-signed certificate, said honestly, and the way back
    expect(text()).toContain("Happ is not verified yet");
    expect(radio("Self-signed")?.getAttribute("aria-checked")).toBe("true");
    expect(button("Create Hysteria2 · 443 and put it on ip1")).toBeDefined();
    await click(button("Back"));
    expect(text()).toContain("Let’s Encrypt will not issue a certificate for an IP");
  });

  it("fills in a free port when the profile's own is taken, and says why; the owner can type his own", async () => {
    listProfiles.mockResolvedValue({ profiles: [hy({ name: "Second" })] });
    createInbound.mockImplementation((r: { validateOnly?: boolean; portOverride: number }) =>
      r.portOverride === 0
        ? Promise.reject(refuse("port_taken: port=443&profile=Main&node=de1&free=8443", Code.AlreadyExists))
        : r.portOverride === 2053
          ? Promise.reject(refuse("port_taken: port=2053&profile=Other&node=de1&free=4443", Code.AlreadyExists))
          : Promise.resolve({ inbound: { port: r.portOverride }, warnings: [] }),
    );
    await mount(data());
    await openAdd();
    await settle();
    await checked();
    expect(input("Port")?.value).toBe("8443");
    expect(text()).toContain("443 is taken by “Main”: the free port 8443 is filled in. You can type your own.");

    await type(input("Port"), "2053");
    await checked();
    expect(text()).toContain("Port 2053 on de1 is already taken by the profile “Other”.");
    expect((document.querySelector("[role=dialog] button[type=submit]") as HTMLButtonElement).disabled).toBe(true);
    await click(button("Take 4443"));
    await checked();
    await submit();
    await settle();
    expect(adds()[0]?.[0]).toMatchObject({ portOverride: 4443 });
  });

  it("warns, without stopping, that a WARP exit has no WARP on this node, with the way to it", async () => {
    listProfiles.mockResolvedValue({ profiles: [hy({ summary: "UDP 8443 · Salamander · Let's Encrypt · WARP" })] });
    createInbound.mockResolvedValue({ inbound: { port: 8443, nodeName: "de1" }, warnings: [{ code: "warp_missing", params: { state: "none" } }] });
    await mount(data());
    await openAdd();
    await settle();
    expect(text()).toContain("de1 has no WARP — a profile with a WARP exit will not pass traffic there.");
    expect(document.querySelector('a[href="/nodes/$id#warp"]')?.textContent).toBe("Set up WARP on de1");
    expect((document.querySelector("[role=dialog] button[type=submit]") as HTMLButtonElement).disabled).toBe(false);
  });

  it("warns, without stopping, that a VLESS profile takes the Hysteria2 site's TCP port, with the certificate sentence and the guide", async () => {
    listProfiles.mockResolvedValue({ profiles: [hy({ id: "prf_vl", name: "vless 443", protocol: "vless", summary: "TCP 443 · XHTTP · REALITY" })] });
    const params = { node: "de1", port: "443", hy2: "Main", vless: "vless 443", via: "site", target: "www.example.org", port80: "unchecked" };
    createInbound.mockResolvedValue({ inbound: { port: 443, nodeName: "de1" }, warnings: [{ code: "hy2_decoy_paused", params }] });
    await mount(data());
    await openAdd();
    await settle();
    expect(text()).toContain(
      "TCP 443 on de1 goes to “vless 443”. The site of “Main” is off while it does and comes back when the port is free; visitors of TCP 443 see www.example.org instead (REALITY passes them on). The Hysteria2 certificate now renews only through TCP 80.",
    );
    const guide = document.querySelector<HTMLAnchorElement>('a[href="https://mistgate.app/guide/vless-and-hysteria2/"]');
    expect(guide?.textContent).toBe("VLESS and Hysteria2 on one node");
    expect(guide?.target).toBe("_blank");
    expect((document.querySelector("[role=dialog] button[type=submit]") as HTMLButtonElement).disabled).toBe(false);
    // REALITY has no certificate name to override: the domain field is not offered, and none is sent
    expect(document.querySelector("[role=dialog]")?.textContent).not.toContain("Domain (SNI)");
    expect(createInbound).toHaveBeenLastCalledWith(expect.objectContaining({ tlsServerNameOverride: "", validateOnly: true }), expect.anything());
  });

  it("says when the node's WARP is there but down by its last report", async () => {
    listProfiles.mockResolvedValue({ profiles: [hy({ summary: "UDP 8443 · Salamander · Let's Encrypt · WARP" })] });
    createInbound.mockResolvedValue({ inbound: { port: 8443, nodeName: "de1" }, warnings: [{ code: "warp_missing", params: { state: "down" } }] });
    await mount(data());
    await openAdd();
    await settle();
    expect(text()).toContain("WARP on de1 does not work now");
    expect(document.querySelector('a[href="/nodes/$id#warp"]')?.textContent).toBe("Open WARP on de1");
  });

  it("says before the click that the profile would stop the node's subscription mirror", async () => {
    listProfiles.mockResolvedValue({ profiles: [hy()] });
    createInbound.mockRejectedValue(refuse("sub_mirror_inbound_unfit: node=de1&reason=hysteria2_site_443", Code.FailedPrecondition));
    await mount(data());
    await openAdd();
    await settle();
    const said = document.querySelector("[role=dialog] [role=alert]")?.textContent ?? "";
    expect(said).toContain("de1 is a subscription mirror, and this change would stop it");
    expect(said).not.toContain("hysteria2_site_443");
    await submit();
    expect(adds()).toHaveLength(0);
  });

  it("keeps the dialog open with the reason when the add itself fails", async () => {
    listProfiles.mockResolvedValue({ profiles: [hy()] });
    createInbound.mockImplementation((r: { validateOnly?: boolean }) => (r.validateOnly ? Promise.resolve({ inbound: { port: 443 }, warnings: [] }) : Promise.reject(refuse("node_retired", Code.FailedPrecondition))));
    await mount(data());
    await openAdd();
    await settle();
    await submit();
    await settle();
    expect(document.querySelector("[role=dialog]")).not.toBeNull();
    expect(document.querySelector("[role=dialog] [role=alert]")?.textContent).toContain("The node is retired from the fleet.");
  });
});

describe("a node with no profile and a panel with none", () => {
  it("says what the empty node means and puts the main button there", async () => {
    listProfiles.mockResolvedValue({ profiles: [{ id: "prf_x", name: "x", protocol: "hysteria2" }] });
    await mount(data({ node: node({ reason: { code: "no_profiles", params: {} } }) }));
    expect(text()).toContain("No profiles on de1 yet — users will not get it");
    expect(button("Add profile")?.className).toContain("bg-accent"); // the main action
    expect(listRelays).not.toHaveBeenCalled();
  });

  it("says that a node which only carries relays is an entry, and does not press for a profile", async () => {
    await mount(data()); // online and the panel names no reason: a relay through it works
    expect(text()).toContain("No profiles on de1: it works as an entry");
    expect(text()).toContain("People connect through it to other nodes. It needs a profile only if they should also go online from de1 itself.");
    expect(text()).not.toContain("users will not get it");
    expect(button("Add profile")).toBeTruthy();
    expect(button("Add profile")?.className).not.toContain("bg-accent");
  });

  it("tells a reader only what the entry is for", async () => {
    role = 3; // Role.READONLY
    await mount(data());
    expect(text()).toContain("People connect through it to other nodes.");
    expect(text()).not.toContain("It needs a profile only if");
    expect(button("Add profile")).toBeFalsy();
  });

  it("asks the relays when the node has another trouble: only a working one through it makes it an entry", async () => {
    const relay = { id: "rly_1", viaNodeId: "nod_1", exitNodeId: "nod_2", enabled: true, exitLive: true, state: InboundState.ACTIVE };
    const away = () => data({ node: node({ status: NodeStatus.DOWN, reason: { code: "agent_silent", params: {} } }) });
    for (const [over, entry] of [[{}, true], [{ enabled: false }, false], [{ exitLive: false }, false], [{ state: InboundState.FAILED }, false], [{ viaNodeId: "nod_2", exitNodeId: "nod_1" }, false]] as const) {
      listRelays.mockResolvedValue({ relays: [{ ...relay, ...over }] });
      await mount(away());
      await settle();
      expect(text().includes("it works as an entry"), JSON.stringify(over)).toBe(entry);
      act(() => root?.unmount());
      host?.remove();
    }
  });

  it("makes a Hysteria2 profile and puts it on the node in one go, into «Все» while it has no Hysteria2", async () => {
    listProfiles.mockResolvedValue({ profiles: [] });
    listGroups.mockResolvedValue({ groups: [{ id: "grp_all", name: "Все", profileIds: [], userCount: 4 }] });
    createProfile.mockResolvedValue({ profile: { id: "prf_new", version: 1 } });
    await mount(data({ node: node({ name: "ip1", address: "203.0.113.10" }) }));
    await openAdd();
    await settle();
    expect(text()).toContain("There are no profiles yet");
    expect(text()).toContain("The address of ip1 is an IP.");
    // Let's Encrypt stays the default: it needs a domain here, so the button waits for one
    expect(button("Create Hysteria2 · 443 and put it on ip1")?.hasAttribute("disabled") || button("Create Hysteria2 · 443 and put it on ip1")?.getAttribute("data-disabled") !== null).toBe(true);
    expect(text()).toContain("“Все” has no Hysteria2 profile yet");
    expect(document.querySelector('button[aria-pressed="true"]')?.textContent).toContain("Все");

    await click(radio("Self-signed"));
    expect(text()).toContain("Happ is not verified yet");
    await click(button("Create Hysteria2 · 443 and put it on ip1"));
    await settle();
    expect(createProfile).toHaveBeenCalledWith({ protocol: "hysteria2", name: "Hysteria2 · 443 · self-signed", settingsJson: JSON.stringify({ tls_mode: "self_signed" }) });
    expect(adds()[0]?.[0]).toMatchObject({ profileId: "prf_new", nodeId: "nod_1" });
    expect(updateGroup).toHaveBeenCalledWith({ groupId: "grp_all", addProfileIds: ["prf_new"] });
  });
});

describe("the profiles list by protocol", () => {
  const hy = { id: "inb_1", profileId: "prf_1", profileName: "test", protocol: "hysteria2", state: InboundState.ACTIVE, port: 443, tlsServerName: "example.com", certNotAfterUnix: 1_900_000_000, certPinSha256: "", lastError: "" };
  const awg = {
    id: "inb_2",
    profileId: "prf_2",
    profileName: "Amnezia 3.1 test",
    protocol: "awg",
    state: InboundState.ACTIVE,
    port: 51820,
    tlsServerName: "ignored.example.com",
    egress: "warp",
    lastError: "",
    awg: { backend: "kernel", backendVersion: "amneziawg kernel module", ifaceUp: true, peers: 3, peersOnline: 1, peersHandshaken: 3, newestHandshakeUnix: 0, udpRxPackets: 5 },
  };

  it("shows port, domain and the certificate for a TLS protocol, and the profile's name is a link to it", async () => {
    await mount(data({ inbounds: [hy] }));
    expect(text()).toContain("Domain (SNI)");
    expect(text()).toContain("example.com");
    expect(text()).toContain("Certificate");
    expect(text()).toContain("until");
    expect(text()).not.toContain("Backend");
    expect(document.querySelector('a[href="/profiles/$id"]')?.getAttribute("data-params")).toBe(JSON.stringify({ id: "prf_1" }));
  });

  it("shows port, backend, egress and devices for AmneziaWG, and neither a domain nor a certificate", async () => {
    await mount(data({ inbounds: [awg] }));
    const t = text();
    expect(t).toContain("Backend");
    expect(t).toContain("kernel");
    expect(t).toContain("Egress");
    expect(t).toContain("WARP");
    expect(t).toContain("Devices");
    expect(t).toContain("3 · 1 online");
    expect(t).not.toContain("Domain (SNI)");
    expect(t).not.toContain("Certificate");
    expect(t).not.toContain("ignored.example.com");
  });

  it("names the port by the network of the protocol (MTProto and VLESS are tcp, Hysteria2 and AmneziaWG udp) and matches the checks of that network", async () => {
    const mt = { ...hy, id: "inb_3", profileId: "prf_3", profileName: "tg", protocol: "mtproto", port: 8443 };
    const vl = { ...hy, id: "inb_4", profileId: "prf_4", profileName: "vl", protocol: "vless", port: 443 };
    await mount(data({ inbounds: [hy, awg, mt, vl], portChecks: [{ port: 8443, verdict: 4, sent: 300, got: 189 }], tcpChecks: [] }));
    const t = text();
    expect(t).toContain("tcp/8443");
    expect(t).toContain("tcp/443");
    expect(t).toContain("udp/443");
    expect(t).toContain("udp/51820");
    expect(t).not.toContain("udp/8443");
    // the UDP check on 8443 is not MTProto's: no verdict on its row
    expect(t).not.toContain("189");
  });

  it("puts what the node counted of connection attempts under each profile, and says so when there were none", async () => {
    getNodeConnections.mockResolvedValue({
      supported: true, sinceUnix: 0n, nowUnix: 0n,
      inbounds: [
        { inboundId: "inb_1", profileId: "prf_1", profileName: "test", protocol: "hysteria2", connects: 12, rejects: 0, drops: 3, stalls: 0, onlineS: 0n, unknownKeys: 4, hellos: 40, handshakes: 10, keysStalled: 0, keysTried: 0,
          unsupported: ["client_closes", "freezes", "quiet", "accepted", "hellos_foreign", "rtt_ms", "loss_permille"] }, // an agent before links/2
      ],
    });
    await mount(data({ inbounds: [hy, awg] }));
    await settle();
    const lines = [...document.querySelectorAll("[data-testid=conn-line]")].map((l) => l.textContent);
    expect(lines).toEqual(["24 h12 connections · dropped at once: 3 · 75% of 40 handshakes did not complete · unknown keys: 4", "24 hno attempts"]);
    expect(document.querySelector("[data-testid=conn-unsupported]")).toBeNull();
  });

  it("says once that an older agent does not count connections, and draws no lines", async () => {
    getNodeConnections.mockResolvedValue({ supported: false, sinceUnix: 0n, nowUnix: 0n, inbounds: [] });
    await mount(data({ inbounds: [hy] }));
    await settle();
    expect(document.querySelector("[data-testid=conn-unsupported]")?.textContent).toContain("does not count connections yet");
    expect(document.querySelectorAll("[data-testid=conn-line]")).toHaveLength(0);
  });

  it("marks a certificate that runs out soon, and says 'none' instead of a dash for a profile that is not running", async () => {
    const soon = Math.floor(Date.now() / 1000) + 5 * 86400 - 60;
    await mount(data({ inbounds: [{ ...hy, certNotAfterUnix: soon }, { ...hy, id: "inb_3", profileName: "down", state: InboundState.FAILED, certNotAfterUnix: 0 }] }));
    const cell = [...document.querySelectorAll("dd")].find((s) => s.textContent?.includes("5 d left"));
    expect(cell?.className).toContain("text-warn-text");
    expect(text()).toContain("none: the profile is not running");
  });
});

describe("a profile that did not start", () => {
  const failed = {
    id: "inb_8",
    profileId: "prf_8",
    profileName: "hy2 · WARP · 8443",
    protocol: "hysteria2",
    state: InboundState.FAILED,
    port: 8443,
    tlsServerName: "de1.example.com",
    certNotAfterUnix: 0,
    certPinSha256: "",
    lastError: "listen udp :8443: bind: address already in use",
  };

  it("says why in words, names the program the doctor saw on the port, and keeps the agent's text under it", async () => {
    getDoctor.mockResolvedValue({
      nowUnix: 1n,
      nodes: [{ nodeId: "nod_1", items: [{ id: "port_conflicts", status: DoctorStatus.FAIL, params: { inbound_id: "inb_8", port: "8443", network: "udp", process: "xray(812)" } }] }],
    });
    await mount(data({ inbounds: [failed] }));
    await settle();
    expect(text()).toContain("Failed to start");
    expect(text()).toContain("Port udp/8443 is taken by another program (xray)");
    expect(text()).toContain("listen udp :8443: bind: address already in use");
  });

  it("names the port of a failed MTProto profile with tcp, not udp", async () => {
    const tg = { ...failed, protocol: "mtproto", profileName: "tg", lastError: "listen tcp :8443: bind: address already in use" };
    await mount(data({ inbounds: [tg] }));
    await settle();
    expect(text()).toContain("Port tcp/8443 is taken by another program");
    expect(text()).not.toContain("Port udp/8443");
  });

  it("changes the port from the row: the edit opens on a port that is free on the node", async () => {
    updateInbound.mockImplementation((r: { validateOnly?: boolean }) => Promise.resolve(r.validateOnly ? { inbound: { port: 8443 }, warnings: [], freePort: 4443 } : {}));
    await mount(data({ inbounds: [failed] }));
    await click(button("Change port"));
    await settle();
    expect(input("Port")?.value).toBe("4443");
    expect(document.activeElement).toBe(input("Port"));
    expect(text()).toContain("Port 8443 is taken by another program: the free port 4443 is filled in.");
    await submit();
    await settle();
    expect(updateInbound).toHaveBeenCalledWith({ inboundId: "inb_8", portOverride: 4443, tlsServerNameOverride: undefined, enabled: undefined });
  });

  it("restarts only this profile, after saying who notices", async () => {
    await mount(data({ inbounds: [failed] }));
    await click(button("Restart"));
    expect(text()).toContain("Restart “hy2 · WARP · 8443” on de1?");
    expect(text()).toContain("Connections through this profile drop for a couple of seconds");
    await click([...document.querySelectorAll("[role=dialog] button")].find((b) => b.textContent === "Restart"));
    await settle();
    expect(restartInbounds).toHaveBeenCalledWith({ nodeId: "nod_1", inboundId: "inb_8" });
  });

  it("offers no restart while the agent is not on the line", async () => {
    await mount(data({ node: node({ status: NodeStatus.DOWN }), inbounds: [failed] }));
    expect(button("Restart")).toBeUndefined();
  });
});

describe("a TrustTunnel server whose HTTP/3 is down", () => {
  const tt = {
    id: "inb_t",
    profileId: "prf_t",
    profileName: "tt",
    protocol: "trusttunnel",
    state: InboundState.ACTIVE,
    port: 443,
    tlsServerName: "tt.example.com",
    certNotAfterUnix: 1_900_000_000,
    certPinSha256: "",
    lastError: "",
    http3Error: "listen udp :443: bind: address already in use",
  };

  it("says why under the server, which still runs over TCP", async () => {
    await mount(data({ inbounds: [tt, { ...tt, id: "inb_u", port: 8443, http3Error: "quic: TLS config has no certificate" }] }));
    expect(text()).toContain("HTTP/3 is down: port udp/443 is taken by another program. People connect over TCP.");
    expect(text()).toContain("HTTP/3 is down: quic: TLS config has no certificate. People connect over TCP.");
    expect(text().split("Running")).toHaveLength(3);
    expect(text()).not.toContain("Failed to start");
    expect(button("Change port")).toBeUndefined();
  });

  it("says nothing when HTTP/3 works, nor of a server that does not run", async () => {
    const states = [InboundState.FAILED, InboundState.PENDING, InboundState.DISABLED];
    await mount(data({ inbounds: [{ ...tt, http3Error: "" }, ...states.map((state) => ({ ...tt, id: `inb_${state}`, port: 9000 + state, state }))] }));
    expect(text()).toContain("tcp/443");
    expect(text()).not.toContain("HTTP/3");
  });
});

describe("removing a profile from the node", () => {
  it("says how many users lose the node at the next subscription update", async () => {
    listProfiles.mockResolvedValue({ profiles: [{ id: "prf_1", name: "test", protocol: "hysteria2", userCount: 12 }] });
    await mount(data({ inbounds: [{ id: "inb_1", profileId: "prf_1", profileName: "test", protocol: "hysteria2", state: InboundState.ACTIVE, port: 443, lastError: "" }] }));
    await click(button("Remove"));
    await settle();
    expect(text()).toContain("Remove “test” from de1?");
    expect(text()).toContain("12 users lose de1 at the next subscription update.");
  });

  it("says that AmneziaVPN keys stop and work again when the profile comes back", async () => {
    listProfiles.mockResolvedValue({ profiles: [] });
    await mount(data({ inbounds: [{ id: "inb_2", profileId: "prf_2", profileName: "awg", protocol: "awg", state: InboundState.ACTIVE, port: 51820, lastError: "", awg: { peers: 3, peersOnline: 0 } }] }));
    await click(button("Remove"));
    await settle();
    expect(text()).toContain("3 AmneziaVPN devices on de1 stop working; if you put the profile back on de1, their keys work again.");
  });

  it("says it of WireGuard keys for a plain WireGuard profile", async () => {
    listProfiles.mockResolvedValue({ profiles: [] });
    await mount(data({ inbounds: [{ id: "inb_3", profileId: "prf_3", profileName: "wg", protocol: "awg", awgVersion: "wg", state: InboundState.ACTIVE, port: 51842, lastError: "", awg: { peers: 3, peersOnline: 0 } }] }));
    await click(button("Remove"));
    await settle();
    expect(text()).toContain("3 WireGuard keys on de1 stop working; if you put the profile back on de1, they work again");
    expect(document.querySelector("[role=dialog]")?.textContent).not.toContain("AmneziaVPN");
  });

  it("keeps the dialog open with the reason when the removal fails", async () => {
    listProfiles.mockResolvedValue({ profiles: [] });
    deleteInbound.mockRejectedValue(new ConnectError("boom", Code.Unavailable));
    await mount(data({ inbounds: [{ id: "inb_1", profileId: "prf_1", profileName: "test", protocol: "hysteria2", state: InboundState.ACTIVE, port: 443, lastError: "" }] }));
    await click(button("Remove"));
    await settle();
    await click([...document.querySelectorAll("[role=dialog] button")].find((b) => b.textContent === "Remove"));
    await settle();
    expect(document.querySelector("[role=dialog] [role=alert]")?.textContent).toContain("Cannot reach the panel");
  });
});

// The UDP delivery check (design/udp-port-check.md): the refusal port_lossy next to port_taken, "add anyway", the wait on
// the button and the warnings after saving.
describe("a port that loses UDP packets", () => {
  const hy = (over: Record<string, unknown> = {}) => ({ id: "prf_hy", name: "Second", protocol: "hysteria2", summary: "UDP 8443 · Salamander · Let's Encrypt", nodeCount: 0, version: 3, ...over });
  const lossy = (port: number, free = 2053) => `port_lossy: port=${port}&node=de1&sent=300&got=190&at=${Math.floor(Date.now() / 1000) - 120}&sender=de2&free=${free}`;
  const dialogButton = (label: string) => [...document.querySelectorAll("[role=dialog] button")].find((b) => b.textContent?.trim() === label) as HTMLButtonElement | undefined;
  const toasts = () => document.body.textContent ?? "";

  it("fills in the clean port the stored checks name, like a taken one, and says why", async () => {
    listProfiles.mockResolvedValue({ profiles: [hy()] });
    createInbound.mockImplementation((r: { portOverride: number }) =>
      r.portOverride === 0 ? Promise.reject(refuse(lossy(8443), Code.FailedPrecondition)) : Promise.resolve({ inbound: { port: r.portOverride }, warnings: [] }),
    );
    await mount(data());
    await openAdd();
    await settle();
    await checked();
    expect(input("Port")?.value).toBe("2053");
    expect(text()).toContain("Port 8443 loses 37 % of UDP packets here: 2053 is filled in instead.");
    await submit();
    await settle();
    expect(adds()[0]?.[0]).toMatchObject({ portOverride: 2053 });
    expect(adds()[0]?.[0]).not.toHaveProperty("allowLossyPort");
  });

  it("refuses the typed port with the loss, the clean port to take and 'Add anyway', which resends with allowLossyPort", async () => {
    listProfiles.mockResolvedValue({ profiles: [hy()] });
    createInbound.mockImplementation((r: { portOverride: number; allowLossyPort?: boolean; validateOnly?: boolean }) =>
      r.portOverride === 8443 && !r.allowLossyPort ? Promise.reject(refuse(lossy(8443, 4443), Code.FailedPrecondition)) : Promise.resolve({ inbound: { port: r.portOverride }, warnings: [] }),
    );
    await mount(data());
    await openAdd();
    await settle();
    await type(input("Port"), "8443");
    await checked();
    expect(text()).toContain("Port 8443 loses 37 % of UDP packets on de1 (checked from de2, 2 min ago).");
    expect((document.querySelector("[role=dialog] button[type=submit]") as HTMLButtonElement).disabled).toBe(true);
    expect(dialogButton("Take 4443")).toBeDefined();
    await click(dialogButton("Add anyway"));
    await settle();
    expect(adds()[0]?.[0]).toMatchObject({ portOverride: 8443, allowLossyPort: true });
    expect(toasts()).toContain("Profile added to de1");
  });

  it("shows the refusal of the real run (the stored checks knew nothing) with its proven port, and takes it", async () => {
    listProfiles.mockResolvedValue({ profiles: [hy()] });
    createInbound.mockImplementation((r: { validateOnly?: boolean; portOverride: number }) =>
      r.validateOnly ? Promise.resolve({ inbound: { port: 8443 }, warnings: [] }) : r.portOverride === 4443 ? Promise.resolve({ inbound: {}, warnings: [] }) : Promise.reject(refuse(lossy(8443, 4443), Code.FailedPrecondition)),
    );
    await mount(data());
    await openAdd();
    await settle();
    await submit();
    await settle();
    expect(document.querySelector("[role=dialog] [role=alert]")).toBeNull(); // not the plain error box: the lossy notice has the choices
    expect(text()).toContain("Port 8443 loses 37 % of UDP packets on de1");
    await click(dialogButton("Take 4443"));
    expect(input("Port")?.value).toBe("4443");
    expect(text()).not.toContain("loses 37 %");
    await checked();
    await submit();
    await settle();
    expect(adds().at(-1)?.[0]).toMatchObject({ portOverride: 4443 });
  });

  it("says 'Checking UDP to port N…' on the button while it saves, and tells afterwards that the check could not run", async () => {
    listProfiles.mockResolvedValue({ profiles: [hy()] });
    let finish: (v: unknown) => void = () => {};
    createInbound.mockImplementation((r: { validateOnly?: boolean }) =>
      r.validateOnly ? Promise.resolve({ inbound: { port: 8443 }, warnings: [] }) : new Promise((res) => (finish = res)),
    );
    await mount(data());
    await openAdd();
    await settle();
    await checked();
    await submit();
    await settle();
    expect(document.querySelector<HTMLButtonElement>("[role=dialog] button[type=submit]")?.textContent).toBe("Checking UDP to port 8443…");
    await act(async () => finish({ inbound: {}, warnings: [{ code: "port_unchecked", params: { node: "de1", port: "8443", reason: "no_sender" } }] }));
    await settle();
    expect(toasts()).toContain("Profile added to de1. Port 8443 on de1 was not checked");
    expect(toasts()).toContain("Port 8443 on de1 was not checked for UDP loss. No other node can send the test packets.");
  });

  it("edits a node's port the same way: the clean port, 'Save anyway' with allowLossyPort, and the wait on the button", async () => {
    const inbound = { id: "inb_1", profileId: "prf_1", profileName: "test", protocol: "hysteria2", state: InboundState.ACTIVE, port: 443, tlsServerName: "example.com", certNotAfterUnix: 0, certPinSha256: "", lastError: "" };
    updateInbound.mockImplementation((r: { portOverride?: number; allowLossyPort?: boolean; validateOnly?: boolean }) =>
      r.portOverride === 8443 && !r.allowLossyPort ? Promise.reject(refuse(lossy(8443, 4443), Code.FailedPrecondition)) : Promise.resolve({ inbound: {}, warnings: [], freePort: 0 }),
    );
    await mount(data({ inbounds: [inbound] }));
    await click(button("Edit"));
    await settle();
    await type(input("Port"), "8443");
    await checked();
    expect(text()).toContain("Port 8443 loses 37 % of UDP packets on de1");
    expect((document.querySelector("[role=dialog] button[type=submit]") as HTMLButtonElement).disabled).toBe(true);
    expect(dialogButton("Take 4443")).toBeDefined();
    await click(dialogButton("Save anyway"));
    await settle();
    expect(updateInbound.mock.calls.filter(([r]) => !(r as { validateOnly?: boolean }).validateOnly).at(-1)?.[0]).toMatchObject({ inboundId: "inb_1", portOverride: 8443, allowLossyPort: true });
  });

  it("the quick profile moves to the clean port like it does for a taken one, then adds the inbound", async () => {
    listProfiles.mockResolvedValue({ profiles: [] });
    listGroups.mockResolvedValue({ groups: [] });
    createProfile.mockResolvedValue({ profile: { id: "prf_new", version: 1 } });
    updateProfile.mockResolvedValue({ profile: { id: "prf_new", version: 2 } });
    createInbound.mockImplementation((r: { validateOnly?: boolean }) => (r.validateOnly ? Promise.reject(refuse(lossy(443, 2053), Code.FailedPrecondition)) : Promise.resolve({ inbound: {}, warnings: [] })));
    await mount(data());
    await openAdd();
    await settle();
    await click(button("Create Hysteria2 · 443 and put it on de1"));
    await settle();
    expect(updateProfile).toHaveBeenCalledWith({ profileId: "prf_new", name: "Hysteria2 · 2053", settingsJson: JSON.stringify({ port: 2053 }), expectedVersion: 1 });
    expect(adds()).toHaveLength(1);
  });

  it("the quick profile also moves when only the real run finds the port bad (the version follows the update)", async () => {
    listProfiles.mockResolvedValue({ profiles: [] });
    listGroups.mockResolvedValue({ groups: [] });
    createProfile.mockResolvedValue({ profile: { id: "prf_new", version: 1 } });
    updateProfile.mockResolvedValue({ profile: { id: "prf_new", version: 2 } });
    let real = 0;
    createInbound.mockImplementation((r: { validateOnly?: boolean }) => (r.validateOnly || real++ > 0 ? Promise.resolve({ inbound: {}, warnings: [] }) : Promise.reject(refuse(lossy(443, 4443), Code.FailedPrecondition))));
    await mount(data());
    await openAdd();
    await settle();
    await click(button("Create Hysteria2 · 443 and put it on de1"));
    await settle();
    expect(updateProfile).toHaveBeenCalledTimes(1);
    expect(updateProfile).toHaveBeenCalledWith(expect.objectContaining({ settingsJson: JSON.stringify({ port: 4443 }), expectedVersion: 1 }));
    expect(adds()).toHaveLength(2);
  });
});

describe("the domain of a VLESS server", () => {
  const vless = { id: "inb_v", profileId: "prf_v", profileName: "vl", protocol: "vless", state: InboundState.ACTIVE, port: 443, tlsServerName: "", certNotAfterUnix: 0, certPinSha256: "", lastError: "" };
  const domain = () => input("Domain (SNI)");
  const edit = async (inbound: object) => {
    updateInbound.mockResolvedValue({ inbound: {}, warnings: [], freePort: 0 });
    await mount(data({ inbounds: [inbound] }));
    await click(button("Edit"));
    await settle();
  };

  it("is in the edit window when the server has a name for it (the node's own site, TLS), and is sent as tlsServerNameOverride", async () => {
    await edit({ ...vless, tlsServerName: "de1.example.com" });
    expect(domain()?.value).toBe("de1.example.com");
    await type(domain(), "vpn.example.com");
    await checked();
    await click(document.querySelector("[role=dialog] button[type=submit]"));
    await settle();
    expect(updateInbound.mock.calls.filter(([r]) => !(r as { validateOnly?: boolean }).validateOnly).at(-1)?.[0]).toMatchObject({ inboundId: "inb_v", tlsServerNameOverride: "vpn.example.com" });
  });

  it("is there to fix a certificate that could not be made, and to clear a name that was set", async () => {
    await edit({ ...vless, state: InboundState.FAILED, lastError: "cannot build inbound: a host name is required for a Let's Encrypt certificate" });
    expect(domain()).toBeDefined();
    act(() => root?.unmount());
    host?.remove();
    await edit({ ...vless, tlsServerNameOverride: "old.example.com" });
    expect(domain()).toBeDefined();
  });

  it("is not there for REALITY with another site, which has no certificate name", async () => {
    await edit(vless);
    expect(domain()).toBeUndefined();
  });
});

describe("the site of a REALITY server on this node", () => {
  const vless = { id: "inb_v", profileId: "prf_v", profileName: "vl", protocol: "vless", state: InboundState.ACTIVE, port: 443, tlsServerName: "", certNotAfterUnix: 0, certPinSha256: "", lastError: "", realityTarget: "www.example.org:443", realityTargetOverride: "" };
  const field = () => input("Site on this node");
  const edit = async (inbound: object) => {
    updateInbound.mockResolvedValue({ inbound: {}, warnings: [], freePort: 0 });
    await mount(data({ inbounds: [inbound] }));
    await click(button("Edit"));
    await settle();
  };
  const saves = () => updateInbound.mock.calls.filter(([r]) => !(r as { validateOnly?: boolean }).validateOnly).map(([r]) => r as Record<string, unknown>);

  it("is a field where the profile shows another site, with the profile's target as its placeholder, and is sent as realityTargetOverride", async () => {
    await edit(vless);
    expect(field()?.placeholder).toBe("from the profile: www.example.org:443");
    expect(input("Domain (SNI)")).toBeUndefined();
    await type(field(), "shop.example.com:443");
    await checked();
    expect(updateInbound.mock.calls.some(([r]) => (r as { validateOnly?: boolean; realityTargetOverride?: string }).validateOnly && (r as { realityTargetOverride?: string }).realityTargetOverride === "shop.example.com:443")).toBe(true);
    await submit();
    await settle();
    expect(saves()).toHaveLength(1);
    expect(saves()[0]).toMatchObject({ inboundId: "inb_v", realityTargetOverride: "shop.example.com:443" });
    expect(saves()[0]!.tlsServerNameOverride).toBeUndefined();
  });

  it("is not there for the node's own site, nor for a server that is not REALITY, and an untouched field sends nothing", async () => {
    await edit({ ...vless, realityTarget: "self", tlsServerName: "de1.example.com" });
    expect(field()).toBeUndefined();
    expect(input("Domain (SNI)")).toBeDefined(); // the node's own site keeps its domain
    act(() => root?.unmount());
    host?.remove();
    await edit({ ...vless, protocol: "hysteria2", realityTarget: "" });
    expect(field()).toBeUndefined();
  });

  it("holds the site the node chose, in place of the domain, and 'Back to the profile's target' sends an empty one", async () => {
    await edit({ ...vless, realityTarget: "shop.example.com:443", realityTargetOverride: "shop.example.com:443", tlsServerName: "shop.example.com" });
    expect(field()?.value).toBe("shop.example.com:443");
    expect(input("Domain (SNI)")).toBeUndefined();
    await click(button("Back to the profile’s target"));
    await checked();
    expect(field()?.value).toBe("");
    await submit();
    await settle();
    expect(saves()[0]).toMatchObject({ inboundId: "inb_v", realityTargetOverride: "" });
  });

  it("is there to reset the site of a server that shows nothing now (its profile went to TLS), and sends an empty one", async () => {
    await edit({ ...vless, state: InboundState.FAILED, realityTarget: "", realityTargetOverride: "shop.example.com:443", tlsServerName: "", lastError: "reality_target_unsupported" });
    expect(field()?.value).toBe("shop.example.com:443");
    await click(button("Back to the profile’s target"));
    await checked();
    await submit();
    await settle();
    expect(saves()[0]).toMatchObject({ inboundId: "inb_v", realityTargetOverride: "" });
  });

  it("takes the same site written another way for no change", async () => {
    await edit({ ...vless, realityTarget: "shop.example.com:443", realityTargetOverride: "shop.example.com:443", tlsServerName: "shop.example.com" });
    await type(field(), " Shop.Example.com.:0443 ");
    await checked();
    expect(updateInbound.mock.calls.every(([r]) => !(r as { realityTargetOverride?: string }).realityTargetOverride)).toBe(true);
    await submit();
    await settle();
    expect(saves().every((r) => r.realityTargetOverride === undefined)).toBe(true);
  });

  it("tells of the port the server shares, and of a second face, when the site typed makes one", async () => {
    await edit(vless);
    updateInbound.mockResolvedValue({
      inbound: {},
      freePort: 0,
      warnings: [
        { code: "tcp_port_shared", params: { node: "de1", port: "443", profiles: "“vl” and “TT”", default: "TT" } },
        { code: "share_two_faces", params: { node: "de1", port: "443", profile: "vl", default: "TT" } },
      ],
    });
    await type(field(), "shop.example.com:443");
    await checked();
    const notes = document.querySelector("[role=dialog] [data-testid=share-notes]")?.textContent ?? "";
    expect(notes).toContain("TCP 443 on de1 is shared by");
    expect(notes).toContain("“vl” shows another site");
    expect(document.querySelectorAll("[role=dialog] [data-testid=share-notes]")).toHaveLength(1); // the window's own check says it once
  });

  it("says why the panel refuses what is typed, and does not save it", async () => {
    await edit(vless);
    updateInbound.mockRejectedValue(refuse("reality_target_invalid: target=198.51.100.7:443"));
    await type(field(), "198.51.100.7:443");
    await checked();
    expect(text()).toContain("“198.51.100.7:443” does not fit: write a site name and a port");
    expect(document.querySelector<HTMLButtonElement>("[role=dialog] button[type=submit]")?.disabled).toBe(true);
    await submit();
    expect(saves()).toHaveLength(0);
  });

  it("says in words that the site typed would stop the node's subscription mirror", async () => {
    await edit(vless);
    updateInbound.mockRejectedValue(refuse("sub_mirror_inbound_unfit: node=de1&reason=reality_foreign_target", Code.FailedPrecondition));
    await type(field(), "shop.example.com:443");
    await checked();
    expect(text()).toContain("de1 is a subscription mirror, and this change would stop it: a REALITY profile on its port 443 borrows another site.");
    expect(document.querySelector<HTMLButtonElement>("[role=dialog] button[type=submit]")?.disabled).toBe(true);
  });

  it("asks about the whole edit: a site that would stop the mirror on 443 is fine on the port typed with it", async () => {
    await edit(vless);
    updateInbound.mockImplementation((r: { portOverride?: number; realityTargetOverride?: string }) =>
      r.realityTargetOverride && r.portOverride !== 8443 ? Promise.reject(refuse("sub_mirror_inbound_unfit: node=de1&reason=reality_foreign_target", Code.FailedPrecondition)) : Promise.resolve({ inbound: { port: 8443 }, warnings: [] }),
    );
    const save = () => document.querySelector<HTMLButtonElement>("[role=dialog] button[type=submit]")!;
    await type(field(), "shop.example.com:443");
    await checked();
    expect(save().disabled).toBe(true);
    await type(input("Port"), "8443");
    await checked();
    expect(text()).not.toContain("is a subscription mirror");
    expect(save().disabled).toBe(false);
    await click(save());
    expect(saves()[0]).toMatchObject({ inboundId: "inb_v", portOverride: 8443, realityTargetOverride: "shop.example.com:443" });
  });

  it("says what the port typed with the site brings, once and without a DNS record for a site of somebody else's", async () => {
    await edit(vless);
    updateInbound.mockImplementation((r: { portOverride?: number }) =>
      Promise.resolve({
        inbound: { port: 8443, tlsServerName: "shop.example.com", realityTarget: "shop.example.com:443" },
        warnings: r.portOverride === 8443 ? [{ code: "tcp_port_shared", params: { node: "de1", port: "8443", profiles: "“vl” and “TT”", default: "TT" } }] : [],
        freePort: 0,
      }),
    );
    await type(field(), "shop.example.com:443");
    await type(input("Port"), "8443");
    await checked();
    const notes = document.querySelectorAll("[role=dialog] [data-testid=share-notes]");
    expect(notes).toHaveLength(1);
    expect(notes[0]!.textContent).toContain("TCP 8443 on de1 is shared by");
    expect(notes[0]!.textContent).not.toContain("shop.example.com");
  });

  it("says why the profile's site cannot come back on a node without a domain: the name has no field here", async () => {
    await edit({ ...vless, realityTarget: "shop.example.com:443", realityTargetOverride: "shop.example.com:443", tlsServerName: "shop.example.com" });
    updateInbound.mockRejectedValue(refuse("reality_needs_domain: address=203.0.113.10&node=ip1"));
    await type(field(), "");
    await checked();
    expect(document.querySelector<HTMLButtonElement>("[role=dialog] button[type=submit]")!.disabled).toBe(true);
    expect(text()).toContain("203.0.113.10");
  });

  it("leads to the card of neighbouring sites, which closes the window", async () => {
    await edit(vless);
    const scroll = vi.fn(function (this: Element) {
      return this.id;
    });
    Element.prototype.scrollIntoView = scroll;
    try {
      await click(button("Find sites nearby…"));
      await settle();
      expect(document.querySelector("[role=dialog]")).toBeNull();
      // the scroll waits for the window to go: by then the test's page may be gone too, so the timer must not look the card up itself
      vi.stubGlobal("document", undefined);
      await new Promise((r) => setTimeout(r, 150));
      vi.unstubAllGlobals();
      expect(scroll.mock.results.map((r) => r.value)).toEqual(["sni-scan"]);
    } finally {
      vi.unstubAllGlobals();
      delete (Element.prototype as { scrollIntoView?: unknown }).scrollIntoView;
    }
  });
});

describe("who may change the servers on a node", () => {
  const hy = { id: "inb_1", profileId: "prf_1", profileName: "test", protocol: "hysteria2", state: InboundState.ACTIVE, port: 443, tlsServerName: "example.com", certNotAfterUnix: 0, certPinSha256: "", lastError: "" };
  const failed = { ...hy, id: "inb_2", state: InboundState.FAILED, lastError: "listen udp :443: bind: address already in use" };
  const labels = () => [...document.querySelectorAll("button")].map((b) => b.textContent?.trim() || b.getAttribute("aria-label"));

  it("the owner has every action", async () => {
    await mount(data({ inbounds: [hy, failed] }));
    expect(labels()).toEqual(expect.arrayContaining(["Add profile", "Edit", "Restart", "Remove", "Change port"]));
    expect(text()).not.toContain("Only the owner can add");
  });

  it("a helper reads the rows and may only restart: RestartInbounds is theirs, the rest is the owner's; one line says so", async () => {
    role = 2; // Role.HELPER
    await mount(data({ inbounds: [hy, failed] }));
    await settle();
    expect(labels()).toContain("Restart");
    for (const gone of ["Add profile", "Edit", "Remove", "Change port"]) expect(labels()).not.toContain(gone);
    expect(text().split("Only the owner can add, change or remove profiles on a node.").length - 1).toBe(1);
    expect(text()).toContain("Port udp/443 is taken by another program");
  });

  it("an observer has no action at all", async () => {
    role = 3; // Role.READONLY
    await mount(data({ inbounds: [hy] }));
    await settle();
    expect(labels()).toEqual([]);
    expect(text()).toContain("Only the owner can add");
  });

  it("with no server on the node a non-owner gets the reason instead of 'Add profile', and the dialog does not open for the profile page's request", async () => {
    role = 2;
    await mount(data({ node: node({ reason: { code: "no_profiles", params: {} } }) }), { addProfile: "prf_1" });
    await settle();
    expect(labels()).not.toContain("Add profile");
    expect(text()).toContain("Only the owner can add, change or remove profiles on a node.");
    expect(document.querySelector("[role=dialog]")).toBeNull();
  });
});

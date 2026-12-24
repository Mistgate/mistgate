import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { DeviceKind } from "@/gen/mistgate/admin/v1/user_pb";
import { en } from "@/i18n/en";
import type { UserN } from "./model";
import { DevicesPanel } from "./user-devices";

// The plain WireGuard keys of a person: their group on the Devices tab, the window of a new key and the window of a ready one.
const createAwgDevice = vi.fn();
const getDeviceConfigs = vi.fn();
const rotateDeviceKeys = vi.fn();
const revokeDevice = vi.fn();
let role = Role.OWNER;
vi.mock("@/lib/api", async (orig) => ({
  ...(await orig<object>()),
  devices: {
    createAwgDevice: (...a: unknown[]) => createAwgDevice(...a),
    getDeviceConfigs: (...a: unknown[]) => getDeviceConfigs(...a),
    rotateDeviceKeys: (...a: unknown[]) => rotateDeviceKeys(...a),
  },
  users: { revokeDevice: (...a: unknown[]) => revokeDevice(...a) },
  auth: { me: () => Promise.resolve({ admin: { id: "adm_1", role } }) },
  clientApi: { getClientApi: () => Promise.resolve({ settings: { enabled: true } }) },
  subscriptions: { getSubscriptionSettings: () => Promise.resolve({ settings: { apps: [] }, effectiveTitle: "" }) },
}));
vi.mock("@/components/qr-code", () => ({ QrCode: ({ value }: { value: string }) => <div data-testid="qr" data-value={value} /> }));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, params, search, className }: { children?: ReactNode; to: string; params?: object; search?: object; className?: string }) => (
    <a href={to} data-params={JSON.stringify(params ?? {})} data-search={JSON.stringify(search ?? {})} className={className}>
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
  role = Role.OWNER;
  getDeviceConfigs.mockResolvedValue({ configs });
});
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  for (const m of [createAwgDevice, getDeviceConfigs, rotateDeviceKeys, revokeDevice]) m.mockReset();
});

// fake key material only
const conf = (over: object) => ({
  inboundId: "inb_wg", nodeId: "nod_de1", nodeName: "de1", countryCode: "DE", profileName: "WG home", awgVersion: "wg", conf: "PrivateKey = direct", vpnKey: "", stale: false, minClients: [], warnings: [], confFilename: "mist-de1.conf", viaCountry: "", viaNodeId: "", ipv6: false, ...over,
});
const configs = [conf({}), conf({ conf: "PrivateKey = via", confFilename: "mist-de1-nl1.conf", viaCountry: "NL", viaNodeId: "nod_nl1", warnings: ["dns_no_split"] })];
const awgP = { id: "p_awg", name: "AWG 3.1", protocol: "awg", awgVersion: "3.1" };
const wgP = { id: "p_wg", name: "WG home", protocol: "awg", awgVersion: "wg" };
const wgP2 = { id: "p_wg2", name: "WG exit", protocol: "awg", awgVersion: "wg" };
const user = { id: "usr_1", name: "alice", groupName: "family", extraGroupIds: [], extraGroupNames: [], extraGroupColors: [], deviceLimit: 5, devicesUsed: 1, apps: { happ: true, amnezia: true } } as unknown as UserN;
const key = (over: object) => ({
  id: "dev_w", kind: DeviceKind.KEY, platform: "router", model: "Home NAS", protocols: ["awg"], awgProfileId: "p_wg", awgProfileName: "WG home", awgVersion: "wg", awgRoute: "", stale: false, dnsStale: false, routeStale: false,
  address: "10.67.0.2", firstSeenUnix: 0, lastSeenUnix: 0, lastHandshakeUnix: 0, online: false, onlineNodeIds: [], client: "", osVersion: "", usedBytes: 0, fingerprint: "", ...over,
});

const settle = async () => {
  for (let i = 0; i < 6; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 10))));
};
async function mount({ devices = [], profiles = [awgP, wgP], person = user, autoAdd }: { devices?: object[]; profiles?: object[]; person?: UserN; autoAdd?: boolean } = {}) {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <DevicesPanel user={person} devices={devices as never} profiles={profiles as never} actions={{ refresh: vi.fn() } as never} onEditGroup={vi.fn()} nodeName={(id) => id.replace("nod_", "")} autoAdd={autoAdd} />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  await settle();
  return qc;
}
const click = async (el: Element | null | undefined) => {
  expect(el).toBeTruthy();
  await act(async () => (el as HTMLElement).click());
  await settle();
};
const group = (id: "wg" | "awg") => document.querySelector<HTMLElement>(`[data-testid=keys-${id}]`);
const dialog = () => [...document.querySelectorAll<HTMLElement>("[role=dialog]")].at(-1)!;
const button = (label: string, within: ParentNode = document) => [...within.querySelectorAll<HTMLElement>("button, [role=menuitem]")].find((b) => b.textContent?.trim() === label);
const radios = (label: string) => [...dialog().querySelectorAll<HTMLElement>(`[role=radiogroup][aria-label="${label}"] [role=radio]`)];
const show = async (over: object) => {
  await mount({ devices: [key(over)] });
  await click(button(en["users.devKeyShow"], group("wg")!));
};

describe("the WireGuard keys on the Devices tab", () => {
  it("stand in a group of their own, out of the AmneziaVPN one, each with its profile", async () => {
    await mount({ devices: [key({}), key({ id: "dev_a", model: "Pixel", platform: "android", awgProfileId: "p_awg", awgProfileName: "AWG 3.1", awgVersion: "3.1" })] });
    expect(group("wg")!.textContent).toContain("Home NAS");
    expect(group("wg")!.textContent).toContain("WG home");
    expect(group("wg")!.textContent).not.toContain("Pixel");
    expect(group("awg")!.textContent).toContain("Pixel");
    expect(group("awg")!.textContent).not.toContain("Home NAS");
    expect(document.body.textContent).not.toContain("AWG wg");
  });

  it("show when the group has a WireGuard profile or the person has such a key, and only then", async () => {
    await mount({ profiles: [awgP] });
    expect(group("wg")).toBeNull();
    act(() => root?.unmount());
    await mount({ profiles: [wgP] });
    expect(group("wg")!.textContent).toContain(en["awg.wg.none"]);
    expect(group("awg")).toBeNull(); // nobody can make an AmneziaVPN key here
    act(() => root?.unmount());
    await mount({ profiles: [wgP], devices: [key({ id: "dev_a", model: "Pixel", awgProfileId: "p_awg", awgVersion: "3.1" })] });
    expect(group("awg")!.textContent).toContain("Pixel"); // a key that is left keeps its card
    expect(group("awg")!.textContent).toContain("no AmneziaWG profile");
    act(() => root?.unmount());
    await mount({ profiles: [] });
    expect(group("awg")!.textContent).toContain("no AmneziaWG profile");
    expect(group("wg")).toBeNull();
    act(() => root?.unmount());
    await mount({ profiles: [awgP], devices: [key({})] });
    expect(group("wg")!.textContent).toContain(en["awg.wgErr.profile_not_in_group"]);
    expect(button(en["awg.wg.addKey"])).toBeUndefined();
  });

  it("give an observer the list and nothing to press", async () => {
    role = Role.READONLY;
    await mount({ devices: [key({})] });
    expect(group("wg")!.textContent).toContain("Home NAS");
    expect(group("wg")!.querySelectorAll("button")).toHaveLength(0);
  });

  it("replace a key from the menu after a question, and open the new one at once", async () => {
    rotateDeviceKeys.mockResolvedValue({ configs });
    await mount({ devices: [key({ stale: true })] });
    await click(group("wg")!.querySelector(".up-dotsb"));
    await click(button(en["awg.cfg.rotate"]));
    expect(dialog().textContent).toContain(en["awg.wg.replaceBody"]);
    expect(rotateDeviceKeys).not.toHaveBeenCalled();
    await click(button(en["users.swYes"], dialog()));
    expect(rotateDeviceKeys).toHaveBeenCalledWith({ deviceId: "dev_w" });
    expect(dialog().textContent).toContain("mist-de1.conf");
    expect(dialog().textContent).not.toContain(en["awg.wg.stale"]); // the file on screen is the new one
    expect(getDeviceConfigs).not.toHaveBeenCalled();
  });
});

describe("a new WireGuard key", () => {
  it("offers the WireGuard profiles only and its own kinds of device; the AmneziaVPN window offers the AmneziaWG ones only", async () => {
    createAwgDevice.mockResolvedValue({ device: key({ platform: "phone" }), configs });
    await mount({ profiles: [awgP, { ...awgP, id: "p_awg2", name: "AWG 2.0", awgVersion: "2.0" }, wgP, wgP2] });
    await click(button(en["awg.dev.add"]));
    const select = dialog().querySelector<HTMLElement>(`button[aria-label="${en["awg.add.profile"]}"]`);
    await click(select);
    expect([...document.querySelectorAll("[role=option]")].map((o) => o.textContent)).toEqual(["AWG 3.1", "AWG 2.0"]);
    act(() => root?.unmount());

    await mount({ profiles: [awgP, wgP, wgP2] });
    await click(button(en["awg.wg.addKey"]));
    expect(radios(en["awg.add.profile"]).map((r) => r.textContent)).toEqual(["WG home", "WG exit"]);
    expect(radios(en["up.q.device"]).map((r) => r.textContent)).toEqual([en["awg.platform.router"], en["awg.platform.computer"], en["awg.platform.phone"], en["awg.platform.other"]]);
    await click(radios(en["awg.add.profile"])[1]);
    await click(radios(en["up.q.device"])[2]);
    await click(radios(en["awg.add.route"])[1]);
    await click(button(en["awg.add.do"], dialog()));
    expect(createAwgDevice).toHaveBeenCalledWith({ userId: "usr_1", profileId: "p_wg2", platform: "phone", label: "", route: "ru-direct" });
  });

  it("opens for ?add=device when the group has WireGuard only", async () => {
    await mount({ profiles: [wgP], autoAdd: true });
    expect(dialog().textContent).toContain(en["awg.wg.newTitle"]);
  });

  it.each([
    ["no free place", { deviceLimit: 1 }, "awg.wgErr.device_limit.t"],
    ["the keys are off", { apps: { happ: true, amnezia: false } }, "awg.wgErr.app_disabled.t"],
  ] as const)("says before any call what is in the way: %s", async (_, over, words) => {
    await mount({ person: { ...user, ...over } as UserN });
    await click(button(en["awg.wg.addKey"]));
    expect(dialog().textContent).toContain(en[words]);
    expect(dialog().querySelector<HTMLElement>("a")!.dataset.search).toBe('{"tab":"access"}');
    expect(button(en["awg.add.do"], dialog())!.hasAttribute("disabled")).toBe(true);
  });

  it.each([
    ["device_limit: 5/5: Pixel", "awg.wgErr.device_limit"],
    ["app_disabled", "awg.wgErr.app_disabled"],
    ["profile_not_in_group", "awg.wgErr.profile_not_in_group"],
    ["no_inbound", "awg.wgErr.no_inbound"],
    ["agent too old", "awg.wgErr.agent_too_old"],
    ["subnet_full", "awg.wgErr.subnet_full"],
    ["user_disabled", "awg.err.user_disabled"],
  ] as const)("says a refusal in its own words: %s", async (message, words) => {
    createAwgDevice.mockRejectedValue(new ConnectError(message, Code.FailedPrecondition));
    await mount();
    await click(button(en["awg.wg.addKey"]));
    await click(button(en["awg.add.do"], dialog()));
    const said = dialog().querySelector("[role=alert]")!.textContent!;
    expect(said).toContain((en as Record<string, string>)[words]);
    if (words.startsWith("awg.wgErr.") && !message.startsWith("app")) expect(said).not.toMatch(/Amnezia/);
  });

  it("lets a helper know who can deploy the profile, without a button that would lead nowhere", async () => {
    role = Role.HELPER;
    createAwgDevice.mockRejectedValue(new ConnectError("no_inbound", Code.FailedPrecondition));
    await mount();
    await click(button(en["awg.wg.addKey"]));
    await click(button(en["awg.add.do"], dialog()));
    expect(dialog().textContent).toContain(en["awg.wgErr.no_inbound.helper"]);
    expect(dialog().querySelector("[role=alert] a")).toBeNull();
  });
});

describe("the window of a WireGuard key", () => {
  it("has the file named by the panel and nothing of AmneziaVPN: no vpn:// key, no list of clients", async () => {
    await show({});
    const said = dialog().textContent!;
    expect(said).toContain("mist-de1.conf");
    expect(said).toContain(en["awg.wg.keyInside"]);
    expect(said).not.toMatch(/Amnezia|AWG|vpn:/);
    expect(said).not.toContain(en["awg.cfg.copyKey"]);
    expect(said).not.toContain(en["awg.cfg.minClients"]);
  });

  it("puts the QR code first for a phone, and the file first for the rest, the code on request", async () => {
    const order = () => [...dialog().querySelectorAll("[data-testid=qr], b[dir=ltr]")].map((x) => (x.tagName === "B" ? "file" : "qr"));
    await show({ platform: "phone" });
    expect(order()).toEqual(["qr", "file"]);
    act(() => root?.unmount());
    await show({});
    expect(order()).toEqual(["file"]);
    await click(button(en["up.tt.qr"], dialog()));
    expect(order()).toEqual(["file", "qr"]);
    expect(document.activeElement!.querySelector("[data-testid=qr]")).not.toBeNull(); // the button is gone, the focus is not
    expect(dialog().contains(document.activeElement)).toBe(true);
  });

  it("has no QR code around the Russian services, and says why", async () => {
    await show({ platform: "phone", awgRoute: "ru-direct" });
    expect(dialog().querySelector("[data-testid=qr]")).toBeNull();
    expect(button(en["up.tt.qr"], dialog())).toBeUndefined();
    expect(dialog().textContent).toContain(en["awg.wg.qrDirect"]);
  });

  it("tells the paths of a node apart, and speaks of the DNS in the words of WireGuard", async () => {
    await show({ platform: "phone" });
    const picks = radios(en["up.router.server"]);
    expect(picks.map((p) => p.textContent)).toEqual(["de1", "de1via nl1"]);
    await click(picks[1]);
    expect(dialog().textContent).toContain("mist-de1-nl1.conf");
    expect(dialog().querySelector<HTMLElement>("[data-testid=qr]")!.dataset.value).toContain("via");
    expect(dialog().textContent).toContain(en["awg.wgWarn.dns_no_split"]);
  });

  it("marks an old file in the list, and says in the window each reason that is true, in the order settings, DNS, services", async () => {
    const reasons = () => [...dialog().querySelectorAll("li")].map((x) => x.textContent);
    await show({ stale: true, dnsStale: true, routeStale: true });
    expect(group("wg")!.textContent).toContain(en["awg.dev.stale"]);
    expect(reasons()).toEqual([en["awg.wg.stale"], en["awg.wg.staleDns"], en["awg.wg.staleRoute"]]);
    for (const [flag, words] of [["dnsStale", "awg.wg.staleDns"], ["routeStale", "awg.wg.staleRoute"]] as const) {
      act(() => root?.unmount());
      await show({ [flag]: true });
      expect(group("wg")!.textContent).toContain(en["awg.dev.stale"]);
      expect(reasons()).toEqual([en[words]]);
    }
    act(() => root?.unmount());
    await show({});
    expect(group("wg")!.textContent).not.toContain(en["awg.dev.stale"]);
    expect(reasons()).toEqual([]);
  });

  it("says that no node serves the key, and tries again after a failure", async () => {
    getDeviceConfigs.mockRejectedValueOnce(new ConnectError("no_inbound", Code.FailedPrecondition));
    await show({});
    expect(dialog().textContent).toContain(en["awg.wg.noNode"]);
    act(() => root?.unmount());
    getDeviceConfigs.mockRejectedValueOnce(new ConnectError("down", Code.Unavailable));
    await show({});
    expect(dialog().textContent).toContain(en["awg.wg.openFail"]);
    await click(button(en["common.retry"], dialog()));
    expect(dialog().textContent).toContain("mist-de1.conf");
  });

  it("keeps the private key out of the query cache and the storage", async () => {
    const qc = await mount({ devices: [key({})] });
    await click(button(en["users.devKeyShow"], group("wg")!));
    expect(dialog().textContent).toContain("mist-de1.conf");
    expect(JSON.stringify(qc.getQueryCache().getAll().map((q) => q.state.data) ?? "")).not.toContain("PrivateKey");
    expect(qc.getMutationCache().getAll()).toHaveLength(0);
    expect(JSON.stringify({ ...localStorage, ...sessionStorage })).not.toContain("PrivateKey");
  });
});

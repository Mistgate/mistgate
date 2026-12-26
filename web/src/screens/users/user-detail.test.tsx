import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { App } from "@/gen/mistgate/admin/v1/common_pb";
import { AlertKind, AlertSeverity } from "@/gen/mistgate/admin/v1/health_pb";
import { Code, ConnectError } from "@connectrpc/connect";
import { LinkDeviceLimit, SubFormat } from "@/gen/mistgate/admin/v1/subscription_pb";
import { DeviceKind, PagePasswordAction, PagePasswordState, QuotaReset, UserStatus } from "@/gen/mistgate/admin/v1/user_pb";
import { UserScreen } from "./user-detail";

const getUser = vi.fn();
const updateUser = vi.fn();
const setUsersEnabled = vi.fn();
const getUserDnsChoices = vi.fn();
const resetUserDnsChoices = vi.fn();
const me = vi.fn();
const listAlerts = vi.fn();
const revokeDevice = vi.fn();
const unblockDevice = vi.fn();
const renameDevice = vi.fn();
const getUserConnection = vi.fn();
const deleteUsers = vi.fn();
const getSubscriptionLink = vi.fn();
const listSubscriptionMirrors = vi.fn();
const extendUsers = vi.fn();
const resetUserTraffic = vi.fn();
const createGroup = vi.fn();
const navigate = vi.fn();
const subsMode = { v: LinkDeviceLimit.ENFORCE as LinkDeviceLimit };
const panelApp = { enabled: true }; // the owner's switch of the Mistgate app, as the panel says it
// the sign-in check in front of a delete: passes the call through, or turns it down as the admin closing the dialog would
const stepUp = { cancel: false };
// the tab of the page, as the address says it (the Overview has none)
const route = { search: {} as Record<string, string> };
// the person of the address, and the page's own client (to read them again, as a poll does)
const at = { id: "usr_1" };
let client: QueryClient;
const tab = (name: string) => void (route.search = { tab: name });
vi.mock("@/components/step-up", async (orig) => {
  const m = await orig<typeof import("@/components/step-up")>();
  return {
    ...m,
    useStepUp:
      () =>
      <T,>(call: () => Promise<T>) =>
        stepUp.cancel ? Promise.reject(new m.StepUpCancelled()) : call(),
  };
});
vi.mock("@/lib/api", async (orig) => ({
  ...(await orig<object>()),
  health: { listAlerts: (...a: unknown[]) => listAlerts(...a) },
  subMirror: { listSubscriptionMirrors: () => Promise.resolve(listSubscriptionMirrors() ?? { mirrors: [], max: 8 }) },
  users: {
    getUser: (...a: unknown[]) => getUser(...a),
    updateUser: (...a: unknown[]) => updateUser(...a),
    setUsersEnabled: (...a: unknown[]) => setUsersEnabled(...a),
    revokeDevice: (...a: unknown[]) => revokeDevice(...a),
    unblockDevice: (...a: unknown[]) => unblockDevice(...a),
    getUserConnection: (...a: unknown[]) => getUserConnection(...a),
    deleteUsers: (...a: unknown[]) => deleteUsers(...a),
    getSubscriptionLink: (...a: unknown[]) => getSubscriptionLink(...a),
    extendUsers: (...a: unknown[]) => extendUsers(...a),
    resetUserTraffic: (...a: unknown[]) => resetUserTraffic(...a),
  },
  devices: { renameDevice: (...a: unknown[]) => renameDevice(...a) },
  clientApi: { getClientApi: () => Promise.resolve({ settings: { enabled: panelApp.enabled } }) },
  groups: {
    createGroup: (...a: unknown[]) => createGroup(...a),
    listGroups: () =>
      Promise.resolve({
        groups: [
          { id: "grp_all", name: "Everyone", profileIds: ["p_hy", "p_awg"], userCount: 4, extraUserCount: 0, dnsPresetId: "", happNodes: 1, amneziaNodes: 1 },
          { id: "grp_f", name: "friends", profileIds: ["p_hy"], userCount: 2, extraUserCount: 0, dnsPresetId: "", happNodes: 1, amneziaNodes: 0 },
        ],
      }),
  },
  profiles: { listProfiles: () => Promise.resolve({ profiles: [] }), listProtocols: () => Promise.resolve({ protocols: [{ id: "hysteria2", apps: [App.HAPP], displayName: "Hysteria2" }, { id: "awg", apps: [App.AMNEZIA], displayName: "AmneziaWG" }] }) },
  dns: {
    listDnsPresets: () => Promise.resolve({ presets: [], providers: [], clientSupport: [] }),
    getUserDnsChoices: (...a: unknown[]) => getUserDnsChoices(...a),
    resetUserDnsChoices: (...a: unknown[]) => resetUserDnsChoices(...a),
  },
  auth: { me: () => me() },
  subscriptions: {
    getSubscriptionSettings: () =>
      Promise.resolve({ settings: { apps: [{ kind: App.HAPP, name: "Happ" }, { kind: App.HAPP, name: "FlClash" }, { kind: App.AMNEZIA, name: "AmneziaVPN" }], linkDeviceLimit: subsMode.v }, effectiveTitle: "" }),
  },
}));
// the select as a native one: what matters here is what a pick does
vi.mock("@/components/ui/select", () => ({
  Select: ({ value, onValueChange, options, ...rest }: { value: string; onValueChange: (v: string) => void; options: { value: string; label: string }[]; "aria-label": string }) => (
    <select aria-label={rest["aria-label"]} value={value} onChange={(e) => onValueChange(e.target.value)}>
      {options.map((o) => (
        <option key={o.value} value={o.value}>
          {o.label}
        </option>
      ))}
    </select>
  ),
}));
vi.mock("@tanstack/react-router", () => ({
  useParams: () => ({ id: at.id }),
  useSearch: () => route.search,
  useNavigate: () => navigate,
  Link: ({ children, to, params, search, hash, className, ...rest }: { children?: ReactNode; to: string; params?: object; search?: object; hash?: string; className?: string }) => (
    <a href={to} data-params={JSON.stringify(params ?? {})} data-search={JSON.stringify(search ?? {})} data-hash={hash} className={className} aria-label={(rest as { "aria-label"?: string })["aria-label"]}>
      {children}
    </a>
  ),
}));

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});

let root: Root | null = null;
let host: HTMLDivElement | null = null;
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  for (const m of [getUser, updateUser, setUsersEnabled, getUserDnsChoices, resetUserDnsChoices, me, listAlerts, revokeDevice, unblockDevice, renameDevice, getUserConnection, deleteUsers, getSubscriptionLink, listSubscriptionMirrors, extendUsers, resetUserTraffic, createGroup, navigate]) m.mockReset();
  subsMode.v = LinkDeviceLimit.ENFORCE;
  stepUp.cancel = false;
  panelApp.enabled = true;
  route.search = {};
  at.id = "usr_1";
});

const user = {
  id: "usr_1",
  name: "alice",
  subscriptionName: "",
  groupId: "grp_all",
  groupName: "Everyone",
  extraGroupIds: [], extraGroupNames: [], extraGroupColors: [],
  status: UserStatus.ACTIVE,
  apps: { happ: true, amnezia: true },
  via: [],
  devicesUsed: 2,
  deviceLimit: 5,
  usedBytes: 0n,
  quotaBytes: 0n,
  expiresUnix: 0n,
  lastSeenUnix: 0n,
  nextResetUnix: 0n,
  speedLimitBps: 0n,
  deviceSpeedLimitBps: 0n,
  createdUnix: 0n,
  nodes: { all: true, nodeIds: [] },
  dnsPresetId: "",
  accessHapp: true,
  accessAmnezia: true,
};
// a device as GetUser sends it: every field there, the ones a test cares about set
const dev = (over: object) => ({
  id: "", platform: "", model: "", firstSeenUnix: 0n, lastSeenUnix: 0n, online: false, protocols: ["hysteria2"], awgProfileId: "", awgProfileName: "", awgVersion: "", stale: false, address: "", lastHandshakeUnix: 0n,
  kind: DeviceKind.LINK, osVersion: "", client: "", usedBytes: 0n, onlineNodeIds: [] as string[], fingerprint: "", ...over,
});
/** A profile's four formats in the order of the API, each [ok, note]. */
const fmts = (...rows: [boolean, string][]) =>
  rows.map(([ok, note], i) => ({ format: [SubFormat.BASE64_URIS, SubFormat.MIHOMO_YAML, SubFormat.XRAY_JSON, SubFormat.SINGBOX_JSON][i]!, ok, note }));
const detail = {
  user,
  devices: [
    dev({ id: "dev_i", kind: DeviceKind.LINK_SHARED, online: true, client: "Hiddify/2.5" }),
    dev({ id: "dev_k", kind: DeviceKind.KEY, platform: "android", model: "Pixel", protocols: ["awg"], awgProfileId: "p_awg", awgProfileName: "AWG 3.1", awgVersion: "3.1", address: "10.66.4.2" }),
  ],
  blockedDevices: [] as object[],
  dailyTraffic: [],
  nodeTraffic: [],
  profiles: [
    { id: "p_hy", name: "hy2 · 443", protocol: "hysteria2", formats: fmts([true, ""], [true, ""], [true, ""], [true, ""]) },
    { id: "p_vl", name: "vless · xhttp", protocol: "vless", formats: fmts([true, ""], [true, ""], [true, ""], [false, "xhttp"]) },
    { id: "p_awg", name: "AWG 3.1", protocol: "awg", formats: fmts([false, "awg"], [true, ""], [false, "awg"], [false, "awg"]) },
  ],
  nodeAccess: [{ nodeId: "nod_1", nodeName: "de1", countryCode: "DE", location: "", provider: "", protocols: ["hysteria2", "awg"], nodeProtocols: ["hysteria2", "awg"], selected: true }],
};

const NOW = 1_800_000_000;
const alert = (over: object) => ({
  id: "alt_1", severity: AlertSeverity.WARNING, kind: AlertKind.ACCESS_ENDED, nodeId: "", nodeName: "", subject: "usr_1", titleKey: "health.alert.access_ended.title",
  params: { user_name: "alice", user_id: "usr_1", since: String(NOW - 86_400) }, whyKey: "health.alert.access_ended.why.expired",
  firstSeenUnix: NOW - 7200, openedUnix: NOW - 3600, lastSeenUnix: NOW, resolvedAtUnix: 0, resolution: "", mutedUntilUnix: 0, actions: ["open_user", "mute"], ...over,
});
const choice = (nodeName: string, presetName: string, over: object = {}) => ({
  nodeId: `nod_${nodeName}`, nodeName, presetId: `dns_${presetName}`, presetName, offered: true, effectivePresetId: `dns_${presetName}`, effectivePresetName: presetName, updatedUnix: 0n, ...over,
});

async function mount(role = 1, choices: object[] | { choices: object[]; link?: object } = [], alerts: object[] = [], data: object = detail) {
  me.mockResolvedValue({ admin: { id: "adm_1", role } });
  listAlerts.mockResolvedValue({ nowUnix: NOW, active: alerts, history: [] });
  const picks = Array.isArray(choices) ? { choices } : choices;
  getUserDnsChoices.mockResolvedValue(picks);
  resetUserDnsChoices.mockResolvedValue({ removed: picks.choices.length + (picks.link ? 1 : 0) });
  getUser.mockResolvedValue(data);
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = (client = new QueryClient({ defaultOptions: { queries: { retry: false } } }));
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <UserScreen />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  await settle();
}
const settle = async () => {
  for (let i = 0; i < 6; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
};
const text = () => document.body.textContent ?? "";
const button = (label: string) => [...document.querySelectorAll("button")].find((b) => b.textContent?.trim() === label);
const click = (b: Element | undefined | null) => act(async () => void b?.dispatchEvent(new MouseEvent("click", { bubbles: true })));
const anchor = (label: string) => [...document.querySelectorAll<HTMLAnchorElement>("a")].find((a) => a.textContent === label);

describe("the user card", () => {
  it("shows the open alerts about this person in a Connection block: title, explanation, since when", async () => {
    await mount(
      1,
      [],
      [
        alert({}),
        alert({ id: "alt_2", severity: AlertSeverity.INFO, kind: AlertKind.USER_CONNECTION, subject: "dev_k", titleKey: "health.alert.user_connection.title", whyKey: "health.alert.user_connection.why.stale_key", params: { user_name: "alice", user_id: "usr_1" } }),
        alert({ id: "alt_3", subject: "usr_2", params: { user_name: "Other", user_id: "usr_2" } }), // somebody else
        alert({ id: "alt_4", kind: AlertKind.USERS_IMPACTED, nodeId: "nod_1", nodeName: "de1", subject: "hysteria2", params: {}, titleKey: "health.alert.users_impacted.title", whyKey: "" }), // a node
      ],
    );
    const list = document.querySelector("[data-testid=conn-alerts]");
    expect(list).toBeTruthy();
    expect(list!.querySelectorAll(".up-alerts > div")).toHaveLength(2);
    expect(list!.textContent).toContain("Access ended, but the person keeps trying");
    expect(list!.textContent).toContain("alice’s subscription ended on");
    expect(list!.textContent).toContain("for 1 h"); // from the start of the episode
    expect(list!.textContent).toContain("Someone may not be able to connect");
    expect(list!.textContent).toContain("AmneziaWG key is older than the last profile change");
    expect(text()).toContain("Connection");
    expect(text()).not.toContain("Other");
    expect(text()).not.toContain("Connections dropped");
  });

  it("lists a torrent alert of this person in the Connection block", async () => {
    await mount(1, [], [alert({ id: "alt_t", kind: AlertKind.TORRENT, subject: "usr_1", titleKey: "health.alert.torrent.title", whyKey: "health.alert.torrent.why",
      params: { user_name: "alice", user_id: "usr_1", nodes: "EE", count: "3", evidence: "dht_query", ports: "6881" } })]);
    expect(text()).toContain("Torrent attempts");
    expect(text()).toContain("alice is trying to use torrents on EE: 3 attempts in a day, blocked. Evidence: DHT query, port 6881.");
  });

  it("shows no Connection block when this person has no such alert", async () => {
    await mount(1, [], [alert({ id: "alt_3", subject: "usr_2", params: { user_name: "Other", user_id: "usr_2" } })]);
    expect(text()).not.toContain("Connection");
    expect(text()).not.toContain("Access ended, but the person keeps trying");
  });

  it("a row through a relay says 'via RU' beside its node, apart from the direct row of the same key; the direct row is unchanged", async () => {
    const row = (over: object) => ({ deviceId: "dev_k", nodeId: "nod_1", nodeName: "de1", inboundId: "inb_awg", profileName: "AWG 3.1", protocol: "awg", connects: 4, rejects: 0, drops: 0, stalls: 0, onlineS: 0n, lastHourUnix: NOW - 3600, viaCountry: "", viaNodeId: "", ...over });
    getUserConnection.mockResolvedValue({
      sinceUnix: NOW - 86_400, nowUnix: NOW, nodesWithoutCounters: [],
      rows: [row({}), row({ connects: 9, viaCountry: "RU", viaNodeId: "nod_msk1" })],
    });
    tab("devices");
    await mount();
    const rows = [...document.querySelectorAll("[data-testid=conn-row]")];
    expect(rows).toHaveLength(2);
    expect(rows[0]!.querySelector("[data-testid=conn-via]")).toBeNull();
    expect(rows[0]!.querySelector("[data-l=Connections]")?.textContent).toBe("4");
    expect(rows[1]!.querySelector("[data-testid=conn-via]")?.textContent).toBe("via RU");
    expect(rows[1]!.textContent).toContain("de1 AWG 3.1");
    expect(rows[1]!.querySelector("[data-l=Connections]")?.textContent).toBe("9");
  });

  it("adds what the nodes counted per device and profile to the Connection block, trouble in the warning colour", async () => {
    getUserConnection.mockResolvedValue({
      sinceUnix: NOW - 86_400, nowUnix: NOW, nodesWithoutCounters: [],
      rows: [
        { deviceId: "dev_i", nodeId: "nod_1", nodeName: "de1", inboundId: "inb_hy", profileName: "hy2 · 443", protocol: "hysteria2", connects: 3, rejects: 0, drops: 2, stalls: 0, onlineS: 4500n, lastHourUnix: NOW - 3600 },
        { deviceId: "dev_k", nodeId: "nod_1", nodeName: "de1", inboundId: "inb_awg", profileName: "AWG 3.1", protocol: "awg", connects: 0, rejects: 0, drops: 0, stalls: 7, onlineS: 0n, lastHourUnix: NOW - 7200 },
        { deviceId: "dev_gone", nodeId: "nod_1", nodeName: "de1", inboundId: "inb_hy", profileName: "hy2 · 443", protocol: "hysteria2", connects: 1, rejects: 1, drops: 0, stalls: 0, onlineS: 60n, lastHourUnix: NOW - 3600 },
      ],
    });
    tab("devices");
    await mount();
    expect(text()).toContain("Connection");
    const rows = [...document.querySelectorAll("[data-testid=conn-row]")].map((r) => r.textContent);
    expect(rows[0]).toContain("Apps without a device ID");
    expect(rows[0]).toContain("de1 hy2 · 443");
    expect(rows[0]).toContain("1 h"); // the time online
    expect(rows[1]).toContain("Pixel");
    expect(rows[1]).toContain("handshake did not complete: 7"); // what the columns have no room for sits under the line
    expect(rows[2]).toContain("A removed device");
    expect(rows[2]).toContain("key refused: 1");
    const warned = [...document.querySelectorAll("[data-testid=conn-counts] .text-warn-text")].map((e) => e.textContent);
    expect(warned).toEqual(["dropped at once: 2", "handshake did not complete: 7", "key refused: 1"]);
  });

  it("says which nodes do not count yet, by name, and says nothing was counted when it was not", async () => {
    getUserConnection.mockResolvedValue({ sinceUnix: NOW - 86_400, nowUnix: NOW, rows: [], nodesWithoutCounters: ["nod_1"] });
    tab("devices");
    await mount();
    expect(text()).toContain("Not counted on de1: the node's agent does not send connection counters yet.");
    act(() => root?.unmount());
    host?.remove();
    getUserConnection.mockResolvedValue({ sinceUnix: NOW - 86_400, nowUnix: NOW, rows: [], nodesWithoutCounters: [] });
    tab("devices");
    await mount();
    expect(text()).toContain("No connection attempt reached the nodes in the last 24 hours.");
  });

  it("pages the counts of the nodes six at a time, as the last card of the Devices tab", async () => {
    getUserConnection.mockResolvedValue({
      sinceUnix: NOW - 86_400, nowUnix: NOW, nodesWithoutCounters: [],
      rows: Array.from({ length: 8 }, (_, i) => ({
        deviceId: "dev_k", nodeId: "nod_1", nodeName: `n${i}`, inboundId: `inb_${i}`, profileName: "AWG 3.1", protocol: "awg", connects: 1, rejects: 0, drops: 0, stalls: 0, onlineS: 60n, lastHourUnix: NOW - 3600,
      })),
    });
    tab("devices");
    await mount();
    const counts = document.querySelector("[data-testid=conn-counts]")!;
    expect(counts.parentElement!.lastElementChild).toBe(counts); // the last card of the tab (the dialogs are portals)
    const shown = () => [...document.querySelectorAll("[data-testid=conn-row]")].map((r) => r.textContent?.match(/n\d/)?.[0]);
    expect(shown()).toEqual(["n0", "n1", "n2", "n3", "n4", "n5"]);
    expect(text()).toContain("Showing 1–6 of 8");
    await click(document.querySelector("[aria-label='Next page']"));
    expect(shown()).toEqual(["n6", "n7"]);
  });

  it("folds the traffic per node and protocol after five rows", async () => {
    const nodeTraffic = Array.from({ length: 8 }, (_, i) => ({ nodeId: `nod_${i}`, nodeName: `t${i}`, protocol: "hysteria2", bytes: BigInt(1000 - i) }));
    await mount(1, [], [], { ...detail, nodeTraffic });
    const rows = () => document.querySelectorAll("[data-testid=traffic-row]").length;
    expect(rows()).toBe(5);
    await click(button("Show all 8"));
    expect(rows()).toBe(8);
    await click(button("Show less"));
    expect(rows()).toBe(5);
    act(() => root?.unmount());
    host?.remove();
    await mount(1, [], [], { ...detail, nodeTraffic: nodeTraffic.slice(0, 6) }); // one more row is shown, not folded
    expect(rows()).toBe(6);
    expect(button("Show all 6")).toBeUndefined();
  });

  it("saves a separate public name while the account name stays unchanged", async () => {
    tab("settings");
    await mount();
    const field = document.querySelector<HTMLInputElement>('input[aria-label="Name shown on the subscription page"]')!;
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(field, "bob");
      field.dispatchEvent(new Event("input", { bubbles: true }));
    });
    expect(text()).toContain("Page greeting: bob");
    await click(button("Save name"));
    await settle();
    expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", subscriptionName: "bob" });
  });

  it("splits the devices into the subscription's apps and the AmneziaVPN keys, and lists both", async () => {
    tab("devices");
    await mount();
    expect(text()).toContain("Apps on the link");
    expect(text()).toContain("Apps without a device ID");
    expect(text()).toContain("Hiddify 2.5 · share one place");
    expect(text()).toContain("AmneziaVPN keys");
    expect(text()).toContain("Pixel");
    expect(text()).toContain("never connected yet");
    expect(text()).not.toContain("10.66.4.2"); // the address is in the key's window, not the row
    expect(button("Show key")).toBeDefined();
    expect(button("Disconnect")).toBeUndefined(); // in the row's menu
  });

  it("shows the group's profiles by what takes them as links, and the group as a link to its page", async () => {
    tab("access");
    await mount();
    expect(text()).toContain("Happ, FlClash");
    const profiles = [...document.querySelectorAll<HTMLAnchorElement>("a[href='/profiles/$id']")].map((a) => a.dataset.params);
    expect(profiles).toContain(JSON.stringify({ id: "p_hy" }));
    expect(profiles).toContain(JSON.stringify({ id: "p_awg" }));
    expect(anchor("de1")?.dataset.search).toBe(JSON.stringify({ tab: "profiles" }));
    tab("overview");
    act(() => root?.unmount());
    host?.remove();
    await mount();
    const group = [...document.querySelectorAll<HTMLAnchorElement>("a[href='/users/groups/$id']")].find((a) => a.textContent === "Everyone")!;
    expect(group.dataset.params).toBe(JSON.stringify({ id: "grp_all" }));
  });

  it("marks a link profile that a subscription format leaves out, and only that one", async () => {
    tab("access");
    await mount();
    expect(document.querySelector("[data-app=link] .up-drops")!.textContent).toBe("not in sing-box: XHTTP");
    // one mark in the card: hy2 works everywhere, and AmneziaWG's own way already says it goes by keys
    expect(text().match(/not in /g)).toHaveLength(1);
  });

  it("asks before a new group, with what the person loses, and only the confirmation moves them", async () => {
    updateUser.mockImplementation(async (r: { dryRun?: boolean }) =>
      r.dryRun ? { user, impact: { users: 1, lost: [{ id: "p_awg", name: "AWG 3.1", protocol: "awg", awgDevices: 1 }], gained: [], gainedNodeIds: [], lostNodeIds: [] } } : { user },
    );
    tab("access");
    await mount();
    await click(document.querySelector("button[aria-label='Group']"));
    await click([...document.querySelectorAll("[role=radio]")].find((r) => r.textContent?.includes("friends")));
    await settle();
    expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", groupId: "grp_f", dryRun: true });
    const dialog = [...document.querySelectorAll("[role=dialog]")].at(-1)!;
    expect(dialog.textContent).toContain("alice: move to “friends”?");
    expect(dialog.textContent).toContain("alice loses: “AWG 3.1” (1 AmneziaVPN key stops working)");
    expect(updateUser).toHaveBeenCalledTimes(1);
    await click(button("Change group"));
    await settle();
    expect(updateUser).toHaveBeenLastCalledWith({ userId: "usr_1", groupId: "grp_f" });
  });

  describe("the extra groups", () => {
    const impactOf = (over: object = {}) => ({ users: 1, lost: [], gained: [], gainedNodeIds: [], lostNodeIds: [], ...over });
    // the person is also in "friends": the chip, its menu, and what each step asks the panel
    const inFriends = { ...detail, user: { ...user, extraGroupIds: ["grp_f"], extraGroupNames: ["friends"], extraGroupColors: ["sky"] } };
    const chip = () => document.querySelector<HTMLButtonElement>("[data-testid=extra-groups] button.up-xc");
    const openChip = async () => {
      const trigger = chip()!;
      await act(async () => {
        trigger.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true, pointerType: "mouse" }));
        trigger.dispatchEvent(new MouseEvent("mousedown", { bubbles: true, button: 0 }));
        trigger.click();
      });
      for (let i = 0; i < 40 && !document.querySelector("[role=menuitem]"); i++) await settle();
      return [...document.querySelectorAll("[role=menuitem]")];
    };

    it("says what an added group gives first, with the nodes that come, and only the confirmation adds it", async () => {
      updateUser.mockImplementation(async (r: { dryRun?: boolean }) =>
        r.dryRun ? { user, impact: impactOf({ gained: [{ id: "p_vl", name: "vless · xhttp", protocol: "vless", awgDevices: 0 }], gainedNodeIds: ["nod_1"] }) } : { user },
      );
      tab("access");
      await mount();
      expect(document.querySelector("[data-testid=extra-groups]")!.textContent).toContain("Also in");
      await click(button("Add to a group"));
      expect(document.querySelector("[data-testid=extra-groups]")!.textContent).not.toContain("Everyone"); // the main group is not offered
      await click([...document.querySelectorAll(".up-gadd")].find((b) => b.textContent?.includes("friends")));
      await settle();
      expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", addGroupIds: ["grp_f"], dryRun: true });
      const dialog = [...document.querySelectorAll("[role=dialog]")].at(-1)!;
      expect(dialog.textContent).toContain("Add alice to “friends”?");
      expect(dialog.textContent).toContain("Gets: “vless · xhttp”");
      expect(dialog.textContent).toContain("New nodes: de1");
      expect(updateUser).toHaveBeenCalledTimes(1);
      await click(button("Add"));
      await settle();
      expect(updateUser).toHaveBeenLastCalledWith({ userId: "usr_1", addGroupIds: ["grp_f"] });
    });

    it("says nothing changes when the group gives the same on the same nodes", async () => {
      updateUser.mockResolvedValue({ user });
      tab("access");
      await mount();
      await click(button("Add to a group"));
      await click([...document.querySelectorAll(".up-gadd")].find((b) => b.textContent?.includes("friends")));
      await settle();
      expect([...document.querySelectorAll("[role=dialog]")].at(-1)!.textContent).toContain("What alice gets stays the same");
    });

    it("shows the chips of the extra groups and takes one away after a look at what that costs", async () => {
      updateUser.mockImplementation(async (r: { dryRun?: boolean }) =>
        r.dryRun ? { user, impact: impactOf({ lost: [{ id: "p_awg", name: "AWG 3.1", protocol: "awg", awgDevices: 2 }], lostNodeIds: ["nod_1"] }) } : { user },
      );
      tab("access");
      await mount(1, [], [], inFriends);
      expect(document.querySelector("[data-testid=extra-groups]")!.textContent).toContain("friends");
      const items = await openChip();
      expect(items.map((i) => i.textContent)).toEqual(["Make main", "Remove from the group"]);
      expect(text()).toContain("Open the group");
      await click(items.at(-1));
      await settle();
      expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", removeGroupIds: ["grp_f"], dryRun: true });
      const dialog = [...document.querySelectorAll("[role=dialog]")].at(-1)!;
      expect(dialog.textContent).toContain("Remove alice from “friends”?");
      expect(dialog.textContent).toContain("alice loses: “AWG 3.1” (2 AmneziaVPN keys stop working)");
      expect(dialog.textContent).toContain("Nodes that go away: de1");
      await click(button("Remove"));
      await settle();
      expect(updateUser).toHaveBeenLastCalledWith({ userId: "usr_1", removeGroupIds: ["grp_f"] });
    });

    it("makes an extra group the main one and keeps the old main group, so nothing is lost", async () => {
      updateUser.mockResolvedValue({ user });
      tab("access");
      await mount(1, [], [], inFriends);
      await click((await openChip())[0]);
      await settle();
      expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", groupId: "grp_f", addGroupIds: ["grp_all"], dryRun: true });
      expect([...document.querySelectorAll("[role=dialog]")].at(-1)!.textContent).toContain("Make “friends” the main group of alice?");
      await click(button("Make main"));
      await settle();
      expect(updateUser).toHaveBeenLastCalledWith({ userId: "usr_1", groupId: "grp_f", addGroupIds: ["grp_all"] });
    });

    it("picks the extra group in the main list as 'make main'", async () => {
      updateUser.mockResolvedValue({ user });
      tab("access");
      await mount(1, [], [], inFriends);
      await click(document.querySelector("button[aria-label='Group']"));
      const row = [...document.querySelectorAll("[role=radio]")].find((r) => r.textContent?.includes("friends"))!;
      expect(row.textContent).toContain("extra");
      await click(row);
      await settle();
      expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", groupId: "grp_f", addGroupIds: ["grp_all"], dryRun: true });
    });

    it("shows the extra groups next to the main one in the facts of the Overview", async () => {
      await mount(1, [], [], inFriends);
      const facts = document.querySelector(".up-facts")!;
      expect(facts.textContent).toContain("Everyone");
      expect(facts.textContent).toContain("friends");
    });

    it("keeps an observer from changing the groups", async () => {
      tab("access");
      await mount(3, [], [], inFriends);
      expect(chip()!.disabled).toBe(true);
      expect((button("Add to a group") as HTMLButtonElement).disabled).toBe(true);
    });
  });

  describe("DNS picked on the page", () => {
    const picks = [choice("de1", "Family"), choice("nl1", "Family", { offered: false, effectivePresetId: "dns_Plain", effectivePresetName: "Plain" })];
    // the card has another "Reset" (traffic): this one is inside the DNS panel
    const resetButtons = () => [...document.querySelectorAll("button")].filter((b) => b.textContent?.trim() === "Reset" && b.closest("section, div")?.parentElement?.textContent?.includes("DNS picked on the page"));

    it("says nothing was picked, and has nothing to reset, for a person who picked nothing", async () => {
      tab("access");
      await mount(1, []);
      expect(text()).toContain("nothing, the DNS above applies");
      expect(resetButtons().every((b) => b.hasAttribute("data-disabled") || (b as HTMLButtonElement).disabled)).toBe(true);
    });

    it("lists the picks per server and says what applies when the node stopped offering one", async () => {
      tab("access");
      await mount(1, picks);
      expect(getUserDnsChoices).toHaveBeenCalledWith({ userId: "usr_1" }, expect.anything());
      expect(text()).toContain("DNS picked on the page");
      expect(text()).toContain("de1");
      expect(text()).toContain("nl1");
      expect(text()).toContain("the node no longer offers it, Plain applies");
      expect(text().match(/no longer offers it/g)).toHaveLength(1); // only the one that is not offered
    });

    it("resets after a confirmation and refreshes", async () => {
      tab("access");
      await mount(1, picks);
      await click(resetButtons()[0]);
      expect(resetUserDnsChoices).not.toHaveBeenCalled();
      const dialog = document.querySelector("[role=dialog]")!;
      expect(dialog.textContent).toContain("Reset the DNS choices");
      getUserDnsChoices.mockResolvedValue({ choices: [] });
      await click([...dialog.querySelectorAll("button")].find((b) => b.textContent?.trim() === "Reset"));
      await settle();
      expect(resetUserDnsChoices).toHaveBeenCalledWith({ userId: "usr_1" });
      expect(text()).toContain("nothing, the DNS above applies"); // refetched: nothing picked any more
    });

    it("shows a read-only admin the picks but not the button", async () => {
      tab("access");
      await mount(3, picks);
      expect(text()).toContain("DNS picked on the page");
      expect(resetButtons()).toHaveLength(0);
    });

    // the row of the picks under the DNS list
    const panel = () => [...document.querySelectorAll(".up-sv-row")].find((r) => r.textContent?.includes("DNS picked on the page")) ?? null;

    it("shows the pick for the apps on the link first", async () => {
      tab("access");
      const link = { ...choice("", "AdGuard"), nodeId: "", nodeName: "" };
      await mount(1, { choices: picks, link });
      expect(panel()!.textContent).toContain("Apps on the link: AdGuard · de1: Family · nl1: Family");
    });

    it("a pick for the apps on the link that is no longer offered says what applies", async () => {
      tab("access");
      const link = { ...choice("", "AdGuard"), nodeId: "", nodeName: "", offered: false, effectivePresetId: "dns_Plain", effectivePresetName: "Plain" };
      await mount(1, { choices: [], link });
      expect(panel()?.textContent).toContain("Apps on the link");
      expect(panel()?.textContent).toContain("no longer offered, Plain applies");
    });

    it("a person who picked only for the apps on the link has the block and the reset, which clears it", async () => {
      tab("access");
      await mount(1, { choices: [], link: { ...choice("", "AdGuard"), nodeId: "", nodeName: "" } });
      expect(text()).toContain("DNS picked on the page");
      await click(resetButtons()[0]);
      const dialog = document.querySelector("[role=dialog]")!;
      expect(dialog.textContent).toContain("for the apps on the link and for every server");
      getUserDnsChoices.mockResolvedValue({ choices: [] });
      await click([...dialog.querySelectorAll("button")].find((b) => b.textContent?.trim() === "Reset"));
      await settle();
      expect(resetUserDnsChoices).toHaveBeenCalledWith({ userId: "usr_1" });
      expect(panel()!.textContent).not.toContain("AdGuard");
    });
  });

  it("disables in red, and the toast can undo it", async () => {
    setUsersEnabled.mockResolvedValue({ users: [] });
    await mount();
    await click(button("Disable"));
    await settle();
    expect(setUsersEnabled).toHaveBeenCalledWith({ userIds: ["usr_1"], enabled: false });
    expect(text()).toContain("alice disabled");
    await click(button("Undo"));
    await settle();
    expect(setUsersEnabled).toHaveBeenLastCalledWith({ userIds: ["usr_1"], enabled: true });
  });
});

describe("the Mistgate app among the apps of a person", () => {
  const row = () => document.querySelector<HTMLElement>("[data-app=mistgate]")!;
  const sw = () => row().querySelector<HTMLElement>("[role=switch]")!;
  const withApps = (apps: object) => ({ ...detail, user: { ...user, apps } });

  it("is the fourth row of the apps, with the panel's mark, its name and what it gives; on when the panel says nothing", async () => {
    tab("access");
    await mount();
    expect(row()).toBeTruthy();
    expect(row().textContent).toContain("Mistgate app");
    expect(row().textContent).toContain("A key of its own on each device: servers, AmneziaWG and Hysteria2 come right into the app");
    expect(row().querySelector("[aria-label=Mistgate]")).not.toBeNull();
    expect(sw().getAttribute("aria-checked")).toBe("true"); // a person without the field is the default: on
    expect(row().getAttribute("data-state")).toBe("on");
    expect(row().querySelector("a[href='/subscriptions']")).toBeNull(); // no pill while the panel has it on
    // the other three rows (link, AmneziaVPN, Telegram) are its neighbours in the same card, and it comes last
    expect(document.querySelectorAll("[data-app] [role=switch]")).toHaveLength(4);
    expect([...document.querySelectorAll("[data-app]")].at(-1)).toBe(row());
  });

  it("switches off with the other three kept as they are, and the switch is the person's own", async () => {
    updateUser.mockResolvedValue({ user });
    tab("access");
    await mount();
    await click(sw());
    expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", apps: { happ: true, amnezia: true, telegram: false, mistgate: false } });
  });

  it("shows an off switch with what off does, and turns on again", async () => {
    updateUser.mockResolvedValue({ user });
    tab("access");
    await mount(1, [], [], withApps({ happ: true, amnezia: true, mistgate: false }));
    expect(sw().getAttribute("aria-checked")).toBe("false");
    expect(row().getAttribute("data-state")).toBe("off");
    expect(row().textContent).toContain("no new device can connect, and the ones already connected get no servers");
    await click(sw());
    expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", apps: { happ: true, amnezia: true, telegram: false, mistgate: true } });
  });

  it("changing another app keeps the Mistgate switch where it is", async () => {
    updateUser.mockResolvedValue({ user });
    tab("access");
    await mount(1, [], [], withApps({ happ: true, amnezia: true, mistgate: false }));
    await click(document.querySelector("[role=switch][aria-label='AmneziaVPN and WireGuard keys']"));
    expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", apps: { happ: true, amnezia: false, telegram: false, mistgate: false } });
  });

  it("names WireGuard and AmneziaWG apart on each node", async () => {
    tab("access");
    const node = (nodeId: string, nodeName: string, protocols: string[]) => ({ nodeId, nodeName, countryCode: "", location: "", provider: "", protocols, nodeProtocols: protocols, selected: true });
    await mount(1, [], [], { ...detail, nodeAccess: [node("nod_1", "de1", ["awg", "wg"]), node("nod_2", "nl1", ["wg"])] });
    const tags = [...document.querySelectorAll(".up-nd")].map((n) => [...n.querySelector(".up-tags")!.children].map((x) => x.textContent));
    expect(tags).toEqual([[expect.stringContaining("AmneziaWG"), "WireGuard"], ["WireGuard"]]);
  });

  it("does not count plain WireGuard among what the app gets, and the keys do", async () => {
    tab("access");
    await mount(1, [], [], { ...detail, profiles: [...detail.profiles, { id: "p_wg", name: "WG home", protocol: "awg", awgVersion: "wg", formats: [] }] });
    expect(row().textContent).not.toMatch(/WireGuard|WG home/);
    expect(document.querySelector("[data-app=amnezia]")!.textContent).toMatch(/AWG 3.1.*WG home/);
  });

  it("is locked while the subscription link is off, and says why; nothing is sent", async () => {
    tab("access");
    await mount(1, [], [], withApps({ happ: false, amnezia: true, mistgate: true }));
    expect(row().getAttribute("data-state")).toBe("locked");
    expect(sw().hasAttribute("data-disabled")).toBe(true);
    expect(sw().getAttribute("aria-checked")).toBe("false");
    expect(row().textContent).toContain("Works through the subscription link: turn that on first");
    await click(sw());
    expect(updateUser).not.toHaveBeenCalled();
  });

  it("carries a quiet pill to the owner's setting when the app is off for the whole panel", async () => {
    panelApp.enabled = false;
    tab("access");
    await mount();
    const pill = row().querySelector("a[href='/subscriptions']")!;
    expect(pill.textContent).toBe("Off for the whole panel");
    expect(pill.getAttribute("href")).toBe("/subscriptions");
    expect(pill.getAttribute("data-search")).toBe(JSON.stringify({ tab: "rules" }));
    expect(pill.getAttribute("data-hash")).toBe("client-api");
    expect(sw().getAttribute("aria-checked")).toBe("true"); // the person's own choice stays shown
  });
});

describe("the devices of the user card", () => {
  const T = Math.floor(Date.now() / 1000);
  const many = {
    ...detail,
    user: { ...user, devicesUsed: 4, deviceLimit: 3 },
    devices: [
      dev({ id: "dev_a", platform: "ios", model: "iPhone 15", osVersion: "iOS 18.1", client: "Happ/3.4.2", online: true, onlineNodeIds: ["nod_1", "nod_2"], fingerprint: "a1b2c3", usedBytes: 2_400_000_000n, firstSeenUnix: BigInt(T - 30 * 86_400), lastSeenUnix: BigInt(T - 20) }),
      dev({ id: "dev_b", platform: "android", model: "Pixel 8", osVersion: "Android 15", client: "Happ/3.4.0", online: true, onlineNodeIds: ["nod_1"], fingerprint: "d4e5f6" }),
      dev({ id: "dev_c", platform: "macos", model: "MacBook", osVersion: "macOS 15", client: "FlClash/0.8", lastSeenUnix: BigInt(T - 60), lastOnlineUnix: BigInt(T - 300), fingerprint: "0a0b0c" }),
      dev({ id: "dev_s", kind: DeviceKind.LINK_SHARED, client: "Hiddify/2.5", lastSeenUnix: BigInt(T - 7200) }),
      dev({ id: "dev_k", kind: DeviceKind.KEY, platform: "android", model: "Router", protocols: ["awg"], awgProfileId: "p_awg", awgProfileName: "AWG 3.1", awgVersion: "3.1" }),
    ],
    nodeAccess: [...detail.nodeAccess, { nodeId: "nod_2", nodeName: "nl1", countryCode: "NL", location: "", provider: "", protocols: ["hysteria2"], nodeProtocols: ["hysteria2"], selected: true }],
    blockedDevices: [{ id: "dev_x", platform: "windows", model: "Work PC", client: "v2rayN/7.1", blockedUnix: BigInt(T - 86_400), fingerprint: "778899" }],
  };
  /** Base UI opens a menu on the press, not on the click. */
  const press = async (el: Element | null | undefined) => {
    expect(el).toBeTruthy();
    await act(async () => {
      for (const type of ["pointerdown", "mousedown"]) el!.dispatchEvent(new MouseEvent(type, { bubbles: true, button: 0 }));
      for (const type of ["pointerup", "mouseup", "click"]) el!.dispatchEvent(new MouseEvent(type, { bubbles: true, button: 0 }));
    });
    await settle();
  };
  const row = (name: string) => [...document.querySelectorAll("li")].find((li) => li.textContent?.startsWith(name))!;
  const menu = (name: string) => press(document.querySelector(`button[aria-label='Actions for ${name}']`));
  const items = () => [...document.querySelectorAll('[role="menuitem"]')].map((i) => i.textContent);
  const item = (label: string) => click([...document.querySelectorAll('[role="menuitem"]')].find((i) => i.textContent === label));
  const dialog = () => [...document.querySelectorAll("[role=dialog]")].at(-1)!;
  const inDialog = (label: string) => click([...dialog().querySelectorAll("button")].find((b) => b.textContent?.trim() === label));

  it("shows a calm row per app on the link with its tile, two servers explained only where they are, the shared place and the keys", async () => {
    tab("devices");
    await mount(1, [], [], many);
    const iphone = row("iPhone 15");
    expect(iphone.textContent).toContain("de1, nl1");
    expect(iphone.textContent).toContain("iOS 18.1 · Happ 3.4.2");
    // the two servers say it themselves; the tooltip (and the status's name) explains what that means
    expect(iphone.querySelector("[aria-label*='The same keys are connected to 2 servers right now']")).not.toBeNull();
    expect(iphone.querySelector(".g")).not.toBeNull(); // the tile of the device, as on the board
    // since when, all-time traffic and the fingerprint wait in the tooltip, named for a screen reader
    expect(iphone.textContent).not.toContain("a1b2c3");
    expect(iphone.textContent).not.toContain("2.4 GB");
    const details = iphone.querySelector("[aria-label^='iOS 18.1']")!.getAttribute("aria-label")!;
    expect(details).toContain("All-time traffic: 2.4 GB");
    expect(details).toContain("Fingerprint a1b2c3: tells two identical phones apart");
    expect(details).toContain("updated just now");
    expect(row("Pixel 8").textContent).toContain("online · de1");
    expect(row("Pixel 8").textContent).not.toContain("servers");
    // the right column says when the nodes last counted a connection; the fetch of the subscription is in its tooltip
    expect(row("MacBook").textContent).toContain("was online 5 min ago");
    expect(row("MacBook").querySelector("[aria-label^='was online 5 min ago']")?.getAttribute("aria-label")).toContain("Subscription refreshed 1 min ago");
    expect(row("Apps without a device ID").textContent).toContain("never online");
    expect(document.querySelectorAll("[aria-label*='The same keys are connected']")).toHaveLength(1);
    expect(row("Apps without a device ID").textContent).toContain("Hiddify 2.5 · share one place");
    expect(row("Router").querySelector(".g")).not.toBeNull(); // a key: the same row
    // the line on top counts the places with the limit, amber when none is free
    const sum = document.querySelector(".up-sum")!;
    expect(sum.textContent).toContain("4 of 3");
    expect(sum.className).toContain("full");
  });

  it("folds the blocked devices and unblocks one from its menu", async () => {
    unblockDevice.mockResolvedValue({ user });
    tab("devices");
    await mount(1, [], [], many);
    expect(text()).toContain("Blocked"); // a card of its own, no fold
    expect(row("Work PC").textContent).toContain("v2rayN 7.1 · blocked");
    await click(button("Unblock"));
    await settle();
    expect(unblockDevice).toHaveBeenCalledWith({ deviceId: "dev_x" });
    expect(text()).toContain("Unblocked. The app gets new keys at its next subscription refresh.");
  });

  it("renames, deletes and blocks from the row menu with the right calls; blocking asks first", async () => {
    tab("devices");
    renameDevice.mockResolvedValue({ device: {} });
    revokeDevice.mockResolvedValue({ user });
    await mount(1, [], [], many);
    await menu("Pixel 8");
    expect(items()).toEqual(["Rename…", "Delete…", "Block…"]);
    expect(text()).toContain("Fingerprint d4e5f6"); // the details, for a touch screen

    await item("Rename…");
    const field = dialog().querySelector("input")!;
    expect(field.value).toBe("Pixel 8");
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(field, "  work phone ");
      field.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await inDialog("Save");
    await settle();
    expect(renameDevice).toHaveBeenCalledWith({ deviceId: "dev_b", label: "work phone" });

    await menu("Pixel 8");
    await item("Delete…");
    expect(dialog().textContent).toContain("Delete “Pixel 8”?");
    await inDialog("Delete");
    await settle();
    expect(revokeDevice).toHaveBeenCalledWith({ deviceId: "dev_b" });

    await menu("Pixel 8");
    await item("Block…");
    expect(dialog().textContent).toContain("Block “Pixel 8”?");
    expect(dialog().textContent).toContain("cannot connect with this device ID again until you unblock it");
    expect(dialog().textContent).toContain("The person’s other devices keep working.");
    expect(revokeDevice).toHaveBeenCalledTimes(1); // nothing before the confirmation
    await inDialog("Block");
    await settle();
    expect(revokeDevice).toHaveBeenLastCalledWith({ deviceId: "dev_b", block: true });
    expect(text()).toContain("Device blocked");
  });

  it("disconnects the shared place from its menu", async () => {
    tab("devices");
    revokeDevice.mockResolvedValue({ user });
    await mount(1, [], [], many);
    await menu("Apps without a device ID");
    expect(items()).toEqual(["Disconnect…"]);
    await item("Disconnect…");
    expect(dialog().textContent).toContain("Disconnect the apps without a device ID?");
    await inDialog("Disconnect");
    await settle();
    expect(revokeDevice).toHaveBeenCalledWith({ deviceId: "dev_s" });
  });

  it("says in the panel's words why a device cannot be blocked", async () => {
    tab("devices");
    revokeDevice.mockRejectedValue(new ConnectError("cannot_block", Code.FailedPrecondition));
    await mount(1, [], [], many);
    await menu("iPhone 15");
    await item("Block…");
    await inDialog("Block");
    await settle();
    expect(text()).toContain("Only the device of an app that reports a device ID can be blocked.");
  });

  it("in the “only count” mode gives a person over the limit one quiet line to the setting instead of the alert", async () => {
    subsMode.v = LinkDeviceLimit.TRACK;
    tab("devices");
    await mount(1, [], [], many);
    expect(text()).toContain("The limit only counts for now: apps over it still connect.");
    expect(anchor("Limit mode")?.dataset.search).toBe(JSON.stringify({ tab: "rules" }));
    expect(button("Raise the limit to 4")).toBeUndefined();
  });

  it("keeps the alert and drops the line when the limit refuses", async () => {
    tab("devices");
    await mount(1, [], [], many);
    expect(text()).not.toContain("The limit only counts for now");
    expect(button("Raise the limit to 4")).toBeDefined();
  });

  it("sets the two speed limits on their own segments, 0 = no limit, and saves them with one click", async () => {
    updateUser.mockResolvedValue({ user });
    tab("access");
    await mount(1, [], [], { ...detail, user: { ...user, speedLimitBps: 20_000_000n } });
    expect(text()).toContain("Speed per person");
    expect(text()).toContain("Speed per device");
    const radio = (group: string, label: string) => [...document.querySelectorAll(`[aria-label='${group}'] [role=radio]`)].find((r) => r.textContent === label)!;
    expect(radio("Speed per person", "20").getAttribute("aria-checked")).toBe("true");
    await click(radio("Speed per device", "20"));
    expect(text()).toContain("Changes not saved");
    expect(updateUser).not.toHaveBeenCalled(); // nothing goes out before Save
    await click(button("Save"));
    await settle();
    expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", deviceSpeedLimitBps: 20_000_000n });
  });

  it("takes a quota that is none of the ready ones through its own field", async () => {
    updateUser.mockResolvedValue({ user });
    tab("access");
    await mount(1, [], [], { ...many, user: { ...many.user, quotaBytes: 120_000_000_000n } });
    const field = document.querySelector<HTMLInputElement>("input[aria-label='Quota, GB']")!;
    expect(field.value).toBe("120");
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(field, "150");
      field.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await click(button("Save"));
    await settle();
    expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", quotaBytes: 150_000_000_000n });
  });

  it("undoes an unsaved change, and a limit below the places in use says nobody is cut off", async () => {
    tab("access");
    await mount(1, [], [], { ...many, user: { ...many.user, devicesUsed: 3, deviceLimit: 5 } });
    for (let i = 0; i < 3; i++) await click(document.querySelector("[aria-label='Decrease Devices']"));
    expect(text()).toContain("extra devices stay connected, but new ones won’t connect");
    await click(button("Undo"));
    expect(updateUser).not.toHaveBeenCalled();
    expect(text()).not.toContain("Changes not saved");
  });
});

describe("the quota period on the user card", () => {
  const pick = (sel: HTMLSelectElement, value: QuotaReset) =>
    act(async () => {
      sel.value = String(value);
      sel.dispatchEvent(new Event("change", { bubbles: true }));
    });
  const select = () => document.querySelector<HTMLSelectElement>("select[aria-label='Resets']")!;
  const labels = () => [...select().options].map((o) => o.textContent);

  it("says when the quota starts again and changes the period with one pick", async () => {
    tab("access");
    updateUser.mockResolvedValue({ user });
    const next = Date.UTC(2027, 0, 4) / 1000; // a Monday, 00:00 UTC
    await mount(1, [], [], { ...detail, user: { ...user, quotaBytes: 100_000_000_000n, quotaReset: QuotaReset.WEEK, nextResetUnix: BigInt(next) } });
    expect(text()).toContain("Weekly");
    expect(labels()).toEqual(["Daily", "Weekly", "Monthly", "Never"]);
    expect(select().value).toBe(String(QuotaReset.WEEK));
    await pick(select(), QuotaReset.DAY);
    await click(button("Save"));
    await settle();
    expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", quotaReset: QuotaReset.DAY });
  });

  it("keeps a 30-day period it was given, and names no next reset when there is none", async () => {
    tab("access");
    await mount(1, [], [], { ...detail, user: { ...user, quotaReset: QuotaReset.ROLLING_MONTH, nextResetUnix: 1_900_000_000n } });
    expect(labels()).toEqual(["Daily", "Weekly", "Monthly", "Every 30 days", "Never"]);
    expect(select().value).toBe(String(QuotaReset.ROLLING_MONTH));
    act(() => root?.unmount());
    host?.remove();
    tab("overview");
    await mount(1, [], [], { ...detail, user: { ...user, quotaReset: QuotaReset.NONE, nextResetUnix: 0n } });
    expect(text()).toContain("no reset");
    expect(text()).not.toContain("resets ");
    expect(updateUser).not.toHaveBeenCalled();
  });
});

describe("deleting the user from the card", () => {
  const dialog = () => [...document.querySelectorAll("[role=dialog]")].at(-1)!;
  async function confirmDelete() {
    await click(button("Delete"));
    const field = dialog().querySelector("input")!;
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(field, "alice");
      field.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await click([...dialog().querySelectorAll("button")].find((b) => b.textContent?.trim() === "Delete"));
    await settle();
  }

  it("asks for the sign-in check, and a check turned down deletes nobody and shows no error", async () => {
    tab("settings");
    stepUp.cancel = true;
    deleteUsers.mockResolvedValue({});
    await mount();
    await confirmDelete();
    expect(deleteUsers).not.toHaveBeenCalled();
    expect(text()).not.toContain("alice deleted");
  });

  it("deletes the user once the check passes", async () => {
    tab("settings");
    deleteUsers.mockResolvedValue({});
    await mount();
    await confirmDelete();
    expect(deleteUsers).toHaveBeenCalledWith({ userIds: ["usr_1"] });
    expect(text()).toContain("alice is deleted"); // the board's card: the link and the keys are gone, the way back
  });
});

describe("the tabs and the head of the page", () => {
  const link = { url: "https://sub.example.com/s/alice-7f3k9q", pagePassword: "lake-2718-moss" };
  const tabs = () => [...document.querySelectorAll("[role=tab]")].map((t) => t.textContent);

  it("has five tabs, the Devices one with the places taken, and puts the chosen one in the address (the Overview has none)", async () => {
    await mount();
    expect(tabs()).toEqual(["Overview", "Devices2", "Access and limits", "Logs", "Notifications", "Settings"]);
    expect(document.querySelector("[role=tab][aria-selected=true]")?.textContent).toBe("Overview");
    await click([...document.querySelectorAll("[role=tab]")].find((t) => t.textContent === "Logs"));
    expect(navigate).toHaveBeenCalledWith(expect.objectContaining({ to: "/users/$id", params: { id: "usr_1" }, search: { tab: "logs" }, replace: true }));
    act(() => root?.unmount());
    host?.remove();
    tab("devices");
    await mount();
    await click([...document.querySelectorAll("[role=tab]")].find((t) => t.textContent === "Overview"));
    expect(navigate).toHaveBeenLastCalledWith(expect.objectContaining({ search: {} }));
  });

  it("opens the tab the address names, and leads the old #client-logs link to the Logs tab", async () => {
    tab("settings");
    await mount();
    expect(document.querySelector("[role=tab][aria-selected=true]")?.textContent).toBe("Settings");
    act(() => root?.unmount());
    host?.remove();
    route.search = {};
    window.location.hash = "#client-logs";
    await mount();
    window.location.hash = "";
    expect(document.querySelector("[role=tab][aria-selected=true]")?.textContent).toBe("Logs");
    expect(navigate).toHaveBeenCalledWith(expect.objectContaining({ search: { tab: "logs" }, hash: "client-logs" }));
  });

  it("calls the keys WireGuard on the Overview when that is all the group has", async () => {
    const wgOnly = { ...detail, devices: [], profiles: [detail.profiles[0], { id: "p_wg", name: "WG home", protocol: "awg", awgVersion: "wg", formats: [] }], nodeTraffic: [{ nodeId: "nod_1", nodeName: "de1", countryCode: "DE", protocol: "wg", bytes: 5_000_000n, deviceCount: 1 }] };
    await mount(1, [], [], wgOnly);
    const page = document.querySelector("[role=tabpanel]")!.textContent!;
    expect(page).toContain("WireGuard");
    expect(page).not.toMatch(/Amnezia|AWG/);
  });

  it("opens the Devices tab for ?tab=devices", async () => {
    tab("devices");
    await mount();
    expect(document.querySelector("[role=tab][aria-selected=true]")?.textContent).toBe("Devices2");
  });

  it("opens Add device on the Devices tab for ?add=device", async () => {
    route.search = { add: "device" };
    await mount();
    expect(document.querySelector("[role=tab][aria-selected=true]")?.textContent).toBe("Devices2");
    expect(document.querySelector("[role=dialog]")?.textContent).toContain("Add a device");
  });

  it("says why a person is stopped in a banner with what puts it right: disabled, expired, over the quota, never connected", async () => {
    await mount(1, [], [], { ...detail, user: { ...user, status: UserStatus.DISABLED } });
    expect(text()).toContain("Disabled by you");
    setUsersEnabled.mockResolvedValue({ users: [] });
    await click([...document.querySelectorAll(".up-ban button")].find((b) => b.textContent === "Enable"));
    expect(setUsersEnabled).toHaveBeenCalledWith({ userIds: ["usr_1"], enabled: true });
    act(() => root?.unmount());
    host?.remove();
    extendUsers.mockResolvedValue({ users: [] });
    await mount(1, [], [], { ...detail, user: { ...user, status: UserStatus.EXPIRED, expiresUnix: BigInt(Math.floor(Date.now() / 1000) - 3 * 86_400) } });
    expect(document.querySelector(".up-ban")?.textContent).toContain("The term ended 3 days ago");
    await click([...document.querySelectorAll(".up-ban button")].find((b) => b.textContent === "Extend 30 days"));
    expect(extendUsers).toHaveBeenCalledWith({ userIds: ["usr_1"], days: 30 });
    act(() => root?.unmount());
    host?.remove();
    await mount(1, [], [], { ...detail, user: { ...user, status: UserStatus.LIMITED, usedBytes: 104_000_000_000n, quotaBytes: 100_000_000_000n } });
    expect(document.querySelector(".up-ban")?.textContent).toContain("Quota used up");
    resetUserTraffic.mockResolvedValue({});
    await click([...document.querySelectorAll(".up-ban button")].find((b) => b.textContent === "Reset"));
    expect(resetUserTraffic).not.toHaveBeenCalled(); // asks first
    await click([...document.querySelectorAll("[role=dialog] button")].find((b) => b.textContent === "Reset"));
    await settle();
    expect(resetUserTraffic).toHaveBeenCalledWith({ userIds: ["usr_1"] });
    act(() => root?.unmount());
    host?.remove();
    await mount(1, [], [], { ...detail, devices: [], user: { ...user, devicesUsed: 0 } });
    expect(document.querySelector(".up-ban")?.textContent).toContain("Never connected");
  });

  it("shows no write button to an observer: no quick actions, no banner action", async () => {
    await mount(3, [], [], { ...detail, user: { ...user, status: UserStatus.DISABLED } });
    expect(button("Disable")).toBeUndefined();
    expect(button("Enable")).toBeUndefined();
    expect(document.querySelector(".up-ban button")).toBeNull();
    expect(document.querySelector(".up-ban")).not.toBeNull(); // the reason is still said
  });

  it("extends by 30 from the head, and by 90 or for ever from the Access tab", async () => {
    extendUsers.mockResolvedValue({ users: [] });
    updateUser.mockResolvedValue({ user });
    await mount(1, [], [], { ...detail, user: { ...user, expiresUnix: BigInt(Math.floor(Date.now() / 1000) + 10 * 86_400) } });
    await click(button("Extend 30 days"));
    expect(extendUsers).toHaveBeenCalledWith({ userIds: ["usr_1"], days: 30 });
    act(() => root?.unmount());
    host?.remove();
    tab("access");
    await mount(1, [], [], { ...detail, user: { ...user, expiresUnix: BigInt(Math.floor(Date.now() / 1000) + 10 * 86_400) } });
    await click(button("+90 days"));
    expect(extendUsers).toHaveBeenLastCalledWith({ userIds: ["usr_1"], days: 90 });
    await click(button("Never"));
    await settle();
    expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", expiresUnix: 0n });
  });

  describe("the link through a mirror", () => {
    const runs = { reportedUnix: 5, error: "", certPublic: true, certError: "", lastSyncUnix: 5, synced: true };
    const mirror = (n: number, status: object = {}, more: object = {}) => ({
      nodeId: `nod_m${n}`, nodeName: `m${n}`, name: `m${n}.example.net`, url: `https://m${n}.example.net/k7q2/`, nodeOnline: true, agentSupported: true, status: { ...runs, ...status }, ...more,
    });
    const token = "alice-7f3k9q";
    const open = async (mirrors: object[], role = 1, url = `https://sub.example.com/k7q2/${token}`) => { // the path is the panel's, the same at a mirror
      getSubscriptionLink.mockResolvedValue({ url, pagePassword: "" });
      listSubscriptionMirrors.mockReturnValue({ mirrors, max: 8 });
      await mount(role);
    };
    const codes = () => [...document.querySelectorAll(".up-code code")].map((c) => c.textContent);

    it("is the mirror's address and the person's token, and is copied whole", async () => {
      const write = vi.fn().mockResolvedValue(undefined);
      Object.defineProperty(navigator, "clipboard", { value: { writeText: write }, configurable: true });
      await open([mirror(1)]);
      expect(codes()).toEqual([`https://sub.example.com/k7q2/${token}`, `https://m1.example.net/k7q2/${token}`]);
      expect(text()).toContain("Link through the mirror");
      expect(document.querySelector(".up-mr [role=radio]")).toBeNull(); // one mirror: nothing to choose
      await click(document.querySelector(".up-mr .up-code button"));
      expect(write).toHaveBeenCalledWith(`https://m1.example.net/k7q2/${token}`);
    });

    it("offers a choice of the mirrors that run and leaves out the others", async () => {
      await open([mirror(1, { error: "front_down" }), mirror(2), mirror(3, { certPublic: false }), mirror(4), mirror(5, {}, { nodeOnline: false }), mirror(6, {}, { url: "" })]);
      const chips = [...document.querySelectorAll(".up-mr [role=radio]")];
      expect(chips.map((c) => c.textContent)).toEqual(["m2.example.net", "m4.example.net"]);
      expect(codes()[1]).toBe(`https://m2.example.net/k7q2/${token}`);
      await click(chips[1]);
      expect(codes()[1]).toBe(`https://m4.example.net/k7q2/${token}`);
    });

    it("keeps the choice when the list is read again, and falls on one that runs when the chosen one is gone", async () => {
      const poll = async (mirrors: object[]) => {
        listSubscriptionMirrors.mockReturnValue({ mirrors, max: 8 });
        await act(async () => void (await client.invalidateQueries({ queryKey: ["submirrors"] })));
        await settle();
      };
      await open([mirror(1), mirror(2)]);
      await click(document.querySelectorAll(".up-mr [role=radio]")[1]);
      await poll([mirror(3), mirror(1), mirror(2)]);
      expect(codes()[1]).toBe(`https://m2.example.net/k7q2/${token}`);
      await poll([mirror(3), mirror(1), mirror(2, { error: "front_down" })]);
      expect(codes()[1]).toBe(`https://m3.example.net/k7q2/${token}`);
      await poll([mirror(1), mirror(2)]);
      expect(codes()[1]).toBe(`https://m2.example.net/k7q2/${token}`); // it runs again
      await poll([]);
      expect(document.querySelector(".up-mr")).toBeNull();
    });

    it("has the new token as soon as the link is replaced in the send window", async () => {
      await open([mirror(1)]);
      await click(document.querySelector("[aria-label='Subscription link']"));
      await settle();
      let late: (v: object) => void = () => {};
      getSubscriptionLink.mockReturnValueOnce(new Promise((r) => (late = r))); // read again before the change, answered after it
      act(() => void client.invalidateQueries({ queryKey: ["users", "link"] }));
      getSubscriptionLink.mockResolvedValue({ url: "https://sub.example.com/k7q2/new-1", pagePassword: "fern-4409" });
      await click(button("New link"));
      await click(button("Replace"));
      await settle();
      late({ url: `https://sub.example.com/k7q2/${token}`, pagePassword: "old-1" });
      await settle();
      expect(codes().slice(0, 2)).toEqual(["https://sub.example.com/k7q2/new-1", "https://m1.example.net/k7q2/new-1"]);
      expect(client.getQueryData(["users", "link", "usr_1"])).toMatchObject({ password: "fern-4409" });
    });

    it("waits for the person's link: no address without a token", async () => {
      getSubscriptionLink.mockReturnValue(new Promise(() => {}));
      listSubscriptionMirrors.mockReturnValue({ mirrors: [mirror(1)], max: 8 });
      await mount();
      expect(document.querySelector(".up-mr")).toBeNull();
    });

    it.each(["https://sub.example.com", "https://host.example.com/deep/path", "https://panel.example.com/k7q2vx9m"])("takes the token of a link under %s", async (base) => {
      await open([mirror(1)], 1, `${base}/${token}`);
      expect(codes()[1]).toBe(`https://m1.example.net/k7q2/${token}`);
    });

    it("is not there when no mirror runs, and nobody but the owner asks for the mirrors", async () => {
      await open([mirror(1, { synced: false })]);
      expect(document.querySelector(".up-mr")).toBeNull();
      act(() => root?.unmount());
      host?.remove();
      listSubscriptionMirrors.mockClear();
      await open([mirror(1)], 2);
      expect(codes()).toEqual([`https://sub.example.com/k7q2/${token}`]); // a helper sees the usual link
      expect(document.querySelector(".up-mr")).toBeNull();
      expect(listSubscriptionMirrors).not.toHaveBeenCalled();
    });
  });

  /** The menu of the password block (of the card, or of the window with `host`), and its item: only the question comes of it. */
  const pwMenu = async (label: string, host = "") => {
    await click(document.querySelector(`${host}[data-pw] [aria-label='Password actions']`));
    await click([...document.querySelectorAll("[role=menuitem]")].find((i) => i.textContent === label));
    await settle();
  };

  it("shows the link and its password on the Overview, copies the link, and changes the password only after the question in the block", async () => {
    getSubscriptionLink.mockResolvedValue(link);
    updateUser.mockResolvedValue({ user });
    const write = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", { value: { writeText: write }, configurable: true });
    await mount();
    expect(document.querySelector(".up-code code")?.textContent).toBe(link.url);
    expect(document.querySelector("[data-pw] [aria-label='Password hidden']")).not.toBeNull();
    expect(text()).not.toContain(link.pagePassword);
    await click(document.querySelector("[data-pw] [aria-label='Show']"));
    expect(text()).toContain(link.pagePassword);
    await click(document.querySelector(".up-code button"));
    expect(write).toHaveBeenCalledWith(link.url);

    getSubscriptionLink.mockResolvedValue({ url: link.url, pagePassword: "fern-4409-dune" });
    await pwMenu("Change password");
    expect(document.querySelector("[role=alertdialog]")?.textContent).toContain("Change the page password?");
    expect(updateUser).not.toHaveBeenCalled(); // nothing before the question
    await click([...document.querySelectorAll("[role=alertdialog] button")].find((b) => b.textContent === "Change"));
    await settle();
    expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", pagePasswordAction: PagePasswordAction.CHANGE });
    expect(getSubscriptionLink).not.toHaveBeenCalledWith({ userId: "usr_1", rotate: true }); // the link stays
    expect(document.querySelector(".up-code code")?.textContent).toBe(link.url);
    expect(text()).toContain("fern-4409-dune");
    expect(text()).toContain("A new password. The old one no longer works");
  });

  it("without the link says why, copies nothing and does not say that the passwords are off", async () => {
    getSubscriptionLink.mockRejectedValue(new Error("boom"));
    const write = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", { value: { writeText: write }, configurable: true });
    await mount();
    await settle();
    expect(document.querySelector("[data-pw]")?.getAttribute("data-pw")).toBe("loading");
    await click(document.querySelector(".up-code button"));
    expect(write).not.toHaveBeenCalled();
  });

  it("removes the password after the question, and brings it back as a new one", async () => {
    getSubscriptionLink.mockResolvedValue(link);
    updateUser.mockResolvedValue({ user: { ...user, pageOpen: true } });
    await mount();
    await pwMenu("Remove password");
    expect(document.querySelector("[role=alertdialog]")?.textContent).toContain("Remove the page password?");
    getSubscriptionLink.mockResolvedValue({ url: link.url, pagePassword: "" });
    await click([...document.querySelectorAll("[role=alertdialog] button")].find((b) => b.textContent === "Remove"));
    await settle();
    expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", pagePasswordAction: PagePasswordAction.REMOVE });
    expect(text()).toContain("not set, anyone with the link can open the page");
    expect(document.querySelector("[data-pw] [aria-label='Show'], [data-pw] [aria-label='Password actions']")).toBeNull();

    updateUser.mockResolvedValue({ user: { ...user, pageOpen: false } });
    getSubscriptionLink.mockResolvedValue({ url: link.url, pagePassword: "back-7788-oak" });
    await click(button("Bring the password back"));
    await settle();
    expect(updateUser).toHaveBeenLastCalledWith({ userId: "usr_1", pagePasswordAction: PagePasswordAction.RESTORE });
    expect(text()).toContain("back-7788-oak");
    expect(text()).toContain("The password is back, and it is a new one. The old one no longer works");
  });

  // the card behind and the send window over it change the same link
  const inWindow = (label: string) => [...document.querySelectorAll("[data-shot=link-modal] button")].find((b) => (b.getAttribute("aria-label") ?? b.textContent?.trim()) === label);
  const yes = (host: string, label: string) => [...document.querySelectorAll(`${host} [role=alertdialog] button`)].find((b) => b.textContent?.trim() === label);
  const card = () => [...document.querySelectorAll("[data-pw]")].find((b) => !b.closest("[data-shot=link-modal]"))!;

  it("a question left open on the card and answered while the window replaces the link waits for the new link", async () => {
    getSubscriptionLink.mockResolvedValue(link);
    updateUser.mockResolvedValue({ user });
    await mount();
    await pwMenu("Change password"); // asked, not answered
    await click(document.querySelector(".up-code button:last-of-type"));
    await settle();
    let answer: (v: unknown) => void = () => {};
    getSubscriptionLink.mockReturnValueOnce(new Promise((r) => (answer = r)));
    await click(inWindow("New link"));
    await click(yes("[data-shot=link-modal]", "Replace"));
    await click(inWindow("Close"));
    await settle();
    await click([...card().querySelectorAll("[role=alertdialog] button")].find((b) => b.textContent?.trim() === "Change"));
    await settle();
    expect(updateUser).not.toHaveBeenCalled();
    getSubscriptionLink.mockResolvedValue({ url: `${link.url}2`, pagePassword: "last-0009" });
    await act(async () => answer({ url: `${link.url}2`, pagePassword: "mid-0008" }));
    await settle();
    expect(updateUser).toHaveBeenCalledTimes(1);
    expect(document.querySelector(".up-code code")?.textContent).toBe(`${link.url}2`);
    expect(card().textContent).toContain("last-0009");
  });

  it("a window opened while the password is being removed does not take that for the setting switched off", async () => {
    getSubscriptionLink.mockResolvedValue(link);
    await mount();
    let answer: (v: unknown) => void = () => {};
    updateUser.mockReturnValueOnce(new Promise((r) => (answer = r)));
    await pwMenu("Remove password");
    await click(yes("", "Remove"));
    await click(document.querySelector(".up-code button:last-of-type"));
    await settle();
    getSubscriptionLink.mockResolvedValue({ url: link.url, pagePassword: "" });
    await act(async () => answer({ user: { ...user, pageOpen: true } }));
    await settle();
    expect(document.querySelector("[data-shot=link-modal] [data-pw]")?.getAttribute("data-pw")).toBe("removed");
  });

  it("a password removed by someone else does not stay on the card", async () => {
    getSubscriptionLink.mockResolvedValue(link);
    await mount();
    expect(card().getAttribute("data-pw")).toBe("set");
    getSubscriptionLink.mockResolvedValue({ url: link.url, pagePassword: "" });
    getUser.mockResolvedValue({ ...detail, user: { ...user, pageOpen: true } });
    await act(async () => void (await client.invalidateQueries({ predicate: (q) => q.queryKey[1] !== "link" })));
    await settle();
    expect(card().getAttribute("data-pw")).toBe("removed");
  });

  it("the card says the setting is off when the panel says so, though the password of this person was removed too", async () => {
    getSubscriptionLink.mockResolvedValue({ url: link.url, pagePassword: "", pagePasswordState: PagePasswordState.OFF });
    await mount(1, [], [], { ...detail, user: { ...user, pageOpen: true } });
    expect(card().getAttribute("data-pw")).toBe("off");
  });

  it("says on the card that the link may have changed when a replacement failed and it cannot be read", async () => {
    getSubscriptionLink.mockResolvedValue(link);
    await mount();
    await click(document.querySelector(".up-code button:last-of-type"));
    await settle();
    getSubscriptionLink.mockRejectedValue(new Error("boom"));
    await click(inWindow("New link"));
    await click(yes("[data-shot=link-modal]", "Replace"));
    await settle();
    expect(document.querySelector("small.up-crit")?.textContent).toBe("The link may have changed. Do not send the old one for now");
  });

  it("a password someone else removed is off the card also when the link cannot be read again", async () => {
    getSubscriptionLink.mockResolvedValue(link);
    await mount();
    expect(card().getAttribute("data-pw")).toBe("set");
    getSubscriptionLink.mockRejectedValue(new Error("boom"));
    getUser.mockResolvedValue({ ...detail, user: { ...user, pageOpen: true } });
    await act(async () => void (await client.invalidateQueries({ predicate: (q) => q.queryKey[1] !== "link" })));
    await settle();
    expect(card().getAttribute("data-pw")).toBe("loading");
    expect(document.querySelector(".up-code code")?.textContent).not.toContain(link.url);
  });

  it("a link that could not be read is read again when the person's password turns", async () => {
    getSubscriptionLink.mockRejectedValue(new Error("boom"));
    await mount(1, undefined, undefined, { ...detail, user: { ...user, pageOpen: false } });
    expect(card().getAttribute("data-pw")).toBe("loading");
    getSubscriptionLink.mockResolvedValue({ url: link.url, pagePassword: "" });
    getUser.mockResolvedValue({ ...detail, user: { ...user, pageOpen: true } });
    await act(async () => void (await client.invalidateQueries({ predicate: (q) => q.queryKey[1] !== "link" })));
    await settle();
    expect(card().getAttribute("data-pw")).toBe("removed");
  });

  it("a password brought back by someone else is on the card, also after it was removed here", async () => {
    getSubscriptionLink.mockResolvedValue(link);
    await mount(1, undefined, undefined, { ...detail, user: { ...user, pageOpen: false } });
    const openIs = async (pageOpen: boolean) => {
      getUser.mockResolvedValue({ ...detail, user: { ...user, pageOpen } });
      await act(async () => void (await client.invalidateQueries({ predicate: (q) => q.queryKey[1] !== "link" })));
      await settle();
    };
    updateUser.mockResolvedValue({ user: { ...user, pageOpen: true } });
    getSubscriptionLink.mockResolvedValue({ url: link.url, pagePassword: "" });
    await pwMenu("Remove password");
    await click(yes("", "Remove"));
    await settle();
    const own = getSubscriptionLink.mock.calls.length;
    await openIs(true); // the row says what was done here: nothing to take off or read
    expect(getSubscriptionLink.mock.calls.length).toBe(own);
    expect(card().getAttribute("data-pw")).toBe("removed");
    getSubscriptionLink.mockResolvedValue({ url: link.url, pagePassword: "back-7788-oak" });
    await openIs(false);
    expect(card().getAttribute("data-pw")).toBe("set");
    const read = getSubscriptionLink.mock.calls.length;
    await openIs(false); // the next readings of the person leave the link alone
    expect(getSubscriptionLink.mock.calls.length).toBe(read);
  });

  it("reads the person again when the change of the password failed: it may have been made", async () => {
    getSubscriptionLink.mockResolvedValue(link);
    updateUser.mockRejectedValue(new Error("boom"));
    await mount();
    const read = getUser.mock.calls.length;
    await pwMenu("Change password");
    await click(yes("", "Change"));
    await settle();
    expect(getUser.mock.calls.length).toBeGreaterThan(read);
  });

  it("the card follows a password removed in the window after it was brought back on the card", async () => {
    const off = { url: link.url, pagePassword: "" };
    getSubscriptionLink.mockResolvedValue(off);
    updateUser.mockResolvedValue({ user });
    await mount(1, undefined, undefined, { ...detail, user: { ...user, pageOpen: true } });
    getSubscriptionLink.mockResolvedValue({ ...off, pagePassword: "back-7788-oak" });
    await click(button("Bring the password back"));
    await settle();
    expect(card().textContent).toContain("back-7788-oak");
    await click(document.querySelector(".up-code button:last-of-type"));
    await settle();
    getSubscriptionLink.mockResolvedValue(off);
    await pwMenu("Remove password", "[data-shot=link-modal] ");
    await click(yes("[data-shot=link-modal]", "Remove"));
    await settle();
    await click(inWindow("Close"));
    await settle();
    expect(card().getAttribute("data-pw")).toBe("removed");
    expect(text()).not.toContain("back-7788-oak");
  });

  it("a person whose password was removed starts as such, and an instance that asks for none says so", async () => {
    getSubscriptionLink.mockResolvedValue({ url: link.url, pagePassword: "" });
    await mount(1, undefined, undefined, { ...detail, user: { ...user, pageOpen: true } });
    expect(text()).toContain("not set, anyone with the link can open the page");
    expect(button("Bring the password back")).toBeDefined();
    act(() => root?.unmount());
    host?.remove();
    await mount();
    expect(text()).toContain("Page passwords are switched off for everyone");
    expect(button("Bring the password back")).toBeUndefined();
  });

  it("does not ask the panel for the link of an observer, and says who sees it", async () => {
    await mount(3);
    expect(text()).toContain("The link is visible to the owner and helpers");
    expect(document.querySelector(".up-code")).toBeNull();
  });

  it("makes a new group from the list as a copy of this one, and moves the person into it without the question", async () => {
    createGroup.mockResolvedValue({ group: { id: "grp_new", name: "colleagues" } });
    updateUser.mockResolvedValue({ user });
    tab("access");
    await mount();
    await click(document.querySelector(".up-gsel"));
    await click(document.querySelector(".up-gnew"));
    const field = document.querySelector<HTMLInputElement>(".up-gnf input")!;
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(field, "colleagues");
      field.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await click(button("Create and move"));
    await settle();
    expect(createGroup).toHaveBeenCalledWith(expect.objectContaining({ name: "colleagues", profileIds: ["p_hy", "p_awg"], dnsPresetId: "", color: "" }));
    expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", groupId: "grp_new" });
  });

  it("refuses a name a group already has, in the form", async () => {
    tab("access");
    await mount();
    await click(document.querySelector(".up-gsel"));
    await click(document.querySelector(".up-gnew"));
    const field = document.querySelector<HTMLInputElement>(".up-gnf input")!;
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(field, "Friends");
      field.dispatchEvent(new Event("input", { bubbles: true }));
    });
    expect(document.querySelector(".up-gnf")?.textContent).toContain("Such a group already exists");
    expect(button("Create and move")?.hasAttribute("data-disabled") || (button("Create and move") as HTMLButtonElement).disabled).toBe(true);
  });

  it("asks the key's switch of the nodes: one by one, or all at once, one call each", async () => {
    updateUser.mockResolvedValue({ user });
    tab("access");
    await mount(1, [], [], { ...detail, user: { ...user, nodes: { all: false, nodeIds: ["nod_1"] } } });
    expect(document.querySelector("[aria-label=de1][role=checkbox]")?.getAttribute("aria-checked")).toBe("true");
    await click(document.querySelector("[aria-label=de1][role=checkbox]"));
    await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
    expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", nodes: { all: false, nodeIds: [] } });
  });
});

describe("a page open for a while, and a second press", () => {
  const person = (over: object) => ({ ...detail, user: { ...user, ...over } });
  const readAgain = async () => {
    await act(async () => void (await client.invalidateQueries({ queryKey: ["users"] })));
    await settle();
  };
  const limits = () => document.querySelector('[data-testid="limits"]')!;

  it("saving one limit does not send back another that was changed elsewhere", async () => {
    updateUser.mockResolvedValue({ user });
    tab("access");
    await mount(1, [], [], person({ quotaBytes: 100_000_000_000n, deviceLimit: 5 }));
    await click(limits().querySelector(".up-step button:last-child"));
    getUser.mockResolvedValue(person({ quotaBytes: 300_000_000_000n, deviceLimit: 5 }));
    await readAgain();
    await click(button("Save"));
    expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", deviceLimit: 6 });
  });

  it("the app switches wait while one of them is being saved", async () => {
    let done: (v: unknown) => void = () => {};
    updateUser.mockImplementation(() => new Promise((r) => (done = r)));
    tab("access");
    await mount();
    const sw = (label: string) => document.querySelector(`[role=switch][aria-label="${label}"]`);
    await click(sw("AmneziaVPN and WireGuard keys"));
    await click(sw("Telegram Proxy"));
    expect(updateUser).toHaveBeenCalledTimes(1);
    await act(async () => done({ user }));
    await settle();
    await click(sw("Telegram Proxy"));
    expect(updateUser).toHaveBeenCalledTimes(2);
  });

  it("a double press of +30 days extends once", async () => {
    let done: (v: unknown) => void = () => {};
    extendUsers.mockImplementation(() => new Promise((r) => (done = r)));
    await mount(1, [], [], person({ expiresUnix: BigInt(NOW + 86_400) }));
    const b = document.querySelector(".up-ha button");
    await click(b);
    await click(b);
    expect(extendUsers).toHaveBeenCalledTimes(1);
    await act(async () => done({ users: [] }));
    await settle();
    await click(b);
    expect(extendUsers).toHaveBeenCalledTimes(2);
  });

  it("a speed limit below 1 Mbit/s does not read as no limit", async () => {
    tab("access");
    await mount(1, [], [], person({ speedLimitBps: 300_000n }));
    expect(limits().querySelector<HTMLInputElement>("input[type=number]")?.value).toBe("0.3");
  });

  it("a half-typed or emptied speed field does not lift the limit", async () => {
    updateUser.mockResolvedValue({ user });
    tab("access");
    await mount(1, [], [], person({ speedLimitBps: 300_000n }));
    const field = () => limits().querySelector<HTMLInputElement>("input[type=number]")!;
    const type = (value: string) =>
      act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(field(), value);
        field().dispatchEvent(new Event("input", { bubbles: true }));
      });
    await type("");
    await type("0.0001");
    expect(button("Save")!.disabled).toBe(true);
    // "0.5" key by key: the browser reports "0." as an empty value
    await type("0");
    await type("");
    await type("0.5");
    expect(field().value).toBe("0.5");
    await click(button("Save"));
    expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", speedLimitBps: 500_000n });
  });

  it("after a person is deleted, another one opens in the same page", async () => {
    deleteUsers.mockResolvedValue({});
    tab("settings");
    await mount();
    await click(document.querySelector("button.up-del"));
    const box = document.querySelector<HTMLInputElement>('[role="dialog"] input')!;
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(box, "alice");
      box.dispatchEvent(new Event("input", { bubbles: true }));
    });
    await click([...document.querySelectorAll('[role="dialog"] button')].at(-1));
    await settle();
    expect(document.querySelector(".up-gone")).toBeTruthy();
    at.id = "usr_2";
    getUser.mockResolvedValue(person({ id: "usr_2", name: "bob" }));
    await act(async () => root!.render(<QueryClientProvider client={client}><ToastProvider><UserScreen /></ToastProvider></QueryClientProvider>));
    await settle();
    expect(document.querySelector(".up-gone")).toBeNull();
    expect(document.querySelector("h1")?.textContent).toBe("bob");
  });
});

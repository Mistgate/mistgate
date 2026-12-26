import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { AddNodeProvider } from "@/components/add-node";
import { ToastProvider } from "@/components/ui/toast";
import { ProtocolTag } from "@/components/ui/protocol-tag";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { App, InboundState, NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import { dictionaries, langs, setLang } from "@/i18n";
import { PK } from "./pf-bits";
import { askNode as askPut } from "./put-check";
import { askNode as askNew } from "./wizard-check";
import { dnstunnel, hy2, vless } from "./schema.fixtures";
import { validateNewProfileSearch } from "./search";
import { ProfileNewScreen } from "./wizard";
import { glyphs, taskGroups, tasks } from "./wizard-model";

// The new-profile wizard: Task, Settings, Nodes, People, Done. What it calls is what the old form called (CreateProfile, the groups'
// own calls, CreateInbound per node); what it asks before the click is CreateInbound with validate_only and no profile yet.

const createProfile = vi.fn();
const createInbound = vi.fn();
const updateGroup = vi.fn();
const updateInbound = vi.fn();
const restartInbounds = vi.fn();
const createGroup = vi.fn();
const getProfile = vi.fn();
const listUsers = vi.fn();
let role = Role.OWNER;
let adminId = "adm_1"; // "" = the session is over
let nodeList: unknown[] = [];
let groupList: unknown[] = [];
let previewErrors: unknown[] = [];

const awgSchema = JSON.stringify({ type: "object", properties: { version: { type: "string", enum: ["3.1", "2.0"], title: "Protocol version", "x-group": "basics", "x-order": 10 }, port: { type: "integer", title: "UDP port", "x-group": "basics", "x-order": 20 } } });
const generateObfuscation = vi.fn();
const mtSchema = JSON.stringify({ type: "object", properties: { port: { type: "integer", title: "TCP port", "x-group": "basics", "x-order": 10 } } });
// Mist as the panel sends it (internal/panel/protocols/mist): experimental, no link app, a dedicated TCP port (9443) and the certificate name; the panel of this
// test has it only where a test asks for it (a Cloudflare panel has none)
const mistSchema = JSON.stringify({ type: "object", properties: { port: { type: "integer", title: "Dedicated TCP port", "x-group": "basics", "x-order": 10 }, sni: { type: "string", title: "Certificate name", "x-group": "basics", "x-order": 20 } } });
let withMist = false;
let profileList: Record<string, unknown>[] = [];
let previewWarnings: Record<string, unknown>[] = [];
let withCustom = false; // a protocol this wizard has no task for
let onlyProtocols: string[] | null = null;
vi.mock("@/lib/api", async (orig) => ({
  ...(await orig<object>()),
  profiles: {
    listProtocols: () =>
      Promise.resolve({
        protocols: [
          { id: "awg", displayName: "AmneziaWG", settingsSchemaJson: awgSchema, defaultSettingsJson: JSON.stringify({ version: "3.1", port: 47213, mtu: 1280, subnet4: "10.66.0.0/22", subnet6: "fd00::/64", obfuscation: { preset: "dns", per_device_signature: true, s1: 10 } }), apps: [App.AMNEZIA] },
          { id: "mtproto", displayName: "MTProto", settingsSchemaJson: mtSchema, defaultSettingsJson: JSON.stringify({ port: 443 }), apps: [App.TELEGRAM] },
          { id: "hysteria2", displayName: "Hysteria2", settingsSchemaJson: hy2, defaultSettingsJson: JSON.stringify({ port: 443, tls_mode: "acme_domain", obfs: { type: "salamander", password: "demo-secret" } }), apps: [App.HAPP], engine: { protocol: "hysteria2", version: "2.14.1", build: "", kernel: false } },
          { id: "vless", displayName: "VLESS", settingsSchemaJson: vless, defaultSettingsJson: JSON.stringify({ port: 443, transport: "xhttp", security: "reality", reality: { target_kind: "self", server_names: [], short_ids: [], fingerprint: "chrome" }, xhttp: { mode: "auto", x_padding_bytes: "100-1000" }, egress: "direct" }), apps: [App.HAPP] },
          // no app of the subscription takes it (the first-party app alone), no domain until the owner names one
          { id: "dnstunnel", displayName: "DNS tunnel", settingsSchemaJson: dnstunnel, defaultSettingsJson: JSON.stringify({ egress: "direct", max_sessions: 64, client_resolvers: ["system", "77.88.8.8", "77.88.8.1"] }), apps: [], experimental: true },
          ...(withMist ? [{ id: "mist", displayName: "Mist", settingsSchemaJson: mistSchema, defaultSettingsJson: JSON.stringify({ port: 9443, sni: "" }), apps: [], experimental: true }] : []),
          ...(withCustom ? [{ id: "custom", displayName: "Custom", settingsSchemaJson: mtSchema, defaultSettingsJson: JSON.stringify({ port: 444 }), apps: [] }] : []),
        ].filter((p) => !onlyProtocols || onlyProtocols.includes(p.id)),
      }),
    listProfiles: () => Promise.resolve({ profiles: profileList }),
    previewProfile: () => Promise.resolve({ errors: previewErrors, warnings: previewWarnings, clientPreview: "hysteria2://••••@node.example.org:443/", clientLabel: "", formats: [] }),
    createProfile: (...a: unknown[]) => createProfile(...a),
    createInbound: (...a: unknown[]) => createInbound(...a),
    getProfile: (...a: unknown[]) => getProfile(...a),
    updateInbound: (...a: unknown[]) => updateInbound(...a),
  },
  groups: { listGroups: () => Promise.resolve({ groups: groupList }), updateGroup: (...a: unknown[]) => updateGroup(...a), createGroup: (...a: unknown[]) => createGroup(...a) },
  users: { listUsers: (...a: unknown[]) => listUsers(...a) },
  nodes: { listNodes: () => Promise.resolve({ nodes: nodeList }), restartInbounds: (...a: unknown[]) => restartInbounds(...a) },
  relays: { listRelays: () => Promise.resolve({ relays: [] }) },
  health: { getChecks: () => Promise.resolve({ nowUnix: 0, intervalS: 300, columns: [], rows: [], countryChecks: [] }) },
  awg: { generateObfuscation: (...a: unknown[]) => generateObfuscation(...a), listMimicryPresets: () => Promise.resolve({ presets: [], domains: [] }) },
  subscriptions: { getSubscriptionSettings: () => Promise.resolve({ settings: { updateIntervalHours: 12, apps: [{ kind: App.HAPP, name: "Happ" }] }, effectiveTitle: "" }) },
  auth: { me: () => (adminId ? Promise.resolve({ admin: { id: adminId, role } }) : Promise.reject(new ConnectError("not signed in", Code.Unauthenticated))) },
}));

// the router: navigate moves the URL of /profiles/new (and re-renders); anything else is only recorded
let search: Record<string, unknown> = {};
let rerender = () => {};
const away = vi.fn();
vi.mock("@tanstack/react-router", () => ({
  useBlocker: () => ({ status: "idle" }),
  useParams: () => ({}),
  useSearch: () => search,
  useNavigate: () => (o: { to?: string; search?: Record<string, unknown> }) => {
    if (o.to === "/profiles/new") {
      search = validateNewProfileSearch(o.search ?? {});
      rerender();
    } else away(o);
    return Promise.resolve();
  },
  Link: ({ children, to, className, onClick, search: next }: { children?: ReactNode; to: string; className?: string; onClick?: (e: unknown) => void; search?: unknown }) => (
    <a href={to} data-search={JSON.stringify(typeof next === "function" ? next(search) : next)} className={className} onClick={onClick}>
      {children}
    </a>
  ),
}));

const node = (n: number, over: Record<string, unknown> = {}) => ({ id: `nod_${n}`, name: `de${n}`, countryCode: "DE", address: `de${n}.example.com`, status: NodeStatus.ONLINE, protocols: [], awgBackend: "auto", awgPrepare: { supported: true }, ...over });
const group = (id: string, name: string, userCount: number, profileIds: string[] = []) => ({ id, name, color: "sky", profileIds, userCount, extraUserCount: 0, dnsPresetId: "", happNodes: 0, amneziaNodes: 0 });

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});

let root: Root | null = null;
let host: HTMLDivElement | null = null;
beforeEach(() => {
  search = {};
  previewErrors = [];
  previewWarnings = [];
  profileList = [{ id: "prf_old", name: "Hysteria2 · 8443", protocol: "hysteria2" }];
  withMist = false;
  onlyProtocols = null;
  withCustom = false;
  role = Role.OWNER;
  adminId = "adm_1";
  nodeList = [node(1), node(2)];
  groupList = [group("grp_f", "friends", 14), group("grp_h", "family", 9, ["prf_old"])];
  createProfile.mockResolvedValue({ profile: { id: "prf_new", name: "Hysteria2 · 443", protocol: "hysteria2" } });
  createInbound.mockImplementation((r: { nodeId: string; validateOnly?: boolean; portOverride?: number }) => Promise.resolve({ inbound: { id: `inb_${r.nodeId}`, port: r.portOverride || 443 }, warnings: [], freePort: 0 }));
  updateGroup.mockResolvedValue({});
  updateInbound.mockResolvedValue({ inbound: { id: "inb_nod_2", nodeId: "nod_2", state: InboundState.PENDING } });
  createGroup.mockResolvedValue({ group: group("grp_all", "Everyone", 23, ["prf_new"]) });
  listUsers.mockResolvedValue({ users: [{ id: "usr_alice", name: "alice", devicesUsed: 1, deviceLimit: 3 }], counts: { all: 1 }, nextPageToken: "" });
  getProfile.mockResolvedValue({ profile: { id: "prf_new" }, settingsJson: "{}", inbounds: [{ id: "inb_nod_1", nodeId: "nod_1", state: InboundState.ACTIVE, port: 443 }, { id: "inb_nod_2", nodeId: "nod_2", state: InboundState.ACTIVE, port: 443 }] });
});
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  for (const m of [createProfile, createInbound, updateInbound, restartInbounds, updateGroup, createGroup, getProfile, listUsers, generateObfuscation, away]) m.mockReset();
});

const settle = async () => {
  for (let i = 0; i < 8; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
};
async function mount() {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const draw = () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <AddNodeProvider>
            <ProfileNewScreen />
          </AddNodeProvider>
        </ToastProvider>
      </QueryClientProvider>,
    );
  rerender = () => act(draw);
  await act(async () => draw());
  await settle();
}
const text = () => document.body.textContent ?? "";
const button = (label: string) => [...document.querySelectorAll<HTMLElement>("button, a")].find((b) => b.textContent?.trim() === label || b.getAttribute("aria-label") === label);
const click = (el: Element | undefined | null) => act(async () => void el?.dispatchEvent(new MouseEvent("click", { bubbles: true })));
const type = (box: HTMLInputElement | null | undefined, value: string) =>
  act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(box, value);
    box!.dispatchEvent(new Event("input", { bubbles: true }));
  });
const next = async () => {
  await click(button("Next"));
  await settle();
};
const cards = () => [...document.querySelectorAll<HTMLElement>("[role=radiogroup] [role=radio]")];
/** The chosen task's facts beside the list: its apps, what it needs, the version. */
const about = () => [...document.querySelectorAll(".wz-d dl > div")].map((r) => r.textContent);
const card = (name: string) => cards().find((c) => c.textContent!.includes(name))!;
const nameBox = () => document.querySelector<HTMLInputElement>("input[data-w=name]");
const portBox = () => document.querySelector<HTMLInputElement>("input[data-w=port]");
const nodeRow = (n: string) => [...document.querySelectorAll(".pw-nodes .pw-pn")].find((r) => r.querySelector("b")?.textContent === n)!;
const ticked = (n: string) => nodeRow(n).querySelector("[role=checkbox]")!.getAttribute("aria-checked");
const group3 = (n: string) => [...document.querySelectorAll(".pw-gr")].find((r) => r.textContent!.includes(n))!;

describe("the tasks", () => {
  it("each has a group, its apps and what it needs, in every language", () => {
    for (const k of tasks.filter((x) => x.protocol)) {
      expect(taskGroups).toContain(k.group);
      // what plain WireGuard suits is a sentence of its own (wiz.wg.apps), not a list of apps
      expect(k.apps.length > 0).toBe(k.id !== "wg");
      for (const lang of langs) {
        const d = dictionaries[lang] as Record<string, string>;
        for (const key of [`wiz.t.${k.id}.t`, `wiz.t.${k.id}.p`, `wiz.t.${k.id}.w`, `wiz.t.${k.id}.need`, `wiz.grp.${k.group}`, "wiz.app", "wiz.apps", "wiz.need"]) expect(d[key], `${lang} ${key}`).toBeTruthy();
      }
    }
  });

  it("VLESS does not promise sing-box: it starts on XHTTP, which the panel leaves out of that format", () => {
    for (const k of tasks.filter((x) => x.protocol === "vless")) expect(k.apps).not.toContain("sing-box");
  });

  it("Mist and the DNS tunnel wear glyphs of their own, the same in the tag, the lists and the wizard; the two arrows are the relay's", async () => {
    const tagPath = async (protocol: string) => {
      const box = document.createElement("div");
      const r = createRoot(box);
      await act(async () => r.render(<ProtocolTag protocol={protocol} compact />));
      const d = box.querySelector("path")?.getAttribute("d");
      act(() => r.unmount());
      return d;
    };
    const relay = await tagPath("relay");
    expect(relay).toBe("M4 8h13l-3-3M20 16H7l3 3");
    expect(await tagPath("mist")).toBe(glyphs.mi);
    expect(await tagPath("dnstunnel")).toBe(glyphs.dn);
    expect(PK.mi.d).toBe(glyphs.mi);
    expect(PK.dn.d).toBe(glyphs.dn);
    expect(new Set([relay, glyphs.mi, glyphs.dn]).size).toBe(3);
  });
});

describe("step 1, the task", () => {
  it("offers the tasks as cards of one radio group, the first chosen, and goes on with the chosen one: the URL keeps the step", async () => {
    search = { node: "nod_1" };
    await mount();
    expect(document.querySelector("[role=radiogroup]")?.getAttribute("aria-label")).toBe("Task");
    // the tasks that have a protocol here (TrustTunnel and Mist have none in this panel: no card), in the board's order; a protocol is never picked by hand, so there is no card for it
    expect(cards().map((c) => c.querySelector("b")?.textContent)).toEqual(["Fast, for most people", "Mobile network or office", "Routers and AmneziaVPN", "Node addresses are blocked", "Only the allowlist is open", "Telegram won’t open", "A device with plain WireGuard"]);
    expect(text()).not.toContain("TrustTunnel");
    expect(cards().some((c) => c.textContent!.includes("The Mistgate app"))).toBe(false);
    expect(card("Fast, for most people").getAttribute("aria-checked")).toBe("true");
    expect(card("Fast, for most people").textContent).toContain("Start with this one");
    expect(card("Telegram won’t open").textContent).toContain("Experimental");
    // the DNS tunnel says what it is on its card: experimental, the first-party app alone by its name, and what it needs
    expect(card("Only the allowlist is open").textContent).toContain("DNS tunnel");
    expect(card("Only the allowlist is open").textContent).toContain("Experimental");
    // the chosen task is told in full, and the description belongs to its row wherever it is drawn
    expect(about()).toEqual(["AppsHapp, Klick, Mihomo, sing-box", "NeedsUDP port 443", "VersionHysteria 2.14.1"]);
    await click(card("Only the allowlist is open"));
    expect(about()).toEqual(["AppMistgate", "Needsyour own domain and port 53 on the node"]);
    // what this release ships says the number; AmneziaWG's is a choice of the next step
    await click(card("Routers and AmneziaVPN"));
    expect(about()[2]).toBe("Version3.1 or 2.0, you choose in the settings");
    // titled groups, one radio group; of the last one only plain WireGuard is here (this panel has neither TrustTunnel nor Mist)
    expect([...document.querySelectorAll(".wz-l h3")].map((h) => h.textContent)).toEqual(["For every day", "When something is blocked", "For a specific app"]);
    expect(document.querySelectorAll("[role=radiogroup]")).toHaveLength(1);
    await click(card("Telegram won’t open"));
    expect(card("Telegram won’t open").getAttribute("aria-checked")).toBe("true");
    expect(card("Fast, for most people").getAttribute("aria-checked")).toBe("false");
    await next();
    expect(search).toEqual({ node: "nod_1", protocol: "mtproto" });
    expect(cards()).toHaveLength(0);
    expect(nameBox()!.value).toBe("Telegram · 443");
    expect(text()).toContain("Telegram won’t open · MTProto");
    expect(document.querySelectorAll(".pw-steps li.pw-done")).toHaveLength(1);
  });

  it("moves the choice with the arrows through every card, across the groups and round, with one tab stop", async () => {
    await mount();
    const names = () => cards().map((c) => c.querySelector("b")?.textContent);
    const all = names();
    const seen: (string | null | undefined)[] = [];
    for (let i = 0; i < all.length; i++) {
      const on = cards().filter((c) => c.getAttribute("aria-checked") === "true");
      expect(on).toHaveLength(1);
      expect(cards().filter((c) => c.tabIndex === 0)).toEqual(on);
      expect(document.activeElement === on[0] || i === 0).toBe(true);
      seen.push(on[0]!.querySelector("b")?.textContent);
      await act(async () => {
        on[0]!.dispatchEvent(new KeyboardEvent("keydown", { key: i % 2 ? "ArrowDown" : "ArrowRight", bubbles: true }));
      });
    }
    // every card once, in the order they are drawn (the third and the fourth lie in different groups), then round to the first
    expect(seen).toEqual(all);
    expect(card(all[0]!).getAttribute("aria-checked")).toBe("true");
    await act(async () => {
      card(all[0]!).dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowLeft", bubbles: true }));
    });
    expect(card(all[all.length - 1]!).getAttribute("aria-checked")).toBe("true");
    expect(document.activeElement).toBe(card(all[all.length - 1]!));
  });

  it("left and right follow the writing where it runs right to left; up and down do not change", async () => {
    setLang("fa");
    try {
      await mount();
      const press = (key: string) => act(async () => void cards().find((c) => c.tabIndex === 0)!.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true })));
      const at = () => cards().findIndex((c) => c.getAttribute("aria-checked") === "true");
      await press("ArrowLeft");
      expect(at()).toBe(1);
      await press("ArrowDown");
      expect(at()).toBe(2);
      await press("ArrowRight");
      expect(at()).toBe(1);
      await press("ArrowUp");
      expect(at()).toBe(0);
    } finally {
      act(() => setLang("en"));
    }
  });

  it("starts on the first task there is when the panel has no Hysteria2", async () => {
    onlyProtocols = ["vless", "mtproto"];
    await mount();
    expect(cards()[0]!.getAttribute("aria-checked")).toBe("true");
    expect(cards().filter((c) => c.tabIndex === 0)).toHaveLength(1);
    await next();
    expect(search).toEqual({ protocol: "vless" });
  });

  it("skips the task when the URL names a protocol, and 'Change' goes back to the tasks", async () => {
    search = { protocol: "vless" };
    await mount();
    expect(cards()).toHaveLength(0);
    expect(nameBox()!.value).toBe("VLESS · 443");
    expect(text()).toContain("Mobile network or office · VLESS");
    await click(button("Change"));
    await settle();
    expect(search).toEqual({});
    expect(cards()).toHaveLength(7);
    expect(card("Mobile network or office").getAttribute("aria-checked")).toBe("true");
  });

  it("opens the CDN task for ?protocol=vless&task=cdn (the node page's \"Add a CDN\") and keeps it in the URL", async () => {
    search = { protocol: "vless", task: "cdn", node: "nod_1" };
    await mount();
    expect(nameBox()!.value).toBe("VLESS · CDN · 443");
    expect(document.querySelector("input[aria-label='CDN host']")).not.toBeNull();
    await click(button("Change"));
    await settle();
    expect(search).toEqual({ node: "nod_1" });
    expect(card("Node addresses are blocked").getAttribute("aria-checked")).toBe("true");
    await next();
    expect(search).toEqual({ node: "nod_1", protocol: "vless", task: "cdn" });
  });

  it("opens on the tasks when the URL names a protocol there is none of", async () => {
    search = { protocol: "nope" };
    await mount();
    expect(cards()).toHaveLength(7);
  });

  it("is the owner's: the others get the reason and the way back", async () => {
    role = Role.HELPER;
    await mount();
    expect(text()).toContain("Only the owner can change profiles.");
    expect(cards()).toHaveLength(0);
    await click(button("Back to profiles"));
    expect(away).toHaveBeenCalledWith(expect.objectContaining({ to: "/profiles" }));
  });
});

describe("step 2, the settings", () => {
  beforeEach(() => {
    search = { protocol: "hysteria2" };
  });

  it("names the profile after the port until a name is typed, and stops at a port that is no port or a name that is taken", async () => {
    await mount();
    expect(nameBox()!.value).toBe("Hysteria2 · 443");
    await type(portBox(), "9443");
    expect(nameBox()!.value).toBe("Hysteria2 · 9443");
    await click(button("8443"));
    expect(nameBox()!.value).toBe("Hysteria2 · 8443");
    // the name is taken (a profile of that name exists): the bar is off and the field says why
    expect(text()).toContain("The name is taken: pick another");
    expect(button("Next")!.getAttribute("aria-disabled")).toBe("true");
    await type(nameBox(), "Mine");
    expect(button("Next")!.getAttribute("aria-disabled")).toBe("false");
    await type(portBox(), "70000");
    expect(text()).toContain("The port is a number from 1 to 65535");
    expect(button("Next")!.getAttribute("aria-disabled")).toBe("true");
    expect(document.querySelector(".pw-bar span")?.textContent).toBe("Fix the marked fields");
    await next();
    expect(document.querySelectorAll(".pw-steps li.pw-cur")[0]?.textContent).toContain("Settings");
    await type(nameBox(), "");
    expect(text()).toContain("Give the profile a name");
  });

  it("shows what the client will see and where it works (the server's preview), and opens All settings with the whole form", async () => {
    await mount();
    expect(text()).toContain("hysteria2://••••@node.example.org:443/");
    expect(document.querySelector(".pw-def")).toBeNull();
    await click(button("All settings"));
    expect(document.querySelector(".pw-def")?.textContent).toContain("Certificate");
    // the protocol's own form, with its groups (what the task does not ask for is here)
    expect(text()).toContain("Obfuscation password");
    await click(button("All settings"));
    expect(document.querySelector(".pw-def")).toBeNull();
  });

  it("asks the server for a whole new block when AmneziaWG goes to 2.0, and names the profile after the version", async () => {
    search = {};
    generateObfuscation.mockResolvedValue({ obfuscationJson: JSON.stringify({ s1: 15, jc: 4 }) });
    await mount();
    await click(card("Routers and AmneziaVPN"));
    await next();
    expect(nameBox()!.value).toBe("AWG 3.1");
    expect(document.querySelector("input[aria-label='UDP port']")).not.toBeNull();
    await click(button("Yes — version 2.0"));
    await settle();
    expect(generateObfuscation).toHaveBeenCalledWith(expect.objectContaining({ version: "2.0", preset: "dns" }));
    expect(nameBox()!.value).toBe("AWG 2.0");
    expect(document.querySelectorAll("[role=radio][aria-checked=true]")[0]?.textContent).toBe("Yes — version 2.0");
  });

  it("leaves AmneziaWG's client networks to the server", async () => {
    search = { protocol: "awg" };
    await mount();
    await next();
    await next();
    await click(button("Create and put on 2 nodes"));
    await settle();
    const settings = JSON.parse((createProfile.mock.calls[0]![0] as { settingsJson: string }).settingsJson) as Record<string, unknown>;
    expect(settings).not.toHaveProperty("subnet4");
    expect(settings).not.toHaveProperty("subnet6");
    expect(settings.version).toBe("3.1");
  });

  it("asks for the CDN host on the CDN task and puts it into the settings", async () => {
    search = {};
    await mount();
    await click(card("Node addresses are blocked"));
    await next();
    expect(nameBox()!.value).toBe("VLESS · CDN · 443");
    expect(button("Next")!.getAttribute("aria-disabled")).toBe("true");
    expect(text()).toContain("Enter the CDN host");
    await type(document.querySelector("input[aria-label='CDN host']"), "cdn.example.org");
    expect(button("Next")!.getAttribute("aria-disabled")).toBe("false");
  });
});

describe("step 3, the nodes", () => {
  beforeEach(() => {
    search = { protocol: "hysteria2" };
  });
  const toNodes = async () => {
    await mount();
    await next();
  };

  it("ticks every node that can take the profile, and the check before the click is the one with no profile yet", async () => {
    await toNodes();
    expect(ticked("de1")).toBe("true");
    expect(ticked("de2")).toBe("true");
    expect(nodeRow("de1").textContent).toContain("OK · port 443 is free");
    expect(document.querySelector(".pw-all2 [role=checkbox]")?.getAttribute("aria-checked")).toBe("true");
    const asks = createInbound.mock.calls.map((c) => c[0] as { profileId: string; protocol: string; validateOnly: boolean; nodeId: string; settingsJson: string });
    expect(asks.length).toBeGreaterThanOrEqual(2);
    expect(asks.every((a) => a.profileId === "" && a.protocol === "hysteria2" && a.validateOnly)).toBe(true);
    expect(JSON.parse(asks[0]!.settingsJson)).toMatchObject({ port: 443, tls_mode: "acme_domain" });
    expect(document.querySelector(".pw-bar span")?.textContent).toBe("2 nodes ticked");
    // one tick off, "All suitable" follows it
    await click(nodeRow("de2").querySelector("[role=checkbox]"));
    expect(ticked("de2")).toBe("false");
    expect(document.querySelector(".pw-all2 [role=checkbox]")?.getAttribute("aria-checked")).toBe("false");
    await click(document.querySelector(".pw-all2 [role=checkbox]"));
    expect(ticked("de2")).toBe("true");
  });

  it("ticks only the node of ?node=", async () => {
    search = { protocol: "hysteria2", node: "nod_2" };
    await toNodes();
    expect(ticked("de1")).toBe("false");
    expect(ticked("de2")).toBe("true");
  });

  it("asks for a domain where the address is an IP, and puts it into the check", async () => {
    nodeList = [node(1), node(2, { address: "203.0.113.20" })];
    createInbound.mockImplementation((r: { nodeId: string; tlsServerNameOverride?: string }) => (r.nodeId === "nod_2" && !r.tlsServerNameOverride ? Promise.reject(new ConnectError("acme_needs_domain: address=203.0.113.20", Code.InvalidArgument)) : Promise.resolve({ inbound: { port: 443 }, warnings: [], freePort: 0 })));
    await toNodes();
    expect(ticked("de2")).toBe("false");
    expect(nodeRow("de2").className).toContain("need");
    const dom = nodeRow("de2").querySelector<HTMLInputElement>("input[aria-label='Domain (SNI)']")!;
    expect(dom.placeholder).toBe("vpn.example.com");
    expect(nodeRow("de2").textContent).toContain("…or a self-signed certificate");
    await type(dom, "vpn.example.com");
    await click(button("Enter domain"));
    await settle();
    expect(createInbound.mock.calls.some((c) => (c[0] as { tlsServerNameOverride?: string; nodeId: string }).tlsServerNameOverride === "vpn.example.com")).toBe(true);
    expect(nodeRow("de2").textContent).toContain("OK · domain entered");
    expect(ticked("de2")).toBe("true");
  });

  it("takes the port the server proved free where the profile's own is taken", async () => {
    createInbound.mockImplementation((r: { nodeId: string; validateOnly?: boolean; portOverride?: number }) =>
      r.nodeId === "nod_1" && !r.portOverride ? Promise.reject(new ConnectError("port_taken: port=443&profile=Site · 443&free=8443", Code.AlreadyExists)) : Promise.resolve({ inbound: { id: "inb", port: r.portOverride || 443 }, warnings: [], freePort: 0 }),
    );
    await toNodes();
    expect(ticked("de1")).toBe("true");
    expect(nodeRow("de1").querySelector<HTMLInputElement>("input[aria-label='Port on the node']")!.value).toBe("8443");
    await next();
    await next();
    await click(button("Create and put on 2 nodes"));
    await settle();
    const real = createInbound.mock.calls.map((c) => c[0] as { validateOnly?: boolean; nodeId: string; portOverride: number }).filter((a) => !a.validateOnly);
    expect(real.find((a) => a.nodeId === "nod_1")!.portOverride).toBe(8443);
    expect(real.find((a) => a.nodeId === "nod_2")!.portOverride).toBe(0);
  });

  it("with no node in the panel says so, and the profile is made without putting it anywhere", async () => {
    nodeList = [];
    await toNodes();
    expect(text()).toContain("There are no nodes yet");
    await next();
    expect(button("Create the profile")).toBeTruthy();
    await click(button("Create the profile"));
    await settle();
    expect(createProfile).toHaveBeenCalled();
    expect(text()).toContain("The profile is made; there is nowhere to put it yet");
    expect(createInbound.mock.calls.filter((c) => !(c[0] as { validateOnly?: boolean }).validateOnly)).toHaveLength(0);
  });
});

describe("step 4 and 5, the people and the run", () => {
  beforeEach(() => {
    search = { protocol: "hysteria2" };
  });
  const toPeople = async () => {
    await mount();
    await next();
    await next();
  };

  it("ticks the groups that have no profile of this protocol yet, says what that adds up to, and how the profile reaches them", async () => {
    await toPeople();
    expect(group3("friends").querySelector("[role=checkbox]") ?? group3("friends")).toBeTruthy();
    expect(group3("friends").getAttribute("aria-checked")).toBe("true");
    expect(group3("family").getAttribute("aria-checked")).toBe("false");
    expect(group3("friends").textContent).toContain("14 people");
    expect(text()).toContain("14 people get it");
    expect(text()).toContain("“family” already gets Hysteria2");
    expect(text()).toContain("Link-based apps get the server on their own at the next subscription refresh (every 12 h)");
    expect(document.querySelector(".pw-bar span")?.textContent).toBe("14 people · 2 nodes");
    await click(group3("friends"));
    expect(text()).toContain("Nobody yet");
    expect(document.querySelector(".pw-bar span")?.textContent).toBe("2 nodes, no groups");
  });

  it("makes the profile, puts it into the groups and on the nodes, follows the nodes, and opens the profile's page", async () => {
    await toPeople();
    await click(button("Create and put on 2 nodes"));
    await settle();
    expect(createProfile).toHaveBeenCalledWith(expect.objectContaining({ protocol: "hysteria2", name: "Hysteria2 · 443" }));
    expect(updateGroup).toHaveBeenCalledTimes(1);
    expect(updateGroup).toHaveBeenCalledWith({ groupId: "grp_f", addProfileIds: ["prf_new"] });
    const real = createInbound.mock.calls.map((c) => c[0] as { validateOnly?: boolean; nodeId: string; profileId: string }).filter((a) => !a.validateOnly);
    expect(real.map((a) => a.nodeId)).toEqual(["nod_1", "nod_2"]);
    expect(real.every((a) => a.profileId === "prf_new")).toBe(true);
    expect(text()).toContain("Runs on 2 nodes of 2");
    expect([...document.querySelectorAll(".pw-dn-n b")].map((x) => x.textContent)).toEqual(["de1", "de2"]);
    // the port once, not again in the name
    expect(document.querySelector(".pw-dn-t p")?.textContent).toBe("Hysteria2UDP 443friends");
    expect(document.querySelector(".pw-bar")).toBeNull();
    expect(listUsers).not.toHaveBeenCalled();
    expect(document.querySelectorAll(".pw-steps li.pw-done")).toHaveLength(5);
    expect((button("Open profile") as HTMLAnchorElement).getAttribute("href")).toBe("/profiles/$id");
    await click(button("Done"));
    expect(away).toHaveBeenCalledWith(expect.objectContaining({ to: "/profiles" }));
  });

  it("made from a node's page returns there", async () => {
    search = { protocol: "hysteria2", node: "nod_1" };
    await toPeople();
    await click(button("Create and put on 1 node"));
    await settle();
    expect(createInbound.mock.calls.filter((c) => !(c[0] as { validateOnly?: boolean }).validateOnly)).toHaveLength(1);
    await click(button("Done"));
    expect(away).toHaveBeenLastCalledWith(expect.objectContaining({ to: "/nodes/$id", params: { id: "nod_1" }, search: { tab: "profiles" } }));
  });

  it("makes the group 'Everyone' when the panel has none", async () => {
    groupList = [];
    await toPeople();
    expect(group3("Everyone").getAttribute("aria-checked")).toBe("true");
    await click(button("Create and put on 2 nodes"));
    await settle();
    expect(createGroup).toHaveBeenCalledWith({ name: "Everyone", profileIds: ["prf_new"] });
  });

  it("says which node did not start, with its port to try again", async () => {
    getProfile.mockResolvedValueOnce({ profile: { id: "prf_new" }, inbounds: [{ id: "inb_nod_1", nodeId: "nod_1", state: InboundState.ACTIVE, port: 443 }, { id: "inb_nod_2", nodeId: "nod_2", state: InboundState.FAILED, lastError: "listen udp :443: bind: address already in use", port: 443, protocol: "hysteria2" }] });
    getProfile.mockResolvedValue({ profile: { id: "prf_new" }, inbounds: [{ id: "inb_nod_1", nodeId: "nod_1", state: InboundState.ACTIVE, port: 443 }, { id: "inb_nod_2", nodeId: "nod_2", state: InboundState.ACTIVE, port: 8443 }] });
    await toPeople();
    await click(button("Create and put on 2 nodes"));
    await settle();
    expect(text()).toContain("Runs on 1 node of 2: de2 — failed");
    expect(document.querySelector(".pw-dn-b .bad")?.textContent).toContain("Failed to start");
    const port = document.querySelector<HTMLInputElement>(".pw-dn-f input")!;
    await type(port, "8443");
    await click(button("Retry: de2"));
    await settle();
    expect(text()).toContain("Runs on 2 nodes of 2");
    expect(document.querySelector(".pw-dn-b")).toBeNull();
    expect(updateInbound).toHaveBeenCalledWith({ inboundId: "inb_nod_2", portOverride: 8443, enabled: true, allowLossyPort: undefined });
    expect(restartInbounds).not.toHaveBeenCalled(); // the change is what starts it
  });

  it("a read that began before the try again of another row does not bring that row's old failure back", async () => {
    const failed = (n: number) => ({ id: `inb_nod_${n}`, nodeId: `nod_${n}`, state: InboundState.FAILED, lastError: "listen udp :443: bind: address already in use", port: 443, protocol: "hysteria2" });
    getProfile.mockResolvedValue({ profile: { id: "prf_new" }, inbounds: [failed(1), failed(2)] });
    await toPeople();
    await click(button("Create and put on 2 nodes"));
    await settle();
    let late: (v: unknown) => void = () => {};
    getProfile.mockReturnValueOnce(new Promise((r) => (late = r))); // the read after the first try again
    getProfile.mockReturnValue(new Promise(() => {}));
    await click(button("Retry: de1"));
    await settle();
    await click(button("Retry: de2"));
    await settle();
    await act(async () => late({ profile: { id: "prf_new" }, inbounds: [{ ...failed(1), state: InboundState.ACTIVE }, failed(2)] }));
    await settle();
    expect(document.querySelector(".pw-dn-b .bad")).toBeNull(); // de2 waits for a read of its own
  });

  describe("a try again with the port and the domain as they were", () => {
    const failed = { id: "inb_nod_2", nodeId: "nod_2", state: InboundState.FAILED, lastError: "listen udp :443: bind: address already in use", port: 443, protocol: "hysteria2" };
    const why = () => document.querySelector(".pw-dn-b .bad > span")?.textContent;
    // the panel holds the old failure until the node's next report, so every read says it, before and after the restart
    const again = async () => {
      getProfile.mockResolvedValue({ profile: { id: "prf_new" }, inbounds: [{ id: "inb_nod_1", nodeId: "nod_1", state: InboundState.ACTIVE, port: 443 }, failed] });
      updateInbound.mockResolvedValue({ inbound: failed }); // nothing changed: the panel wrote nothing
      await toPeople();
      await click(button("Create and put on 2 nodes"));
      await settle();
      expect(why()).toContain("443");
      await click(button("Retry: de2"));
      await settle();
    };

    it("starts the server again on its node and believes the node, not the old failure the panel still holds", async () => {
      restartInbounds.mockResolvedValue({ restarted: 1 });
      await again();
      expect(restartInbounds.mock.calls).toEqual([[{ nodeId: "nod_2", inboundId: "inb_nod_2" }]]);
      expect(text()).toContain("Runs on 2 nodes of 2");
    });

    it("waits for the node's answer: it is not done, nor failed, before that", async () => {
      let answer: (v: unknown) => void = () => {};
      restartInbounds.mockReturnValue(new Promise((r) => (answer = r)));
      await again();
      expect(text()).not.toContain("Runs on 2 nodes of 2");
      expect(document.querySelector(".pw-dn-b .bad")).toBeNull();
      await act(async () => answer({ restarted: 1 }));
      await settle();
      expect(text()).toContain("Runs on 2 nodes of 2");
    });

    it("says why it did not start this time, with what mends that", async () => {
      restartInbounds.mockRejectedValue(new ConnectError("the agent could not restart: inb_nod_2: sni_shadowed: vpn.example.com", Code.Internal));
      await again();
      expect(text()).toContain("Runs on 1 node of 2: de2 — failed");
      expect(why()).toMatch(/name/i);
      expect(document.querySelector(".pw-dn-f input")?.getAttribute("placeholder")).toBe("vpn.example.com");
      expect(button("Retry: de2")).toBeTruthy();
    });

    it("keeps the row's reason when the node was never given the server or started nothing", async () => {
      restartInbounds.mockRejectedValueOnce(new ConnectError("the agent could not restart: unknown inbound inb_nod_2", Code.Internal));
      restartInbounds.mockResolvedValueOnce({ restarted: 0 });
      await again();
      const first = why();
      expect(first).toContain("443");
      await click(button("Retry: de2"));
      await settle();
      expect(why()).toBe(first);
      expect(text()).toContain("Runs on 1 node of 2: de2 — failed");
    });

    it("says that the node is off line", async () => {
      restartInbounds.mockRejectedValue(new ConnectError("node offline", Code.FailedPrecondition));
      await again();
      expect(why()).not.toContain("443");
      expect(text()).toContain("Runs on 1 node of 2: de2 — failed");
    });
  });

  it("says that the profile itself was refused, and 'Fix' goes back to the settings", async () => {
    createProfile.mockRejectedValue(new ConnectError("name_taken", Code.AlreadyExists));
    await toPeople();
    await click(button("Create and put on 2 nodes"));
    await settle();
    expect(text()).toContain("Could not make “Hysteria2 · 443”");
    expect(createInbound.mock.calls.filter((c) => !(c[0] as { validateOnly?: boolean }).validateOnly)).toHaveLength(0);
    await click(button("Fix"));
    expect(document.querySelectorAll(".pw-steps li.pw-cur")[0]?.textContent).toContain("Settings");
  });
});

it("follows the address on step 2 too: another task or protocol opens its own settings, one the panel does not have opens the tasks", async () => {
  search = { protocol: "vless", task: "cdn" };
  await mount();
  expect(text()).toContain("Node addresses are blocked · VLESS");
  const go = async (to: Record<string, unknown>) => {
    search = to;
    rerender();
    await settle();
  };
  await go({ protocol: "vless" });
  expect(text()).toContain("Mobile network or office · VLESS");
  expect(nameBox()!.value).toBe("VLESS · 443");
  await go({ protocol: "mtproto" });
  expect(text()).toContain("Telegram won’t open · MTProto");
  await go({ protocol: "nope" });
  expect(cards()).toHaveLength(7);
  expect(card("Telegram won’t open").getAttribute("aria-checked")).toBe("true");
});

it("a protocol with no task opens by its address; the way back lands on a card the keyboard can reach", async () => {
  withCustom = true;
  search = { protocol: "custom" };
  await mount();
  expect(text()).toContain("Set it up yourself · Custom");
  await click(button("Back"));
  await settle();
  expect(cards().filter((c) => c.tabIndex === 0 && c.getAttribute("aria-checked") === "true")).toHaveLength(1);
  await next();
  expect(search).toEqual({ protocol: "hysteria2" });
});

it("keeps what was typed on the way to the tasks and back, by the buttons and by the browser; another task starts afresh", async () => {
  await mount();
  await click(card("Mobile network or office"));
  await next();
  await type(nameBox(), "mine");
  await click(button("Back"));
  await settle();
  expect(card("Mobile network or office").getAttribute("aria-checked")).toBe("true");
  await next();
  expect(nameBox()!.value).toBe("mine");
  for (const to of [{}, { protocol: "vless" }]) {
    search = to;
    rerender();
    await settle();
  }
  expect(nameBox()!.value).toBe("mine");
  await click(button("Change"));
  await click(card("Telegram won’t open"));
  await next();
  expect(search).toEqual({ protocol: "mtproto" });
  expect(nameBox()!.value).toBe("Telegram · 443");
});

describe("the DNS tunnel", () => {
  const domainBox = () => document.querySelector<HTMLInputElement>("input[data-w=domain]");
  const toSettings = async () => {
    await mount();
    await click(card("Only the allowlist is open"));
    await next();
  };

  it("asks for a domain where the others ask for a port, under a warning of what the channel is", async () => {
    await toSettings();
    expect(search).toEqual({ protocol: "dnstunnel" });
    expect(text()).toContain("Only the allowlist is open · DNS tunnel");
    expect(nameBox()!.value).toBe("DNS tunnel");
    expect(portBox()).toBeNull();
    const warn = document.querySelector("[role=note]")!;
    for (const line of ["An emergency channel, not a replacement for regular servers", "Slow: traffic travels inside DNS queries", "Only the Mistgate app on Windows and macOS", "Not measured inside Russia yet", "Needs a separate domain"]) expect(warn.textContent).toContain(line);
    expect(text()).toContain("experimental");
    expect(text()).toContain("for getting past whitelists");
    // who gets it: the first-party app, and none of the apps a subscription link feeds
    const apps = [...document.querySelectorAll(".dt-apps li")].map((li) => li.textContent);
    expect(apps).toEqual(["MMistgateWindows and macOSgets it", "HHappXray corenot supported", "KKlickMihomo corenot supported", "AAmneziaVPNkey linksnot supported"]);
    // the domain is the task's own field: "All settings" does not ask for it again, and its problem does not open the fold
    expect(domainBox()!.getAttribute("dir")).toBe("ltr");
    expect(document.querySelector(".pw-all")!.getAttribute("aria-expanded")).toBe("false");
    await click(document.querySelector(".pw-all"));
    expect(document.querySelectorAll("input[aria-label='Domain']")).toHaveLength(1);
    expect(text()).toContain("Sessions per node");
  });

  it("does not go on without a domain of its own: empty, an address, the panel's own (the server's word)", async () => {
    await toSettings();
    expect(domainBox()!.getAttribute("aria-invalid")).toBe("true");
    expect(text()).toContain("Write a domain: the channel does not work without one");
    expect(button("Next")!.getAttribute("aria-disabled")).toBe("true");
    await type(domainBox(), "203.0.113.7");
    expect(text()).toContain("A domain name like t.example.net: not an IP address, no port");
    expect(button("Next")!.getAttribute("aria-disabled")).toBe("true");
    await type(domainBox(), " t.example.net ");
    expect(domainBox()!.value).toBe("t.example.net");
    expect(domainBox()!.getAttribute("aria-invalid")).toBe("false");
    expect(button("Next")!.getAttribute("aria-disabled")).toBe("false");
    // the panel knows more of its own hosts than this page does: its refusal is worded at the field too
    previewErrors = [{ pointer: "/base_domain", code: "panel_domain", message: "the panel's own domain must not hold the zones of the nodes: use a domain of its own", params: {} }];
    await type(domainBox(), "example.com");
    await act(async () => void (await new Promise((r) => setTimeout(r, 400))));
    await settle();
    expect(text()).toContain("This is the panel’s own domain, or the one above it.");
    expect(button("Next")!.getAttribute("aria-disabled")).toBe("true");
  });

  it("makes the profile with the domain and says what is next: the two DNS records", async () => {
    createProfile.mockResolvedValue({ profile: { id: "prf_new", name: "DNS tunnel", protocol: "dnstunnel" } });
    await toSettings();
    await type(domainBox(), "t.example.net");
    await next();
    await next();
    expect(text()).toContain("“friends”, “family”: no DNS tunnel profile yet. Without one their people get nothing in the Mistgate app, so they are ticked.");
    await click(button("Create and put on 2 nodes"));
    await settle();
    const sent = createProfile.mock.calls[0]![0] as { protocol: string; name: string; settingsJson: string };
    expect(sent.protocol).toBe("dnstunnel");
    expect(sent.name).toBe("DNS tunnel");
    expect(JSON.parse(sent.settingsJson)).toEqual({ base_domain: "t.example.net", egress: "direct", max_sessions: 64, client_resolvers: ["system", "77.88.8.8", "77.88.8.1"] });
    expect(text()).toContain("Now add the two DNS records: open the profile, the Servers tab");
  });
});

describe("Mist", () => {
  const title = "The Mistgate app";
  beforeEach(() => {
    withMist = true;
  });

  it("is a card when the panel has the protocol: experimental, the Mistgate app only, in the last group", async () => {
    await mount();
    expect(cards().map((c) => c.querySelector("b")?.textContent)).toEqual(["Fast, for most people", "Mobile network or office", "Routers and AmneziaVPN", "Node addresses are blocked", "Only the allowlist is open", "Telegram won’t open", title, "A device with plain WireGuard"]);
    const mist = card(title);
    expect(mist.textContent).toContain("Experimental");
    await click(mist);
    expect(document.querySelector(".wz-d")?.textContent).toContain("Our own protocol");
    expect(about()).toEqual(["AppMistgate", "Needsa node with a domain"]);
    expect(mist.closest("section")?.querySelector("h3")?.textContent).toBe("For a specific app");
    expect(mist.querySelector(".pw-g")?.classList.contains("mi")).toBe(true);
  });

  it("makes the profile all the way: the dedicated port and the certificate name, the nodes, the people, done", async () => {
    await mount();
    await click(card(title));
    await next();
    expect(search).toEqual({ protocol: "mist" });
    expect(text()).toContain(`${title} · Mist`);
    expect(nameBox()!.value).toBe("Mist · 9443");
    expect(portBox()!.value).toBe("9443");
    expect(document.querySelector("input[aria-label='TCP port']")).not.toBeNull();
    // a port of its own: the 443 and 8443 of the others are not offered
    expect(button("443")).toBeUndefined();
    expect(button("8443")).toBeUndefined();
    expect(text()).toContain("Only the Mistgate app");
    await click(button("All settings"));
    expect(document.querySelector(".pw-def")?.textContent).toContain("Certificate domain");
    // the nodes are asked about the settings the person looked at (they follow the screen after a short pause)
    await act(async () => void (await new Promise((r) => setTimeout(r, 400))));
    await next();
    expect(ticked("de1")).toBe("true");
    expect(ticked("de2")).toBe("true");
    const asks = createInbound.mock.calls.map((c) => c[0] as { protocol: string; settingsJson: string; validateOnly: boolean });
    expect(asks.every((a) => a.protocol === "mist" && a.validateOnly)).toBe(true);
    expect(JSON.parse(asks[0]!.settingsJson)).toMatchObject({ port: 9443 });
    await next();
    // the Mistgate app is the one that gets it: not the subscription's apps
    expect(text()).toContain("The Mistgate app gets the server by itself");
    expect(text()).toContain("get nothing in the Mistgate app");
    createProfile.mockResolvedValue({ profile: { id: "prf_new", name: "Mist · 9443", protocol: "mist" } });
    await click(button("Create and put on 2 nodes"));
    await settle();
    const sent = createProfile.mock.calls[0]![0] as { protocol: string; name: string; settingsJson: string };
    expect(sent.protocol).toBe("mist");
    expect(sent.name).toBe("Mist · 9443");
    expect(JSON.parse(sent.settingsJson)).toEqual({ port: 9443, sni: "" });
    const real = createInbound.mock.calls.map((c) => c[0] as { validateOnly?: boolean; nodeId: string; profileId: string }).filter((a) => !a.validateOnly);
    expect(real.map((a) => a.nodeId)).toEqual(["nod_1", "nod_2"]);
    expect(real.every((a) => a.profileId === "prf_new")).toBe(true);
    expect(text()).toContain("Runs on 2 nodes of 2");
    expect(document.querySelectorAll(".pw-steps li.pw-done")).toHaveLength(5);
    expect((button("Open profile") as HTMLAnchorElement).getAttribute("href")).toBe("/profiles/$id");
  });

  it("opens on the settings for ?protocol=mist, and 'Change' goes back to its card", async () => {
    search = { protocol: "mist" };
    await mount();
    expect(cards()).toHaveLength(0);
    expect(nameBox()!.value).toBe("Mist · 9443");
    await click(button("Change"));
    await settle();
    expect(card(title).getAttribute("aria-checked")).toBe("true");
  });

  it("shows a node whose agent lacks mist/1 as unable to carry it: not ticked, with the reason, and the others go on without it", async () => {
    search = { protocol: "mist" };
    createInbound.mockImplementation((r: { nodeId: string; validateOnly?: boolean }) =>
      r.nodeId === "nod_2" && r.validateOnly ? Promise.reject(new ConnectError("agent_too_old", Code.FailedPrecondition)) : Promise.resolve({ inbound: { id: `inb_${r.nodeId}`, port: 9443 }, warnings: [], freePort: 0 }),
    );
    await mount();
    await next();
    expect(ticked("de1")).toBe("true");
    expect(ticked("de2")).toBe("false");
    expect(nodeRow("de2").className).toContain("need");
    expect(nodeRow("de2").textContent).toContain("too old for this");
    expect(nodeRow("de2").textContent).not.toContain("AmneziaWG");
    await next();
    await click(button("Create and put on 1 node"));
    await settle();
    const real = createInbound.mock.calls.map((c) => c[0] as { validateOnly?: boolean; nodeId: string }).filter((a) => !a.validateOnly);
    expect(real.map((a) => a.nodeId)).toEqual(["nod_1"]);
    expect(text()).toContain("Runs on 1 node of 1");
  });
});

describe("plain WireGuard", () => {
  const area = () => document.querySelector("textarea");
  const paste = (value: string) =>
    act(async () => {
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(area(), value);
      area()!.dispatchEvent(new Event("input", { bubbles: true }));
    });
  const field = (label: string) => document.querySelector<HTMLInputElement>(`input[aria-label="${label}"]`);
  const secret = "c2VjcmV0LWZvci10ZXN0LW9ubHk=";
  const wgConf = `[Interface]\nPrivateKey = ${secret}\nAddress = 10.66.8.2/32\nMTU = 1380\n[Peer]\nPublicKey = ${secret}\nPersistentKeepalive = 30`;
  const awgConf = `[Interface]\nPrivateKey = ${secret}\nJc = 5\nJmin = 30\nJmax = 80\nS1 = 20\nS2 = 21\nS3 = 22\nS4 = 23\nH1 = 10-20\nH2 = 30-40\nH3 = 50-60\nH4 = 70-80`;
  const sent = () => createProfile.mock.calls[0]![0] as { protocol: string; name: string; settingsJson: string };
  const make = async () => {
    await next();
    await next();
    await click(button("Create and put on 2 nodes"));
    await settle();
  };

  it("is the last card of the last group, says what it does not do, and opens settings with nothing of AmneziaWG in them", async () => {
    await mount();
    expect(cards().at(-1)?.textContent).toContain("A device with plain WireGuard");
    await click(card("A device with plain WireGuard"));
    expect(about()).toEqual(["Works withWireGuard, routers, NAS", "Needsany UDP port"]);
    await next();
    expect(search).toMatchObject({ protocol: "wg" });
    expect(nameBox()!.value).toBe("WireGuard");
    await click(button("Advanced"));
    expect(field("MTU")!.value).toBe("1280");
    expect(field("Persistent keepalive")!.value).toBe("25");
    expect(text()).not.toMatch(/version 2\.0|AmneziaWG|Obfuscation|New values|domain/i);
    expect(generateObfuscation).not.toHaveBeenCalled();
  });

  it("sends version wg, the port, the MTU and the exit, with no block and no networks; the keys are then given out by hand", async () => {
    search = { protocol: "wg" };
    await mount();
    await type(portBox(), "51842");
    await click([...document.querySelectorAll("[role=radio]")].find((r) => r.textContent === "WARP"));
    await make();
    expect(sent()).toMatchObject({ protocol: "awg", name: "WireGuard" });
    expect(JSON.parse(sent().settingsJson)).toEqual({ version: "wg", port: 51842, mtu: 1280, egress: "warp" });
    expect(document.querySelector(".pw-dk header > div")?.textContent).toBe("One step left: issue a key" + dictionaries.en["wiz.wg.leftSub"]);
    expect(listUsers.mock.calls.map((c) => (c[0] as { groupId: string }).groupId)).toEqual(["grp_f", "grp_h"]);
    expect(button("Issue key")).toBeTruthy();
    expect(button("To users")?.getAttribute("href")).toBe("/users");
    expect(button("Done")).toBeUndefined();
  });

  it("a try again that fails brings the people back, each group asked for once: the run's refresh of the users does not ask again", async () => {
    const usual = createInbound.getMockImplementation()!;
    createInbound.mockImplementation((r: { nodeId: string; validateOnly?: boolean }) => (!r.validateOnly && r.nodeId === "nod_2" ? Promise.reject(new ConnectError("no", Code.Internal)) : usual(r)));
    getProfile.mockResolvedValue({ profile: { id: "prf_new" }, inbounds: [{ id: "inb_nod_1", nodeId: "nod_1", state: InboundState.ACTIVE, port: 443 }] });
    search = { protocol: "wg" };
    await mount();
    await make();
    listUsers.mockClear();
    getProfile.mockImplementation(() => new Promise((r) => setTimeout(() => r({ profile: { id: "prf_new" }, inbounds: [] }), 20))); // the network takes its time
    await click(button("Retry: de2"));
    await act(async () => void (await new Promise((r) => setTimeout(r, 60))));
    expect(button("Issue key")).toBeTruthy();
    expect(listUsers.mock.calls.map((c) => (c[0] as { groupId: string }).groupId)).toEqual(["grp_f", "grp_h"]);
  });

  it("asks for the people of 'Everyone' by the id the new group got", async () => {
    groupList = [];
    search = { protocol: "wg" };
    await mount();
    await make();
    expect(listUsers.mock.calls.map((c) => (c[0] as { groupId: string }).groupId)).toEqual(["grp_all"]);
  });

  it("takes the MTU and the keepalive of a pasted .conf, and its keys go nowhere", async () => {
    search = { protocol: "wg" };
    await mount();
    await click(button("Advanced"));
    await click(button("Fill from .conf"));
    await paste(wgConf);
    await click(button("Fill in"));
    expect([field("MTU")!.value, field("Persistent keepalive")!.value, area()!.value]).toEqual(["1380", "30", ""]);
    await make();
    const settings = JSON.parse(sent().settingsJson);
    expect(settings).toMatchObject({ version: "wg", mtu: 1380 });
    expect(settings.obfuscation).toEqual({ persistent_keepalive: "30" }); // the server keeps the rest neutral
    expect(JSON.stringify([createProfile.mock.calls, createInbound.mock.calls, search]) + document.body.innerHTML).not.toContain(secret);
  });

  it("sends what is typed: the MTU as a number, the keepalive on its own, and neither an emptied network nor an emptied keepalive", async () => {
    search = { protocol: "wg" };
    await mount();
    await click(button("Advanced"));
    await type(field("MTU"), "1300");
    await type(field("Persistent keepalive"), "40");
    await type(field("IPv4 network"), "10.66.8.0/22");
    await type(field("IPv4 network"), "");
    await type(field("IPv6 network"), "fd66::/64");
    await make();
    const settings = JSON.parse(sent().settingsJson);
    expect(settings).toEqual({ version: "wg", port: settings.port, mtu: 1300, subnet6: "fd66::/64", obfuscation: { persistent_keepalive: "40" } });
    createProfile.mockClear();
    act(() => root!.unmount());
    host!.remove();
    await mount();
    await click(button("Advanced"));
    await type(field("Persistent keepalive"), "");
    expect(field("Persistent keepalive")!.value).toBe("");
    await make();
    expect(JSON.parse(sent().settingsJson).obfuscation).toEqual({});
  });

  it("says what the server warns of, and shows a refusal of a field it does not have", async () => {
    previewWarnings = [
      { pointer: "/mtu", code: "mtu_ipv6_min", message: "", params: { mtu: "1200" } },
      { pointer: "/obfuscation/persistent_keepalive", code: "keepalive_over_nat", message: "", params: { max: "40" } },
    ];
    search = { protocol: "wg" };
    await mount();
    await click(button("Advanced"));
    await settle();
    expect(text()).toContain("MTU 1200 is below 1280: a config with an IPv6 route will not come up in the app.");
    expect(text()).toContain("Keepalive 40 s is longer than the UDP timeout of many NATs");
    act(() => root!.unmount());
    host!.remove();
    previewErrors = [
      { pointer: "/obfuscation/persistent_keepalive", code: "invalid", message: "", params: {} },
      { pointer: "/engine/other", code: "", message: "something else is wrong", params: {} },
    ];
    await mount();
    await settle();
    expect(text()).toContain("something else is wrong");
    await type(field("Persistent keepalive"), "70000");
    await settle();
    expect(text()).toContain("up to 65535"); // one number already: it is too big, not a range
    await type(field("Persistent keepalive"), "20-30");
    await settle();
    expect(text()).toContain("WireGuard takes one number of seconds, not a range");
  });

  it("a group with AmneziaWG only still lacks WireGuard, and no one is promised a key of their own", async () => {
    profileList = [
      { id: "prf_awg", name: "AWG 3.1", protocol: "awg", awgVersion: "3.1" },
      { id: "prf_wg", name: "NAS", protocol: "awg", awgVersion: "wg" },
    ];
    groupList = [group("grp_f", "friends", 14, ["prf_awg"]), group("grp_h", "family", 9, ["prf_wg"])];
    search = { protocol: "wg" };
    await mount();
    await next();
    await next();
    const ticked = (name: string) => [...document.querySelectorAll("[role=checkbox]")].find((x) => x.textContent?.includes(name))?.getAttribute("aria-checked");
    expect([ticked("friends"), ticked("family")]).toEqual(["true", "false"]);
    expect(text()).toContain("People can’t get this key themselves");
    expect(text()).not.toContain("get nothing");
  });

  it("an AmneziaWG .conf is not for this form, a WireGuard one is not for AmneziaWG's: each says so and takes nothing", async () => {
    search = { protocol: "wg" };
    await mount();
    await click(button("Advanced"));
    await click(button("Fill from .conf"));
    await paste(awgConf);
    expect(document.querySelector(".wg-n")?.textContent).toBe("This is AmneziaWGWireGuard and AmneziaWG cannot be turned into each otherMake an AmneziaWG profile");
    expect(button("Fill in")).toBeUndefined();
    act(() => root!.unmount());
    host!.remove();
    search = { protocol: "awg", node: "nod_1" };
    await mount();
    await click(button("All settings"));
    await click(button("Paste .conf"));
    await paste(wgConf);
    expect(document.querySelector(".wg-n")?.textContent).toContain("This is plain WireGuard");
    expect(button("Make a WireGuard profile")?.dataset.search).toBe('{"node":"nod_1","protocol":"wg"}'); // still that node's
    await click(button("Paste .conf"));
    await click(button("Paste .conf"));
    expect(area()!.value).toBe(""); // closed, the box forgets the text and the keys in it
    expect(generateObfuscation).not.toHaveBeenCalled();
  });
});

describe("leaving", () => {
  it("asks before leaving with something typed, and leaves at once with nothing", async () => {
    search = { protocol: "hysteria2" };
    await mount();
    await click(button("Profiles"));
    expect(text()).not.toContain("Leave without creating the profile?");
    await type(nameBox(), "x");
    await click(button("Profiles"));
    expect(text()).toContain("Leave without creating the profile?");
  });
});

describe("the new profile's URL", () => {
  it("keeps the node and a protocol id, and drops what is not one", () => {
    expect(validateNewProfileSearch({ node: "nod_1", protocol: "vless" })).toEqual({ node: "nod_1", protocol: "vless" });
    expect(validateNewProfileSearch({ protocol: "Robert'); DROP" })).toEqual({});
    expect(validateNewProfileSearch({ protocol: "vless", task: "cdn" })).toEqual({ protocol: "vless", task: "cdn" });
    expect(validateNewProfileSearch({ task: "cdn" })).toEqual({});
    expect(validateNewProfileSearch({ protocol: "awg", task: "fast" })).toEqual({ protocol: "awg" });
  });
});

describe("the run of the last step", () => {
  const real = () => createInbound.mock.calls.map((c) => c[0] as { validateOnly?: boolean; nodeId: string }).filter((a) => !a.validateOnly).map((a) => a.nodeId);
  const create = async () => {
    search = { protocol: "hysteria2" };
    await mount();
    await next();
    await next();
    await click(button("Create and put on 2 nodes"));
    await settle();
  };
  const asks = () => !window.dispatchEvent(new Event("beforeunload", { cancelable: true }));
  const check = createInbound.getMockImplementation;
  /** Leaves the page while the first node is being asked, does `meanwhile`, lets it answer: the nodes that were asked. */
  const leaveThen = async (meanwhile: () => void) => {
    let first: () => void = () => {};
    const usual = check()!;
    createInbound.mockImplementation((r: { nodeId: string; validateOnly?: boolean }) => (!r.validateOnly && r.nodeId === "nod_1" ? new Promise((done) => (first = () => done({ inbound: { id: "inb_nod_1" }, warnings: [] }))) : usual(r)));
    await create();
    act(() => root!.unmount());
    root = null;
    meanwhile();
    await act(async () => first());
    await settle();
    return real();
  };

  it("asks for nothing more once someone else is signed in (another tab shares the cookie)", async () => {
    expect(await leaveThen(() => void (adminId = "adm_2"))).toEqual(["nod_1"]);
    expect(asks()).toBe(false);
  });

  it("asks for nothing more once the session is over", async () => {
    expect(await leaveThen(() => void (adminId = ""))).toEqual(["nod_1"]);
  });

  it("stops following and says so when the session has ended", async () => {
    getProfile.mockRejectedValue(new ConnectError("not signed in", Code.Unauthenticated));
    await create();
    expect(text()).toContain("Session ended");
    expect(getProfile).toHaveBeenCalledTimes(1);
  });

  it("goes on when the page is left; closing the tab asks until every node has been asked", async () => {
    let first: () => void = () => {};
    const usual = check()!;
    createInbound.mockImplementation((r: { nodeId: string; validateOnly?: boolean }) => (!r.validateOnly && r.nodeId === "nod_1" ? new Promise((done) => (first = () => done({ inbound: { id: "inb_nod_1" }, warnings: [] }))) : usual(r)));
    await create();
    expect(document.querySelector(".pw-dn-t p")?.textContent).toBe("Installing…");
    expect(asks()).toBe(true);
    act(() => root!.unmount());
    root = null;
    await act(async () => first());
    await settle();
    expect(real()).toEqual(["nod_1", "nod_2"]);
    expect(asks()).toBe(false);
  });

  it("reads the nodes again after a read that failed", async () => {
    getProfile.mockRejectedValueOnce(new ConnectError("Failed to fetch", Code.Unavailable));
    await create();
    await act(async () => void (await new Promise((r) => setTimeout(r, 1700))));
    expect(text()).toContain("Runs on 2 nodes of 2");
  });

  it("an inbound that is there already is read, not taken as running", async () => {
    const usual = check()!;
    createInbound.mockImplementation((r: { nodeId: string; validateOnly?: boolean }) => (!r.validateOnly && r.nodeId === "nod_2" ? Promise.reject(new ConnectError("already_on_node", Code.AlreadyExists)) : usual(r)));
    getProfile.mockResolvedValue({ profile: { id: "prf_new" }, inbounds: [{ id: "inb_nod_1", nodeId: "nod_1", state: InboundState.ACTIVE, port: 443 }, { id: "inb_nod_2", nodeId: "nod_2", state: InboundState.FAILED, lastError: "listen udp :443: bind: address already in use", port: 443, protocol: "hysteria2" }] });
    await create();
    expect(text()).toContain("Runs on 1 node of 2: de2 — failed");
  });

  it.each([
    ["the wizard", askNew],
    ["“Put on nodes”", askPut],
  ] as const)("%s: a lost connection or the rate limit is no refusal of the node", async (_name, ask) => {
    for (const message of ["Failed to fetch", "HTTP 429"]) {
      createInbound.mockRejectedValueOnce(new ConnectError(message, Code.Unavailable));
      const r = await (ask as (q: object) => Promise<{ state: string }>)({ protocol: "hysteria2", settingsJson: "{}", profileId: "prf", nodeId: "nod_1", port: "", sni: "", anyway: false });
      expect(r.state).toBe("error");
    }
  });
});

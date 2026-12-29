import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { App } from "@/gen/mistgate/admin/v1/common_pb";
import { Platform } from "@/gen/mistgate/admin/v1/subscription_pb";
import { hideForTest, setHidden } from "@/lib/private";
import { appOf, knownApps } from "./known-apps";
import { validDownload, type Settings } from "./model";
import { PageTab } from "./page";

const updateSubscriptionSettings = vi.fn();
const getSubscriptionSettings = vi.fn();
const listDnsPresets = vi.fn();
vi.mock("@/lib/api", async (orig) => ({
  ...(await orig<object>()),
  subscriptions: {
    getSubscriptionSettings: (...a: unknown[]) => getSubscriptionSettings(...a),
    updateSubscriptionSettings: (...a: unknown[]) => updateSubscriptionSettings(...a),
  },
  dns: { listDnsPresets: (...a: unknown[]) => listDnsPresets(...a) },
  users: { listUsers: () => Promise.resolve({ users: [] }) },
}));

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  window.matchMedia = ((q: string) => ({ matches: true, media: q, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, onchange: null, dispatchEvent: () => false })) as never;
});

let root: Root | null = null;
let host: HTMLDivElement | null = null;
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  updateSubscriptionSettings.mockReset();
  getSubscriptionSettings.mockReset();
  listDnsPresets.mockReset();
});

const preset = (id: string, name: string) => ({ id, name, servers: [], split: [], splitDirect: false, isDefault: false });

const app = (platform: Platform, kind: App, name: string, extra: Partial<Settings["apps"][number]> = {}) => ({ platform, kind, name, downloadUrl: "https://example.com/" + name, addLinkTemplate: "", description: "", recommended: false, ...extra });

const settingsOf = (over: Partial<Settings> = {}): Settings =>
  ({
    title: "",
    announcement: "",
    supportUrl: "",
    updateIntervalHours: 12,
    serverNameTemplate: "{flag} {node}",
    rules: [],
    defaultDnsPresetId: "",
    apps: [app(Platform.WINDOWS, App.HAPP, "First"), app(Platform.IOS, App.HAPP, "Phone"), app(Platform.WINDOWS, App.HAPP, "Second"), app(Platform.WINDOWS, App.AMNEZIA, "Third")],
    userPage: { showAnnouncement: true, showSupport: true, showQr: true, allowDeviceSelfService: true },
    ...over,
  }) as Settings;

async function mount(settings: Settings) {
  getSubscriptionSettings.mockResolvedValue({ settings, effectiveTitle: "" });
  listDnsPresets.mockResolvedValue({ presets: [preset("dns_a", "Preset A"), preset("dns_b", "Preset B"), preset("dns_c", "Preset C")], providers: [], clientSupport: [] });
  updateSubscriptionSettings.mockImplementation(async (r: { settings: unknown }) => ({ settings: r.settings }));
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await act(async () => root!.render(<QueryClientProvider client={qc}><PageTab settings={settings} /></QueryClientProvider>));
  for (let i = 0; i < 3; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
}
const text = () => document.body.textContent ?? "";
const button = (label: string) => [...document.querySelectorAll("button")].find((b) => b.textContent?.trim() === label);
const labelled = (aria: string) => document.querySelector<HTMLElement>(`[aria-label="${aria}"]`);
const click = (b: Element | undefined | null) => act(async () => void b?.dispatchEvent(new MouseEvent("click", { bubbles: true })));
const switchOf = (label: string) => document.querySelector<HTMLElement>(`[role=switch][aria-label="${label}"]`);
const stripOn = () => document.querySelector(".sb-save")!.classList.contains("on");
const type = (el: HTMLInputElement, v: string) =>
  act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(el, v);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  });
const names = () => [...document.querySelectorAll<HTMLElement>(".sb-aph b")].map((b) => b.textContent);
const saved = () => (updateSubscriptionSettings.mock.calls[0]![0] as { settings: Settings }).settings;

describe("the password setting", () => {
  it("is on for a document that has no such key (the upgrade) and saves an explicit off", async () => {
    await mount(settingsOf());
    const sw = switchOf("Password on the page");
    expect(sw?.getAttribute("aria-checked")).toBe("true");
    expect(text()).toContain("Apps still fetch the subscription without one");
    await click(sw);
    await click(button("Save"));
    expect(saved().userPage?.requirePagePassword).toBe(false);
    expect(saved().userPage?.allowDeviceSelfService).toBe(true); // the other options go along unchanged
  });

  it("an explicit off reads as off", async () => {
    await mount(settingsOf({ userPage: { showAnnouncement: true, showSupport: true, showQr: true, allowDeviceSelfService: true, requirePagePassword: false } as Settings["userPage"] }));
    expect(switchOf("Password on the page")?.getAttribute("aria-checked")).toBe("false");
  });
});

describe("the DNS choice setting", () => {
  it("is off for a document that has no such key (the upgrade) and saves an explicit on without losing the others", async () => {
    await mount(settingsOf());
    const sw = switchOf("DNS choice on the page");
    expect(sw?.getAttribute("aria-checked")).toBe("false");
    expect(text()).toContain("keeps the choices already made");
    await click(sw);
    await click(button("Save"));
    expect(saved().userPage?.allowDnsChoice).toBe(true);
    expect(saved().userPage?.allowDeviceSelfService).toBe(true);
    expect(saved().userPage?.requirePagePassword).toBe(true);
  });

  it("an explicit on reads as on, an unchanged form has nothing to save, and off is saved as off", async () => {
    await mount(settingsOf({ userPage: { showAnnouncement: true, showSupport: true, showQr: true, allowDeviceSelfService: true, allowDnsChoice: true } as Settings["userPage"] }));
    const sw = switchOf("DNS choice on the page");
    expect(sw?.getAttribute("aria-checked")).toBe("true");
    expect(stripOn()).toBe(false);
    await click(sw);
    await click(button("Save"));
    expect(saved().userPage?.allowDnsChoice).toBe(false);
  });
});

describe("the node names setting", () => {
  it("is off for a document that has no such key, says what a person will see, and saves an explicit on without losing the others", async () => {
    await mount(settingsOf());
    const sw = switchOf("Show the node name and address");
    expect(sw?.getAttribute("aria-checked")).toBe("false");
    expect(text()).toContain("the node’s short name and the address their keys and links connect to");
    await click(sw);
    await click(button("Save"));
    expect(saved().userPage?.showNodeNames).toBe(true);
    expect(saved().userPage?.allowDnsChoice).toBe(false);
    expect(saved().userPage?.allowDeviceSelfService).toBe(true);
  });

  it("an explicit on reads as on, and off is saved as off", async () => {
    await mount(settingsOf({ userPage: { showAnnouncement: true, showSupport: true, showQr: true, allowDeviceSelfService: true, showNodeNames: true } as Settings["userPage"] }));
    const sw = switchOf("Show the node name and address");
    expect(sw?.getAttribute("aria-checked")).toBe("true");
    expect(stripOn()).toBe(false);
    await click(sw);
    await click(button("Save"));
    expect(saved().userPage?.showNodeNames).toBe(false);
  });
});

describe("the apps list", () => {
  it("names the kinds by what they do, not by an app", async () => {
    await mount(settingsOf());
    expect(text()).toContain("By subscription link");
    expect(text()).toContain("AmneziaWG key");
  });

  it("a description and the recommended mark are saved, the description trimmed", async () => {
    await mount(settingsOf());
    await click(document.querySelector(".sb-aph")); // the first card
    const desc = document.querySelectorAll<HTMLInputElement>("input[maxlength='80']");
    expect(desc).toHaveLength(1);
    expect(desc[0]!.maxLength).toBe(80);
    await type(desc[0]!, "  Two protocols in one app  ");
    expect(text()).toContain("28/80");
    await click([...document.querySelectorAll("[role=checkbox]")].find((s) => s.textContent?.includes("Recommended")));
    await click(button("Save"));
    const a = saved().apps[0]!;
    expect(a).toMatchObject({ name: "First", description: "Two protocols in one app", recommended: true });
    expect(saved().apps[2]).toMatchObject({ name: "Second", description: "", recommended: false });
  });

  it("an app moves one place up or down the list, the first and the last stay put", async () => {
    await mount(settingsOf());
    await click(document.querySelector(".sb-aph")); // the first card holds the arrows
    expect(names()).toEqual(["First", "Phone", "Second", "Third"]);
    expect(labelled("Move First up")?.getAttribute("aria-disabled")).toBe("true");
    await click(labelled("Move First down"));
    expect(names()).toEqual(["Phone", "First", "Second", "Third"]);
    await click(button("Save"));
    expect(saved().apps.map((x) => x.name)).toEqual(["Phone", "First", "Second", "Third"]);
  });

  it("the grip moves a card with the arrow keys", async () => {
    await mount(settingsOf());
    const grip = document.querySelectorAll<HTMLElement>(".sb-grip")[2]!;
    await act(async () => void grip.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowUp", bubbles: true })));
    expect(names()).toEqual(["First", "Second", "Phone", "Third"]);
  });

  it("several apps of one kind on one platform are fine, and a new app starts without description or badge", async () => {
    await mount(settingsOf({ apps: [] }));
    await click(button("Add app"));
    await click(button("Add app"));
    expect(document.querySelectorAll(".sb-ap")).toHaveLength(2);
    expect(document.querySelectorAll("input[maxlength='60']")).toHaveLength(1); // the new card is the one that is open
    expect(text()).toContain("0/80");
  });
});

const tick = (ms = 10) => act(async () => void (await new Promise((r) => setTimeout(r, ms))));
/** Base UI opens a Select on the press and takes an option on the release. */
const press = (el: Element) =>
  act(async () => {
    for (const ev of ["pointerdown", "mousedown", "pointerup", "mouseup", "click"]) el.dispatchEvent(new MouseEvent(ev, { bubbles: true, button: 0 }));
  });
// a closed list may linger in the document: the options of one Select are the ones in its own listbox (id = trigger id + "-list")
const options = (label: string) => [...(document.getElementById(`${labelled(label)!.id}-list`)?.querySelectorAll("[role=option]") ?? [])];
async function open(label: string) {
  await press(labelled(label)!);
  for (let i = 0; i < 100 && options(label).length === 0; i++) await tick(10); // the popup opens asynchronously
}
/** The platform and the kind are segments: press the one with this text. */
const segment = (label: string, word: string) => click([...(document.querySelector(`[aria-label="${label}"]`)?.querySelectorAll("[role=radio]") ?? [])].find((r) => r.textContent === word));
/** Opens a Select by its label and takes the option with this text. */
async function choose(label: string, optionText: string) {
  await open(label);
  const option = options(label).find((o) => o.textContent?.trim() === optionText);
  expect(option, `option ${optionText}`).toBeDefined();
  await press(option!);
  for (let i = 0; i < 100 && labelled(label)?.textContent?.trim() !== optionText; i++) await tick(10); // the value lands
}
/** What a Select offers, in order (the first option is taken afterwards, which closes the list: the blank choice or the first platform). */
async function optionTexts(label: string) {
  await open(label);
  const out = options(label).map((o) => o.textContent?.trim() ?? "");
  await choose(label, out[0]!);
  return out;
}

describe("the known-apps picker", () => {
  it("fills a new card from a known app for the chosen platform, and the card stays editable", async () => {
    await mount(settingsOf({ apps: [] }));
    await segment("Platform", "Windows");
    await choose("Known app", "kl!ck");
    expect(labelled("Takes")).toBeNull(); // a known app brings its own kind
    await click(button("Add app"));
    const inputs = [...document.querySelectorAll<HTMLInputElement>("input")].map((i) => i.value);
    expect(inputs).toContain("kl!ck");
    expect(inputs).toContain("https://github.com/vbu00/klick/releases/latest");
    expect(inputs).toContain("klick://add?url={url_enc}&name={name_enc}");
    expect(text()).toContain("By subscription link");
    await type(document.querySelector<HTMLInputElement>("input[maxlength='60']")!, "kl!ck 0.5");
    await click(button("Save"));
    expect(saved().apps).toEqual([{ platform: Platform.WINDOWS, kind: App.HAPP, name: "kl!ck 0.5", downloadUrl: "https://github.com/vbu00/klick/releases/latest", addLinkTemplate: "klick://add?url={url_enc}&name={name_enc}", description: "", recommended: false }]);
  });

  it("offers the apps that exist on the platform: kl!ck on a computer, not on a phone", async () => {
    await mount(settingsOf({ apps: [] }));
    expect(await optionTexts("Known app")).toEqual(["Custom app, fill in by hand", "Happ", "AmneziaVPN", "Hiddify", "sing-box"]); // iOS, the platform it opens on
    await segment("Platform", "macOS");
    expect(await optionTexts("Known app")).toEqual(["Custom app, fill in by hand", "kl!ck", "Happ", "AmneziaVPN", "Clash Verge Rev", "FlClash", "Hiddify", "sing-box"]);
  });

  it("an AmneziaVPN pick is the key kind and has no add link; a change of platform takes the pick back to a blank card", async () => {
    await mount(settingsOf({ apps: [] }));
    await segment("Platform", "Android");
    await choose("Known app", "AmneziaVPN");
    await click(button("Add app"));
    await segment("Platform", "Windows"); // the same pick has a build here too, so it stays
    await click(button("Add app"));
    await choose("Known app", "kl!ck");
    await segment("Platform", "iOS"); // kl!ck has no iOS build: back to the blank card and its kind choice
    expect(labelled("Takes")).not.toBeNull();
    await click(button("Add app"));
    await type(document.querySelector<HTMLInputElement>("input[maxlength='60']")!, "Mine"); // a blank card cannot be saved (the new card is the one open)
    await click(button("Save"));
    expect(saved().apps).toMatchObject([
      { platform: Platform.ANDROID, kind: App.AMNEZIA, name: "AmneziaVPN", downloadUrl: "https://play.google.com/store/apps/details?id=org.amnezia.vpn", addLinkTemplate: "" },
      { platform: Platform.WINDOWS, kind: App.AMNEZIA, name: "AmneziaVPN", downloadUrl: "https://amnezia.org/downloads", addLinkTemplate: "" },
      { platform: Platform.IOS, kind: App.HAPP, name: "Mine", downloadUrl: "", addLinkTemplate: "" },
    ]);
  });
});

describe("the known-apps catalog", () => {
  it("only holds download links the panel accepts and add-link templates with a real scheme and known placeholders", () => {
    const placeholders = new Set(["{url}", "{url_enc}", "{name_enc}"]);
    for (const k of knownApps) {
      expect(Object.keys(k.downloads).length, k.id).toBeGreaterThan(0);
      for (const u of Object.values(k.downloads)) expect(validDownload(u) && u.startsWith("https://"), `${k.id} ${u}`).toBe(true);
      if (k.addLinkTemplate) {
        expect(k.addLinkTemplate, k.id).toMatch(/^[a-z][a-z0-9+.-]{1,31}:\/\/\S+$/);
        for (const m of k.addLinkTemplate.match(/\{[^{}]*\}/g) ?? []) expect(placeholders.has(m), `${k.id} ${m}`).toBe(true);
      }
    }
  });

  it("offers no app whose add-link scheme is not confirmed (Streisand, Shadowrocket)", () => {
    expect(knownApps.map((k) => k.id)).not.toEqual(expect.arrayContaining(["streisand"]));
    expect(knownApps.map((k) => k.id)).not.toEqual(expect.arrayContaining(["shadowrocket"]));
    expect(knownApps.some((k) => /^(streisand|sub):/.test(k.addLinkTemplate ?? ""))).toBe(false);
  });

  it("has the official sing-box apps with their remote-profile import (sing-box.sagernet.org/clients/)", () => {
    const sb = knownApps.find((k) => k.id === "sing-box")!;
    expect(sb.addLinkTemplate).toBe("sing-box://import-remote-profile?url={url_enc}#{name_enc}");
    expect(Object.keys(sb.downloads).map(Number).sort()).toEqual([Platform.IOS, Platform.ANDROID, Platform.MACOS].sort());
    expect(appOf("sing-box", Platform.ANDROID)).toMatchObject({ kind: App.HAPP, name: "sing-box", downloadUrl: "https://play.google.com/store/apps/details?id=io.nekohasekai.sfa" });
    expect(appOf("sing-box", Platform.MACOS)?.downloadUrl).toBe("https://github.com/SagerNet/sing-box/releases/latest"); // SFM: the App Store build is iOS and tvOS only
    expect(appOf("sing-box", Platform.WINDOWS)).toBeNull();
  });

  it("kl!ck is on Windows and macOS only; the defaults' Happ and AmneziaVPN links are the catalog's", () => {
    expect(Object.keys(knownApps.find((k) => k.id === "klick")!.downloads).map(Number).sort()).toEqual([Platform.WINDOWS, Platform.MACOS].sort());
    expect(appOf("happ", Platform.WINDOWS)).toMatchObject({ downloadUrl: "https://github.com/Happ-proxy/happ-desktop/releases/latest/download/setup-Happ.x64.exe", addLinkTemplate: "happ://add/{url}" });
    expect(appOf("amnezia", Platform.LINUX)).toMatchObject({ kind: App.AMNEZIA, downloadUrl: "https://amnezia.org/downloads" });
    expect(appOf("klick", Platform.IOS)).toBeNull();
  });
});
describe("the DNS offer for the apps on the link", () => {
  const on = (linkDns?: Settings["linkDns"]) =>
    settingsOf({ userPage: { showAnnouncement: true, showSupport: true, showQr: true, allowDeviceSelfService: true, allowDnsChoice: true } as Settings["userPage"], ...(linkDns && { linkDns }) });
  const box = (aria: string) => document.querySelector<HTMLElement>(`[role=checkbox][aria-label="${aria}"]`);
  const ticked = () => [...document.querySelectorAll<HTMLElement>("[role=checkbox][aria-label^=Offer]")].filter((c) => c.getAttribute("aria-checked") === "true").map((c) => c.getAttribute("aria-label"));
  const settle = async () => {
    for (let i = 0; i < 3; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
  };

  it("is always there; dimmed while the choice is off, with what it reaches and what goes first", async () => {
    await mount(settingsOf());
    await settle();
    expect(text()).toContain("DNS for the apps on the link");
    expect(text()).toContain("One DNS for all servers in Happ, the Mihomo apps, Xray JSON and sing-box.");
    expect(document.querySelector(".sb-dl")!.classList.contains("off")).toBe(true);
    expect(text()).toContain("DNS choice on the page is off: the list is saved and comes back when you turn it on");
    await click(switchOf("DNS choice on the page"));
    expect(document.querySelector(".sb-dl")!.classList.contains("off")).toBe(false);
    expect(text()).toContain("Without a default, a person who picked nothing gets the preset of their user, group or instance.");
  });

  it("ticks presets in their order, marks a default and saves them with the settings", async () => {
    await mount(on());
    await click(box("Offer Preset C"));
    await click(box("Offer Preset A"));
    await click(labelled("Default: Preset A"));
    await click(labelled("Move Preset A up"));
    expect(ticked()).toEqual(["Offer Preset A", "Offer Preset C"]);
    expect(text()).toContain("2 of 20");
    await click(button("Save"));
    expect(saved().linkDns).toEqual({ presetIds: ["dns_a", "dns_c"], defaultPresetId: "dns_a" });
    expect(saved().userPage?.allowDnsChoice).toBe(true);
  });

  it("reads a saved offer back; unticking the default leaves no default; the other settings go along with it", async () => {
    await mount(on({ presetIds: ["dns_b", "dns_a"], defaultPresetId: "dns_b" }));
    expect(ticked()).toEqual(["Offer Preset B", "Offer Preset A"]);
    expect(labelled("Default: Preset B")!.getAttribute("aria-pressed")).toBe("true");
    await click(box("Offer Preset B"));
    await click(button("Save"));
    expect(saved().linkDns).toEqual({ presetIds: ["dns_a"], defaultPresetId: "" });
    expect(saved().apps).toHaveLength(4);
  });
});

describe("while personal info is hidden", () => {
  it("“Show” of the preview loads the page again: the browser asks while there are changes that are not saved", async () => {
    const asks = () => (setHidden(false), !window.dispatchEvent(new Event("beforeunload", { cancelable: true })));
    hideForTest(true);
    try {
      await mount(settingsOf());
      expect(asks()).toBe(false);
      await click(switchOf("Password on the page"));
      expect(asks()).toBe(true);
      await click(button("Discard"));
      expect(asks()).toBe(false);
    } finally {
      hideForTest(false);
    }
  });
});

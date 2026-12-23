import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { en } from "@/i18n/en";
import { fa } from "@/i18n/fa";
import { ru } from "@/i18n/ru";
import { tr } from "@/i18n/tr";
import { zh } from "@/i18n/zh";
import { DnsOptionsCard } from "./dns-options";

// Node → Settings → "DNS choice on the user page": what the node offers a person, in order, and the default.

const listDnsPresets = vi.fn();
const listNodeDnsOptions = vi.fn();
const setNodeDnsOptions = vi.fn();
const me = vi.fn();
vi.mock("@/lib/api", () => ({
  dns: {
    listDnsPresets: (...a: unknown[]) => listDnsPresets(...a),
    listNodeDnsOptions: (...a: unknown[]) => listNodeDnsOptions(...a),
    setNodeDnsOptions: (...a: unknown[]) => setNodeDnsOptions(...a),
  },
  auth: { me: (...a: unknown[]) => me(...a) },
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
  for (const m of [listDnsPresets, listNodeDnsOptions, setNodeDnsOptions, me]) m.mockReset();
});

const preset = (id: string, name: string, blockAds = false) => ({ id, name, servers: [], split: [], splitDirect: false, isDefault: false, blockAds });
const presets = [preset("dns_a", "Preset A"), preset("dns_b", "Preset B"), preset("dns_c", "Preset C")];

async function mount(role: number, offered: { presetIds: string[]; defaultPresetId: string } | null = { presetIds: ["dns_b"], defaultPresetId: "" }, list = presets, edition: object = {}) {
  me.mockResolvedValue({ admin: { id: "adm_1", role }, ...edition });
  listDnsPresets.mockResolvedValue({ presets: list, providers: [], clientSupport: [] });
  listNodeDnsOptions.mockResolvedValue({
    nodes: [{ nodeId: "nod_2", presetIds: ["dns_c"], defaultPresetId: "dns_c" }, ...(offered ? [{ nodeId: "nod_1", ...offered }] : [])],
  });
  setNodeDnsOptions.mockResolvedValue({});
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <DnsOptionsCard nodeId="nod_1" />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  for (let i = 0; i < 4; i++) await settle();
}
const settle = () => act(async () => void (await new Promise((r) => setTimeout(r, 0))));
const text = () => document.body.textContent ?? "";
const button = (label: string) => [...document.querySelectorAll("button")].find((b) => b.textContent?.trim() === label);
const input = (aria: string) => document.querySelector<HTMLElement>(`[aria-label="${aria}"]`);
const checked = (el: Element | null | undefined) => el?.getAttribute("aria-checked") === "true";
const locked = (el: Element | null | undefined) => !!el && (el.hasAttribute("disabled") || el.hasAttribute("data-disabled") || el.getAttribute("aria-disabled") === "true");
const labelled = (aria: string) => document.querySelector<HTMLElement>(`[aria-label="${aria}"]`);
const click = async (el: Element | null | undefined) => {
  await act(async () => void el?.dispatchEvent(new MouseEvent("click", { bubbles: true })));
  for (let i = 0; i < 3; i++) await settle();
};
const order = () => [...document.querySelectorAll<HTMLElement>("[role=switch]")].filter((c) => checked(c)).map((c) => c.getAttribute("aria-label"));

describe("DNS choice on the user page (node)", () => {
  const blocking = [...presets, preset("dns_builtin_ads_device", "Без рекламы на устройстве", true)];

  it("says which keys get a DNS per node, in one sentence", async () => {
    await mount(1, undefined, blocking);
    expect(text()).toContain("DNS choice on the user page");
    expect(text()).toContain("Per node, DNS works for AmneziaWG and TrustTunnel keys; the apps on the link have one for all nodes");
    expect(text()).not.toContain(en["subs.dnsOpt.warn"]);
    expect(text()).not.toContain(en["subs.dns.awgNoBlock"]);
  });

  it("on the Cloudflare edition names AmneziaWG keys alone, which do not block ads and Max once a preset does", async () => {
    const edge = { edition: "edge", unavailable: ["trusttunnel", "node_blocking"] };
    await mount(1, undefined, presets, edge);
    expect(text()).toContain("Per node it works only for AmneziaWG keys.");
    expect(text()).not.toContain("TrustTunnel");
    expect(text()).not.toContain(en["subs.dns.awgNoBlock"]);
    act(() => root?.unmount());
    host?.remove();
    await mount(1, undefined, blocking, edge);
    expect(text()).toContain("AmneziaWG keys take only the resolvers: ads and Max are not blocked there.");
  });

  it.each(Object.entries({ en, ru, zh, fa, tr }))("names the tab of the Cloudflare sentence as the menu does (%s)", (lang, m) => {
    const way = `${m["nav.subscriptions"]} ${lang === "fa" ? "←" : "→"} ${m["subs.tab.page"]}`;
    const [, after] = m["subs.dnsOpt.warn"].split(way);
    expect(after).toMatch(/^(\.|」| بده| bölümünde)/); // the whole name, not the start of a longer one
  });

  it("sends the offered presets in the owner's order and the default, and reads only its own node", async () => {
    await mount(1);
    expect(order()).toEqual(["Offer Preset B"]); // the other node's Preset C is not shown as offered here
    await click(input("Offer Preset A"));
    expect(order()).toEqual(["Offer Preset B", "Offer Preset A"]);
    await click(labelled("Move Preset A up"));
    expect(order()).toEqual(["Offer Preset A", "Offer Preset B"]);
    expect(labelled("Move Preset A up")?.hasAttribute("disabled")).toBe(true); // first
    await click(input("Default: Preset B"));
    await click(button("Save"));
    expect(setNodeDnsOptions).toHaveBeenCalledWith({ nodeId: "nod_1", presetIds: ["dns_a", "dns_b"], defaultPresetId: "dns_b" });
  });

  it("drops the default when its preset is no longer offered, and an empty list is a valid save", async () => {
    await mount(1, { presetIds: ["dns_b"], defaultPresetId: "dns_b" });
    expect(checked(input("Default: Preset B"))).toBe(true);
    await click(input("Offer Preset B"));
    expect(text()).toContain(en["subs.dnsOpt.nothing"]);
    await click(button("Save"));
    expect(setNodeDnsOptions).toHaveBeenCalledWith({ nodeId: "nod_1", presetIds: [], defaultPresetId: "" });
  });

  it("has nothing to save until something changes, and a node without a record offers nothing", async () => {
    await mount(1, null);
    expect(order()).toEqual([]);
    expect(button("Save")?.hasAttribute("disabled")).toBe(true);
  });

  it("is read-only for a helper: no save, no reordering, the boxes are locked", async () => {
    await mount(2);
    expect(text()).toContain(en["subs.dnsOpt.ownerOnly"]);
    expect(button("Save")).toBeUndefined();
    expect(labelled("Move Preset B up")).toBeNull();
    expect(locked(input("Offer Preset A"))).toBe(true);
    expect(locked(input("Default: Preset B"))).toBe(true);
    expect(text()).toContain(en["subs.dnsOpt.note"]); // still shown
  });
});

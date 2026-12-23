import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { isFresh, resetFresh } from "@/components/fx/registry";
import { ToastProvider } from "@/components/ui/toast";
import { App } from "@/gen/mistgate/admin/v1/common_pb";
import type { Group } from "@/gen/mistgate/admin/v1/group_pb";
import { QuotaReset } from "@/gen/mistgate/admin/v1/user_pb";
import { CreateUserModal } from "./create-user";

const listGroups = vi.fn();
const listProfiles = vi.fn();
const createUser = vi.fn();
vi.mock("@/lib/api", async (orig) => ({
  ...(await orig<object>()),
  groups: { listGroups: (...a: unknown[]) => listGroups(...a), createGroup: vi.fn(), updateGroup: vi.fn() },
  profiles: { listProfiles: (...a: unknown[]) => listProfiles(...a), listProtocols: () => Promise.resolve({ protocols: [{ id: "hysteria2", apps: [App.HAPP] }, { id: "awg", apps: [App.AMNEZIA] }] }) },
  nodes: { listNodes: () => Promise.resolve({ nodes: [] }) },
  users: { createUser: (...a: unknown[]) => createUser(...a) },
  dns: { listDnsPresets: () => Promise.resolve({ presets: [], providers: [], clientSupport: [] }) },
  subscriptions: { getSubscriptionSettings: () => Promise.resolve({ settings: { apps: [{ kind: App.HAPP, name: "Happ" }] }, effectiveTitle: "" }) },
}));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, params, className }: { children?: ReactNode; to: string; params?: { section: string }; className?: string }) => (
    <a href={params ? to.replace("$section", params.section) : to} className={className}>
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
  for (const m of [listGroups, listProfiles, createUser]) m.mockReset();
});

const group = (over: Record<string, unknown> = {}) =>
  ({ id: "grp_all", name: "Все", profileIds: ["p_hy"], userCount: 5, extraUserCount: 0, dnsPresetId: "", happNodes: 2, amneziaNodes: 0, ...over }) as unknown as Group;
const profiles = [{ id: "p_hy", name: "hy2 · 443", protocol: "hysteria2" }];

async function mount(groups: Group[], ps = profiles) {
  listGroups.mockResolvedValue({ groups });
  listProfiles.mockResolvedValue({ profiles: ps });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <CreateUserModal open onOpenChange={() => {}} onCreated={() => {}} />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  await settle();
}
const settle = async () => {
  for (let i = 0; i < 5; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
};
const text = () => document.body.textContent ?? "";
const button = (label: string) => [...document.querySelectorAll("button")].find((b) => b.textContent?.trim() === label);
const groupButton = (name: string) => [...document.querySelectorAll("button[aria-pressed]")].find((b) => b.querySelector("b")?.textContent === name);
const click = (b: Element | undefined | null) => act(async () => void b?.dispatchEvent(new MouseEvent("click", { bubbles: true })));
const switches = () => [...document.querySelectorAll("[role=switch]")].map((s) => s.getAttribute("aria-checked"));
const type = (el: HTMLInputElement, value: string) =>
  act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(el, value);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  });

describe("the new user form", () => {
  it("starts in “Everyone”, says what the person gets, and switches off the way the group gives nothing for", async () => {
    createUser.mockResolvedValue({});
    await mount([group({ id: "grp_f", name: "friends", amneziaNodes: 1 }), group()]);
    expect(groupButton("Все")?.getAttribute("aria-pressed")).toBe("true");
    expect(groupButton("friends")?.getAttribute("aria-pressed")).toBe("false");
    // what the person gets, in the preview: the subscription on two nodes, and nothing for the keys (no AmneziaWG runs on a node)
    const preview = document.querySelector("aside")!.textContent!;
    expect(preview).toContain("Subscription");
    expect(preview).toContain("2 nodes");
    expect(preview).not.toContain("AmneziaVPN keys");
    // "all nodes" on, then Happ on, AmneziaVPN off with the reason, Telegram off, TrustTunnel off, the Mistgate app on
    expect(switches()).toEqual(["true", "true", "false", "false", "false", "true"]); // all nodes, link, AmneziaVPN, Telegram, TrustTunnel, Mistgate app
    expect(text()).toContain("Off: no AmneziaWG or WireGuard of the group runs on an enabled node");
    expect(text()).not.toContain("gets nothing yet");

    await type(document.querySelector<HTMLInputElement>("input[placeholder='For example, carol']")!, "carol");
    await click(button("Create"));
    await settle();
    expect(createUser).toHaveBeenCalledWith(expect.objectContaining({ name: "carol", groupId: "grp_all", apps: { happ: true, amnezia: false, telegram: false, mistgate: true } }));
  });

  it("keeps the draft and links to Domains if the subscription address is not ready", async () => {
    createUser.mockRejectedValue(new ConnectError("sub_address_missing", Code.FailedPrecondition));
    await mount([group()]);
    const name = document.querySelector<HTMLInputElement>("input[placeholder='For example, carol']")!;
    await type(name, "carol");
    await click(button("Create"));
    await settle();
    expect(name.value).toBe("carol");
    expect(document.querySelector('a[href="/settings/domains"]')?.textContent).toBe("Settings → Domains");
    expect(text()).not.toContain("mistgate setup");
  });

  it("offers the Mistgate app on for the new person, switches it off alone, and locks it while the subscription link is off", async () => {
    createUser.mockResolvedValue({});
    await mount([group()]);
    const mistgate = () => document.querySelector<HTMLElement>("[data-app=mistgate]")!;
    const mgSwitch = () => mistgate().querySelector<HTMLElement>("[role=switch]")!;
    expect(mistgate().textContent).toContain("Mistgate app");
    expect(mgSwitch().getAttribute("aria-checked")).toBe("true");
    await click(mgSwitch());
    expect(mgSwitch().getAttribute("aria-checked")).toBe("false");
    await type(document.querySelector<HTMLInputElement>("input[placeholder='For example, carol']")!, "carol");
    await click(button("Create"));
    await settle();
    expect(createUser).toHaveBeenLastCalledWith(expect.objectContaining({ apps: { happ: true, amnezia: false, telegram: false, mistgate: false } }));

    // the subscription link off (AmneziaVPN on instead): the app rides on the link, so its row is locked and says so
    await click(mgSwitch()); // back on
    const rows = [...document.querySelectorAll("label")].filter((l) => l.querySelector("[role=switch]") && !l.closest("[data-app=mistgate]"));
    await click(rows[1]!.querySelector("[role=switch]")); // AmneziaVPN on
    await click(rows[0]!.querySelector("[role=switch]")); // the link off
    expect(mistgate().getAttribute("data-state")).toBe("locked");
    expect(mgSwitch().hasAttribute("data-disabled")).toBe(true);
    expect(mistgate().textContent).toContain("turn that on first");
  });

  it("marks the new person fresh, so their row sweeps in once when the list shows it", async () => {
    resetFresh();
    createUser.mockResolvedValue({ user: { id: "usr_new", name: "carol", usedBytes: 0n, quotaBytes: 0n, nextResetUnix: 0n, expiresUnix: 0n, lastSeenUnix: 0n, speedLimitBps: 0n, deviceSpeedLimitBps: 0n, createdUnix: 0n }, subscriptionUrl: "https://x/s", pagePassword: "" });
    await mount([group()]);
    await type(document.querySelector<HTMLInputElement>("input[placeholder='For example, carol']")!, "carol");
    expect(isFresh("user", "usr_new")).toBe(false);
    await click(button("Create"));
    await settle();
    expect(isFresh("user", "usr_new")).toBe(true);
    resetFresh();
  });

  it("says in red when the group gives nothing at all, and leaves Happ on", async () => {
    await mount([group({ happNodes: 0, amneziaNodes: 0 })]);
    expect(document.querySelector("aside")!.textContent).toContain("This person gets nothing yet: no enabled node has a profile from the group “Все”.");
    expect(switches().slice(1, 3)).toEqual(["true", "false"]);
  });

  it("offers the new-group window only when there is no group at all, and asks no DNS of a group", async () => {
    await mount([]);
    expect(text()).toContain("Create a group first");
    // one DNS choice, the person's own, waiting under "More" (the group's is not asked here)
    await click(button("More"));
    expect(document.querySelectorAll("[aria-label='DNS']")).toHaveLength(1);
    expect(document.querySelector("[data-shot=new-group]")).toBeNull();
    await click(button("New group"));
    expect(document.querySelector("[data-shot=new-group]")).not.toBeNull();
  });

  it("offers the two speed limits under “More”, both off by default, and sends them in bit/s", async () => {
    createUser.mockResolvedValue({});
    await mount([group()]);
    await click(button("More"));
    const more = button("More")!.nextElementSibling as HTMLElement;
    expect(more.textContent).toContain("Speed per person");
    expect(more.textContent).toContain("all devices on one node");
    expect(more.textContent).toContain("Speed per device");
    expect(more.textContent).toContain("each device on its own");
    expect(more.textContent?.match(/experimental/g)).toHaveLength(1); // one mark for the pair
    // the DNS keeps one line; when it reaches the apps and what "empty" means are behind the (i)
    expect(more.querySelector("button[aria-label^='When it arrives']")?.getAttribute("aria-label")).toContain("Empty means the group’s preset");
    const step = (label: string) => click(document.querySelector(`[aria-label='${label}']`));
    const preset = (name: string, label: string) => click([...document.querySelectorAll(`[aria-label='${name}'] [role=radio]`)].find((r) => r.textContent === label));
    expect([...more.querySelectorAll("[aria-label='Speed per device'] [role=radio]")].find((r) => r.getAttribute("aria-checked") === "true")?.textContent).toBe("no limit");
    await type(document.querySelector<HTMLInputElement>("input[placeholder='For example, carol']")!, "alice");
    await click(button("Create"));
    await settle();
    expect(createUser).toHaveBeenLastCalledWith(expect.objectContaining({ speedLimitBps: 0n, deviceSpeedLimitBps: 0n }));

    // a preset, then a value of its own on the stepper that "Other" opens (5 at a time)
    await preset("Speed per person", "20");
    await preset("Speed per device", "Other");
    await step("Increase Speed per device");
    await step("Increase Speed per device");
    expect([...more.querySelectorAll("[aria-label='Speed per person'] [role=radio]")].find((r) => r.getAttribute("aria-checked") === "true")?.textContent).toBe("20");
    expect(more.textContent).toContain("10 Mbit/s");
    await click(button("Create"));
    await settle();
    expect(createUser).toHaveBeenLastCalledWith(expect.objectContaining({ name: "alice", speedLimitBps: 20_000_000n, deviceSpeedLimitBps: 10_000_000n }));
  });

  it("resets the quota every month by default, and sends the period picked instead", async () => {
    createUser.mockResolvedValue({});
    await mount([group()]);
    await click(button("More"));
    const trigger = document.querySelector<HTMLElement>("[aria-label='Resets']")!;
    expect(trigger.textContent).toContain("Monthly");
    expect(text()).toContain("per month");
    await type(document.querySelector<HTMLInputElement>("input[placeholder='For example, carol']")!, "alice");
    await click(button("Create"));
    await settle();
    expect(createUser).toHaveBeenLastCalledWith(expect.objectContaining({ name: "alice", quotaReset: QuotaReset.MONTH, quotaBytes: 100_000_000_000n }));

    // from the keyboard: the list opens on ArrowDown
    await act(async () => {
      trigger.focus();
      trigger.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true }));
    });
    await settle();
    const options = () => [...document.querySelectorAll<HTMLElement>("[role=option]")];
    // four periods, each with when it happens; the 30-day one only for a person who already has it
    expect(options().map((o) => o.textContent)).toEqual(["Dailyat 00:00 UTC", "Weeklyon Monday, 00:00 UTC", "Monthlyon the 1st, 00:00 UTC", "Neveronly with “Reset traffic”"]);
    await act(async () => options()[1]!.click());
    await settle();
    expect(trigger.textContent).toContain("Weekly");
    expect(text()).toContain("per week");
    await click(button("Create"));
    await settle();
    expect(createUser).toHaveBeenLastCalledWith(expect.objectContaining({ quotaReset: QuotaReset.WEEK }));
  });

  it("without a profile says to make one first, with the way to Profiles", async () => {
    await mount([group({ profileIds: [], happNodes: 0 })], []);
    expect(text()).toContain("Create a profile first and put it on a node.");
    expect(document.querySelector("a[href='/profiles']")?.textContent).toContain("Profiles");
  });
});

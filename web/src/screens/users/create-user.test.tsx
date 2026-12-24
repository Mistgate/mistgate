import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, useState, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { isFresh, resetFresh } from "@/components/fx/registry";
import { ToastProvider } from "@/components/ui/toast";
import { App } from "@/gen/mistgate/admin/v1/common_pb";
import type { Group } from "@/gen/mistgate/admin/v1/group_pb";
import { PagePasswordAction, QuotaReset, UserStatus } from "@/gen/mistgate/admin/v1/user_pb";
import { CreateUserModal } from "./create-user";

const listGroups = vi.fn();
const listProfiles = vi.fn();
const createUser = vi.fn();
const getSubscriptionLink = vi.fn();
const updateUser = vi.fn();
let client: QueryClient;
vi.mock("@/lib/api", async (orig) => ({
  ...(await orig<object>()),
  groups: { listGroups: (...a: unknown[]) => listGroups(...a), createGroup: vi.fn(), updateGroup: vi.fn() },
  profiles: { listProfiles: (...a: unknown[]) => listProfiles(...a), listProtocols: () => Promise.resolve({ protocols: [{ id: "hysteria2", apps: [App.HAPP] }, { id: "awg", apps: [App.AMNEZIA] }] }) },
  nodes: { listNodes: () => Promise.resolve({ nodes: [] }) },
  users: { createUser: (...a: unknown[]) => createUser(...a), getSubscriptionLink: (...a: unknown[]) => getSubscriptionLink(...a), updateUser: (...a: unknown[]) => updateUser(...a) },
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
  for (const m of [listGroups, listProfiles, createUser, getSubscriptionLink, updateUser]) m.mockReset();
});

const group = (over: Record<string, unknown> = {}) =>
  ({ id: "grp_all", name: "Все", profileIds: ["p_hy"], userCount: 5, extraUserCount: 0, dnsPresetId: "", happNodes: 2, amneziaNodes: 0, ...over }) as unknown as Group;
const profiles = [{ id: "p_hy", name: "hy2 · 443", protocol: "hysteria2" }];

// the page the window lives on: closed, it can be opened again
function Page() {
  const [open, setOpen] = useState(true);
  return (
    <>
      <button type="button" onClick={() => setOpen(true)}>
        open again
      </button>
      <CreateUserModal open={open} onOpenChange={setOpen} onCreated={() => {}} />
    </>
  );
}

async function mount(groups: Group[], ps = profiles) {
  listGroups.mockResolvedValue({ groups });
  listProfiles.mockResolvedValue({ profiles: ps });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = (client = new QueryClient({ defaultOptions: { queries: { retry: false } } }));
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <Page />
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

describe("the window of the person just made: “Done” and “Link and QR” in one", () => {
  const url = (n: number) => `https://sub.example.com/k7q2/link-${n}`;
  // the panel: one link and one password at a time, both change with a new link
  let now = { n: 1, pw: "aaaa-0001", open: false };
  const answer = () => ({ url: url(now.n), pagePassword: now.open ? "" : now.pw });
  const later = () => {
    let done: (v: unknown) => void = () => {};
    const promise = new Promise((r) => (done = r));
    return { promise, done: (v: unknown) => act(async () => done(v)) };
  };
  const written: string[] = [];
  const win = () => document.querySelector("[data-shot=create-user]")!;
  const inside = (label: string) => [...win().querySelectorAll("button")].find((b) => (b.getAttribute("aria-label") ?? b.textContent?.trim()) === label);
  const copyBtn = (n: number) => win().querySelectorAll(".snd-r")[n]?.querySelector(".a > button:last-child") ?? undefined; // by its place: it says “Copied” for a while
  const asked = (label: string) => [...win().querySelectorAll("[role=alertdialog] button")].find((b) => b.textContent?.trim() === label);
  // the link and the password as the window shows them; “…” is one that is being read or changed
  const shown = () => [...win().querySelectorAll(".snd-r code, .snd-sk")].map((c) => (c.tagName === "CODE" ? c.textContent : "…"));
  const openSend = async () => {
    await click(inside("QR code"));
    await settle();
    expect(inside("New link")).toBeDefined();
  };
  const closeSend = async () => {
    await click(inside("Back"));
    await settle();
    expect(inside("Add another")).toBeDefined();
  };
  const askPassword = async (label: string) => {
    await click(inside("Password actions"));
    await click([...document.querySelectorAll("[role=menuitem]")].find((i) => i.textContent === `${label} password`));
    await settle();
  };
  const password = async (label: string) => {
    await askPassword(label);
    await click(asked(label));
    await settle();
  };
  const replace = async () => {
    await click(inside("New link"));
    await click(asked("Replace"));
    await settle();
  };
  const copied = async (b: Element | undefined) => {
    written.length = 0;
    await click(b);
    await settle();
    return written;
  };

  const start = async (over: object = {}) => {
    now = { n: 1, pw: "aaaa-0001", open: false };
    Object.defineProperty(navigator, "clipboard", { value: { writeText: (s: string) => (written.push(s), Promise.resolve()) }, configurable: true });
    getSubscriptionLink.mockImplementation(async (req: { rotate?: boolean }) => {
      if (req.rotate) now = { ...now, n: now.n + 1, pw: `aaaa-000${now.n + 1}` };
      return answer();
    });
    updateUser.mockImplementation(async (req: { pagePasswordAction: PagePasswordAction }) => {
      now = { ...now, pw: `${now.pw}x`, open: req.pagePasswordAction === PagePasswordAction.REMOVE };
      return { user: { pageOpen: now.open } };
    });
    createUser.mockResolvedValue({
      user: { id: "usr_new", name: "carol", accessHapp: true, apps: { happ: true }, usedBytes: 0n, quotaBytes: 0n, nextResetUnix: 0n, expiresUnix: 0n, lastSeenUnix: 0n, speedLimitBps: 0n, deviceSpeedLimitBps: 0n, createdUnix: 0n, ...over },
      subscriptionUrl: url(1),
      pagePassword: "aaaa-0001",
    });
    await mount([group()]);
    await type(document.querySelector<HTMLInputElement>("input[placeholder='For example, carol']")!, "carol");
    await click(button("Create"));
    await settle();
  };

  it("starts with the answer to “Create” and asks for nothing", async () => {
    await start();
    expect(shown()).toEqual([url(1), "aaaa-0001"]);
    await openSend();
    expect(getSubscriptionLink).not.toHaveBeenCalled();
  });

  it("shows and copies the new link and password, and so does the window opened again; a second replacement too", async () => {
    await start();
    for (const n of [2, 3]) {
      await openSend();
      await replace();
      await closeSend();
      expect(shown()).toEqual([url(n), `aaaa-000${n}`]);
      expect(await copied(copyBtn(0))).toEqual([url(n)]);
      expect(await copied(copyBtn(1))).toEqual([`aaaa-000${n}`]);
      await openSend();
      expect(await copied(inside("Copy to send"))).toEqual([`Your link: ${url(n)}\nPage password: aaaa-000${n}`]);
      expect(win().querySelector("a[target=_blank]")?.getAttribute("href")).toBe(url(n));
      await closeSend();
    }
  });

  it("gets the new link when the window was closed before the answer came", async () => {
    await start();
    await openSend();
    const slow = later();
    getSubscriptionLink.mockReturnValueOnce(slow.promise);
    await replace();
    await closeSend();
    await slow.done({ url: url(7), pagePassword: "aaaa-0007" });
    await settle();
    expect(shown()).toEqual([url(7), "aaaa-0007"]);
  });

  it("shows and copies nothing while the replacement is under way, also when the tab comes back into focus", async () => {
    await start();
    await openSend();
    const slow = later();
    getSubscriptionLink.mockReturnValueOnce(slow.promise);
    await replace();
    expect(text()).not.toContain("link-1");
    expect(text()).not.toContain("aaaa-0001");
    expect(win().querySelector("a[target=_blank]")).toBeNull();
    expect(await copied(inside("Copy to send"))).toEqual([]);
    // nothing to replace or to change until the answer
    expect(inside("New link")?.getAttribute("aria-disabled")).toBe("true");
    expect(inside("Password actions")).toBeUndefined();
    await closeSend();
    expect(await copied(inside("Copy to send"))).toEqual([]);
    await act(async () => void document.dispatchEvent(new Event("visibilitychange", { bubbles: true }))); // the panel answers the reading with the old link
    await settle();
    expect(getSubscriptionLink).toHaveBeenCalledTimes(2);
    expect(shown()).toEqual(["…", "…"]);
    expect(await copied(copyBtn(0))).toEqual([]);
    expect(await copied(copyBtn(1))).toEqual([]);
    // nothing to show a QR of until the answer
    expect(inside("QR code")).toHaveProperty("disabled", true);
    await slow.done({ url: url(2), pagePassword: "aaaa-0002" });
    await settle();
    expect(shown()).toEqual([url(2), "aaaa-0002"]);
    await openSend();
    expect(inside("New link")?.getAttribute("aria-disabled")).not.toBe("true");
    expect(shown()).toEqual([url(2), "aaaa-0002"]);
  });

  it("keeps the link and hides the password while only the password changes", async () => {
    await start();
    await openSend();
    const slow = later();
    updateUser.mockReturnValueOnce(slow.promise);
    await password("Change");
    expect(shown()).toEqual([url(1), "…"]);
    expect(text()).not.toContain("aaaa-0001");
    expect(await copied(inside("Copy to send"))).toEqual([]);
    now = { ...now, pw: "dddd-0004" };
    await slow.done({ user: { pageOpen: false } });
    await settle();
    expect(shown()).toEqual([url(1), "dddd-0004"]);
  });

  it("keeps no link in memory once everything is closed, also when the answer comes after that", async () => {
    await start();
    await openSend();
    await password("Change");
    const slow = later();
    getSubscriptionLink.mockReturnValueOnce(slow.promise);
    await replace();
    await closeSend();
    await click(inside("Done"));
    await settle();
    await slow.done({ url: url(2), pagePassword: "aaaa-0002" });
    await act(async () => void (await new Promise((r) => setTimeout(r, 1200))));
    expect(client.getQueryCache().findAll({ queryKey: ["users", "link"] })).toEqual([]);
    expect(JSON.stringify(client.getMutationCache().getAll().map((m) => m.state.data ?? null), (_, v) => (typeof v === "bigint" ? Number(v) : v))).not.toContain("link-");
  });

  it("takes the old link off when the replacement fails, and shows what the panel has now", async () => {
    await start();
    await openSend();
    const read = later();
    getSubscriptionLink.mockRejectedValueOnce(new ConnectError("gone", Code.Unavailable)).mockReturnValueOnce(read.promise);
    await replace();
    expect(text()).not.toContain(url(1));
    expect(text()).not.toContain("aaaa-0001");
    expect(await copied(copyBtn(0))).toEqual([]); // nothing to copy: the clipboard stays
    await read.done({ url: url(5), pagePassword: "aaaa-0005" }); // the panel had replaced it, only the answer was lost
    await settle();
    expect(shown()).toEqual([url(5), "aaaa-0005"]);
  });

  it("keeps the old link off when it cannot be read either, says why and reads it again in the window", async () => {
    await start();
    await openSend();
    getSubscriptionLink.mockRejectedValueOnce(new ConnectError("gone", Code.Unavailable)).mockRejectedValueOnce(new ConnectError("gone", Code.Unavailable));
    await replace();
    expect(shown()).toEqual([]);
    expect(win().textContent).toContain("The link may have changed. Do not send the old one for now");
    expect(win().querySelector("svg[role=img]")).toBeNull(); // no QR
    await closeSend();
    expect(shown()).toEqual([]);
    expect(win().textContent).toContain("Couldn’t read the link");
    expect(win().textContent).toContain("The link may have changed. Do not send the old one for now");
    expect(await copied(inside("Copy to send"))).toEqual([]);
    expect(inside("QR code")).toHaveProperty("disabled", true);
    await click(inside("Try again"));
    await settle();
    expect(shown()).toEqual([url(1), "aaaa-0001"]);
  });

  it("shows the password changed in the window, and none when it was removed; the window remembers that", async () => {
    await start();
    await openSend();
    await password("Change");
    expect(shown()).toEqual([url(1), "aaaa-0001x"]);
    await password("Remove");
    expect(shown()).toEqual([url(1)]);
    await closeSend();
    await openSend();
    expect(win().textContent).toContain("not set, anyone with the link can open the page");
  });

  it("does not show the old password when it was changed and the new one could not be read", async () => {
    await start();
    await openSend();
    const read = later();
    getSubscriptionLink.mockRejectedValueOnce(new ConnectError("gone", Code.Unavailable)).mockReturnValue(read.promise);
    await password("Change");
    expect(text()).not.toContain("aaaa-0001");
    await read.done({ url: url(1), pagePassword: "bbbb-0002" });
    await settle();
    expect(shown()).toEqual([url(1), "bbbb-0002"]);
  });

  it("reads the password again when its change was refused or its answer lost", async () => {
    await start();
    await openSend();
    updateUser.mockImplementationOnce(async () => {
      now = { ...now, pw: "cccc-0003" };
      throw new ConnectError("gone", Code.Unavailable);
    });
    await password("Change");
    expect(shown()).toEqual([url(1), "cccc-0003"]);
    expect(text()).not.toContain("Page password changed");
    expect(win().textContent).not.toContain("The old one no longer works");
  });

  it("knows the password is removed when its answer was lost and the panel could be read only later", async () => {
    await start();
    await openSend();
    updateUser.mockImplementationOnce(async () => {
      now = { ...now, open: true };
      throw new ConnectError("gone", Code.Unavailable);
    });
    getSubscriptionLink.mockRejectedValueOnce(new ConnectError("gone", Code.Unavailable));
    await password("Remove");
    await closeSend();
    await click(inside("Try again"));
    await settle();
    await openSend();
    expect(shown()).toEqual([url(1)]);
    expect(win().textContent).toContain("not set, anyone with the link can open the page");
  });

  it("knows the password is removed even when the link could not be read after it", async () => {
    await start();
    await openSend();
    getSubscriptionLink.mockRejectedValueOnce(new ConnectError("gone", Code.Unavailable));
    await password("Remove");
    expect(text()).toContain("Page password removed"); // made, only the reading failed
    expect(shown()).toEqual([url(1)]);
    await closeSend();
    await openSend();
    expect(win().textContent).toContain("not set, anyone with the link can open the page");
  });

  it("tells a removed password from the setting that is off when the answer to the removal is lost, and the same for bringing it back", async () => {
    await start();
    await openSend();
    const lost = (open: boolean) =>
      updateUser.mockImplementationOnce(async () => {
        now = { ...now, open, pw: "eeee-0005" };
        throw new ConnectError("gone", Code.Unavailable);
      });
    lost(true);
    await password("Remove");
    expect(win().textContent).toContain("not set, anyone with the link can open the page");
    await closeSend();
    await openSend();
    expect(win().textContent).toContain("not set, anyone with the link can open the page");
    lost(false);
    await click(inside("Bring the password back"));
    await settle();
    expect(shown()).toEqual([url(1), "eeee-0005"]);
    expect(win().textContent).not.toContain("not set, anyone");
    expect(inside("Password actions")).toBeDefined();
  });

  it("does not go on saying “Link replaced” after a replacement that failed", async () => {
    await start();
    await openSend();
    await replace();
    expect(win().textContent).toContain("Link replaced");
    getSubscriptionLink.mockRejectedValueOnce(new ConnectError("gone", Code.Unavailable));
    await replace();
    expect(shown()).toEqual([url(2), "aaaa-0002"]);
    expect(win().textContent).not.toContain("Link replaced");
  });

  it("is gone with its link when the window is closed by “Done” and opened again", async () => {
    await start();
    await openSend();
    await replace();
    await closeSend();
    await click(inside("Done"));
    await settle();
    await click(button("open again"));
    await settle();
    expect(text()).not.toContain("link-");
    expect(button("Create")).toBeDefined();
  });

  it("turns into “Link and QR” in its place and back, and the focus goes with it", async () => {
    await start();
    expect(win().querySelector("h2")?.textContent).toBe("carol");
    expect(win().textContent).toContain("Person added");
    expect(win().contains(document.activeElement)).toBe(true); // the form that had the focus is gone
    await openSend();
    expect(document.querySelectorAll("[role=dialog]")).toHaveLength(1);
    expect(win().querySelector("h2")?.textContent).toBe("carol");
    expect(win().textContent).not.toContain("Person added");
    expect(document.activeElement).toBe(inside("Back"));
    // a question left open does not go along
    await click(inside("New link"));
    await closeSend();
    expect(document.activeElement).toBe(inside("QR code"));
    await openSend();
    expect(win().querySelector("[role=alertdialog]")).toBeNull();
    expect(getSubscriptionLink).not.toHaveBeenCalled();
  });

  it("moves the person's circle to its new place, and does not with reduced motion", async () => {
    const animate = vi.fn();
    const media = window.matchMedia;
    Object.assign(HTMLElement.prototype, { animate });
    try {
      await start();
      await openSend();
      expect(animate).toHaveBeenCalledTimes(1);
      Object.assign(window, { matchMedia: () => ({ matches: true, addEventListener() {}, removeEventListener() {} }) });
      await closeSend();
      expect(animate).toHaveBeenCalledTimes(1);
    } finally {
      Object.assign(window, { matchMedia: media });
      delete (HTMLElement.prototype as { animate?: unknown }).animate;
    }
  });

  it("“Done” shows the password with nothing to do to it but copy, and no row for it when there is none", async () => {
    await start();
    const row = win().querySelector("[data-pw]")!;
    expect([...row.querySelectorAll("button")].map((b) => b.getAttribute("aria-label"))).toEqual(["Copy the page password"]);
    expect(inside("New link")).toBeUndefined();
    await openSend();
    expect(inside("Password actions")).toBeDefined();
    await password("Remove");
    await closeSend();
    expect(win().querySelector("[data-pw]")).toBeNull();
    expect(win().textContent).not.toContain("Page password");
    expect(await copied(inside("Copy to send"))).toEqual([url(1)]);
  });

  it("tells the group, the traffic, the term and the devices of the person as the panel made them", async () => {
    const day = 86400;
    await start({ groupName: "friends", quotaBytes: 50_000_000_000n, quotaReset: QuotaReset.WEEK, expiresUnix: BigInt(Math.floor(Date.now() / 1000) + 30 * day), deviceLimit: 3 });
    expect([...win().querySelectorAll("ul li")].map((l) => l.textContent)).toEqual(["friends", "50 GB per week", "30 days", "3 devices"]);
  });

  it("a person who gets nothing yet: says so with the way to the group, and sending is not the green button", async () => {
    await start();
    expect(inside("Copy to send")?.className).toContain("bg-accent");
    act(() => root?.unmount());
    host?.remove();
    await start({ accessHapp: false, status: UserStatus.ACTIVE, groupId: "grp_all", groupName: "Все", extraGroupIds: [] });
    expect(win().querySelector("[role=alert]")?.textContent).toContain("carol gets nothing yet");
    expect(win().querySelector("[role=alert] a")?.textContent).toBe("Open group “Все”");
    expect(inside("Copy to send")?.className).not.toContain("bg-accent");
    expect(await copied(inside("Copy to send"))).toHaveLength(1); // it still copies
  });

  it("“Add another” is the empty form again", async () => {
    await start();
    await click(inside("Add another"));
    await settle();
    expect(text()).not.toContain("link-");
    expect(document.querySelector<HTMLInputElement>("input[placeholder='For example, carol']")?.value).toBe("");
  });
});

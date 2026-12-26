import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { SubFormat } from "@/gen/mistgate/admin/v1/subscription_pb";
import { DeviceKind, UserStatus } from "@/gen/mistgate/admin/v1/user_pb";
import { en } from "@/i18n/en";
import { dayOf } from "@/lib/format";
import { platformGlyph } from "./link-devices";
import type { DeviceN } from "./model";
import { P } from "./user-bits";
import { DevicesPanel } from "./user-devices";

vi.mock("@/lib/api", async (orig) => ({
  ...(await orig<object>()),
  subscriptions: { getSubscriptionSettings: () => Promise.resolve({ settings: { apps: [] }, effectiveTitle: "" }) },
  profiles: { listProtocols: () => Promise.resolve({ protocols: [] }) },
}));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to }: { children?: ReactNode; to: string }) => <a href={to}>{children}</a>,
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
});

async function mount(devices: DeviceN[], userOver: Record<string, unknown> = {}) {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const user = { id: "usr_alice", name: "alice", groupName: "all", deviceLimit: 5, devicesUsed: devices.length, devicesIdle: 0, apps: { happ: true, amnezia: false }, ...userOver } as never;
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <DevicesPanel user={user} devices={devices} profiles={[]} actions={{ refresh: vi.fn() } as never} nodeCountry={(id) => id.slice(0, 2).toUpperCase()} onEditGroup={vi.fn()} />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  for (let i = 0; i < 4; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
}
const device = (id: string, model: string, over: object = {}) =>
  ({ id, kind: DeviceKind.LINK, model, platform: "windows", client: "", osVersion: "", awgProfileId: "", onlineNodeIds: [], firstSeenUnix: 0, lastSeenUnix: 0, lastHandshakeUnix: 0, usedBytes: 0, enrolled: false, enrolLinkStale: false, idle: false, idleSinceUnix: 0, ...over }) as unknown as DeviceN;
const row = (name: string) => [...document.querySelectorAll("li")].find((li) => li.textContent?.includes(name));
const badge = (name: string) => [...(row(name)?.querySelectorAll("span[tabindex]") ?? [])].find((s) => /^(By key|Link changed)$/.test(s.textContent ?? ""));

describe("the app-key labels on a device row", () => {
  it("marks a device connected by its own key and one whose link has changed, and leaves a plain link device alone", async () => {
    await mount([device("d1", "Plain PC"), device("d2", "Keyed PC", { enrolled: true }), device("d3", "Old Link PC", { enrolled: true, enrolLinkStale: true })]);
    expect(row("Plain PC")?.textContent).not.toMatch(/By key|Link changed/);
    expect(badge("Plain PC")).toBeUndefined();
    expect(badge("Keyed PC")?.textContent).toBe("By key");
    expect(badge("Keyed PC")?.getAttribute("aria-label")).toContain("servers come to the app, not through the link");
    expect(badge("Old Link PC")?.textContent).toBe("Link changed");
    expect(badge("Old Link PC")?.getAttribute("aria-label")).toContain("reconnects on its own at the next sync");
    // the stale one is amber, the keyed one quiet grey
    expect(badge("Old Link PC")?.className).toContain("warn");
    expect(badge("Keyed PC")?.className).not.toContain("warn");
  });
});

describe("an inactive device", () => {
  const IDLE_SINCE = Math.floor(Date.UTC(2026, 9, 12, 12) / 1000);
  const counter = () => document.querySelector(".up-sum")?.textContent ?? "";

  it("gets a calm plaque with the date and a line that it takes no place, and a live device gets neither", async () => {
    await mount([device("d1", "Live PC"), device("d2", "Old Tablet", { idle: true, idleSinceUnix: IDLE_SINCE })], { devicesIdle: 1 });
    expect(row("Live PC")?.textContent).not.toMatch(/Inactive|Takes no place/);
    const old = row("Old Tablet")!;
    expect(old.textContent).toContain("Inactive since");
    expect(old.textContent).toContain("Oct 12");
    expect(old.textContent).toContain("Takes no place in the limit");
    const plaque = [...old.querySelectorAll("span[tabindex]")].find((s) => s.textContent?.startsWith("Inactive since"))!;
    expect(plaque.getAttribute("aria-label")).toContain("does not count toward the limit. If the limit is on and every place is taken, it may not connect.");
    // quiet, not an alarm: the grey-blue pill, nothing red or amber on the row
    expect(old.innerHTML).not.toContain("danger");
    expect(old.innerHTML).not.toContain("warn");
  });

  it("is said beside the count: '1 of 5' and '+1 inactive'", async () => {
    await mount([device("d1", "Live PC"), device("d2", "Old Tablet", { idle: true, idleSinceUnix: IDLE_SINCE })], { devicesUsed: 1, devicesIdle: 1 });
    expect(counter()).toContain("1 of 5");
    expect(counter()).toContain("+1 inactive");
  });

  it("leaves the count alone when no device is inactive", async () => {
    await mount([device("d1", "Live PC")]);
    expect(counter()).toContain("1 of 5");
    expect(counter()).not.toContain("inactive");
  });

  it("marks an AmneziaWG key the same way", async () => {
    await mount(
      [device("k1", "Pixel", { kind: DeviceKind.KEY, awgProfileId: "p1", awgProfileName: "AWG 3.1", platform: "android", idle: true, idleSinceUnix: IDLE_SINCE })],
      { devicesIdle: 1, devicesUsed: 0, apps: { happ: false, amnezia: true } },
    );
    expect(row("Pixel")?.textContent).toContain("Inactive since");
    expect(row("Pixel")?.textContent).toContain("Takes no place in the limit");
  });
});

describe("the status on the right of a link device", () => {
  const now = Math.floor(Date.now() / 1000);
  const seen = (name: string) => row(name)?.querySelector(".up-seen");

  it("says when the nodes last counted a connection, not when the subscription was fetched", async () => {
    // fetched 5 minutes ago, last connected 3 hours ago
    await mount([device("d1", "Quiet PC", { lastSeenUnix: now - 300, lastOnlineUnix: now - 3 * 3600 })]);
    expect(seen("Quiet PC")?.textContent).toBe("was online 3 h ago");
    // the fetch is in the tooltip, as a fetch
    expect(row("Quiet PC")?.querySelector("span[tabindex][aria-label^='was online']")?.getAttribute("aria-label")).toContain("Subscription refreshed 5 min ago");
  });

  it("says 'never online' for a device that only fetched, and keeps the fetch in the tooltip", async () => {
    await mount([device("d1", "Fetch PC", { lastSeenUnix: now - 120, lastOnlineUnix: 0 })]);
    expect(seen("Fetch PC")?.textContent).toBe("never online");
    expect(row("Fetch PC")?.querySelector("span[tabindex][aria-label^='never online']")?.getAttribute("aria-label")).toContain("Subscription refreshed 2 min ago");
  });

  it("says 'online' for a live device and leaves a key's own handshake as its time", async () => {
    await mount([
      device("d1", "Live PC", { online: true, onlineNodeIds: [], lastSeenUnix: now - 300, lastOnlineUnix: now - 60 }),
      device("k1", "Pixel", { kind: DeviceKind.KEY, awgProfileId: "p1", awgProfileName: "AWG 3.1", platform: "android", lastSeenUnix: now - 2 * 3600, lastHandshakeUnix: now - 2 * 3600 }),
    ]);
    expect(seen("Live PC")?.textContent).toContain("online");
    expect(seen("Pixel")?.textContent).toBe("2 h ago");
  });
});

describe("servers the app does not get", () => {
  const out = (node: string, note: string, profileName = "web") => ({ nodeId: `nod_${node}`, nodeName: node, profileName, note });
  const app = (over: object) => device("d1", "Phone", { client: "SFA/1.12", subFormat: SubFormat.SINGBOX_JSON, leftOut: [], leftOutAll: false, ...over });
  const line = () => [...(row("Phone")?.querySelectorAll("span[tabindex]") ?? [])].find((s) => /left out|gets no servers/.test(s.textContent ?? ""));
  const details = () => row("Phone")?.querySelector("span[tabindex][aria-label*='All-time']")?.getAttribute("aria-label") ?? "";
  const active = { status: UserStatus.ACTIVE };

  it("are counted under the app with the reasons, and named one by one in the tooltips", async () => {
    await mount([app({ leftOut: [out("de1", "xhttp"), out("nl1", "xhttp"), out("fi1", "awg", "wg")] })], active);
    expect(line()?.textContent).toBe("3 servers left out: XHTTP, AmneziaWG");
    expect(line()?.className).not.toContain("warn");
    for (const said of [line()!.getAttribute("aria-label")!, details()]) {
      expect(said).toContain("This app takes the subscription as “sing-box JSON”. Left out:");
      expect(said).toContain("de1 · web: XHTTP");
      expect(said).toContain("fi1 · wg: AmneziaWG");
      expect(said).toContain("Subscriptions → Who gets what");
    }
  });

  it("make no line when only AmneziaWG is left out: the details still say it", async () => {
    await mount([app({ subFormat: SubFormat.BASE64_URIS, leftOut: [out("fi1", "awg", "wg")] })], active);
    expect(line()).toBeUndefined();
    expect(details()).toContain("fi1 · wg: AmneziaWG");
  });

  it("make a yellow line when nothing is left, AmneziaWG alone too", async () => {
    await mount([app({ leftOut: [out("fi1", "awg", "wg")], leftOutAll: true })], active);
    expect(line()?.textContent).toBe("This app gets no servers: AmneziaWG");
    expect(line()?.className).toContain("warn");
  });

  it("are cut at five names", async () => {
    await mount([app({ leftOut: ["a", "b", "c", "d", "e", "f", "g"].map((n) => out(n, "xhttp")) })], active);
    expect(details()).toContain("e · web");
    expect(details()).not.toContain("f · web");
    expect(details()).toContain("and 2 more");
  });

  it("say nothing when all fit, and that the format is not known yet only for an app that will tell it", async () => {
    const unknown = "will be known once the app refreshes it";
    await mount([app({})], active);
    expect(line()).toBeUndefined();
    expect(details()).not.toMatch(/Left out|will be known/);
    act(() => root?.unmount());
    host?.remove();
    await mount([app({ subFormat: SubFormat.UNSPECIFIED })], active);
    expect(details()).toContain(unknown);
    act(() => root?.unmount());
    host?.remove();
    await mount([app({ subFormat: SubFormat.UNSPECIFIED, enrolled: true })], active);
    expect(details()).not.toContain(unknown);
    act(() => root?.unmount());
    host?.remove();
    await mount([app({ subFormat: SubFormat.UNSPECIFIED })], { status: UserStatus.DISABLED });
    expect(details()).not.toContain(unknown);
  });
});

describe("a Keenetic router", () => {
  const now = Math.floor(Date.now() / 1000);
  /** A moment `days` back at 14:20 local, in Unix seconds. */
  const at1420 = (days: number) => {
    const d = new Date();
    d.setDate(d.getDate() - days);
    return Math.floor(d.setHours(14, 20, 0, 0) / 1000);
  };
  const router = (id: string, model: string, over: object = {}) =>
    device(id, model, { platform: "linux", osVersion: "KeeneticOS 5.1.8", client: "Mistgate/0.3.1", enrolled: true, fingerprint: "c41f07", firstSeenUnix: now - 86400 * 30, lastSeenUnix: at1420(0), lastOnlineUnix: now - 3 * 3600, ...over });
  const apps = () => [...document.querySelectorAll("section")].find((s) => s.querySelector("h3")?.textContent === en["users.devSubApps"])!;
  const cards = () => [...document.querySelectorAll<HTMLElement>(".up-rtr")];
  const card = (name: string) => cards().find((c) => c.querySelector("h3")?.textContent === name)!;
  const head = (name: string) => card(name).querySelector("header")!;
  /** The four facts of a card, by their labels. */
  const facts = (name: string) => Object.fromEntries([...card(name).querySelectorAll("dl > div")].map((f) => [f.querySelector("dt")!.textContent, f.querySelector("dd")!]));
  const fact = (name: string, label: string) => facts(name)[label]!.textContent;
  /** All that is read on an element, and what a screen reader or the pointer gets on top of it. */
  const all = (el: Element) => [el.textContent, ...[...el.querySelectorAll("[aria-label]")].map((e) => e.getAttribute("aria-label"))].join("\n");
  const labelled = (name: string, text: string) => [...head(name).querySelectorAll("[tabindex]")].find((e) => e.textContent?.startsWith(text));
  const press = (el: Element | null | undefined) =>
    act(async () => {
      for (const type of ["pointerdown", "mousedown", "pointerup", "mouseup", "click"]) el!.dispatchEvent(new MouseEvent(type, { bubbles: true, button: 0 }));
      await new Promise((r) => setTimeout(r, 0));
    });
  const menu = async (name: string) => {
    await press(document.querySelector(`button[aria-label='Actions for ${name}']`));
    return [...document.querySelectorAll<HTMLElement>("[role=menuitem]")];
  };
  /** The window a menu item of a device opens. */
  const open = async (name: string, item: string) => {
    await press((await menu(name)).find((i) => i.textContent === item));
    return [...document.querySelectorAll("[role=dialog]")].at(-1)!;
  };

  it("has a card of its own above the apps, and is not among them", async () => {
    await mount([device("d1", "Office PC"), router("r1", "Home router")]);
    expect(cards()).toHaveLength(1);
    expect(card("Home router")).toBeDefined();
    expect(apps().textContent).toContain("Office PC");
    expect(apps().textContent).not.toContain("Home router");
    expect(cards()[0]!.compareDocumentPosition(apps()) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(document.querySelector(".up-sum")!.textContent).toContain(en["up.slotsNoteRouter"]);
  });

  it("has a card each when there are two", async () => {
    await mount([router("r1", "Home router"), router("r2", "Dacha", { osVersion: "KeeneticOS 4.3.6" })]);
    expect(cards().map((c) => c.querySelector("h3")!.textContent)).toEqual(["Home router", "Dacha"]);
    expect(fact("Home router", "Firmware")).toBe("KeeneticOS 5.1.8");
    expect(fact("Dacha", "Firmware")).toBe("KeeneticOS 4.3.6");
  });

  it("has no card when there is none: neither a Linux computer with a key nor a KeeneticOS without one is a router", async () => {
    await mount([device("d1", "Linux PC", { platform: "linux", osVersion: "Ubuntu 26.04", enrolled: true }), router("d2", "Keyless box", { enrolled: false })]);
    expect(cards()).toHaveLength(0);
    expect(apps().querySelectorAll("li")).toHaveLength(2);
    expect(document.body.textContent).not.toContain(en["users.dev.router"]);
    expect(row("Keyless box")!.textContent).toContain("KeeneticOS 5.1.8");
    expect(row("Keyless box")!.textContent).not.toContain("Linux");
    expect(document.querySelector(".up-sum")!.textContent).toContain(en["up.slotsNote"]);
  });

  it("is enough for the tab not to say that there are no devices", async () => {
    await mount([router("r1", "Home router")], { apps: { happ: false, amnezia: false } });
    expect(cards()).toHaveLength(1);
    expect(document.body.textContent).not.toContain(en["users.noDevices"]);
  });

  it("says four facts: the firmware, our client, the server with its flag, and when it took its subscription", async () => {
    await mount([router("r1", "Home router", { online: true, onlineNodeIds: ["de1"] })]);
    expect(Object.entries(facts("Home router")).map(([k, v]) => [k, v.textContent])).toEqual([
      ["Firmware", "KeeneticOS 5.1.8"],
      ["Mistgate", "0.3.1"],
      ["Server", "de1"],
      ["Subscription updated", "today at 14:20"],
    ]);
    expect(facts("Home router")["Server"]!.querySelector("svg")).not.toBeNull();
    expect([...card("Home router").querySelectorAll("dd .font-mono")].map((e) => e.textContent)).toEqual(["5.1.8", "0.3.1", "de1", "14:20"]);
  });

  it("says yesterday with the time, any other day as a date, and that there is no data when it never took one", async () => {
    const old = at1420(9);
    await mount([router("r1", "One", { lastSeenUnix: at1420(1) }), router("r2", "Nine", { lastSeenUnix: old }), router("r3", "Never", { lastSeenUnix: 0, client: "" })]);
    expect(fact("One", "Subscription updated")).toBe("yesterday at 14:20");
    expect(fact("Nine", "Subscription updated")).toBe(dayOf(old, "en"));
    for (const label of ["Subscription updated", "Mistgate"]) {
      expect(fact("Never", label)).toBe(`—${en["up.router.none"]}`);
      expect(facts("Never")[label]!.querySelector("[aria-hidden]")!.textContent).toBe("—");
    }
  });

  it("keeps to the reader's day: a server's clock ahead of midnight is still today, and a page left open turns to yesterday", async () => {
    vi.useFakeTimers({ toFake: ["Date", "setInterval", "clearInterval"] });
    try {
      const late = new Date(2026, 11, 22, 23, 59, 40);
      vi.setSystemTime(late);
      const sec = Math.floor(late.getTime() / 1000);
      await mount([router("r1", "Ahead", { lastSeenUnix: sec + 40 }), router("r2", "Late", { lastSeenUnix: sec - 60 })]);
      expect(fact("Ahead", "Subscription updated")).toMatch(/^today at/);
      expect(fact("Late", "Subscription updated")).toBe("today at 23:58");
      await act(async () => void vi.advanceTimersByTime(60_000));
      expect(fact("Late", "Subscription updated")).toBe("yesterday at 23:58");
    } finally {
      vi.useRealTimers();
    }
  });

  it("keeps a number whole and in its order in a right-to-left page, and lets a long firmware wrap between words", async () => {
    await mount([router("r1", "Home router", { client: "Mistgate/0.3.1-beta", osVersion: "KeeneticOS 5.1 Beta 2" })]);
    expect(facts("Home router")["Mistgate"]!.querySelector("[dir=ltr]")!.textContent).toBe("0.3.1-beta");
    const firmware = facts("Home router")["Firmware"]!;
    expect(firmware.textContent).toBe("KeeneticOS 5.1 Beta 2");
    expect(firmware.querySelector(".nd")).toBeNull();
  });

  it("is quietly not connected when it is offline, with no time and no node it was on", async () => {
    await mount([router("r1", "Home router", { online: false, onlineNodeIds: ["de1"] })]);
    expect(fact("Home router", "Server")).toBe("not connected");
    expect(facts("Home router")["Server"]!.querySelector(".off")).not.toBeNull();
    expect(facts("Home router")["Server"]!.querySelector("i, svg")).toBeNull();
  });

  it("names both servers when it is on two, and says why that is odd", async () => {
    await mount([router("r1", "Home router", { online: true, onlineNodeIds: ["de1", "fi1"] })]);
    const server = facts("Home router")["Server"]!;
    expect(server.textContent).toBe("de1,fi1");
    expect(server.querySelectorAll("svg")).toHaveLength(2);
    expect(server.querySelector("[tabindex]")!.getAttribute("aria-label")).toMatch(/^de1, fi1\. .*connected to 2 servers right now/);
  });

  it("never says when it was last online, and leads to its page by the name alone", async () => {
    await mount([router("r1", "Home router", { online: true, onlineNodeIds: ["de1"] }), router("r2", "Dacha"), router("r3", "Old one", { idle: true, idleSinceUnix: now - 86400 * 40 })]);
    for (const c of cards()) {
      expect(all(c)).not.toMatch(/online| ago|in touch|°/i);
      expect(c.querySelector(".up-seen")).toBeNull();
      expect([...c.querySelectorAll("a")].map((a) => [a.parentElement!.tagName, a.getAttribute("href")])).toEqual([["H3", "/users/$id/routers/$device"]]);
    }
    await menu("Home router");
    const details = [...document.querySelectorAll(".up-mn p")].map((p) => p.textContent);
    expect(details).toHaveLength(3);
    expect(details[0]).toMatch(/^since /);
    expect(details[1]).toContain(en["users.dev.traffic"]);
    expect(details[2]).toContain("c41f07");
    expect(details.join()).not.toMatch(/updated|online| ago/);
  });

  it("says what it is under its name, the model only while it is the name, and itself once when it has none", async () => {
    await mount([router("r1", "Hero (KN-1012)"), router("r2", "Dacha"), router("r3", "")]);
    expect(head("Hero (KN-1012)").textContent).toBe("Hero (KN-1012)Keenetic router");
    expect(head("Dacha").textContent).toBe("DachaKeenetic router");
    expect(head("Keenetic router").textContent).toBe("Keenetic router");
    expect(document.body.textContent).not.toContain("Linux");
  });

  it("says in its head that the link has changed and that the new one goes on its page, and is not labelled 'By key'", async () => {
    await mount([router("r1", "Home router"), router("r2", "Dacha", { enrolLinkStale: true })]);
    expect(document.body.textContent).not.toContain("By key");
    expect(labelled("Home router", "Link changed")).toBeUndefined();
    expect(labelled("Dacha", "Link changed")!.getAttribute("aria-label")).toBe(`Link changed. ${en["users.dev.routerLinkChangedTip"]}`);
  });

  it("is dimmed when inactive, and says in its head since when and that it takes no place", async () => {
    await mount([router("r1", "Home router"), router("r2", "Old one", { idle: true, idleSinceUnix: now - 86400 * 40 })]);
    expect(card("Home router").classList.contains("idle")).toBe(false);
    expect(card("Old one").classList.contains("idle")).toBe(true);
    expect(labelled("Old one", "Inactive since")!.getAttribute("aria-label")).toContain(en["users.dev.idleTip"]);
    expect(head("Old one").textContent).toContain(en["users.dev.idleNote"]);
    expect(head("Home router").textContent).not.toContain(en["users.dev.idleNote"]);
  });

  it("has the actions of an app, and is renamed from its card", async () => {
    await mount([device("d1", "Office PC"), router("r1", "Home router")]);
    const app = (await menu("Office PC")).map((i) => i.textContent);
    await press(document.body);
    expect((await menu("Home router")).map((i) => i.textContent)).toEqual(app);
    expect(app).toEqual([en["users.dev.rename"], en["users.dev.delete"], en["users.dev.block"]]);
    await press(document.body);
    const rename = await open("Home router", en["users.dev.rename"]);
    expect(rename.textContent).toContain(en["users.dev.renameT"]);
    expect(rename.querySelector("input")!.value).toBe("Home router");
  });

  it.each([
    ["delete", "users.dev.delete", "users.dev.deleteBody", "users.dev.routerDeleteBody", /every device behind the router.*depends on the router’s own setting.*add the subscription on/],
    ["block", "users.dev.block", "users.dev.blockBody", "users.dev.routerBlockBody", /every device behind the router until you unblock it.*subscription has to be added/],
  ] as const)("asks before a %s in its own words: the VPN of the whole home goes", async (_, item, app, own, words) => {
    await mount([device("d1", "Office PC"), router("r1", "Home router")]);
    const text = (await open("Home router", en[item])).textContent!;
    expect(text).toContain("“Home router”?");
    expect(text).toContain(en[own]);
    expect(text).not.toContain(en[app]);
    expect(text).toMatch(words);
    // the router says it in words of its own, which the panel must not promise
    expect(text).not.toContain("unlinked");
    act(() => root?.unmount());
    host?.remove();
    await mount([device("d1", "Office PC"), router("r1", "Home router")]);
    expect((await open("Office PC", en[item])).textContent).toContain(en[app]);
  });

  it("leaves an app's row as it was beside it", async () => {
    await mount([device("d1", "Office PC", { osVersion: "11", client: "Happ/3.4.2", enrolled: true, enrolLinkStale: true, lastSeenUnix: now - 300, lastOnlineUnix: now - 3 * 3600 }), router("r1", "Home router")]);
    const app = row("Office PC")!;
    expect(app.textContent).toContain("Windows 11 · Happ 3.4.2");
    expect(app.querySelector(".up-seen")!.textContent).toBe("was online 3 h ago");
    expect(all(app)).toContain("updated 5 min ago");
    expect(all(app)).toContain("Subscription refreshed 5 min ago");
    expect(badge("Office PC")!.getAttribute("aria-label")).toContain(en["users.dev.linkChangedTip"]);
  });

  it("has a glyph of its own wherever devices are drawn", () => {
    expect(platformGlyph(router("r1", "Home router"))).toBe(P.router);
    expect(platformGlyph(router("r1", "Keyless box", { enrolled: false }))).toBe(P.pc);
  });
});

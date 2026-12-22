import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { DeviceKind } from "@/gen/mistgate/admin/v1/user_pb";
import { en } from "@/i18n/en";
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
          <DevicesPanel user={user} devices={devices} profiles={[]} actions={{ refresh: vi.fn() } as never} onEditGroup={vi.fn()} />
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
    expect(plaque.getAttribute("aria-label")).toContain("its keys keep working, but it does not count toward the limit");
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

describe("a Keenetic router", () => {
  const now = Math.floor(Date.now() / 1000);
  const router = (id: string, model: string, over: object = {}) =>
    device(id, model, { platform: "linux", osVersion: "KeeneticOS 5.1.8", client: "Mistgate/0.3.1", enrolled: true, fingerprint: "c41f07", firstSeenUnix: now - 86400, lastSeenUnix: now - 12 * 60, lastOnlineUnix: now - 3 * 3600, ...over });
  const card = (title: string) => [...document.querySelectorAll("section")].find((s) => s.querySelector("h3")?.textContent === title);
  const press = (el: Element | null | undefined) =>
    act(async () => {
      for (const type of ["pointerdown", "mousedown", "pointerup", "mouseup", "click"]) el!.dispatchEvent(new MouseEvent(type, { bubbles: true, button: 0 }));
      await new Promise((r) => setTimeout(r, 0));
    });
  const menu = async (name: string) => {
    await press(document.querySelector(`button[aria-label='Actions for ${name}']`));
    return [...document.querySelectorAll<HTMLElement>("[role=menuitem]")];
  };
  /** The question a row's menu item opens. */
  const question = async (name: string, item: string) => {
    await press((await menu(name)).find((i) => i.textContent === item));
    return [...document.querySelectorAll("[role=dialog]")].at(-1)!.textContent!;
  };

  it("stands in its own card above the apps, and not among them", async () => {
    await mount([device("d1", "Office PC"), router("r1", "Home router")]);
    expect(card("Routers")!.querySelectorAll("li")).toHaveLength(1);
    expect(card("Routers")!.textContent).toContain("Home router");
    expect(card("Routers")!.textContent).toContain(en["up.routersHint"]);
    expect(card(en["users.devSubApps"])!.textContent).toContain("Office PC");
    expect(card(en["users.devSubApps"])!.textContent).not.toContain("Home router");
    expect(card("Routers")!.compareDocumentPosition(card(en["users.devSubApps"])!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(document.querySelector(".up-sum")!.textContent).toContain(en["up.slotsNoteRouter"]);
  });

  it("has no card when there is none: neither a Linux computer with a key nor a KeeneticOS without one is a router", async () => {
    await mount([device("d1", "Linux PC", { platform: "linux", osVersion: "Ubuntu 26.04", enrolled: true }), router("d2", "Keyless box", { enrolled: false })]);
    expect(card("Routers")).toBeUndefined();
    expect(card(en["users.devSubApps"])!.querySelectorAll("li")).toHaveLength(2);
    expect(document.body.textContent).not.toContain(en["users.dev.router"]);
    expect(document.querySelector(".up-sum")!.textContent).toContain(en["up.slotsNote"]);
  });

  it("is enough for the tab not to say that there are no devices", async () => {
    const off = { apps: { happ: false, amnezia: false } };
    await mount([router("r1", "Home router")], off);
    expect(card("Routers")).toBeDefined();
    expect(document.body.textContent).not.toContain(en["users.noDevices"]);
  });

  it("stays a router under any name, with its firmware, its version and no 'Linux'", async () => {
    await mount([router("r1", "Hero (KN-1012)"), router("r2", "Dacha")]);
    for (const name of ["Hero (KN-1012)", "Dacha"]) {
      expect(card("Routers")!.contains(row(name)!)).toBe(true);
      expect(row(name)!.textContent).toContain(`${name}Keenetic router`);
      expect(row(name)!.textContent).toContain("KeeneticOS 5.1.8 · Mistgate 0.3.1");
      expect(row(name)!.textContent).not.toContain("Linux");
    }
  });

  it("says when the subscription was refreshed once, and nothing the panel does not know", async () => {
    await mount([router("r1", "Home router", { online: true }), router("r2", "Dacha")]);
    for (const name of ["Home router", "Dacha"]) {
      // what is read on the row and what a screen reader or the pointer gets on top of it
      const labels = [...row(name)!.querySelectorAll("[aria-label]")].map((e) => e.getAttribute("aria-label"));
      const all = [row(name)!.textContent, ...labels].join("\n");
      expect(all.match(/12 min ago/g)).toHaveLength(1);
      expect(row(name)!.textContent).toContain("subscription refreshed 12 min ago");
      expect(all).not.toMatch(/in touch|direct|mirror|DNS|slow|available|0\.3\.2|waiting|command|°|devices at home/i);
      expect(row(name)!.querySelector("a")).toBeNull();
    }
    expect(row("Home router")!.querySelector(".up-seen")!.textContent).toBe("online");
    expect(row("Dacha")!.querySelector(".up-seen")!.textContent).toBe("was online 3 h ago");
  });

  it("is not labelled 'By key', but says that the link has changed, and that the new one goes on its page", async () => {
    await mount([router("r1", "Home router"), router("r2", "Dacha", { enrolLinkStale: true })]);
    expect(badge("Home router")).toBeUndefined();
    expect(badge("Dacha")!.textContent).toBe("Link changed");
    expect(badge("Dacha")!.getAttribute("aria-label")).toContain(en["users.dev.routerLinkChangedTip"]);
    expect(badge("Dacha")!.getAttribute("aria-label")).not.toContain("reconnects on its own");
  });

  it("has the actions of an app", async () => {
    await mount([device("d1", "Office PC"), router("r1", "Home router")]);
    const app = (await menu("Office PC")).map((i) => i.textContent);
    await press(document.body);
    expect((await menu("Home router")).map((i) => i.textContent)).toEqual(app);
    expect(app).toEqual([en["users.dev.rename"], en["users.dev.delete"], en["users.dev.block"]]);
  });

  it.each([
    ["delete", "users.dev.delete", "users.dev.deleteBody", "users.dev.routerDeleteBody", /every device behind the router.*depends on the router’s own setting.*add the subscription on/],
    ["block", "users.dev.block", "users.dev.blockBody", "users.dev.routerBlockBody", /every device behind the router until you unblock it.*subscription has to be added/],
  ] as const)("asks before a %s in its own words: the VPN of the whole home goes", async (_, item, app, own, words) => {
    await mount([device("d1", "Office PC"), router("r1", "Home router")]);
    const text = await question("Home router", en[item]);
    expect(text).toContain(en[own]);
    expect(text).not.toContain(en[app]);
    expect(text).toMatch(words);
    // the router says it in words of its own, which the panel must not promise
    expect(text).not.toContain("unlinked");
    act(() => root?.unmount());
    host?.remove();
    await mount([device("d1", "Office PC"), router("r1", "Home router")]);
    expect(await question("Office PC", en[item])).toContain(en[app]);
  });

  it("has a glyph of its own wherever devices are drawn", () => {
    expect(platformGlyph(router("r1", "Home router"))).toBe(P.router);
    expect(platformGlyph(router("r1", "Keyless box", { enrolled: false }))).toBe(P.pc);
  });
});

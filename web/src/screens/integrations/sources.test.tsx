import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { setLang } from "@/i18n";
import { meQuery } from "@/lib/session";
import { SourcesTab } from "./sources";

// Integrations -> Node checks: the owner's switches of the services the nodes ask, saved one by one; the two that stop a whole check ask first.

const api = vi.hoisted(() => ({ getCheckSources: vi.fn(), setCheckSource: vi.fn() }));
vi.mock("@/lib/api", () => ({
  basepath: "/",
  assetUrl: (p: string) => p,
  isUnauthenticated: () => false,
  auth: { me: () => Promise.resolve({}) },
  nodeCheck: {
    getCheckSources: (...a: unknown[]) => api.getCheckSources(...a),
    setCheckSource: (...a: unknown[]) => api.setCheckSource(...a),
  },
}));

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});

type Src = { id: string; check: string; group: string; host: string; enabled: boolean; optIn: boolean; v6: boolean; plain: boolean; canary: boolean };
const src = (id: string, check: string, group: string, host: string, o: Partial<Src> = {}): Src => ({ id, check, group, host, enabled: true, optIn: false, v6: true, plain: false, canary: false, ...o });
const list = (o: Record<string, Partial<Src>> = {}) =>
  [
    src("cloudflare", "ip_region", "geo_db", "www.cloudflare.com", { canary: true }),
    src("ipinfo", "ip_region", "geo_db", "ipinfo.io", { v6: false }),
    src("ip_api", "ip_region", "geo_db", "ip-api.com", { v6: false, plain: true }),
    src("ip2location_io", "ip_region", "geo_db", "api.ip2location.io", { optIn: true, enabled: false }),
    src("google", "ip_region", "services", "www.google.com"),
    src("netflix", "ip_region", "flags", "www.netflix.com"),
    src("spotify", "site_reach", "geo_restricted", "www.spotify.com"),
    src("hulu", "site_reach", "geo_restricted", "www.hulu.com", { enabled: false }),
    src("ctl_wikipedia", "site_reach", "controls", "www.wikipedia.org"),
    src("ctl_debian", "site_reach", "controls", "www.debian.org"),
  ].map((s) => ({ ...s, ...o[s.id] }));

let root: Root | null = null;
let host: HTMLDivElement | null = null;
beforeEach(() => {
  setLang("en");
  api.getCheckSources.mockResolvedValue({ sources: list() });
  api.setCheckSource.mockImplementation(async (r: { check: string; id: string; enabled: boolean }) => ({ source: { ...list().find((s) => s.id === r.id && s.check === r.check)!, enabled: r.enabled } }));
});
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  api.getCheckSources.mockReset();
  api.setCheckSource.mockReset();
});

const settle = async () => {
  for (let i = 0; i < 6; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
};
async function mount(owner = true) {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  qc.setQueryData(meQuery.queryKey, { admin: { id: "adm_2", displayName: "Alice", role: owner ? Role.OWNER : Role.HELPER } } as never);
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <div className="aip igr">
            <SourcesTab owner={owner} />
          </div>
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  await settle();
}
const text = () => document.body.textContent ?? "";
const row = (key: string) => document.querySelector<HTMLElement>(`[data-source="${key}"]`)!;
const sw = (key: string) => row(key).querySelector<HTMLElement>("[role=switch]")!;
const click = async (el: Element | null | undefined) => {
  await act(async () => void el?.dispatchEvent(new MouseEvent("click", { bubbles: true })));
  await settle();
};
const button = (label: string) => [...document.querySelectorAll("button")].find((b) => b.textContent?.trim() === label);

describe("the switches", () => {
  it("draws the three cards, the tags and the count", async () => {
    await mount();
    expect(text()).toContain("Node checks: external services");
    expect(text()).toContain("8 of 10 on");
    expect([...document.querySelectorAll(".is-g h3")].map((h) => h.textContent)).toEqual(["Address databases", "Services", "Site availability"]);
    expect(row("ip_region:ip_api").textContent).toContain("IPv4 only");
    expect(row("ip_region:ip_api").textContent).toContain("http, unencrypted");
    expect(row("ip_region:ip2location_io").textContent).toContain("off by default");
    expect(row("ip_region:cloudflare").textContent).toContain("It checks the node’s own network");
    // a switched-off site is shown, the sites that are on are folded behind the button
    expect(row("site_reach:hulu")).not.toBeNull();
    expect(document.querySelector('[data-source="site_reach:spotify"]')).toBeNull();
  });

  it("switching a service off calls SetCheckSource and the switch follows the answer", async () => {
    await mount();
    expect(sw("ip_region:google").getAttribute("aria-checked")).toBe("true");
    await click(sw("ip_region:google"));
    expect(api.setCheckSource).toHaveBeenCalledWith({ check: "ip_region", id: "google", enabled: false });
    expect(sw("ip_region:google").getAttribute("aria-checked")).toBe("false");
  });

  it("a failed save puts the switch back, marks the row and says so in a toast", async () => {
    api.setCheckSource.mockRejectedValue(new Error("down"));
    await mount();
    await click(sw("ip_region:google"));
    expect(api.setCheckSource).toHaveBeenCalledTimes(1);
    expect(sw("ip_region:google").getAttribute("aria-checked")).toBe("true");
    expect(row("ip_region:google").textContent).toContain("Not saved, the service is still on");
    expect(text()).toContain("Couldn’t save. The switch went back to where it was");
  });

  it("Cloudflare asks first: Cancel keeps it, Turn off saves it", async () => {
    await mount();
    await click(sw("ip_region:cloudflare"));
    expect(api.setCheckSource).not.toHaveBeenCalled();
    expect(text()).toContain("Turn off Cloudflare?");
    expect(text()).toContain("The IP country check will stop on every node");
    await click(button("Cancel"));
    expect(api.setCheckSource).not.toHaveBeenCalled();
    await click(sw("ip_region:cloudflare"));
    await click(button("Turn off"));
    expect(api.setCheckSource).toHaveBeenCalledWith({ check: "ip_region", id: "cloudflare", enabled: false });
  });

  it("the last control site that is on asks first", async () => {
    api.getCheckSources.mockResolvedValue({ sources: list({ ctl_debian: { enabled: false } }) });
    await mount();
    await click(sw("site_reach:ctl_wikipedia"));
    expect(api.setCheckSource).not.toHaveBeenCalled();
    expect(text()).toContain("Turn off the last control site?");
  });

  it("two quick clicks on the last two control sites still ask before the last one", async () => {
    api.setCheckSource.mockImplementation(() => new Promise(() => {})); // the first save never answers
    await mount();
    expect(text()).toContain("Site availability");
    const on = [...document.querySelectorAll<HTMLElement>('[data-source^="site_reach:ctl_"]')].filter((r) => r.querySelector("[role=switch]")?.getAttribute("aria-checked") === "true");
    expect(on.length).toBe(2);
    await click(on[0]?.querySelector("[role=switch]"));
    expect(api.setCheckSource).toHaveBeenCalledTimes(1);
    await click(on[1]?.querySelector("[role=switch]"));
    expect(api.setCheckSource).toHaveBeenCalledTimes(1);
    expect(text()).toContain("Turn off the last control site?");
  });

  it("one who is not the owner sees the switches and cannot press them", async () => {
    await mount(false);
    expect(text()).toContain("Only the owner can change this");
    expect(text()).toContain("You’re signed in as admin Alice");
    expect(sw("ip_region:google").hasAttribute("data-disabled")).toBe(true);
    await click(sw("ip_region:google"));
    await click(sw("ip_region:cloudflare"));
    expect(api.setCheckSource).not.toHaveBeenCalled();
    expect(text()).not.toContain("Turn off Cloudflare?");
  });

  it("credits IP2Location.io only while it is on", async () => {
    await mount();
    expect(row("ip_region:ip2location_io").querySelector(".is-at")).toBeNull();
    act(() => root?.unmount());
    host?.remove();
    api.getCheckSources.mockResolvedValue({ sources: list({ ip2location_io: { enabled: true } }) });
    await mount();
    const at = row("ip_region:ip2location_io").querySelector(".is-at");
    expect(at?.textContent).toBe("IP geolocation by IP2Location.io");
    expect(at?.querySelector("a")?.textContent).toBe("IP geolocation");
    expect(at?.querySelector("a")?.getAttribute("href")).toBe("https://www.ip2location.io");
  });

  it("every service off: the IP country check does not run, and Turn all on leaves the opt-in one off", async () => {
    const off = Object.fromEntries(["cloudflare", "ipinfo", "ip_api", "google", "netflix"].map((id) => [id, { enabled: false }]));
    api.getCheckSources.mockResolvedValue({ sources: list(off) });
    await mount();
    expect(text()).toContain("All services are off: the IP country check isn’t running");
    await click(button("Turn all on"));
    expect(api.setCheckSource.mock.calls.map((c) => (c[0] as { id: string }).id).sort()).toEqual(["cloudflare", "google", "ip_api", "ipinfo", "netflix"]);
  });

  it("a list that did not load says so and asks again", async () => {
    api.getCheckSources.mockRejectedValueOnce(new Error("down"));
    await mount();
    expect(text()).toContain("Couldn’t load the list of services");
    await click(button("Retry"));
    expect(text()).toContain("Address databases");
  });
});

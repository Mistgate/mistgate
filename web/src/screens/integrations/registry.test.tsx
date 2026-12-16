import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { StepUpProvider } from "@/components/step-up";
import { ToastProvider } from "@/components/ui/toast";
import { setLang, type Lang } from "@/i18n";
import { accessQuery } from "@/lib/assistant";
import { integrationStatusQuery, type IgRow } from "@/lib/igstatus";
import { instanceQuery } from "@/lib/instance";
import { subHostQuery } from "@/lib/queries";
import { telegramQuery } from "@/lib/telegram";
import { registryData } from "../dev-kit-integrations-rows";
import { IntegrationsView } from "./index";

// The registry: every state of a row, the owner and the rest, the cross-links, the assistant. The server's answer is seeded into the cache; nothing calls out.

vi.mock("@/lib/api", () => ({ basepath: "/", auth: { me: () => Promise.resolve({ admin: { id: "adm_1", role: 1 } }) }, telegram: {}, nodes: {}, integrationStatus: {} }));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, className, to, search }: { children?: ReactNode; className?: string; to: string; search?: Record<string, string> }) => (
    <a className={className} href={to + (search && Object.keys(search).length ? `?${new URLSearchParams(search)}` : "")}>
      {children}
    </a>
  ),
  useSearch: () => ({}),
  useNavigate: () => vi.fn(),
}));
vi.mock("@/lib/updates", async (orig) => ({ ...(await orig<typeof import("@/lib/updates")>()), useIsOwner: () => owner }));

let owner = true;
beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});

let root: Root | null = null;
let host: HTMLDivElement | null = null;
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  localStorage.clear();
  setLang("en");
  document.body.innerHTML = "";
  owner = true;
});

const NOW = Math.floor(Date.now() / 1000);
const mk = (id: string, state: string, over: Partial<IgRow> = {}): IgRow => ({ id, group: "notify", state, reason: "", checkedUnix: NOW, lastOkUnix: 0, count: 0, page: "/settings/backups", dependsOn: [], affects: [], ...over });

async function draw(rows: IgRow[] | null, opts: { tab?: "all" | "ext" | "telegram"; row?: string; assistant?: boolean; owner?: boolean } = {}) {
  owner = opts.owner ?? true;
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity, gcTime: Infinity } } });
  qc.setQueryData(integrationStatusQuery.queryKey, rows ? { rows, checkedUnix: NOW } : registryData({ owner }));
  qc.setQueryData(accessQuery.queryKey, { available: opts.assistant ?? true, readOnly: false, model: "", reason: "", unread: 0 } as never);
  qc.setQueryData(subHostQuery.queryKey, { state: 2, domain: "sub.example.org", caaRecord: 'sub.example.org. CAA 0 issue "letsencrypt.org"', caaStatus: "absent", caaWaived: false } as never);
  qc.setQueryData(instanceQuery.queryKey, { instance: { adminUrl: "https://panel.example.org" } } as never);
  qc.setQueryData(telegramQuery.queryKey, { status: { bot: { configured: true, username: "example_bot", error: "" }, links: [], adminUrlKnown: true }, mine: { chatId: 100200300 } } as never);
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <StepUpProvider>
            <IntegrationsView scene={{ tab: opts.tab ?? "all", row: opts.row }} />
          </StepUpProvider>
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
}
const text = () => document.body.textContent ?? "";
const rowEl = (id: string) => document.querySelector<HTMLElement>(`.ir-r[data-row="${id}"]`);
const click = (el: Element | null) => act(() => void (el as HTMLElement).click());

describe("every state of a row", () => {
  // each state is drawn as a row of a group that is shown whole (the fold opened by the test) so the words of the state are on the page
  const cases: [string, Partial<IgRow>, string][] = [
    ["ok", {}, "Running"],
    ["degraded", { reason: "caa_lost" }, "Unstable"],
    ["broken", { reason: "revoked" }, "Not working"],
    ["needs_action", { reason: "waiting", count: 2 }, "Waiting for you"],
    ["off", {}, "Off"],
    ["not_configured", {}, "Not set up"],
    ["edition_unavailable", {}, "Not in this edition"],
    ["needs_owner", {}, "Owner only"],
  ];
  it.each(cases)("%s says %s", async (state, over, word) => {
    await draw([mk("backups", state, { group: "cloudflare", ...over }), mk("warp", "ok", { group: "cloudflare" })]);
    // a row that is not bad is folded: open the group
    const fold = document.querySelector<HTMLElement>("[data-group=cloudflare] .ir-fold");
    if (fold && !rowEl("backups")) click(fold);
    expect(rowEl("backups")?.textContent).toContain(word);
  });
  it("the watcher that the panel never heard from says so", async () => {
    await draw([mk("panel_watcher", "not_configured", { reason: "not_seen", page: "/integrations" })]);
    click(document.querySelector("[data-group=notify] .ir-fold"));
    expect(rowEl("panel_watcher")?.textContent).toContain("The panel can’t see");
  });
  it("a row of a state the SPA does not know still draws, with the server's own id and reason", async () => {
    await draw([mk("brand_new_thing", "broken", { reason: "weird_code" })]);
    expect(text()).toContain("weird_code");
  });
});

describe("the page", () => {
  it("the problems come on top, with what each one breaks", async () => {
    await draw(null);
    expect(document.querySelector(".ir-att")).not.toBeNull();
    expect(text()).toContain("Telegram for admins isn’t working");
    // the first broken one is open: what it needs and what suffers
    expect(document.querySelector(".ir-dep")).not.toBeNull();
    expect(text()).toContain("5 need attention");
  });
  it("when everything works there is the calm card and no list of problems", async () => {
    await draw(registryData({ calm: true }).rows);
    expect(document.querySelector(".ir-att")).toBeNull();
    expect(document.querySelector(".ir-calm")).not.toBeNull();
  });
  it("a row that is broken stays on the group, the rest fold into one line", async () => {
    await draw(null);
    expect(document.querySelectorAll("[data-group=notify] .ir-r").length).toBe(1);
    const fold = document.querySelector<HTMLElement>("[data-group=notify] .ir-fold")!;
    click(fold);
    expect(document.querySelectorAll("[data-group=notify] .ir-r").length).toBe(3);
  });
});

describe("owner and not owner", () => {
  it("the owner sees why", async () => {
    await draw(null, { owner: true });
    expect(text()).toContain("The last backup failed");
  });
  it("a helper sees that the owner's rows are the owner's, and not what is in them", async () => {
    await draw(null, { owner: false });
    expect(text()).not.toContain("The last backup failed");
    const fold = document.querySelector<HTMLElement>("[data-group=cloudflare] .ir-fold");
    click(fold);
    expect(rowEl("backups")?.textContent).toContain("Owner only");
    // its details have a name and a status and no way into the owner's page, no tools
    click(rowEl("backups"));
    // (the scene holds the open row in its own state)
    expect(document.querySelector(".ir-dlg")?.textContent ?? "").not.toContain("backup_status");
  });
  it("what to create outside is the owner's", async () => {
    await draw(null, { tab: "ext", owner: false });
    expect(text()).not.toContain("wrangler secret put");
    await act(async () => root?.unmount());
    root = null;
    host?.remove();
    await draw(null, { tab: "ext", owner: true });
    expect(text()).toContain("wrangler secret put TELEGRAM_BOT_TOKEN");
  });
});

describe("the details of a row", () => {
  it("say the status, the reason, the last success, where it is set up, and the tools of the row, and link there", async () => {
    await draw(null, { row: "backups" });
    const dlg = document.querySelector(".ir-dlg")!;
    expect(dlg.textContent).toContain("The last backup failed");
    expect(dlg.textContent).toContain("Last success");
    expect(dlg.textContent).toContain("Settings → Backups");
    expect(dlg.textContent).toContain("integrations_status");
    expect(dlg.textContent).toContain("backup_status");
    expect([...dlg.querySelectorAll("a")].map((a) => a.getAttribute("href"))).toContain("/settings/backups");
  });
  it("a row of a place of this very screen links to its tab", async () => {
    await draw(null, { row: "panel_watcher" });
    expect([...document.querySelectorAll(".ir-dlg a")].map((a) => a.getAttribute("href"))).toContain("/integrations?tab=ext");
  });
  it("the fix of a lost CAA record is the tab that says how, and the other fixes are the row's own page", async () => {
    await draw(null);
    const hrefs = (id: string) => [...document.querySelector(`.ir-ai[data-row="${id}"]`)!.querySelectorAll("a")].map((a) => a.getAttribute("href"));
    expect(hrefs("subscription_host")).toContain("/integrations?tab=ext");
    expect(document.querySelector('.ir-ai[data-row="backups"] a')?.getAttribute("href")).toBe("/settings/backups");
  });
});

describe("the assistant", () => {
  const ask = vi.fn();
  const listen = (e: Event) => ask((e as CustomEvent<{ text: string }>).detail.text);
  it("a broken row has the button, and it opens the assistant with the question filled in", async () => {
    window.addEventListener("mistgate:assistant-open", listen);
    await draw(null);
    const btn = [...document.querySelectorAll<HTMLElement>('.ir-ai[data-row="backups"] button')].find((b) => b.textContent === "Work it out with the assistant")!;
    click(btn);
    window.removeEventListener("mistgate:assistant-open", listen);
    expect(ask).toHaveBeenCalledTimes(1);
    const q = ask.mock.calls[0]![0] as string;
    expect(q).toContain("Backups to R2");
    expect(q).toContain("The last backup failed");
    expect(q).not.toMatch(/token|secret/i);
    ask.mockReset();
  });
  it("a row that waits for you has none, and without an assistant nobody has", async () => {
    await draw(null);
    expect([...document.querySelectorAll('.ir-ai[data-row="approvals"] button')].some((b) => b.textContent === "Work it out with the assistant")).toBe(false);
    await act(async () => root?.unmount());
    root = null;
    host?.remove();
    await draw(null, { assistant: false });
    expect(text()).not.toContain("Work it out with the assistant");
  });
});

describe("every language", () => {
  it.each(["en", "ru", "zh", "fa", "tr"] as Lang[])("draws the three tabs without a raw key (%s)", async (lang) => {
    setLang(lang);
    for (const tab of ["all", "ext", "telegram"] as const) {
      await draw(null, { tab, row: tab === "all" ? "backups" : undefined });
      expect(text(), `${lang}/${tab}`).not.toMatch(/\b(igr|igp|int)\.[a-z]/);
      await act(async () => root?.unmount());
      root = null;
      host?.remove();
    }
  });
});

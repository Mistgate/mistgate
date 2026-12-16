import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";
import { attention, attentionCount, fixTargetOf, kindOf, reasonKey, targetOf, toolsOf, type IgRow } from "./igstatus";

const row = (id: string, state: string, over: Partial<IgRow> = {}): IgRow => ({ id, group: "notify", state, reason: "", checkedUnix: 0, lastOkUnix: 0, count: 0, page: "", dependsOn: [], affects: [], ...over });

describe("kindOf", () => {
  it.each([
    ["ok", "ok"],
    ["degraded", "warn"],
    ["broken", "crit"],
    ["needs_action", "wait"],
    ["off", "off"],
    ["not_configured", "none"],
    ["edition_unavailable", "edge"],
    ["needs_owner", "owner"],
  ])("%s is %s", (state, kind) => {
    expect(kindOf(row("backups", state))).toBe(kind);
  });
  it("the watcher the panel never heard from is blind, not just not configured", () => {
    expect(kindOf(row("panel_watcher", "not_configured", { reason: "not_seen" }))).toBe("blind");
    expect(kindOf(row("panel_watcher", "not_configured"))).toBe("none");
  });
  it("the edge edition row off is the edition's own", () => {
    expect(kindOf(row("edge_edition", "off"))).toBe("edge");
  });
});

describe("attention", () => {
  const rows = [row("a", "degraded"), row("b", "ok"), row("c", "broken"), row("d", "needs_action"), row("e", "broken"), row("f", "needs_owner")];
  it("lists broken first, then what waits, then what is unstable; a stable order inside", () => {
    expect(attention(rows).map((r) => r.id)).toEqual(["c", "e", "d", "a"]);
    expect(attentionCount(rows)).toBe(4);
  });
});

describe("targets", () => {
  it("the admins' bot and the watcher are the tabs of this very screen", () => {
    expect(targetOf(row("telegram_admin_bot", "ok", { page: "/integrations" }))).toMatchObject({ to: "/integrations", search: { tab: "telegram" } });
    expect(targetOf(row("panel_watcher", "ok", { page: "/integrations" }))).toMatchObject({ to: "/integrations", search: { tab: "ext" } });
  });
  it("any other row goes where the server says, with its query", () => {
    expect(targetOf(row("approvals", "ok", { page: "/ai?tab=approvals" }))).toMatchObject({ to: "/ai", search: { tab: "approvals" } });
  });
  it("a page that is not a path of the panel goes nowhere", () => {
    expect(targetOf(row("x", "ok", { page: "https://example.org/x" }))).toBeNull();
    expect(targetOf(row("x", "ok", { page: "//example.org/x" }))).toBeNull();
    expect(targetOf(row("edge_edition", "off", { page: "" }))).toBeNull();
  });
  it("a lost CAA record is made outside the panel: the fix is the tab that says how", () => {
    expect(fixTargetOf(row("subscription_host", "degraded", { reason: "caa_lost", page: "/settings/domains" }))).toMatchObject({ to: "/integrations", search: { tab: "ext" } });
  });
});

describe("reasons", () => {
  it("a code the SPA has words for gets a key, any other none", () => {
    expect(reasonKey("revoked")).toBe("igr.r.revoked");
    expect(reasonKey("some_new_code")).toBeNull();
  });
});

describe("MCP tools of a row", () => {
  // the names are the server's: a tool that is renamed there must be renamed here
  const names = new Set(
    readFileSync(resolve(process.cwd(), "../internal/panel/mcp/testdata/tools_by_profile.txt"), "utf8")
      .split(/\s+/)
      .map((w) => w.replace(/[^a-z0-9_]/g, "")),
  );
  it("every tool the registry names exists", () => {
    const all = Object.values(toolsOf).flat();
    expect(all.length).toBeGreaterThan(0);
    for (const n of all) expect(names.has(n), n).toBe(true);
    expect(names.has("integrations_status")).toBe(true);
  });
});

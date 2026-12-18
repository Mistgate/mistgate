import { validatePaging } from "@/lib/paging";
import { isWayId, type WayId } from "@/lib/ways";

export const nodeTabs = ["overview", "ways", "profiles", "exit", "checks", "history", "doctor", "server"] as const;
export type NodeTab = (typeof nodeTabs)[number];

/** The questions of the Checks tab, the five tiles in the board's order; the bare `?tab=checks` opens the one with something to say. */
export const checkSections = ["country", "sites", "port", "speed", "loss"] as const;
export type CheckSection = (typeof checkSections)[number];

/** The parts of the History tab; the events are its first, the bare `?tab=history`. */
export const historyViews = ["events", "journal", "logs"] as const;
export type HistoryView = (typeof historyViews)[number];

/** The sections of the Server tab, the menu on its left; the bare `?tab=server` is the first. */
export const serverSections = ["node", "ch", "ag", "ssh", "guard", "site", "awg", "sys", "dbg", "del"] as const;
export type ServerSection = (typeof serverSections)[number];

/** The Ways in tab's view: the list or the graph (ADR 0016); the graph is the board's schematic, `map=1` its whole route map. */
export type WaysView = "list" | "graph";
export type NodeSearch = { tab?: NodeTab; sv?: Exclude<ServerSection, "node">; way?: WayId; add?: string; view?: Exclude<HistoryView, "events"> | WaysView; before?: number; size?: number; /** The Checks tab: the open question, and the IPv6 read (`ip=6`; IPv4 is the bare one). */ ck?: CheckSection; ip?: "6"; /** The graph of the Ways in tab, full screen. */ full?: "1"; /** The route map (the graph's canvas with drag and drop) in place of the schematic. */ map?: "1"; /** Came from the fleet map: the page shows its breadcrumb back. */ from?: "map" };

/**
 * Search-param validation of /nodes/$id: only a known tab other than the first is kept in the URL. `add` (a profile id,
 * on the profiles tab) opens the add-profile dialog with that profile chosen: the profile page links here. On the ways
 * tab `way` is the open lane (direct, ipv6, via:<entry>, out:<exit>) and `add` the "New way in" dialog: "1", or
 * "via:<entry>" straight at that entry's servers ("via:<entry>/<server>" with that one server only), "from:<entry>" the entry's wizard "Carry more nodes through…" (on the entry's own page), or "ipv6" the IPv6 entry's dialog (Reachability and the alerts link there). The history
 * tab keeps its part (`view`, the events without one) and, on the events, where their log is read from (`before`) and
 * the rows per page (`size`).
 */
export const validateNodeSearch = (s: Record<string, unknown>): NodeSearch => {
  const r = validateTab(s);
  return s.from === "map" ? { ...r, from: "map" } : r;
};
const validateTab = (s: Record<string, unknown>): NodeSearch => {
  if (!nodeTabs.includes(s.tab as NodeTab) || s.tab === "overview") return {};
  const tab = s.tab as NodeTab;
  if (tab === "history") {
    if (s.view === "journal" || s.view === "logs") return { tab, view: s.view };
    const { before, size } = validatePaging(s);
    return { tab, ...(before ? { before } : {}), ...(size ? { size } : {}) };
  }
  if (tab === "ways") {
    const add = s.add === "1" || s.add === 1 ? "1" : typeof s.add === "string" && (s.add === "ipv6" || /^via:[\w-]+(\/[\w-]+)?$/.test(s.add) || /^from:[\w-]+$/.test(s.add)) ? s.add : undefined;
    return { tab, ...(isWayId(s.way) ? { way: s.way } : {}), ...(add ? { add } : {}), ...(s.view === "graph" || s.view === "list" ? { view: s.view } : {}), ...(s.map === "1" || s.map === 1 ? { map: "1" as const } : {}), ...(s.full === "1" || s.full === 1 ? { full: "1" as const } : {}) };
  }
  if (tab === "checks") return { tab, ...(checkSections.includes(s.ck as CheckSection) ? { ck: s.ck as CheckSection } : {}), ...(s.ip === "6" || s.ip === 6 ? { ip: "6" as const } : {}) };
  if (tab === "server") return serverSections.includes(s.sv as ServerSection) && s.sv !== "node" ? { tab, sv: s.sv as Exclude<ServerSection, "node"> } : { tab };
  return tab === "profiles" && typeof s.add === "string" && s.add !== "" ? { tab, add: s.add } : { tab };
};

/**
 * Where a link made for the old tabs lands now (bookmarks, the docs of older versions): the Ports and Relays of Profiles
 * went into Ways in, Settings split into Exit (WARP and its `#warp`) and Server, Users went into the Overview (`#people`), Logs, Journal and Events into History. Undefined
 * for a link that needs nothing. The route answers it with a `replace` redirect.
 */
export function upgradeNodeLink(s: Record<string, unknown>, hash: string): { search: NodeSearch; hash: string } | undefined {
  switch (s.tab) {
    case "profiles":
      // the ports and the relays moved to the ways in
      return hash === "ports" ? { search: { tab: "ways", way: "direct" }, hash: "" } : hash === "relays" ? { search: { tab: "ways" }, hash: "" } : undefined;
    case "settings":
      return hash === "warp" ? { search: { tab: "exit" }, hash } : { search: { tab: "server" }, hash };
    case "users":
      return { search: {}, hash: "people" };
    case "logs":
    case "journal":
      return { search: { tab: "history", view: s.tab }, hash };
    case "events":
      return { search: validateNodeSearch({ ...s, tab: "history" }), hash };
  }
  return undefined;
}

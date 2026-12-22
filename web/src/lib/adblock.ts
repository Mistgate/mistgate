import { Code, ConnectError } from "@connectrpc/connect";
import { queryOptions } from "@tanstack/react-query";
import { AdblockListState, type CheckAdblockDomainResponse, type GetAdblockListsResponse } from "@/gen/mistgate/admin/v1/dns_pb";
import type { T } from "@/i18n";
import type { MessageKey } from "@/i18n/en";
import { dns } from "./api";
import { nearDay, type Fmt } from "./format";
import { plain, type Plain } from "./plain";
import { pollMs } from "./queries";

// The ad block lists of the node resolver (GetAdblockLists) in words. The server decides the state (dns.proto AdblockListState,
// internal/panel/adblock/service.go); here it only gets a word, a tone and a sentence.

export type AdblockLists = Plain<GetAdblockListsResponse>;
export type AdblockList = AdblockLists["lists"][number];

/** The lists by the id the panel gives them, in its order. */
export const adblockSources = [
  { id: "hagezi_normal", name: "HaGeZi Multi NORMAL", text: "dn.bk.hagezi", url: "https://github.com/hagezi/dns-blocklists" },
  { id: "adguard_dns", name: "AdGuard DNS filter", text: "dn.bk.adguard", url: "https://github.com/AdguardTeam/AdGuardSDNSFilter" },
] as const;
export const listName = (id: string): string => adblockSources.find((s) => s.id === id)?.name ?? id;

/** null: this panel has no such calls (the Cloudflare edition, an older panel), so there is nothing to ask again. Under "dns": saved rules change the built list. */
export const adblockListsQuery = queryOptions({
  queryKey: ["dns", "adblock-lists"],
  queryFn: async ({ signal }): Promise<AdblockLists | null> => {
    try {
      return plain(await dns.getAdblockLists({}, { signal }));
    } catch (e) {
      if (ConnectError.from(e).code === Code.Unimplemented) return null;
      throw e;
    }
  },
  refetchInterval: (q) => adblockPollMs(q.state),
  staleTime: 5_000, // the tab and its first card read it one after the other
});

/**
 * How often the lists are read. After "Try again" (`asked`) sooner, until the panel says something new. A first read that failed waits for the
 * person: asking again by itself would take the message away and bring it back every time.
 */
export const adblockPollMs = ({ data, status }: { data: AdblockLists | null | undefined; status: string }, asked: readonly AdblockList[] | null = null): number | false =>
  data === null || (!data && status === "error") ? false : data?.lists.some((l) => isOldFailure(l, asked)) ? 2_000 : pollMs;

/** Is this the failure that was on the screen when "Try again" was pressed? A new one has a time of its own for the next try. */
export const isOldFailure = (l: AdblockList, asked: readonly AdblockList[] | null): boolean =>
  l.state === AdblockListState.FAILED && !!asked?.some((a) => a.id === l.id && a.state === l.state && a.errorCode === l.errorCode && a.nextTryUnix === l.nextTryUnix);

export type ListTone = "busy" | "warn" | "off" | "";

/** The state of a list in a word or two. `said` is the same for a screen reader, without the time that goes on. */
export function listState(t: T, fmt: Fmt, l: AdblockList, waiting: boolean, now: number): { text: string; said: string; tone: ListTone } {
  const say = (key: MessageKey, tone: ListTone) => ({ text: t(key), said: t(key), tone });
  if (waiting) return say("dn.ls.asked", "busy");
  switch (l.state) {
    case AdblockListState.NOT_NEEDED:
      return say("dn.ls.off", "off");
    case AdblockListState.DOWNLOADING:
      return say("dn.ls.loading", "busy");
    case AdblockListState.READY:
      // no names yet: the panel has just started and has not read its copy
      return l.names === 0 ? say("dn.ls.unread", "off") : { text: t("dn.ls.updated", { ago: fmt.ago(l.updatedUnix, now) }), said: t("dn.ls.ready"), tone: "" };
    case AdblockListState.FAILED:
      return say(l.errorCode === "store_failed" ? "dn.ls.unsaved" : l.errorCode === "build_failed" ? "dn.ls.unbuilt" : "dn.ls.failed", "warn");
  }
  return { text: "—", said: "", tone: "off" };
}

const whys: Record<string, MessageKey> = {
  unreachable: "dn.ls.why.unreachable",
  http_status: "dn.ls.why.http_status",
  too_large: "dn.ls.why.too_large",
  unreadable: "dn.ls.why.unreadable",
  too_few_names: "dn.ls.why.too_few_names",
  canary: "dn.ls.why.canary",
  shrunk: "dn.ls.why.shrunk",
  build_failed: "dn.ls.why.build_failed",
  store_failed: "dn.ls.why.store_failed",
};

/** Why the last attempt failed, what works meanwhile and when the next one is; "" for a list that did not fail. `built`: the panel has built a list since its start. */
export function listWhy(t: T, fmt: Fmt, l: AdblockList, built: boolean, now: number): string {
  if (l.state !== AdblockListState.FAILED) return "";
  const why = t(whys[l.errorCode] ?? "dn.ls.why.other");
  const copy =
    l.errorCode === "store_failed" // the nodes have the new list, whatever copy the panel holds
      ? ""
      : l.names === 0
        ? t("dn.ls.noCopy")
        : l.errorCode === "build_failed" && !built // a copy that nothing was built from yet: not known to work
          ? ""
          : t("dn.ls.copy", { date: fmt.date(l.updatedUnix) });
  const at = l.nextTryUnix;
  const next =
    at === 0
      ? ""
      : at * 1000 <= now // due; the panel looks every 10 minutes
        ? t("dn.ls.nextSoon")
        : nearDay(at, new Date(now)) === "today"
          ? t("dn.ls.next", { time: fmt.clock(at) })
          : t("dn.ls.nextDay", { date: fmt.date(at), time: fmt.clock(at) });
  const comma = t("dn.ls.comma");
  return copy ? why + t("rsv.sep") + [copy, next].filter(Boolean).join(comma) : [why, next].filter(Boolean).join(comma);
}

/** What came of a domain check: the panel's answer to what was typed, or why there is none. */
export type DomainCheckResult = { typed: string; answer: Plain<CheckAdblockDomainResponse> } | { error: unknown };

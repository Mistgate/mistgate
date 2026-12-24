import { Code, ConnectError } from "@connectrpc/connect";
import { queryOptions, useQuery } from "@tanstack/react-query";
import { NodeResolverMode, NodeResolverState, type GetResolverFleetResponse, type NodeResolver } from "@/gen/mistgate/admin/v1/node_pb";
import type { T } from "@/i18n";
import type { MessageKey } from "@/i18n/en";
import { nodes } from "./api";
import type { Fmt } from "./format";
import { plain, type Plain } from "./plain";
import { pollMs } from "./queries";

// The node resolver (Node.resolver) in words, for every screen that names it: DNS → Resolver, the Exit tab, and later the presets and
// Doctor. The server decides the state (node.proto NodeResolverState); here it only gets a word, a tone and a sentence.

export type Resolver = Plain<NodeResolver>;
export type ResolverFleet = Plain<GetResolverFleetResponse>;
export type ResolverRow = ResolverFleet["nodes"][number];
export type ResolverTone = "ok" | "warn" | "bad" | "off";

/** The built-in preset that hands out the node's own address (DnsPreset.node_resolver); a panel that does not have it gives the address to nobody. */
export const NODE_PRESET = "dns_builtin_node";

/** The resolver of every active node. null: this panel does not collect it (Unimplemented), so there is nothing to ask again. */
export const resolverFleetQuery = queryOptions({
  queryKey: ["resolver-fleet"],
  queryFn: async ({ signal }): Promise<ResolverFleet | null> => {
    try {
      return plain(await nodes.getResolverFleet({}, { signal }));
    } catch (e) {
      if (ConnectError.from(e).code === Code.Unimplemented) return null;
      throw e;
    }
  },
  refetchInterval: (q) => (q.state.data === null ? false : pollMs),
});

const troubles: readonly NodeResolverState[] = [NodeResolverState.DOWN, NodeResolverState.DEGRADED, NodeResolverState.FALLBACK];

/**
 * What the DNS section needs for its strip: is there a Resolver tab (`undefined` while the panel has not answered; a failed read is not
 * "no tab": the tab says what went wrong), and does it carry the dot "something needs a look".
 */
export function useResolverTab(): { shown: boolean | undefined; mark: boolean } {
  const q = useQuery(resolverFleetQuery);
  return {
    shown: q.data === undefined ? (q.isError ? true : undefined) : q.data !== null,
    mark: !!q.data?.nodes.some((n) => n.resolver && troubles.includes(n.resolver.state)),
  };
}

const tones: Record<NodeResolverState, ResolverTone> = {
  [NodeResolverState.UNSPECIFIED]: "off",
  [NodeResolverState.AGENT_OLD]: "off",
  [NodeResolverState.OFF]: "off",
  [NodeResolverState.UNKNOWN]: "off",
  [NodeResolverState.OK]: "ok",
  [NodeResolverState.FALLBACK]: "warn",
  [NodeResolverState.DEGRADED]: "bad",
  [NodeResolverState.DOWN]: "bad",
};
export const resolverTone = (state: NodeResolverState): ResolverTone => tones[state] ?? "off";

const words: Partial<Record<NodeResolverState, MessageKey>> = {
  [NodeResolverState.AGENT_OLD]: "rsv.st.old",
  [NodeResolverState.OFF]: "rsv.st.off",
  [NodeResolverState.UNKNOWN]: "rsv.st.unknown",
  [NodeResolverState.OK]: "rsv.st.ok",
  [NodeResolverState.FALLBACK]: "rsv.st.fallback",
  [NodeResolverState.DEGRADED]: "rsv.st.awg",
  [NodeResolverState.DOWN]: "rsv.st.down",
};
/** "answers", "fallback path"…; a state this page does not know (or none yet) is only the switch: on or off. */
export const resolverWord = (t: T, state: NodeResolverState, enabled: boolean): string => t(words[state] ?? (enabled ? "rsv.st.on" : "rsv.st.off"));

/** The quiet word after the state: how it answers, or since when it does not. */
export function resolverDetail(t: T, fmt: Fmt, r: Resolver | undefined): string {
  switch (r?.state) {
    case NodeResolverState.OK:
      return r.mode === NodeResolverMode.SELF ? t("rsv.mode.self") : r.mode === NodeResolverMode.SERVERS ? t("rsv.mode.servers") : "";
    case NodeResolverState.DOWN:
    case NodeResolverState.FALLBACK:
      return r.stateSinceUnix > 0 ? t("rsv.since", { time: fmt.stamp(r.stateSinceUnix) }) : "";
  }
  return "";
}

/** How old a report may be before the panel takes it for none (internal/panel/dns/resolver.go ResolverStale). */
const STALE_S = 5 * 60;

/** What the state means for people, in a sentence; "" where the state says it all (it answers). */
export function resolverWhy(t: T, fmt: Fmt, r: Resolver | undefined, o: { enabled: boolean; country?: string; now?: number }): string {
  switch (r?.state) {
    case NodeResolverState.AGENT_OLD:
      return t(o.enabled ? "rsv.why.oldOn" : "rsv.why.old");
    case NodeResolverState.OFF:
      return r.addressGiven ? t("rsv.why.standby") : t(o.country === "RU" ? "rsv.why.ru" : "rsv.why.off");
    case NodeResolverState.UNKNOWN:
      // just switched on: the last report is fresh, but it is about the forwarding of a node that was off
      if (o.enabled && r.mode === NodeResolverMode.STANDBY && (o.now ?? Date.now()) / 1000 - r.checkedUnix < STALE_S) return t("rsv.ex.first");
      return [t("rsv.why.unknown"), r.checkedUnix > 0 ? t("rsv.why.checked", { ago: fmt.ago(r.checkedUnix, o.now) }) : ""].filter(Boolean).join(t("rsv.sep"));
    case NodeResolverState.DOWN:
      return t("rsv.why.down");
    case NodeResolverState.DEGRADED:
      return t("rsv.why.awg");
    case NodeResolverState.FALLBACK:
      return t("rsv.why.fallback");
  }
  return "";
}

/**
 * The state to draw beside the switch. A switch that was just turned is ahead of the node's report (and of the next read): "off" next to a
 * switch that is on, or "answers" next to one that is off, is the state of a moment ago, so only the switch speaks until the panel has a new one.
 * (By the contract a node that is off is OFF, unless its agent is old or a subscription may carry its address: that one keeps answering, so it
 * can also be silent or in trouble.)
 */
export function resolverStateNow(r: Resolver | undefined, enabled: boolean): NodeResolverState {
  const s = r?.state ?? NodeResolverState.UNSPECIFIED;
  const working = s === NodeResolverState.OK || s === NodeResolverState.FALLBACK;
  const settled = s === NodeResolverState.OFF || s === NodeResolverState.AGENT_OLD;
  const stale = enabled ? s === NodeResolverState.OFF : working || (!settled && !r?.addressGiven);
  return stale ? NodeResolverState.UNSPECIFIED : s;
}

/**
 * Switched on and answering now, so its address can be typed by hand. One in trouble in its AmneziaWG tunnels is not (that is where people
 * type it), nor one whose first check is still running: the panel calls it OK, with no check behind it yet.
 */
export const answersNow = (r: Resolver | undefined, enabled: boolean): boolean => !!r?.checkedUnix && [NodeResolverState.OK, NodeResolverState.FALLBACK].includes(resolverStateNow(r, enabled));

/** The hash of the card with the addresses on DNS → Resolver. */
export const ADDRESSES = "addresses";

/** A share of the day's queries in the language's own way, a dash when nobody asked anything. A few are "<1", not "0". */
export const queryShare = (t: T, fmt: Fmt, part: number, queries: number): string => {
  if (queries <= 0) return "—";
  const share = (part / queries) * 100;
  return t("rsv.pct", { n: share > 0 && share < 0.5 ? `<${fmt.num(1, 0)}` : fmt.num(share, 0) });
};

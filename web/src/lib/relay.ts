import { queryOptions } from "@tanstack/react-query";
import type { StatusKind } from "@/components/ui/status";
import { InboundState } from "@/gen/mistgate/admin/v1/common_pb";
import type { Relay, RelayCandidate, RelayCountryHint, RelayReachHint, RelayStage } from "@/gen/mistgate/admin/v1/relay_pb";
import type { T } from "@/i18n";
import type { MessageKey } from "@/i18n/en";
import { relays as relaysApi } from "./api";
import { plain, type Plain } from "./plain";
import { pollMs } from "./queries";
import { blockedOf, bridgeCarries, bridgeFailed, bridgeReason, modeOf, reachReason } from "./relay-bridge";

// Relays (relay.proto): a port of an entry node that passes a server of another node (the exit) on, unchanged. Owner only.
// The node page shows them twice: on the entry, the list with its checks and switches (screens/node/relays.tsx); on the
// exit, a quiet line. Everything worded here is what that page says; the codes come from the panel, the words are
// i18n/relay.ts.

export type RelayMsg = Plain<Relay>;
export type Candidate = Plain<RelayCandidate>;
export type Stage = Plain<RelayStage>;
export type CountryHint = Plain<RelayCountryHint>;
export type ReachHint = Plain<RelayReachHint>;

/** The label of a path through an entry: "via RU", or "via a relay" for an entry with no country. */
export const viaLabel = (t: T, cc: string) => (cc ? t("relay.via", { cc }) : t("relay.viaAny"));

/** The relays with this node at either end, oldest first. Under ["relays"], so a change refreshes every node page. */
export const relaysQuery = (nodeId: string) =>
  queryOptions({
    queryKey: ["relays", nodeId],
    queryFn: async ({ signal }) => plain(await relaysApi.listRelays({ nodeId }, { signal })).relays,
    refetchInterval: pollMs,
  });

/** What the entry could pass on, with the hints. Read once a minute at most: it builds every server of the fleet. */
export const candidatesQuery = (viaNodeId: string) =>
  queryOptions({
    queryKey: ["relays", "candidates", viaNodeId],
    queryFn: async ({ signal }) => plain(await relaysApi.listRelayCandidates({ viaNodeId }, { signal })),
    staleTime: 60_000,
  });

/** How fresh a passing leg check must be to switch a relay on (relay_check.go relayCheckTTL). */
export const checkTtlS = 15 * 60;

/** Failed rounds in a row that make a relay that is on "down", as they open its alert. */
export const monitorStreak = 2;

/** The row's state: what the agent, the last check and the panel's rounds through it say. "checking" is the page's own, while a call runs. */
export type RelayState = "on" | "off" | "failed" | "applying" | "checking";

export function relayState(r: Pick<RelayMsg, "enabled" | "state" | "check" | "monitor"> & { mode?: string; activeMode?: string; reverseBlocked?: string; network?: string }): Exclude<RelayState, "checking"> {
  if (r.enabled && r.state === InboundState.FAILED) return "failed"; // the entry could not install the forward
  if (bridgeFailed(r)) return "failed"; // it stands in the bridge and the exit does not hold it
  if (r.check && !r.check.ok && !bridgeCarries(r)) return "failed"; // the last check failed: switched off by it, or found broken while on (a leg the bridge stands in for is no failure)
  // the panel's rounds through it failed twice running: what opens the relay_down alert (relay_round.go failStreakMin)
  if (r.enabled && r.monitor && !r.monitor.ok && r.monitor.failStreak >= monitorStreak) return "failed";
  if (r.enabled) return r.state === InboundState.ACTIVE ? "on" : "applying";
  return "off";
}

export const statePill: Record<RelayState, { kind: StatusKind; word: MessageKey }> = {
  on: { kind: "ok", word: "relay.state.on" },
  off: { kind: "off", word: "relay.state.off" },
  failed: { kind: "bad", word: "relay.state.failed" },
  applying: { kind: "busy", word: "relay.state.applying" },
  checking: { kind: "busy", word: "relay.state.checking" },
};

/** Why "Turn on" is not offered yet, or "" when it is: the panel's gate (a passing leg check under 15 min), said before the click. */
export type Gate = "" | "agent_old" | "exit_down" | "unchecked" | "failed" | "stale";

export function enableGate(r: Pick<RelayMsg, "agentSupported" | "exitLive" | "check" | "network"> & { mode?: string; reverseBlocked?: string }, nowS: number): Gate {
  if (!r.agentSupported) return "agent_old";
  if (!r.exitLive) return "exit_down";
  const mode = modeOf(r);
  const reach = r.check?.reverseReach;
  const bridgeOk = blockedOf(r) === "" && reach?.status === "ok" && nowS - reach.atUnix <= checkTtlS;
  // the bridge only (relay_check.go reverseRelayGate): the exit reached the entry's bridge a moment ago, the leg does not matter
  if (mode === "reverse") return bridgeOk ? "" : !reach?.status ? "unchecked" : reach.status === "fail" || reach.status === "skipped" ? "failed" : "stale";
  const leg = r.check?.leg;
  const direct: Gate = !leg?.status ? "unchecked" : leg.status !== "ok" && !unverifiable(leg) ? "failed" : nowS - leg.atUnix > checkTtlS || r.check!.network !== r.network ? "stale" : "";
  // auto: the direct leg passed, or it failed and the bridge passes
  return mode === "auto" && direct !== "" && bridgeOk && leg?.status === "fail" ? "" : direct;
}

/** A stage the panel had no way to probe (a server with no name of its own to check, like MTProto fronting another site):
 * not a failure, the relay may be on, it is just not proven (relay_check.go). */
export const unverifiable = (s?: Pick<Stage, "status" | "code">) => s?.status === "skipped" && s.code === "unverifiable";

/** The names a reason sentence fills in. */
export type RelayNames = { entry: string; exit: string; exitPort: number; port: number; network: string };

export const namesOf = (r: Pick<RelayMsg, "viaNodeName" | "exitNodeName" | "exitPort" | "port" | "network">): RelayNames => ({
  entry: r.viaNodeName,
  exit: r.exitNodeName,
  exitPort: r.exitPort,
  port: r.port,
  network: r.network,
});

/**
 * The leg by address family: the family the relay is on now and the other one, each with the newest probe made over it. The last
 * check's leg stands for the family in use and other_leg for the other, unless the stage names its family itself (a check made
 * before the owner changed the family).
 */
export function legFamilies(r: Pick<RelayMsg, "check" | "otherLeg"> & { activeLeg?: string }): { cur: "4" | "6"; other: "4" | "6"; curStage?: Stage; otherStage?: Stage } {
  const cur = r.activeLeg === "6" ? "6" : "4";
  const other = cur === "6" ? "4" : "6";
  const known = [
    { s: r.check?.leg, f: cur },
    { s: r.otherLeg, f: other },
  ].flatMap(({ s, f }) => (s?.status ? [{ s, f: s.family || f }] : []));
  const of = (f: string) => known.filter((x) => x.f === f).sort((a, b) => b.s.atUnix - a.s.atUnix)[0]?.s;
  return { cur, other, curStage: of(cur), otherStage: of(other) };
}

/** The leg fails over the family in use and passes over the other: the owner is told to change the family. */
export function otherLegPasses(r: Parameters<typeof legFamilies>[0]): boolean {
  const f = legFamilies(r);
  return f.curStage?.status === "fail" && f.otherStage?.status === "ok";
}

// Codes of a failed stage with a sentence of their own; the rest ("refused", "timeout", "no_route", "failed", a new one) read
// as the stage's plain reason.
const ownWords = ["node_offline", "exit_offline", "agent_too_old", "no_sender", "same_host", "busy", "unverifiable", "spec", "apply_failed", "apply_timeout", "switched_off", "no_ipv6_address"] as const;

/**
 * A failed stage in words: "msk1 cannot reach de1 on 443/tcp" (leg), "8443/tcp on msk1 is not reachable from outside" (path),
 * or the code's own sentence. The leg is about the exit's port, the path about the entry's.
 */
export function stageReason(t: T, stage: "leg" | "path", s: Pick<Stage, "code" | "verdict" | "sent" | "got">, n: RelayNames): string {
  const port = stage === "leg" ? n.exitPort || n.port : n.port;
  const vars = { entry: n.entry, exit: n.exit, port, net: n.network || "tcp", got: s.got, sent: s.sent };
  if ((ownWords as readonly string[]).includes(s.code)) return t(`relay.why.${s.code as (typeof ownWords)[number]}`, vars);
  if (s.code === "other" || s.verdict === "other") return t(`relay.why.other.${stage}`, vars);
  if ((s.code === "lossy" || s.code === "broken") && s.sent > 0) return t(`relay.why.udp.${stage}`, vars);
  return t(`relay.why.${stage}`, vars);
}

/**
 * The first failed stage of the relay's last check in words, or "" when none failed. A bridge stage ("reverse_reach", "bridge")
 * speaks of the bridge; a failed leg of a relay that may use a bridge says when the bridge does not help either.
 */
export function checkReason(t: T, r: Pick<RelayMsg, "check" | "viaNodeName" | "exitNodeName" | "exitPort" | "port" | "network"> & { enabled?: boolean; mode?: string; activeMode?: string }): string {
  const c = r.check;
  const n = { entry: r.viaNodeName, exit: r.exitNodeName };
  if (c?.bridge && (c.stage === "bridge" || bridgeFailed(r))) return bridgeReason(t, c.bridge, n);
  if (!c || c.ok) return "";
  if (c.stage === "reverse_reach") return c.reverseReach ? reachReason(t, c.reverseReach, n) : "";
  const stage = c.stage === "path" ? "path" : "leg";
  const s = c[stage];
  const why = s ? stageReason(t, stage, s, namesOf(r)) : "";
  const reach = c.reverseReach;
  // the bridge was tried because the leg failed, and it failed too
  if (why && stage === "leg" && reach?.status === "fail" && modeOf(r) !== "dnat") return t("relay.why.both", { reason: why, bridge: reachReason(t, reach, n) });
  return why;
}

/**
 * What the entry's agent reported when it could not install the forward ("forward_drop", "resolve: …", "refused: …"), or why the
 * panel did not send it one ("agent_old", "no_ipv6_address": an IPv6 leg).
 */
export function agentError(t: T, lastError: string, n: Pick<RelayNames, "entry" | "exit">): string {
  const head = lastError.split(":")[0]!.trim();
  const key = (
    {
      forward_drop: "relay.err.forward_drop",
      resolve: "relay.err.resolve",
      refused: "relay.err.refused",
      unsupported_host: "relay.err.unsupported_host",
      agent_old: "relay.err.agent_old",
      no_ipv6_address: "relay.err.no_ipv6_address",
    } as const
  )[head];
  return t(key ?? "relay.err.other", n);
}

/** The exits a relay is for: some networks of the audience country see them dark. */
export const isCut = (h?: Pick<CountryHint, "verdict">) => h?.verdict === "blocked" || h?.verdict === "partial";

export type Hint = { tone: StatusKind; text: string };

/** "From RU: blocked on MTS, Tele2": the exit's country check. */
export function countryHint(t: T, cc: string, h?: CountryHint): Hint {
  const networks = (h?.dark ?? []).join(", ");
  switch (h?.verdict) {
    case "blocked":
    case "partial":
      return { tone: h.verdict === "blocked" ? "bad" : "warn", text: networks ? t("relay.hint.country.cut", { cc, networks }) : t("relay.hint.country.cutAll", { cc }) };
    case "ok":
      return { tone: "ok", text: t("relay.hint.country.ok", { cc }) };
    case "listed":
      return { tone: "warn", text: t("relay.hint.country.listed", { cc }) };
  }
  return { tone: "off", text: t("relay.hint.country.no_data", { cc }) };
}

/** Does the entry reach the exit: the TSPU probe's row for it ("msk1 → de1 passes"), or "no TSPU on the entry's path", or no data. */
export function reachHint(t: T, entry: string, exit: string, h?: ReachHint): Hint {
  switch (h?.verdict) {
    case "reach":
      return h.source === "refs_pass" ? { tone: "ok", text: t("relay.hint.reach.refs", { entry }) } : { tone: "ok", text: t("relay.hint.reach.tspu", { entry, exit }) };
    case "partial":
      return { tone: "warn", text: t("relay.hint.reach.partial", { entry, exit }) };
    case "blocked":
      return { tone: "bad", text: t("relay.hint.reach.blocked", { entry, exit }) };
  }
  return { tone: "off", text: t("relay.hint.reach.no_data", { entry }) };
}

/**
 * Do people reach the entry on the networks that see the exit dark? Only for an exit that is dark somewhere (else there is
 * nothing to compare): the entry dark on some of them too means the relay does not help there.
 */
export function seenHint(t: T, entry: string, exit?: CountryHint, entryHint?: CountryHint): Hint | null {
  const dark = exit?.dark ?? [];
  if (!isCut(exit) || dark.length === 0) return null;
  if (!entryHint || entryHint.verdict === "no_data" || !entryHint.verdict) return { tone: "off", text: t("relay.hint.seen.no_data", { entry }) };
  const both = dark.filter((x) => entryHint.dark.includes(x));
  if (both.length > 0) return { tone: "bad", text: t("relay.hint.seen.no", { entry, networks: both.join(", ") }) };
  return { tone: "ok", text: t("relay.hint.seen.yes", { entry, networks: dark.join(", ") }) };
}

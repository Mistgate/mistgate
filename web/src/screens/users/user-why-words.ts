import type { GetUserCauseResponse } from "@/gen/mistgate/admin/v1/user_pb";
import { type Fmt } from "@/lib/format";
import { countryIn } from "@/lib/health";
import type { Plain } from "@/lib/plain";
import { GB, dayDate } from "./format";
import type { DetailN, UserN as User } from "./model";
import type { Key, Tx } from "./t";
import { P } from "./user-bits";
import { deviceLabel } from "./user-connection";

// What the panel answers to "why can this person not connect" (UserService.GetUserCause, internal/panel/cause/why.go), in words. The
// codes are the panel's, and so is the choice of the cause: nothing is weighed here. A code that has no words yet is never shown raw.

export type Cause = Plain<GetUserCauseResponse>;
export type Item = Cause["also"][number];
export type Gap = Cause["notChecked"][number];
export type Ctx = { t: Tx; fmt: Fmt; data: DetailN; now: number };

/** Where the button of a cause leads: another tab of this page or another screen. `owner`: the policy lets nobody else act there. */
export type Go = { word: Key; owner?: boolean } & ({ tab: "access" | "logs" } | { to: string; params?: Record<string, string>; search?: Record<string, string> });
export type Say = { title: string; line?: string; icon: string; go?: Go };

/** The states the banner at the top of the page names itself. */
export const stops = ["disabled", "expired", "over_quota"];

/** What stops the person altogether, in the words of the banner. */
export function stopWords(code: string, user: User, t: Tx, now: number): { title: string; line: string } {
  if (code === "disabled") return { title: t("up.ban.off"), line: t("up.ban.offBody") };
  if (code === "expired") {
    const days = Math.floor((now - user.expiresUnix) / 86400);
    return { title: days < 1 ? t("users.alert.expiredToday") : t.n("up.ban.expired", days), line: t("up.ban.expiredBody") };
  }
  return {
    title: t("up.ban.quota"),
    line: t("up.ban.quotaBody", { used: String(Math.round((user.usedBytes / GB) * 10) / 10), q: Math.round(user.quotaBytes / GB), date: user.nextResetUnix > 0 ? dayDate(t, user.nextResetUnix, false) : "—" }),
  };
}

const access = (word: Key): Go => ({ word, tab: "access" });
const nodePage = (id: string): Go => ({ word: "up.why.toNode", to: "/nodes/$id", params: { id } });
const nodeList: Go = { word: "up.why.toNodes", to: "/nodes" };
const profiles: Go = { word: "up.why.toProfiles", to: "/profiles", owner: true };

type Node = Item["nodes"][number];
/** Words that name the item's node; without its name there are none. */
const named = <R>(x: Item, say: (n: Node) => R): R | null => {
  const n = x.nodes.find((v) => v.nodeName !== "");
  return n ? say(n) : null;
};
/** The same for a check from a country: the node and the country as it stands after "from". */
const from = <R>(x: Item, t: Tx, say: (at: { node: string; country: string }) => R): R | null => named(x, (n) => (n.country ? say({ node: n.nodeName, country: countryIn(t, n.country) }) : null));

/** "de1, fi1 and 2 more". */
function names(t: Tx, nodes: readonly Node[]): string {
  const [a = "", b, ...rest] = nodes.map((n) => n.nodeName).filter(Boolean);
  if (!b) return a;
  return rest.length > 0 ? t("up.why.nodesMore", { a, b, n: rest.length }) : t("up.why.nodes2", { a, b });
}
const percent = (fmt: Fmt, permille: number) => fmt.num(permille / 10, permille < 100 ? 1 : 0);

type Words = {
  /** As the cause; null: the answer lacks what the words need. Absent: this is never the cause. */
  say?: (c: Ctx, x: Item) => Say | null;
  /** As lines of "Also noticed"; absent: the title of `say`. */
  also?: (c: Ctx, x: Item) => (string | null)[];
};

const stop = (code: string): Words => ({ say: ({ t, data, now }) => ({ ...stopWords(code, data.user, t, now), icon: P.warn }) });

/** Every code of why.go (user-why.test.tsx reads them there: one without words here fails). */
export const causeWords: Record<string, Words> = {
  disabled: stop("disabled"),
  expired: stop("expired"),
  over_quota: stop("over_quota"),
  no_profiles: {
    say: ({ t, data: { user } }) =>
      user.extraGroupIds.length > 0
        ? { title: t("up.why.noProfiles"), line: t("up.why.noProfilesGroups"), icon: P.tune, go: { word: "up.why.toGroups", to: "/users", search: { tab: "groups" } } }
        : { title: t("up.why.noProfiles"), line: t("up.why.noProfilesGroup", { group: user.groupName }), icon: P.tune, go: { word: "up.why.toGroup", to: "/users/groups/$id", params: { id: user.groupId } } },
  },
  no_node_access: { say: ({ t }) => ({ title: t("up.why.noNodes"), line: t("up.why.noNodesLine"), icon: P.server, go: access("up.why.toPick") }) },
  nothing_deployed: { say: ({ t }) => ({ title: t("up.why.undeployed"), line: t("up.why.undeployedLine"), icon: P.tune, go: profiles }) },
  node_unreachable: {
    say: ({ t }, x) => {
      const n = x.nodes.length;
      if (n > 1) return { title: n >= x.nodesTotal ? t("up.why.failAll") : t("up.why.failSome", { n, total: x.nodesTotal }), line: t("up.why.failNodes", { nodes: names(t, x.nodes) }), icon: P.server, go: nodeList };
      return named(x, (v) => ({ title: t("up.why.fail", { node: v.nodeName }), line: t("up.why.failLine"), icon: P.server, go: nodePage(v.nodeId) }));
    },
  },
  node_down: {
    say: ({ t, fmt }, x) => {
      const n = x.nodes.length;
      const nodes = names(t, x.nodes);
      if (n > 1 && n >= x.nodesTotal) return { title: t("up.why.downAll"), line: t("up.why.downAllLine", { nodes }), icon: P.server, go: nodeList };
      if (n > 1) return { title: t("up.why.downSome", { n, total: x.nodesTotal }), line: t("up.why.downSomeLine", { nodes }), icon: P.server, go: nodeList };
      return named(x, (v) => {
        const only = x.nodesTotal <= 1;
        const line = v.sinceUnix > 0 ? t(only ? "up.why.downOnly" : "up.why.downOther", { time: fmt.stamp(v.sinceUnix) }) : t(only ? "up.why.downOnlyNoTime" : "up.why.downOtherNoTime");
        return { title: t("up.why.down", { node: v.nodeName }), line, icon: P.server, go: nodePage(v.nodeId) };
      });
    },
    also: (c, x) => (x.nodes.length > 1 ? [causeWords.node_down!.say!(c, x)!.title] : [named(x, (v) => c.t("up.why.downAlso", { node: v.nodeName }))]),
  },
  handshake_unanswered: {
    say: ({ t }, x) => named(x, (v) => ({ title: t("up.why.mute", { node: v.nodeName }), line: t("up.why.muteLine"), icon: P.server, go: nodePage(v.nodeId) })),
  },
  node_blocked_in_country: {
    say: ({ t }, x) => from(x, t, (at) => ({ title: t("up.why.geo", at), line: t("up.why.geoLine"), icon: P.globe, go: access("up.why.toOther") })),
    also: ({ t }, x) => [from(x, t, (at) => t("up.why.geoAlso", at))],
  },
  node_partly_in_country: {
    say: ({ t }, x) => from(x, t, (at) => ({ title: t("up.why.geoPart", at), line: t("up.why.geoPartLine"), icon: P.globe, go: access("up.why.toOther") })),
  },
  handshake_answers_lost: {
    say: ({ t }) => ({ title: t("up.why.lost"), line: t("up.why.lostLine"), icon: P.reply, go: access("up.why.toOther") }),
    also: ({ t }, x) => [named(x, (v) => t("up.why.lostAlso", { node: v.nodeName }))],
  },
  stalls: { say: ({ t }, x) => named(x, (v) => ({ title: t("up.why.stalls", { node: v.nodeName }), line: t("up.why.stallsLine"), icon: P.link })) },
  tcp_freeze_16k: {
    say: ({ t }) => ({ title: t("up.why.start"), line: t("up.why.startLine"), icon: P.tune, go: profiles }),
    also: ({ t }, x) => [named(x, (v) => t("up.why.startAlso", { node: v.nodeName }))],
  },
  freezes: {
    say: ({ t }, x) => ({ title: t("up.why.midway"), line: t.n("up.why.midwayLine", x.count), icon: P.pulse }),
    also: ({ t }, x) => [named(x, (v) => t("up.why.midwayAlso", { node: v.nodeName }))],
  },
  high_loss: {
    say: ({ t, fmt }, x) => ({ title: t("up.why.loss", { n: percent(fmt, x.value) }), line: t("up.why.lossLine"), icon: P.pulse }),
    also: ({ t, fmt }, x) => [named(x, (v) => t("up.why.lossAlso", { node: v.nodeName, n: percent(fmt, x.value) }))],
  },
  high_rtt: {
    say: ({ t }, x) => ({ title: t("up.why.slow", { n: x.value }), line: t("up.why.slowLine"), icon: P.clock }),
    also: ({ t }, x) => [named(x, (v) => t("up.why.slowAlso", { node: v.nodeName, n: x.value }))],
  },
  device_limit_reached: { say: ({ t, data }) => ({ title: t("up.ban.full", { n: data.user.deviceLimit }), line: t("up.ban.fullBody"), icon: P.phone }) },
  rejects_auth: { also: ({ t }, x) => [named(x, (v) => t.n("up.why.rejects", x.count, { node: v.nodeName }))] },
  node_problem: { also: ({ t }, x) => [named(x, (v) => t("up.why.problem", { node: v.nodeName }))] },
  // the answer has no ids for the blocked ones: the code means all that the page lists as blocked
  device_blocked: { also: ({ t, data }, x) => data.blocked.filter((d) => x.deviceIds.length === 0 || x.deviceIds.includes(d.id)).map((d) => t("up.why.devBlocked", { name: deviceLabel(d, t) })) },
  device_idle: { also: ({ t, data }, x) => data.devices.filter((d) => x.deviceIds.includes(d.id)).map((d) => t("up.why.devIdle", { name: deviceLabel(d, t) })) },
};

const wordsOf = (code: string): Words | undefined => (Object.hasOwn(causeWords, code) ? causeWords[code] : undefined);

/** The cause in words; null when there is none, its code is new to this page, or the answer lacks what the words need. */
export const causeSay = (c: Ctx, x: Item | undefined): Say | null => (x && wordsOf(x.code)?.say?.(c, x)) ?? null;

/** The lines of "Also noticed" for one item: none for a code new to this page. */
export function alsoLines(c: Ctx, x: Item): string[] {
  const w = wordsOf(x.code);
  return (w?.also ? w.also(c, x) : [causeSay(c, x)?.title ?? null]).filter((s) => s !== null);
}

/** What follows from the cause. */
export function becauseLines(t: Tx, codes: readonly string[]): string[] {
  return codes.flatMap((code) => (code === "keys_paused" ? [t("up.why.soKeys")] : code === "counters_stale" ? [t("up.why.soCounters")] : [])).slice(0, 3);
}

const checksGap: Record<string, Key> = { node_offline: "up.why.gapChecksDown", stale: "up.why.gapStale", confirming: "up.why.gapConfirming", not_yet: "up.why.gapNotYet" };

/** One line of "Not checked". `owner` is the one who can update an agent; `country` is where the panel checks the node from, "" while not known. */
export function gapLine({ t, fmt }: Pick<Ctx, "t" | "fmt">, g: Gap, owner: boolean, country: string): string | null {
  const node = g.nodeName;
  const one = g.nodeId !== "";
  if (one && node === "") return null;
  switch (g.what) {
    case "counters":
      if (!one) return t("up.why.gapCounters");
      if (g.reason === "node_offline") return t("up.why.gapCountersDown", { node });
      return g.reason === "agent_old" ? t(owner ? "up.why.gapAgentUpdate" : "up.why.gapAgentOld", { node }) : null;
    case "node_status":
      return one ? t("up.why.gapStatusNode", { node }) : t("up.why.gapStatus");
    case "alerts":
      return t("up.why.gapAlerts");
    case "checks":
      if (!one) return t("up.why.gapChecks");
      return t(Object.hasOwn(checksGap, g.reason) ? checksGap[g.reason]! : "up.why.gapNoResult", { node });
    case "country":
      if (!one) return null;
      if (g.reason !== "stale") return t("up.why.gapNoResult", { node });
      return country ? t("up.why.gapCountry", { node, country: fmt.country(country) }) : t("up.why.gapStale", { node });
    default:
      return null;
  }
}

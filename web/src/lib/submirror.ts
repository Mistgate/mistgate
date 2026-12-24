import type { QueryClient } from "@tanstack/react-query";
import type { CheckSubscriptionMirrorResponse, SubscriptionMirror } from "@/gen/mistgate/submirror/v1/submirror_pb";
import { NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import type { T } from "@/i18n";
import { mirrorUnfit } from "./errors";
import type { Plain } from "./plain";
import { mirrorsQuery } from "./queries";

// The subscription mirrors (submirror.proto, design/adr/0020-subscription-mirrors.md) as Settings → Domains reads them.
export type Mirror = Plain<SubscriptionMirror>;
export type MirrorCheck = Plain<CheckSubscriptionMirrorResponse>;

export type MirrorState = { tone: "ok" | "part" | "bad" | "none" | "busy"; title: string; sub?: string };

/**
 * One line for a mirror, the first thing that stands in its way. The panel keeps the last report of a node, so one that is offline
 * is known to have worked by it: the certificate was issued and nothing had stopped the mirror. (A node that could not save its
 * settings serves until its agent restarts.)
 */
export function mirrorState(t: T, m: Mirror): MirrorState {
  const s = m.status;
  const saved = s?.error !== "role_not_saved";
  if (!m.nodeOnline) {
    const worked = s?.certPublic && (!s.error || !saved);
    return { tone: "none", title: t("set.domains.mirror.st.offline"), sub: t(worked ? "set.domains.mirror.st.offlineWorked" : "set.domains.mirror.st.offlineNew") };
  }
  if (!m.agentSupported) return { tone: "part", title: t("set.domains.mirror.why.agent_too_old") };
  if (!s) return { tone: "busy", title: t("set.domains.mirror.st.wait") };
  if (!saved) return { tone: "bad", title: t("set.domains.mirror.st.notSaved"), sub: t("set.domains.mirror.st.notSavedHint") };
  if (s.error) return { tone: "bad", title: t("set.domains.mirror.st.stopped"), sub: mirrorUnfit(t, s.error, true) };
  if (!s.certPublic) {
    if (!s.certError) return { tone: "part", title: t("set.domains.mirror.st.cert"), sub: t("set.domains.mirror.st.certHint") };
    return { tone: "bad", title: t("set.domains.mirror.st.certBad"), sub: t(s.certError === "rateLimited" ? "set.domains.mirror.st.certRate" : "set.domains.mirror.st.certBadHint") };
  }
  if (!s.synced) return { tone: "busy", title: t("set.domains.mirror.st.sync") };
  return { tone: "ok", title: t("set.domains.mirror.st.ok") };
}

/** The nodes a new mirror can be made of: neither retired nor a mirror already. */
export const mirrorNodes = <N extends { id: string; status: NodeStatus }>(nodes: readonly N[], mirrors: readonly Mirror[]) =>
  nodes.filter((n) => n.status !== NodeStatus.RETIRED && !mirrors.some((m) => m.nodeId === n.id));

/** What became of a save whose answer was lost: the list is read again and `done` looks for the change in it. */
export async function lostSave(qc: QueryClient, done: (mirrors: Mirror[]) => boolean): Promise<"saved" | "failed" | "unknown"> {
  await qc.cancelQueries({ queryKey: mirrorsQuery.queryKey });
  try {
    const { mirrors } = await qc.fetchQuery({ ...mirrorsQuery, staleTime: 0, retry: false });
    return done(mirrors) ? "saved" : "failed";
  } catch {
    return "unknown";
  }
}

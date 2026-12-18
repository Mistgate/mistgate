import type { Head } from "@/lib/nodecheck";
import { seen, type Ctx, type Dot } from "./model";

// One check in its states (the board's "Состояния" view): what a card says in place of its body, or above it, when the check is not simply done.

export type StateCode = "never_run" | "queued" | "running" | "partial" | "stale" | "error" | "unsupported" | "node_offline" | "retry_after" | "sources_off" | "no_ipv6" | "no_target" | "target_offline";

export type StateView = {
  code: StateCode;
  dot: Dot;
  title: string;
  sub: string;
  /** The share of a running check that is done, 0 to 100. */
  progress?: number;
  /** The one thing to do: start the check (the owner's), open the Doctor, update the agent. */
  action?: "run" | "doctor" | "agent" | "addNode";
  /** The button is there and cannot be pressed (the node is offline, the check was asked a moment ago). */
  actionOff?: boolean;
  /** The result under it stays on the page, dimmed: it is old, or the node is away. */
  dim?: boolean;
};

/**
 * The state of a check as a row; null for a check that is done (nothing to say beside its result).
 * `runnable`: the owner may start this check by hand (RunNodeCheck takes it); `retryS`: seconds until it may be asked again.
 * The speed check also gives `target` (what the fleet offers as the measuring point now: ok | no_target | target_offline) and its `targetName`.
 */
export function stateOf(c: Ctx, head0: Head, o: { owner: boolean; runnable: boolean; retryS?: number; target?: string; targetName?: string }): StateView | null {
  const { t, fmt } = c;
  const head = seen(c, head0);
  const retryS = Math.max(o.retryS ?? 0, head.retryAfterS);
  const run = o.owner && o.runnable ? ("run" as const) : undefined;
  const ago = head.finishedUnix > 0 ? fmt.ago(head.finishedUnix, c.nowS * 1000) : "";
  const idle = head.state !== "queued" && head.state !== "running";
  // nothing to measure against: there is no node in Russia (the owner can add one), or none of them is connected now
  if (idle && (head.state === "no_target" || o.target === "no_target"))
    return { code: "no_target", dot: "off", title: t("ck.st.notarget.t"), sub: t("ck.st.notarget.s"), action: o.owner ? "addNode" : undefined };
  if (o.target === "target_offline" && ["never_run", "stale", "done"].includes(head.state))
    return { code: "target_offline", dot: "warn", title: t("ck.st.targetoff.t"), sub: o.targetName ? t("ck.st.targetoff.s", { name: o.targetName }) : t("ck.st.targetoff.s0") };
  switch (head.state) {
    case "never_run":
      return retryS > 0
        ? { code: "retry_after", dot: "off", title: t("ck.st.retry.t", { n: Math.max(1, Math.ceil(retryS / 60)) }), sub: t("ck.st.retry.s") }
        : { code: "never_run", dot: "off", title: t("ck.st.never.t"), sub: run ? t("ck.st.never.s") : t("ck.st.never.sAuto"), action: run };
    case "queued":
      return { code: "queued", dot: "sky", title: t("ck.st.queued.t"), sub: retryS > 0 ? t("ck.st.queued.sIn", { s: retryS }) : t("ck.st.queued.s") };
    case "running": {
      const s = head.startedUnix > 0 ? Math.max(0, c.nowS - head.startedUnix) : 0;
      const total = head.progressTotal;
      return {
        code: "running",
        dot: "run",
        title: total > 0 ? t("ck.st.running.t", { done: head.progressDone, total }) : t("ck.st.running.t0"),
        sub: s > 0 ? t("ck.st.running.s", { s }) : "",
        progress: total > 0 ? Math.min(100, Math.round((head.progressDone / total) * 100)) : undefined,
      };
    }
    case "partial":
      return { code: "partial", dot: "ok", title: t("ck.st.partial.t"), sub: t("ck.st.partial.s") };
    case "stale":
      return retryS > 0
        ? { code: "retry_after", dot: "warn", title: t("ck.st.retry.t", { n: Math.max(1, Math.ceil(retryS / 60)) }), sub: t("ck.st.retry.s"), dim: true }
        : { code: "stale", dot: "warn", title: t("ck.st.stale.t", { ago }), sub: t("ck.st.stale.s"), action: run, dim: true };
    case "error":
      return {
        code: "error",
        dot: "crit",
        title: t(head.error === "control_failed" ? "ck.st.err.control.t" : head.error === "no_network" ? "ck.st.err.net.t" : "ck.st.err.failed.t"),
        sub: t(head.error === "control_failed" ? "ck.st.err.control.s" : "ck.st.err.s"),
        action: "doctor",
      };
    case "unsupported":
      return { code: "unsupported", dot: "off", title: t("ck.st.agent.t"), sub: c.agentVersion ? t("ck.st.agent.s", { version: c.agentVersion }) : t("ck.st.agent.s0"), action: "agent" };
    case "node_offline":
      return { code: "node_offline", dot: "off", title: t("ck.st.offline.t"), sub: ago ? t("ck.st.offline.s", { ago }) : t("ck.st.offline.s0"), action: run, actionOff: true, dim: true };
    case "sources_off":
      return { code: "sources_off", dot: "off", title: t("ck.st.off.t"), sub: t("ck.st.off.s") };
    case "no_ipv6":
      return { code: "no_ipv6", dot: "off", title: t("ck.st.noip.t"), sub: t("ck.st.noip.s") };
    default:
      // a result that is fine says nothing, unless the owner has just pressed the button too early: that gets its answer
      return (o.retryS ?? 0) > 0 ? { code: "retry_after", dot: "off", title: t("ck.st.retry.t", { n: Math.max(1, Math.ceil(retryS / 60)) }), sub: t("ck.st.retry.s") } : null;
  }
}

/** A state that leaves the body of the card empty: there is nothing of a result to draw under it. */
export const replacesBody = (code: StateCode, hasData: boolean) => !hasData && code !== "partial";

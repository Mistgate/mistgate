import type { QueryClient } from "@tanstack/react-query";
import type { CheckRouterGateResponse, RouterGate } from "@/gen/mistgate/routergate/v1/routergate_pb";
import type { T } from "@/i18n";
import { gateUnfit } from "./errors";
import type { Plain } from "./plain";
import { routerGateQuery } from "./queries";
import type { MirrorState } from "./submirror";

// Remote sign-in to the routers (routergate.proto) as Settings → Domains reads it: the node it goes through and the domain.
export type Gate = Plain<RouterGate>;
export type GateCheck = Plain<CheckRouterGateResponse>;

/** One line for the gate, the first thing that stands in its way. */
export function gateState(t: T, g: Gate): MirrorState {
  if (!g.nodeOnline) return { tone: "none", title: t("set.domains.mirror.st.offline") };
  if (!g.agentSupported) return { tone: "part", title: t("set.domains.mirror.why.agent_too_old") };
  if (!g.status) return { tone: "busy", title: t("set.domains.gate.st.wait"), sub: t("set.domains.gate.st.waitHint") };
  if (g.status.error) return { tone: "bad", title: t("set.domains.gate.st.bad"), sub: gateUnfit(t, g.status.error) };
  return { tone: "ok", title: t("set.domains.mirror.st.ok") };
}

/** What became of a save whose answer was lost: the gate is read again and `done` looks for the change in it. */
export async function lostGateSave(qc: QueryClient, done: (gate: Gate | null) => boolean): Promise<"saved" | "failed" | "unknown"> {
  await qc.cancelQueries({ queryKey: routerGateQuery.queryKey });
  try {
    return done(await qc.fetchQuery({ ...routerGateQuery, staleTime: 0, retry: false })) ? "saved" : "failed";
  } catch {
    return "unknown";
  }
}

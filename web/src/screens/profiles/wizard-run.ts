// The last step of the wizard: the profile is made, put into the chosen groups and on the chosen nodes, one row for each, and
// every node's inbound is followed until the node says it runs. The calls are the old form's: CreateProfile, then the groups'
// own calls, then CreateInbound per node (the AmneziaWG backend of a node's first AmneziaWG profile is saved first). A node that
// refuses does not undo the others; a row that failed can be tried again with the port or the domain typed in it.

import { Code, ConnectError } from "@connectrpc/connect";
import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { markFresh } from "@/components/fx/registry";
import { type Inbound, InboundState } from "@/gen/mistgate/admin/v1/common_pb";
import { PrepareAwgOutcome } from "@/gen/mistgate/admin/v1/node_pb";
import { groups as groupsApi, nodes as nodesApi, profiles } from "@/lib/api";
import { errorText } from "@/lib/errors";
import { holdTab, readIsOver, samePerson } from "@/lib/hold-tab";
import { inboundErrorKind, inboundErrorText, nameFixes } from "@/lib/inbound-error";
import { portNotes } from "@/lib/port-check";
import { meQuery } from "@/lib/session";
import { asMode } from "@/screens/node/awg-backend";
import { fieldErrors } from "@/screens/users/rpc";
import { useTx } from "@/screens/users/t";
import { refusalOf, type Refusal } from "./deploy";
import type { Fix } from "./wizard-check";
import { reveal } from "@/lib/private";

export type Phase = "wait" | "put" | "apply" | "ok" | "bad" | "off";

/** What a failed row can be mended with: a port, a domain, or nothing but another try. */
export type Mend = "port" | "domain" | "";

export type RunNode = {
  id: string;
  name: string;
  phase: Phase;
  text: string;
  inboundId?: string;
  /** The row's fields: the port the server proved free, what was typed. */
  fix: Fix;
  mend: Mend;
  free?: string;
  lossy?: string;
  notes?: string[];
  since: number;
};

/** A group the profile goes into. The id of "Everyone" is empty until it is made. */
export type RunGroup = { id: string; name: string; color: string };

export type RunState = {
  profile: { phase: "busy" | "ok" | "bad"; text: string; id: string; fields?: boolean };
  groups: { phase: "none" | "wait" | "busy" | "ok" | "bad"; list: RunGroup[]; text: string };
  nodes: RunNode[];
};

/** The node the run puts the profile on: what the window of "Put on nodes" knew of it. */
export type RunTarget = { id: string; name: string; address: string; linked: boolean; awgMode: string; firstAwg: boolean; fix: Fix; canPrepare: boolean };

export type RunInput = {
  protocol: string;
  name: string;
  settingsJson: string;
  groups: RunGroup[];
  /** No group exists yet and the owner wants "Everyone": it is made with the profile in it. */
  everyone: boolean;
  nodes: RunTarget[];
};

export const emptyRun = (nodes: { id: string; name: string }[] = [], groups: RunGroup[] = []): RunState => ({
  profile: { phase: "busy", text: "", id: "" },
  groups: { phase: groups.length > 0 ? "wait" : "none", list: groups, text: "" },
  nodes: nodes.map((n) => ({ id: n.id, name: n.name, phase: "wait", text: "", fix: {}, mend: "", since: 0 })),
});

/** Everything has an answer: the profile is made (or refused), each node runs, failed, or waits for a node that is not on line. */
export const runDone = (r: RunState) => r.profile.phase === "bad" || (r.profile.phase === "ok" && r.groups.phase !== "busy" && r.groups.phase !== "wait" && r.nodes.every((n) => n.phase === "ok" || n.phase === "bad" || n.phase === "off"));

/** Something is still to be asked of the panel: closing the tab now would leave it undone. */
export const runSending = (r: RunState) => r.profile.phase === "busy" || r.groups.phase === "busy" || r.groups.phase === "wait" || r.nodes.some((n) => n.phase === "wait" || n.phase === "put");

/** How far the run is, 0..100: the profile, the groups, and two steps for each node (put on, answered). */
export function progressOf(r: RunState): number {
  const total = 2 + 2 * r.nodes.length;
  const units = (r.profile.phase === "busy" ? 0 : 1) + (r.groups.phase === "busy" || r.groups.phase === "wait" ? 0 : 1) + r.nodes.reduce((a, n) => a + (n.phase === "wait" ? 0 : n.phase === "put" ? 0.5 : n.phase === "apply" ? 1 : 2), 0);
  return Math.min(100, Math.round((units / total) * 100));
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));
const POLL_MS = 1500;
/** A node that has not answered in this long keeps its row as "still applying"; the profile's page goes on following it. */
const PATIENCE_MS = 120_000;

/** The run: `start` makes everything, `retry` tries one node's row again. The state is the screen's whole fifth step. */
export function useRun(onCreated: (profileId: string) => void) {
  const t = useTx();
  const qc = useQueryClient();
  const [run, setRun] = useState<RunState>(() => emptyRun());
  const live = useRef(run);
  const patch = (f: (r: RunState) => RunState) => {
    live.current = f(live.current);
    setRun(live.current);
  };
  const row = (id: string, p: Partial<RunNode>) => patch((r) => ({ ...r, nodes: r.nodes.map((n) => (n.id === id ? { ...n, ...p } : n)) }));
  const input = useRef<RunInput | null>(null);
  const alive = useRef(true);
  useEffect(() => {
    alive.current = true;
    return () => void (alive.current = false);
  }, []);

  const refresh = async () => {
    const keys = ["profiles", "nodes", "node", "groups", "users", "subs"];
    await Promise.all(keys.map((k) => qc.invalidateQueries({ queryKey: [k] })));
  };

  /** One node: its AmneziaWG backend if it is the first AmneziaWG there, then the inbound. The answer of the node comes from `follow`. */
  async function put(profileId: string, n: RunTarget, protocol: string, fix: Fix) {
    row(n.id, { phase: "put", text: "", since: Date.now(), fix });
    try {
      const mode = fix.backend ?? asMode(n.awgMode);
      if (protocol === "awg" && n.firstAwg && mode !== asMode(n.awgMode)) {
        if (mode === "kernel" && n.canPrepare) {
          const plan = await nodesApi.prepareAwgKernel({ nodeId: n.id, confirm: false });
          if (plan.outcome !== PrepareAwgOutcome.READY) throw new ConnectError("kernel_not_ready", Code.FailedPrecondition);
        }
        await nodesApi.updateNode({ nodeId: n.id, awgBackend: mode });
      }
      const added = await profiles.createInbound({
        profileId,
        nodeId: n.id,
        portOverride: fix.port ? Number(fix.port) : 0,
        tlsServerNameOverride: protocol === "awg" ? "" : (fix.sni ?? "").trim(),
        ...(fix.anyway && { allowLossyPort: true }),
      });
      if (added.inbound) markFresh("inbound", added.inbound.id);
      row(n.id, { phase: n.linked ? "apply" : "off", inboundId: added.inbound?.id, text: n.linked ? "" : t("wiz.res.offline"), notes: portNotes(t, added.warnings), mend: "" });
    } catch (e) {
      const ref: Refusal = refusalOf(e, t, n, protocol);
      // "already" says the inbound is there, not that it runs (it may have failed, or the first answer was lost): `follow` reads which
      if (ref.kind === "already") return row(n.id, { phase: n.linked ? "apply" : "off", text: n.linked ? "" : t("wiz.res.offline"), mend: "" });
      row(n.id, { phase: "bad", text: ref.text, mend: ref.kind === "port" ? "port" : ref.kind === "domain" || ref.kind === "share" ? "domain" : "", free: ref.kind === "port" ? ref.free : undefined, lossy: ref.kind === "port" ? ref.lossy : undefined, fix: ref.kind === "port" && ref.free ? { ...fix, port: ref.free } : fix });
    }
  }

  /** Why a server did not start, in words, and what the row can be mended with. */
  const failure = (error: string, port: number, protocol: string, awgVersion: string): Pick<RunNode, "text" | "mend"> => {
    const kind = error ? inboundErrorKind(error) : "other";
    return { text: t("wiz.run.failed", { why: inboundErrorText(t, error, { port, protocol, awgVersion }) }), mend: kind === "port" ? "port" : nameFixes(kind) ? "domain" : "" };
  };

  /** Reads the profile's inbounds once: a node that runs is "ok", one that failed says why. Returns whether any row still waits. */
  async function follow(profileId: string, protocol: string): Promise<boolean> {
    // a read that failed is no news: the rows wait on, and are let go after PATIENCE_MS like any other. Signed out, or the
    // profile gone, is the end of it
    let got: Awaited<ReturnType<typeof profiles.getProfile>> | null = null;
    // only the rows that waited when the read began: it may be older than the try again of a row that joined them meanwhile
    const asked = new Map(live.current.nodes.filter((n) => n.phase === "apply").map((n) => [n.id, n.since]));
    try {
      got = await profiles.getProfile({ profileId });
    } catch (e) {
      if (readIsOver(e)) {
        for (const n of live.current.nodes) if (n.phase === "apply") row(n.id, { phase: "off", text: errorText(e, t) });
        return false;
      }
    }
    for (const n of live.current.nodes) {
      if (n.phase !== "apply" || asked.get(n.id) !== n.since) continue;
      const i = got?.inbounds.find((x) => x.nodeId === n.id);
      if (i?.state === InboundState.ACTIVE) row(n.id, { phase: "ok", text: t("wiz.run.ok") });
      else if (i?.state === InboundState.FAILED) row(n.id, { phase: "bad", inboundId: i.id, ...failure(i.lastError, i.port, protocol, i.awgVersion) });
      else if (Date.now() - n.since > PATIENCE_MS) row(n.id, { phase: "off", text: t("wiz.run.slow") });
    }
    return live.current.nodes.some((n) => n.phase === "apply");
  }

  async function watch(profileId: string, protocol: string) {
    while (alive.current && (await follow(profileId, protocol))) await sleep(POLL_MS);
    await refresh();
  }

  /** The profile, its groups, then every node, one call after another. Leaving the page does not stop it: only this page knows what is left. */
  async function make(inp: RunInput): Promise<string> {
    input.current = inp;
    patch(() => emptyRun(inp.nodes, inp.everyone ? [{ id: "", name: t("users.everyone"), color: "sky" }] : inp.groups));
    let id: string;
    try {
      const res = await profiles.createProfile({ protocol: inp.protocol, name: inp.name.trim(), settingsJson: inp.settingsJson });
      id = res.profile!.id;
      onCreated(id);
      markFresh("profile", id);
      patch((r) => ({ ...r, profile: { phase: "ok", text: "", id } }));
    } catch (e) {
      // the form went wrong: the settings or the name; the row says it and "Fix" goes back to them
      const fe = fieldErrors(e);
      const text = fe.length > 0 ? fe.map((x) => x.message).join(". ") : errorText(e, t);
      patch((r) => ({ ...r, profile: { phase: "bad", text, id: "", fields: true }, groups: { ...r.groups, phase: "none" }, nodes: [] }));
      return "";
    }
    // every write from here on may happen with the screen left: it is made only for the person who asked
    const still = samePerson(qc.getQueryData(meQuery.queryKey)?.admin?.id);
    // the groups decide who gets it: cheap, and before the nodes
    if (inp.everyone || inp.groups.length > 0) {
      patch((r) => ({ ...r, groups: { ...r.groups, phase: "busy" } }));
      try {
        await still();
        if (inp.everyone) {
          const { group: g } = await groupsApi.createGroup({ name: t("users.everyone"), profileIds: [id] });
          if (g) patch((r) => ({ ...r, groups: { ...r.groups, list: [{ id: g.id, name: g.name, color: g.color }] } }));
        }
        for (const g of inp.groups) await groupsApi.updateGroup({ groupId: g.id, addProfileIds: [id] });
        patch((r) => ({ ...r, groups: { ...r.groups, phase: "ok" } }));
      } catch (e) {
        patch((r) => ({ ...r, groups: { ...r.groups, phase: "bad", text: errorText(e, t) } })); // the profile is there: the rest of the way goes on
      }
    }
    await refresh();
    for (const n of inp.nodes) {
      try {
        await still();
      } catch (e) {
        patch((r) => ({ ...r, nodes: r.nodes.map((x) => (x.phase === "wait" ? { ...x, phase: "off", text: errorText(e, t) } : x)) }));
        break;
      }
      await put(id, n, inp.protocol, n.fix);
    }
    return id;
  }

  async function start(inp: RunInput) {
    const id = await holdTab(() => make(inp));
    if (id && live.current.nodes.length > 0) await watch(id, inp.protocol);
  }

  /**
   * A server that failed and has nothing changed in it: the panel sends the node nothing for that, so the node is asked to start it again.
   * The node's answer is the result: the panel keeps the old failure until the node's next report, and a read now would show it again.
   */
  async function restart(n: RunNode, i: Inbound, protocol: string) {
    try {
      const { restarted } = await nodesApi.restartInbounds({ nodeId: n.id, inboundId: i.id });
      row(n.id, restarted > 0 ? { phase: "ok", text: t("wiz.run.ok"), mend: "" } : { phase: "bad", text: n.text });
    } catch (e) {
      const ce = ConnectError.from(e);
      const why = /^the agent could not restart: (?:inb_\S+: )?([^]*)$/.exec(reveal(ce.rawMessage))?.[1];
      // a node that does not know the server was never given it: the row's reason (its agent is too old, say) stands
      if (why?.startsWith("unknown inbound")) row(n.id, { phase: "bad", text: n.text });
      else row(n.id, { phase: "bad", ...(why ? failure(why, i.port, protocol, i.awgVersion) : { text: errorText(e, t) }) });
    }
  }

  /** One row again: an inbound that failed on the node is changed (its port, its domain) or started again as it is, one that was refused is asked for again. */
  async function retry(nodeId: string, fix: Fix) {
    const inp = input.current;
    const n = live.current.nodes.find((x) => x.id === nodeId);
    if (!inp || !n) return;
    const id = live.current.profile.id;
    if (n.inboundId) {
      row(nodeId, { phase: "put", text: "", since: Date.now(), fix });
      try {
        const { inbound: i } = await profiles.updateInbound({ inboundId: n.inboundId, ...(fix.port && { portOverride: Number(fix.port) }), ...(fix.sni && { tlsServerNameOverride: fix.sni.trim() }), enabled: true, ...(fix.anyway && { allowLossyPort: true }) });
        // a change makes it pending; one that is still failed had none
        if (i?.state === InboundState.FAILED) await restart(n, i, inp.protocol);
        else row(nodeId, { phase: "apply", text: "" });
      } catch (e) {
        const ref = refusalOf(e, t, inp.nodes.find((x) => x.id === nodeId) ?? { name: n.name, address: "" }, inp.protocol);
        row(nodeId, { phase: "bad", text: ref.text, mend: ref.kind === "port" ? "port" : ref.kind === "domain" || ref.kind === "share" ? "domain" : "" });
      }
    } else {
      const target = inp.nodes.find((x) => x.id === nodeId);
      if (target) await holdTab(() => put(id, target, inp.protocol, fix));
    }
    await watch(id, inp.protocol);
  }

  return { run, start, retry };
}

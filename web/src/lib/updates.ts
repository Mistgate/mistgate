import { Code, ConnectError } from "@connectrpc/connect";
import { queryOptions, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useMemo } from "react";
import { isStepUpCancelled, useStepUp } from "@/components/step-up";
import type { StatusKind } from "@/components/ui/status";
import { useToast } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { BundleStatus, NodeUpdateState, RolloutStatus, StepState, type GetUpdatesResponse } from "@/gen/mistgate/admin/v1/update_pb";
import { useT, type T } from "@/i18n";
import { en, type MessageKey } from "@/i18n/en";
import { updates } from "./api";
import { errorText } from "./errors";
import { plain, type Plain } from "./plain";
import { meQuery } from "./session";
import { reveal, veilText } from "./private";

// Everything the Updates screen reads and the small pure helpers it shares (node states, rollout stages, the wording of
// keys the server sends). The server sends keys and params, never prose (update.proto); the wording is in i18n/updates.ts.

export type Updates = Plain<GetUpdatesResponse>;
export type NodeUpdate = Updates["nodes"][number];
export type Rollout = NonNullable<Updates["rollout"]>;
export type Step = Rollout["steps"][number];
export type Bundle = NonNullable<Updates["bundle"]>;
export type LastUpdate = NonNullable<NodeUpdate["lastUpdate"]>;
type Params = Record<string, string>;

// ---------------------------------------------------------------------------------------------------
// Query: every 5 s while something is in flight, every 30 s otherwise (the page is about slow events).

export const fastPollMs = 5_000;
export const slowPollMs = 30_000;

export const isActive = (r?: { status: RolloutStatus } | null) => r?.status === RolloutStatus.RUNNING || r?.status === RolloutStatus.PAUSED;

export function updatesPollMs(d?: Updates): number {
  if (!d) return slowPollMs;
  return d.rollout?.status === RolloutStatus.RUNNING || d.nodes.some((n) => n.state === NodeUpdateState.UPDATING) ? fastPollMs : slowPollMs;
}

export const updatesQuery = queryOptions({
  queryKey: ["updates"],
  queryFn: async ({ signal }) => plain(await updates.getUpdates({}, { signal })),
  refetchInterval: (q) => updatesPollMs(q.state.data),
});

export const useUpdates = () => useQuery(updatesQuery);

/** Only the owner changes what runs on the nodes (policy.go); everyone else sees the page without the buttons. */
export function useIsOwner(): boolean {
  return useQuery(meQuery).data?.admin?.role === Role.OWNER;
}

// ---------------------------------------------------------------------------------------------------
// The notice at the foot of the menu (components/update-card.tsx)

export type UpdateNotice =
  | { kind: "panel"; id: string; version: string; url: string; installable: boolean }
  | { kind: "nodes"; id: string; version: string; outdated: number; total: number };

/**
 * What the owner is told away from the Updates page, most important first: a newer signed panel release (the server sets
 * `available` only for one whose manifest verifies), then nodes that run an older agent than the trusted bundle. `id` names
 * the version, so a notice that was closed stays closed until another version shows up.
 */
export function updateNotices(d?: Updates): UpdateNotice[] {
  if (!d) return [];
  const out: UpdateNotice[] = [];
  const u = d.panel?.update;
  if (u?.available && u.version && !u.installing) out.push({ kind: "panel", id: u.version, version: u.version, url: u.url, installable: u.installable });
  const outdated = outdatedNodes(d.nodes).length;
  if (d.bundle?.status === BundleStatus.TRUSTED && !isActive(d.rollout) && outdated > 0) {
    out.push({ kind: "nodes", id: `${d.bundle.version}@${d.bundle.built}`, version: d.bundle.version, outdated, total: d.nodes.length });
  }
  return out;
}

// ---------------------------------------------------------------------------------------------------
// Node states

const nodeStates: Record<NodeUpdateState, { kind: StatusKind; key: MessageKey }> = {
  [NodeUpdateState.UNSPECIFIED]: { kind: "off", key: "up.state.offline" },
  [NodeUpdateState.UP_TO_DATE]: { kind: "ok", key: "up.state.up_to_date" },
  [NodeUpdateState.OUTDATED]: { kind: "warn", key: "up.state.outdated" },
  [NodeUpdateState.UPDATING]: { kind: "busy", key: "up.state.updating" },
  [NodeUpdateState.ROLLED_BACK]: { kind: "warn", key: "up.state.rolled_back" },
  [NodeUpdateState.FAILED]: { kind: "bad", key: "up.state.failed" },
  // the one thing the panel cannot do itself: amber, not the grey of "offline"
  [NodeUpdateState.UNSUPPORTED]: { kind: "warn", key: "up.state.unsupported" },
  [NodeUpdateState.OFFLINE]: { kind: "off", key: "up.state.offline" },
};

export const nodeStateKind = (s: NodeUpdateState): StatusKind => nodeStates[s].kind;
export const nodeStateKey = (s: NodeUpdateState): MessageKey => nodeStates[s].key;

/** A node with an older supported agent; offline nodes can still be scheduled for later. */
export const canUpdateNode = (n: Pick<NodeUpdate, "state" | "supportsUpdate" | "built">, targetBuilt: number) =>
  n.supportsUpdate && n.built < targetBuilt &&
  (n.state === NodeUpdateState.OUTDATED || n.state === NodeUpdateState.OFFLINE || n.state === NodeUpdateState.ROLLED_BACK || n.state === NodeUpdateState.FAILED);

export function updateTimezoneName(offsetMinutes: number): string {
  const sign = offsetMinutes < 0 ? "−" : "+";
  const absolute = Math.abs(offsetMinutes);
  return `UTC${sign}${String(Math.floor(absolute / 60)).padStart(2, "0")}:${String(absolute % 60).padStart(2, "0")}`;
}

/** Format a UTC timestamp as the wall-clock time in its saved fixed offset, independent of the browser timezone. */
export function updateDateTimeAtOffset(unixSeconds: number, offsetMinutes: number): string {
  const date = new Date((unixSeconds + offsetMinutes * 60) * 1000);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${date.getUTCFullYear()}-${pad(date.getUTCMonth() + 1)}-${pad(date.getUTCDate())} ${pad(date.getUTCHours())}:${pad(date.getUTCMinutes())}`;
}

export function updateDateTimeInputAtOffset(unixSeconds: number, offsetMinutes: number): string {
  return updateDateTimeAtOffset(unixSeconds, offsetMinutes).replace(" ", "T");
}

/** A node that ran an update and is not busy: the agent still holds the previous binary (it says so when it does not). */
export const canRollbackNode = (n: Pick<NodeUpdate, "state" | "supportsUpdate" | "lastUpdate">) =>
  n.supportsUpdate && n.lastUpdate?.outcome === "ok" && n.state !== NodeUpdateState.OFFLINE && n.state !== NodeUpdateState.UPDATING;

/** The node runs an older agent than the release: an update is waiting, failed, was rolled back or has to be done by hand. */
export const isOlder = (s: NodeUpdateState) =>
  s === NodeUpdateState.OUTDATED || s === NodeUpdateState.UNSUPPORTED || s === NodeUpdateState.ROLLED_BACK || s === NodeUpdateState.FAILED;

/** Ids of the nodes with an older agent, for the "outdated agent" mark of the Nodes screens (empty until the answer arrives). */
export function useOlderNodes(): ReadonlySet<string> {
  const data = useUpdates().data;
  return useMemo(() => new Set((data?.nodes ?? []).filter((n) => isOlder(n.state)).map((n) => n.nodeId)), [data]);
}

/**
 * The step of a node that is still to go in the active rollout (waiting, being sent or being checked). Such a node is part
 * of the rollout: the server refuses to add it again, so its row offers no update of its own. Undefined for a node that is
 * not in the active rollout, or whose step is decided.
 */
export function pendingStep(r: Rollout | null | undefined, nodeId: string): Step | undefined {
  if (!r || !isActive(r)) return undefined;
  return r.steps.find((s) => s.nodeId === nodeId && (s.state === StepState.PENDING || s.state === StepState.SENT || s.state === StepState.GATING));
}

/** Is the node in the active rollout at all, decided or not? The server adds a node to a rollout once: a decided step blocks a new one too. */
export const inActiveRollout = (r: Rollout | null | undefined, nodeId: string) => !!r && isActive(r) && r.steps.some((s) => s.nodeId === nodeId);

/** Nodes the "update all" button would take: the server's own rule for an empty node list. */
export const outdatedNodes = (nodes: readonly NodeUpdate[]) => nodes.filter((n) => n.state === NodeUpdateState.OUTDATED);

export type FleetCounts = { total: number; ok: number; outdated: number; updating: number; attention: number; manual: number; offline: number };

/** How the nodes stand against the release, in the groups the fleet bar and its legend use. */
export function fleetCounts(nodes: readonly NodeUpdate[]): FleetCounts {
  const c: FleetCounts = { total: nodes.length, ok: 0, outdated: 0, updating: 0, attention: 0, manual: 0, offline: 0 };
  for (const n of nodes) {
    switch (n.state) {
      case NodeUpdateState.UP_TO_DATE:
        c.ok++;
        break;
      case NodeUpdateState.OUTDATED:
        c.outdated++;
        break;
      case NodeUpdateState.UPDATING:
        c.updating++;
        break;
      case NodeUpdateState.ROLLED_BACK:
      case NodeUpdateState.FAILED:
        c.attention++;
        break;
      case NodeUpdateState.UNSUPPORTED:
        c.manual++;
        break;
      default:
        c.offline++;
    }
  }
  return c;
}

/** The node a rollout starts with: fewest people online, then fewest profiles, then name (the same order the panel uses). */
export function canaryOf<N extends Pick<NodeUpdate, "name" | "onlineUsers" | "inbounds">>(nodes: readonly N[]): N | undefined {
  return [...nodes].sort((a, b) => a.onlineUsers - b.onlineUsers || a.inbounds - b.inbounds || a.name.localeCompare(b.name))[0];
}

/** Nodes updated together after the canary: the panel's default for a batch size of 0. */
export const defaultBatch = (toUpdate: number) => (toUpdate < 5 ? 1 : 2);

// ---------------------------------------------------------------------------------------------------
// Wording of keys from the server

const hasKey = (k: string): k is MessageKey => Object.hasOwn(en, k);

/** The text of a key when the dictionary has it, else null. */
function known(t: T, key: string, params: Params = {}): string | null {
  return hasKey(key) ? t(key, params) : null;
}

/** "rolled_back_by_agent" and friends carry codes in `reason` and `gate`: turn them into sentences first. */
function withSentences(t: T, params: Params): Params {
  const out = { ...params };
  if (out.reason) out.reason = reasonText(t, out.reason);
  if (out.gate) out.gate = known(t, `updates.step.err.${out.gate}`) ?? out.gate;
  return out;
}

/**
 * What the agent (or the gate) gave as the reason of a rollback: a code from updates.last.reason.*, a step error code, or
 * free text kept as it is. "gate_<code>" is the panel's own rollback after a failed check (the agent says "manual" for
 * any rollback it is sent; the panel names who sent it), "command" a rollback the panel has no record of.
 */
export function reasonText(t: T, code: string): string {
  const c = code.replace(/^failed: ?/, "");
  const own = known(t, `updates.last.reason.${c}`);
  if (own) return own;
  if (c.startsWith("gate_")) return t("updates.last.reason.gate", { code: c.slice("gate_".length) });
  return known(t, `updates.step.err.${c}`) ?? code;
}

/** A pause's reason as the end of its sentence ("de2 did not pass the check: <this>"): the short form when there is one, so nothing is said twice. */
export function pauseReasonText(t: T, code: string): string {
  return known(t, `updates.pause.why.${code}`) ?? reasonText(t, code);
}

const last = (key: string) => key.slice(key.lastIndexOf(".") + 1);

/** One profile a failed gate names (the step's and the pause's `failed_profiles`, written by internal/panel/update/gate_profiles.go). */
type GateProfile = { name: string; code: string };

/** The profiles that did not pass, from `failed_profiles` (JSON); none when the param is absent or unreadable. `more` = how many were left out. */
function gateProfiles(params: Params): { list: GateProfile[]; more: number } {
  try {
    const raw: unknown = JSON.parse(params.failed_profiles ?? "[]");
    const list = Array.isArray(raw)
      ? raw.flatMap((p: unknown) => {
          const { name, code } = (p ?? {}) as Record<string, unknown>;
          return typeof name === "string" && typeof code === "string" ? [{ name, code }] : [];
        })
      : [];
    return { list, more: list.length > 0 ? Number(params.failed_more) || 0 : 0 };
  } catch {
    return { list: [], more: 0 };
  }
}

/** "“Main”: No answer in time…; “Backup”: not checked yet", or "" when the gate named no profile. Returns the plural count too. */
function profileList(t: T, params: Params): { text: string; n: number } {
  const { list, more } = gateProfiles(params);
  const items = list.map((p) => `${t("doctor.tok.quoted", { name: p.name })}: ${known(t, `health.check.err.${p.code}`) ?? known(t, `updates.step.profile.why.${p.code}`) ?? p.code}`);
  if (more > 0) items.push(t("updates.step.profiles.more", { n: more }));
  return { text: items.join("; "), n: list.length + more };
}

/** The profiles a gate did not hold against the update because they did not work before it (`skipped_profiles`, JSON names), as a sentence; "" when none. */
export function skippedProfilesNote(t: T, params: Params): string {
  try {
    const raw: unknown = JSON.parse(params.skipped_profiles ?? "[]");
    const names = Array.isArray(raw) ? raw.filter((n): n is string => typeof n === "string").map((n) => t("doctor.tok.quoted", { name: n })) : [];
    if (names.length === 0) return "";
    if (Number(params.skipped_more) > 0) names.push(t("updates.step.profiles.more", { n: Number(params.skipped_more) }));
    return t("updates.step.skipped", { names: names.join(", ") });
  } catch {
    return "";
  }
}

/** "The client-eye check failed after the update for the profile “Main”: …", or "" when the gate named no profile (agent and OS steps alike). */
export function failedProfilesText(t: T, params: Params): string {
  const { text, n } = profileList(t, params);
  return text ? t.n("updates.step.profiles", n, { list: text }) : "";
}

/** Why a step failed, was rolled back or skipped. `key` arrives whole ("updates.step.err.<code>"). */
export function stepErrorText(t: T, key: string, params: Params = {}): string {
  if (!key) return "";
  if (last(key) === "probe_failed") {
    const named = failedProfilesText(t, params);
    if (named) return named;
  }
  return known(t, key, withSentences(t, params)) ?? t("up.err.other", { code: last(key) });
}

/**
 * What the gate's second look from another node (internal/panel/update/vantage.go) found about the panel's own path to `node`,
 * from the step's params: the note of a pass ("the panel's path is lossy") or why a probe failure stands. "" when nobody asked.
 */
export function vantageNote(t: T, node: string, params: Params, passed: boolean): string {
  const vantage = params.vantage ?? "";
  if (reveal(params.panel_path ?? "") === "lossy") return passed ? t("updates.step.note.lossy", { node, vantage }) : "";
  if (params.vantage_verdict === "bad") return t("updates.step.note.bad", { node, vantage });
  if (params.vantage_verdict === "none") return t("updates.step.note.none", { node });
  return "";
}

/**
 * What "read the folder again" did, from the answer's bundle params (internal/panel/update/bundle_auto.go): the folder was read, and
 * the bundle of a newer release was already the newest, was downloaded, is on its way, could not be checked, or waits for a job.
 * A panel with no GitHub source says only that the folder was read.
 */
export function rescanText(t: T, answer: unknown): string {
  const params = (answer as { bundle?: { params?: Params } } | undefined)?.bundle?.params ?? {};
  const outcome = params.sync;
  if (outcome === "waiting") return known(t, `up.bundle.sync.wait.${reveal(params.sync_wait ?? "")}`) ?? t("up.bundle.sync.wait.other");
  return (outcome && known(t, `up.bundle.sync.${outcome}`)) || t("up.bundle.rescanned");
}

/** Why the rollout waits ("updates.pause.<code>"). */
export function pauseText(t: T, key: string, params: Params = {}): string {
  if (!key) return "";
  let reason = params.reason ? pauseReasonText(t, params.reason) : "";
  if (params.reason === "probe_failed") {
    const { text, n } = profileList(t, params); // the pause names the profiles when the gate did
    if (text) reason = t.n("updates.pause.why.profiles", n, { list: text });
  }
  return known(t, key, params.reason ? { ...params, reason } : params) ?? last(key);
}

/** Pauses that a failing node caused (not the owner, not a changed bundle): the owner looks at that node before going on. */
export const isFailurePause = (pauseKey: string) => ["gate_failed", "step_failed", "panel_restart_ambiguous"].includes(last(pauseKey));

/** A cancel that waits for work already on a node, including OS rows that still carry the legacy cancel_requested field. */
export const isCancelWait = (pauseKey: string, legacyParams: Params = {}) => last(pauseKey) === "cancel_wait" || legacyParams.cancel_requested === "true";

/** The step of the node a pause names (its params carry the name; the link to the node needs the id). */
export const pausedStep = (r: Pick<Rollout, "pauseParams" | "steps">): Step | undefined => r.steps.find((s) => s.nodeName === r.pauseParams.node);

/** What is wrong with the bundle ("updates.bundle.err.<code>"). */
export function bundleErrorText(t: T, key: string, params: Params = {}): string {
  if (!key) return "";
  return known(t, key, params) ?? last(key);
}

/** The "last update" cell: a headline, the reason under it (rollbacks and failures) and how it looks. */
export function lastUpdateView(t: T, lu: LastUpdate | undefined): { head: string; detail: string; kind: StatusKind } {
  if (!lu) return { head: t("up.last.none"), detail: "", kind: "off" };
  const to = lu.toVersion || t("up.unknownVersion");
  const reason = lu.reason ? reasonText(t, lu.reason) : "";
  switch (lu.outcome) {
    case "ok":
      return { head: lu.fromVersion ? t("up.last.ok", { from: lu.fromVersion, to }) : t("up.last.okNoFrom", { to }), detail: "", kind: "ok" };
    case "rolled_back":
      return { head: t("up.last.rolled_back", { to }), detail: reason, kind: "warn" };
    default:
      return { head: t("up.last.failed", { to }), detail: reason, kind: "bad" };
  }
}

const unsigned = "the selected release has no panel manifest signed with this panel's release key"; // may go on with ": why"

/**
 * What the panel answers when it refuses, word for word (internal/panel/update, and fleet for a node that cannot be reached).
 * update-refusals.test.ts reads the server's source: a refusal without words here, and words for a text the server no longer sends, fail it.
 */
export const refusals: Record<string, MessageKey> = {
  "no trusted bundle": "up.e.noBundle",
  "no release key in this build": "up.e.noKey",
  "a rollout is already active": "up.e.active",
  "finish or cancel the active node rollout before updating the panel": "up.e.active",
  "a GitHub node bundle is being installed": "os.block.panel_busy",
  "the GitHub node bundle is being installed": "os.block.panel_busy",
  "a panel update is already being installed": "os.block.panel_busy",
  "a panel update is being installed": "os.block.panel_busy",
  "the active rollout is paused; resume or cancel it before adding a node": "up.schedule.rolloutPaused",
  "the active rollout uses a different release; finish it before updating this node": "up.schedule.otherRelease",
  "this node is already included in the active rollout": "up.schedule.alreadyQueued",
  "the failed step was already retried; resume with skip_failed or cancel": "osf.stop.retried",
  "an OS update of a node is running; wait for it to finish": "up.e.refused.busy",
  "an OS update of a node is running; wait for it to finish before updating the panel": "up.e.refused.busy",
  "no node to update": "up.e.noNode",
  "rollout is not active": "up.e.notActive",
  "rollout is not running": "up.e.notActive",
  "rollout is not paused": "up.e.notPaused",
  "the active rollout changed; refresh the page and try again": "up.e.changed",
  "rollout cancellation is waiting for a node to finish": "up.e.cancelling",
  "rollout cancellation is waiting for a job on a node to finish": "up.e.cancelling",
  "the update step changed; retry the rollback": "up.e.stepChanged",
  "node cannot update itself": "up.e.cantUpdate",
  "node is offline": "up.e.offline",
  "the bundle differs from this rollout: cancel it and start again": "up.e.bundleDiffers",
  "a command is already running on this node": "up.e.commandBusy",
  "the update bundle changed; review the new version": "up.e.bundleChanged",
  "the selected signed panel release is not the one that was confirmed": "up.e.panelChanged",
  "no panel release is published on the selected channel": "up.e.noPanelRelease",
  "the panel is already up to date": "up.e.panelCurrent",
  // the same text can go on with the paths of a layout the helper does not know: those are read as they are
  "panel self-update requires a supported systemd update path": "up.panel.unsupported",
  "the selected release has no binary for this architecture": "up.panel.noAsset",
  [unsigned]: "up.e.panelUnsigned",
  "the signed panel manifest of the selected release has expired": "up.e.panelExpired",
  "this panel build has no release key to verify panel releases": "up.panel.noKeyUpdate",
  "node_ids must contain 1 to 20 nodes": "up.e.tooManyNodes",
  "the schedule timezone changed; review the date and time": "up.e.zoneChanged",
  "scheduled time must be at least one minute in the future": "up.e.tooSoon",
  "scheduled time cannot be more than one year in the future": "up.e.tooFar",
  // the date field takes a year of five digits, and the server reads four
  "date and time must use YYYY-MM-DDTHH:mm": "up.e.tooFar",
};

/** The shared helper is taken: what the panel answers to its own update, and to a restore, while something else is under way. */
export const panelHeld: readonly string[] = [
  "a GitHub node bundle is being installed",
  "a panel update is already being installed",
  "finish or cancel the active node rollout before updating the panel",
  "an OS update of a node is running; wait for it to finish before updating the panel",
];

export function callErrorText(e: unknown, t: T): string {
  const c = ConnectError.from(e);
  if (c.code === Code.FailedPrecondition || c.code === Code.InvalidArgument) {
    const raw = reveal(c.rawMessage);
    const key = refusals[raw];
    if (key) return t(key);
    if (raw.startsWith(`${unsigned}: `)) return t("up.e.panelUnsigned");
    if (raw.startsWith("the signed bundle expires at ")) return t("up.e.signatureEnds");
    const refused = /^agent refused: (.+)$/.exec(raw);
    if (refused) return known(t, `up.e.refused.${refused[1]}`) ?? t("up.e.refused.other", { code: veilText(refused[1]!) });
  }
  return errorText(e, t);
}

// ---------------------------------------------------------------------------------------------------
// The hero: one sentence about what the owner can do now

export type Hero =
  | { id: "running" | "paused"; rollout: Rollout }
  | { id: "none" }
  | { id: "noBundle"; older: number }
  | { id: "untrusted" }
  | { id: "noKey" }
  | { id: "available"; outdated: number }
  | { id: "attention"; retry: number }
  | { id: "manual"; nodes: NodeUpdate[] }
  | { id: "current" };

/** Nodes whose agent cannot update itself and is older than the release: the owner updates them by hand, once. */
export const manualNodes = (nodes: readonly NodeUpdate[]) => nodes.filter((n) => n.state === NodeUpdateState.UNSUPPORTED);

export function heroOf(d: Updates): Hero {
  const ro = d.rollout;
  if (d.nodes.length === 0) return { id: "none" };
  if (ro && isActive(ro)) return { id: ro.status === RolloutStatus.RUNNING ? "running" : "paused", rollout: ro };
  const outdated = outdatedNodes(d.nodes).length;
  if (outdated === 0) {
    // a node that rolled back or failed still runs the old build: the fleet is not current
    const retry = d.nodes.filter((n) => n.state === NodeUpdateState.ROLLED_BACK || n.state === NodeUpdateState.FAILED).length;
    if (retry > 0) return { id: "attention", retry };
    // "all up to date" only when no node runs an older agent at all
    const manual = manualNodes(d.nodes);
    return manual.length > 0 ? { id: "manual", nodes: manual } : { id: "current" };
  }
  switch (d.bundle?.status) {
    case BundleStatus.TRUSTED:
      return { id: "available", outdated };
    case BundleStatus.UNTRUSTED:
      return { id: "untrusted" };
    case BundleStatus.NO_KEY:
      return { id: "noKey" };
    default:
      return { id: "noBundle", older: outdated };
  }
}

export type ManualCommands = {
  /**
   * Puts the release binary on the node: scp run on the panel's server, or (onNode) a download checked against the signed
   * SHA-256, run on the node. Null when there is no file for its architecture.
   */
  copy: string | null;
  /** Installs it (the binary, the unit, a restart): over SSH from anywhere, or (onNode) on the node itself. */
  install: string;
  /** The binary's file name; the architecture was guessed ("amd64") when the node did not report one. */
  file: string;
  guessedArch: boolean;
  /** Both commands run on the node: the panel has no dist folder and offers its release download instead (the Cloudflare edition). */
  onNode: boolean;
};

/**
 * The manual update of a node whose agent cannot update itself, as two commands: put the release binary on the node (copied
 * from the panel's dist folder, or downloaded on the node from the panel's release and checked), then run its "install"
 * (which replaces the installed binary and the unit, and restarts it). `edge` keeps the node-side commands while the edition's
 * release cannot be offered: its panel has no dist folder to copy from.
 */
export function manualCommands(d: Pick<Updates, "distDir" | "bundle">, n: Pick<NodeUpdate, "address" | "arch">, edge = false): ManualCommands {
  const arch = n.arch || "amd64";
  const f = d.bundle?.files.find((x) => x.os === "linux" && x.arch === arch);
  const file = f?.name ?? `mistgate-node-linux-${arch}`;
  const base = d.bundle?.downloadBase ?? "";
  if (edge || (base && !d.distDir)) {
    const tmp = "/root/mistgate-node.new";
    return {
      copy: f && base ? `curl -fL -o ${tmp} ${base}${f.name} && echo "${f.sha256}  ${tmp}" | sha256sum -c -` : null,
      install: `chmod +x ${tmp} && mv ${tmp} /root/mistgate-node && /root/mistgate-node install`,
      file,
      guessedArch: !n.arch,
      onNode: true,
    };
  }
  const host = reveal(n.address).includes(":") ? `[${n.address}]` : n.address; // an IPv6 literal in scp needs brackets
  return {
    copy: f ? `scp ${d.distDir || "<data-dir>/dist"}/${f.name} root@${host}:/root/mistgate-node` : null,
    install: `ssh root@${n.address} 'chmod +x /root/mistgate-node && /root/mistgate-node install'`,
    file,
    guessedArch: !n.arch,
    onNode: false,
  };
}

// ---------------------------------------------------------------------------------------------------
// Rollout: stages and progress

export type Stage = { stage: number; kind: "canary" | "batch" | "skipped"; steps: Step[] };

const skipCodes = new Set(["offline", "unsupported", "up_to_date"]);

/** Steps grouped by stage in order; a stage of nodes that were passed over (offline, cannot update, current) is told apart. */
export function stagesOf(steps: readonly Step[]): Stage[] {
  const by = new Map<number, Step[]>();
  for (const s of steps) by.set(s.stage, [...(by.get(s.stage) ?? []), s]);
  return [...by.entries()]
    .sort((a, b) => a[0] - b[0])
    .map(([stage, list]) => {
      const passedOver = list.every((s) => s.state === StepState.SKIPPED && skipCodes.has(last(s.errorKey)));
      return { stage, kind: passedOver ? "skipped" : stage === 0 ? "canary" : "batch", steps: list };
    });
}

/** How many of the nodes this rollout goes through are updated. */
export function progressOf(r: Rollout): { done: number; total: number } {
  const real = r.steps.filter((s) => s.state !== StepState.SKIPPED);
  return { done: real.filter((s) => s.state === StepState.PASSED).length, total: real.length };
}

const stepStates: Record<StepState, { kind: StatusKind; key: MessageKey; pct: number }> = {
  [StepState.UNSPECIFIED]: { kind: "off", key: "up.step.pending", pct: 0 },
  [StepState.PENDING]: { kind: "off", key: "up.step.pending", pct: 0 },
  [StepState.SENT]: { kind: "busy", key: "up.step.sent", pct: 35 },
  [StepState.GATING]: { kind: "busy", key: "up.step.gating", pct: 70 },
  [StepState.PASSED]: { kind: "ok", key: "up.step.passed", pct: 100 },
  [StepState.FAILED]: { kind: "bad", key: "up.step.failed", pct: 100 },
  [StepState.ROLLED_BACK]: { kind: "warn", key: "up.step.rolled_back", pct: 100 },
  [StepState.SKIPPED]: { kind: "off", key: "up.step.skipped", pct: 0 },
};
export const stepInfo = (s: StepState) => stepStates[s];

const rolloutStates: Record<RolloutStatus, { kind: StatusKind; key: MessageKey }> = {
  [RolloutStatus.UNSPECIFIED]: { kind: "off", key: "up.ro.status.cancelled" },
  [RolloutStatus.RUNNING]: { kind: "busy", key: "up.ro.status.running" },
  [RolloutStatus.PAUSED]: { kind: "warn", key: "up.ro.status.paused" },
  [RolloutStatus.DONE]: { kind: "ok", key: "up.ro.status.done" },
  [RolloutStatus.CANCELLED]: { kind: "off", key: "up.ro.status.cancelled" },
  [RolloutStatus.FAILED]: { kind: "bad", key: "up.ro.status.failed" },
};
export const rolloutInfo = (s: RolloutStatus) => rolloutStates[s];

// ---------------------------------------------------------------------------------------------------
// Changes. Each asks for a fresh step-up (useStepUp runs the dialog and repeats the call); a cancelled dialog is not an error.

export type UpdateActions = ReturnType<typeof useUpdateActions>;

export function useUpdateActions() {
  const t = useT();
  const toast = useToast();
  const qc = useQueryClient();
  const guard = useStepUp();

  const call = useMutation({
    mutationFn: async (run: () => Promise<unknown>) => guard(run),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: updatesQuery.queryKey });
      void qc.invalidateQueries({ queryKey: ["nodes"] });
      void qc.invalidateQueries({ queryKey: ["health"] });
    },
    onError: (e) => {
      if (!isStepUpCancelled(e)) toast.error(callErrorText(e, t));
    },
  });

  const checkPanel = useMutation({
    mutationFn: () => updates.checkPanelUpdate({}),
    onSuccess: () => toast(t("up.panel.checked")),
    onSettled: () => void qc.invalidateQueries({ queryKey: updatesQuery.queryKey }),
    onError: (e) => toast.error(callErrorText(e, t)),
  });

  /** Runs one call; resolves true when it went through (the dialogs close on it). `done` may read the answer. */
  const run = (fn: () => Promise<unknown>, done?: string | ((answer: unknown) => string)) =>
    call.mutateAsync(fn).then(
      (answer) => {
        if (done) toast(typeof done === "function" ? done(answer) : done);
        return true;
      },
      () => false,
    );

  return {
    busy: call.isPending || checkPanel.isPending,
    /** GitHub is being asked right now (the Check button of the panel, its spinner and the board's sweep line over the card). */
    checking: checkPanel.isPending,
    /** Updates the nodes to the bundle the owner saw; the server refuses when the trusted bundle is another one by then. */
    start: (nodeIds: string[], bundle: { version: string; built: number }) =>
      run(() => updates.startRollout({ nodeIds, batchSize: 0, expectedVersion: bundle.version, expectedBuilt: BigInt(bundle.built) }), t("up.start.started")),
    scheduleNode: (input: { nodeId: string; localDatetime: string; timezoneOffsetMinutes: number; expectedVersion: string; expectedBuilt: number }) =>
      run(() => updates.scheduleNodeUpdate({
        nodeId: input.nodeId,
        localDatetime: input.localDatetime,
        timezoneOffsetMinutes: input.timezoneOffsetMinutes,
        expectedVersion: input.expectedVersion,
        expectedBuilt: BigInt(input.expectedBuilt),
      }), t("up.schedule.saved")),
    cancelNodeSchedule: (nodeId: string) => run(() => updates.cancelNodeUpdateSchedule({ nodeId }), t("up.schedule.cancelled")),
    setUpdateTimezone: (timezoneOffsetMinutes: number) => run(() => updates.setUpdateTimezone({ timezoneOffsetMinutes }), t("up.timezone.saved")),
    /** The release channel (ADR 0011): the next check uses it at once. */
    setChannel: (channel: string) => run(() => updates.setUpdateChannel({ channel }), t("common.saved")),
    setDownloadTimeout: (timeoutSeconds: number) => run(() => updates.setUpdateDownloadTimeout({ timeoutSeconds }), t("up.downloadTimeoutSaved")),
    /** The optional fallbacks (github); the panel is always first and is not part of the list. */
    setDownloadSources: (sources: string[]) => run(() => updates.setUpdateDownloadSources({ sources }), t("up.downloadSourcesSaved")),
    pause: (id: string) => run(() => updates.pauseRollout({ rolloutId: id }), t("up.toast.paused")),
    resume: (id: string) => run(() => updates.resumeRollout({ rolloutId: id }), t("up.toast.resumed")),
    cancel: (id: string) => run(() => updates.cancelRollout({ rolloutId: id }), t("up.toast.cancelled")),
    rollback: (n: { id: string; name: string }) => run(() => updates.rollbackNode({ nodeId: n.id }), t("up.toast.rollback", { name: n.name })),
    rescan: () => run(() => updates.rescanBundle({}), (answer) => rescanText(t, answer)),
    checkPanel: () => checkPanel.mutateAsync().then(() => true, () => false),
    /** Installs exactly the signed release the owner saw (its version and this architecture's SHA-256). */
    installPanel: (release: { version: string; sha256: string }) =>
      run(() => updates.installPanelUpdate({ expectedVersion: release.version, expectedSha256: release.sha256 }), t("up.panel.installStarted")),
  };
}

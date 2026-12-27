import { ConnectError } from "@connectrpc/connect";
import { FirewallState, type FirewallException, type FirewallPlan, type FirewallStatus } from "@/gen/mistgate/firewall/v1/firewall_pb";
import { errorCode, errorVars } from "./errors";
import type { Plain } from "./plain";
import { reveal, veilText } from "./private";

// The server firewall of a node (firewall/v1, issue #82): the plain shapes the Protection card works with, the owner's own
// ports as the rows of their editor, and the codes the panel answers with. The limits are the panel's (fleet/firewall.go).

export { FirewallState };
export type FwException = Plain<FirewallException>;
export type FwPlan = Plain<FirewallPlan>;
/** The node's status, plus what only this page knows: how long the rollback was armed for, and when a confirm was seen. */
export type FwStatus = Plain<FirewallStatus> & { total?: number; confirmedAt?: number; by?: "auto" | "manual" };

export const maxExceptions = 32;
export const maxNoteBytes = 60;
export const rollbackChoices = [60, 180, 300, 600] as const;

export const firewallKey = (nodeId: string) => ["firewall", nodeId] as const;

export const isWaiting = (s: FirewallState | undefined) => s === FirewallState.WAITING || s === FirewallState.ROLLING_BACK;

/** "8080/tcp", "5000-5010/udp". */
export const exceptionText = (e: Pick<FwException, "protocol" | "from" | "to">) => `${e.to && e.to !== e.from ? `${e.from}-${e.to}` : e.from}/${e.protocol}`;

/** The plan's listeners ("443", "20000:30000") as the card writes ports: "443/tcp", "20000-30000/udp". */
export const planPorts = (list: readonly string[], protocol: string) => list.map((p) => `${p.replace(":", "-")}/${protocol}`);

/** The rollback length nearest above what is left, for a countdown found already running (the API does not say the length). */
export const guessTotal = (left: number) => rollbackChoices.find((c) => c >= left) ?? 600;

export function exceptionsOfJson(json: string | undefined): FwException[] {
  try {
    const real = reveal(json ?? "");
    const list: unknown = JSON.parse(real || "[]");
    return Array.isArray(list) ? list.map((e: Partial<FwException>) => ({ protocol: String(e.protocol ?? "tcp"), from: Number(e.from) || 0, to: Number(e.to) || 0, note: real === json ? String(e.note ?? "") : veilText(String(e.note ?? "")) })) : [];
  } catch {
    return [];
  }
}

// ---------------------------------------------------------------------------------------------------
// The editor of the owner's own ports

/** One line of the editor. `orig`: the exception it was before the edit, so removing or changing it closes that port at once. */
export type FwRow = { id: number; protocol: "tcp" | "udp"; port: string; note: string; orig?: string; del?: boolean };

export const rowsOf = (list: readonly FwException[]): FwRow[] =>
  list.map((e, id) => ({ id, protocol: e.protocol === "udp" ? "udp" : "tcp", port: exceptionText(e).split("/")[0]!, note: e.note, orig: exceptionText(e) }));

export type RowError = "empty" | "port" | "order" | "duplicate" | "note";

/** "8080" or "5000-5010" as a range; the error when it is neither. */
export function parsePorts(text: string): { from: number; to: number } | Exclude<RowError, "duplicate" | "note"> {
  const s = text.trim();
  if (!s) return "empty";
  const m = /^(\d{1,6})(?:\s*[-:]\s*(\d{1,6}))?$/.exec(s);
  if (!m) return "port";
  const from = Number(m[1]);
  const to = m[2] === undefined ? from : Number(m[2]);
  if (from < 1 || from > 65535 || to < 1 || to > 65535) return "port";
  return from > to ? "order" : { from, to };
}

const noteBytes = (s: string) => new TextEncoder().encode(s).length;

/** What is wrong with each row (null: nothing), in the rows' order. A removed row is not checked. */
export function rowErrors(rows: readonly FwRow[]): (RowError | null)[] {
  const seen = new Set<string>();
  return rows.map((r) => {
    if (r.del) return null;
    const p = parsePorts(r.port);
    if (typeof p === "string") return p;
    const key = `${r.protocol} ${p.from} ${p.to}`;
    if (seen.has(key)) return "duplicate";
    seen.add(key);
    // one line, as the panel asks: a control character cannot be typed into the field anyway
    return noteBytes(r.note) > maxNoteBytes ? "note" : null;
  });
}

/** The rows as the API takes them. Call it only when rowErrors found nothing. */
export function exceptionsOf(rows: readonly FwRow[]): FwException[] {
  return rows.flatMap((r) => {
    const p = r.del ? "empty" : parsePorts(r.port);
    return typeof p === "string" ? [] : [{ protocol: r.protocol, from: p.from, to: p.to, note: r.note.trim() }];
  });
}

/** The ports of the saved exceptions that the edit no longer keeps open: they close as soon as it is saved. */
export function closedBy(rows: readonly FwRow[]): string[] {
  const kept = new Set(exceptionsOf(rows).map(exceptionText));
  return [...new Set(rows.flatMap((r) => (r.orig && !kept.has(r.orig) ? [r.orig] : [])))];
}

// ---------------------------------------------------------------------------------------------------
// What the panel answers

/** A refusal of the node (FirewallPlan.refusal). */
export type Refusal = "no_ufw" | "firewalld" | "already_closed" | "no_ssh_port" | "ssh_denied";
export const isRefusal = (s: string): s is Refusal => ["no_ufw", "firewalld", "already_closed", "no_ssh_port", "ssh_denied"].includes(s);

/**
 * The code of a failed firewall call: node_offline, agent_too_old, stale, not_managed, rolled_back, or a refusal's reason
 * ("refused: no_ufw" reads as "no_ufw"); "" for anything else, which gets the usual error line.
 */
export function firewallError(e: unknown): "node_offline" | "agent_too_old" | "stale" | "not_managed" | "rolled_back" | Refusal | "" {
  const message = ConnectError.from(e).rawMessage;
  const code = errorCode(message);
  if (code === "refused") {
    const why = reveal(errorVars(message).detail ?? "");
    return isRefusal(why) ? why : "";
  }
  return code === "node_offline" || code === "agent_too_old" || code === "stale" || code === "not_managed" || code === "rolled_back" ? code : "";
}

import type { ReactNode } from "react";
import type { StatusKind } from "@/components/ui/status";
import type { T } from "@/i18n";
import { cx } from "@/lib/cx";
import { isCut, type Candidate, type RelayMsg } from "@/lib/relay";
import { blockedOf } from "@/lib/relay-bridge";

// What the two wizards of the Ways in tab share: the exit's wizard ("Make reachable from…", relay-wizard.tsx, one exit through one entry) and the entry's
// ("Carry more nodes through…", relay-wizard-entry.tsx, several exits through one entry). A server of a node goes through an entry or says why not; the
// words of that are made here once, so the two windows never tell the same server two ways.

export const glyph = (k: StatusKind): "ok" | "part" | "bad" | "none" => (k === "ok" ? "ok" : k === "warn" ? "part" : k === "bad" ? "bad" : "none");

export const tick = (
  <svg className="i" viewBox="0 0 24 24" aria-hidden>
    <path d="M5 12.5l4.5 4.5L19 7.5" />
  </svg>
);
export const info = (
  <svg className="i" viewBox="0 0 24 24" aria-hidden>
    <path d="M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM12 11v5M12 8v.5" />
  </svg>
);
export const link = (
  <svg className="i" viewBox="0 0 24 24" aria-hidden>
    <path d="M9 15l6-6M10.5 6.5l1.5-1.5a4.24 4.24 0 0 1 6 6l-1.5 1.5M13.5 17.5L12 19a4.24 4.24 0 0 1-6-6l1.5-1.5" />
  </svg>
);

/** The box of a choice. */
export const Cb = ({ on }: { on: boolean }) => (
  <span className={cx("wy-cb", on && "on")} aria-hidden>
    {tick}
  </span>
);

/** One server of a node as the wizard offers it. */
export type Row = {
  c: Candidate;
  /** The relay of this server through this entry that is there already. */
  relay?: RelayMsg;
  /** Why it is not ticked or what to know of it; "" when there is nothing to say. */
  why: string;
  warn?: boolean;
  /** Not for the run: it cannot go, is on already or does not go over the bridge. */
  off: boolean;
  /** It is on already. */
  live: boolean;
};

/** The exit reaches the entry's bridge and the entry does not reach the exit: the servers of this node go over the bridge. */
const viaBridge = (c: Candidate) => isCut(c.reach) && (c.exitReachesEntry?.verdict === "reach" || c.exitReachesEntry?.verdict === "partial") && blockedOf(c) === "";

/**
 * The servers of one node (`cands` are its candidates through the entry) as rows, with `relays` the relays that are there (a candidate names its relay by
 * id). `bridge`: some server of the node goes over the bridge, and the ones that cannot (UDP) wait.
 */
export function serverRows(t: T, cands: readonly Candidate[], relays: readonly RelayMsg[]): { rows: Row[]; bridge: boolean } {
  const bridge = cands.some((c) => !c.unsupported && viaBridge(c));
  const rows = cands.map((c): Row => {
    const relay = c.relayId ? relays.find((r) => r.id === c.relayId) : undefined;
    const live = !!relay?.enabled;
    const blocked = bridge && blockedOf(c) !== "";
    const why = c.unsupported
      ? (["cdn", "acme_ip", "build_failed"] as const).includes(c.unsupported as "cdn")
        ? t(`relay.unsupported.${c.unsupported as "cdn"}`)
        : c.unsupported
      : live
        ? t("wy.wz.isOn")
        : blocked
          ? t("wy.wz.noBridge")
          : relay
            ? t("wy.wz.made")
            : c.protocol === "awg"
              ? t("wy.wz.awgKey")
              : c.hop
                ? t("relay.dlg.hop", { port: c.port })
                : "";
    return { c, relay, why, warn: !!c.hop && !c.unsupported && !live && !blocked && !relay, off: !!c.unsupported || live || blocked, live };
  });
  return { rows, bridge };
}

/** The port of a server on the entry as it is asked for: the exit's own, which the panel moves when it is taken. */
export const portOf = (c: Pick<Candidate, "network" | "port">) => `${c.network || "tcp"}/${c.port}`;

/** What a server row says: its profile, the port on the entry (or `port` in its place), and why it is not ticked. */
export function ServerCells({ row, port, em }: { row: Row; port: ReactNode; em?: string }) {
  return (
    <>
      <b>{row.c.profileName}</b>
      <span className="mono">{port}</span>
      <em className={cx(row.warn && "warn", em)}>{row.why}</em>
    </>
  );
}

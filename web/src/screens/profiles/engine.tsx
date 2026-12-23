import type { EngineVersion } from "@/gen/mistgate/admin/v1/common_pb";
import type { ProfileSummary, ProtocolInfo } from "@/gen/mistgate/admin/v1/profile_pb";
import { Tip } from "@/components/ui/tooltip";
import { shownAs } from "@/lib/series";
import type { Tx } from "@/screens/users/t";
import { protocolLabel } from "./dnstunnel";
import { summaryParts } from "./protocol-meta";

// Which version of the protocol's software a profile runs with, in words. The number comes from the node, so it is only ever drawn as text.
// It is short after the protocol's name (the list, the page's head) and long by a server ("Mist 1.0.0-rc.1 · build 22.12.2026"). Different
// versions are no fault, that is how a rolling update looks: nothing here is a remark, and only the server that is behind says so.

type Engine = Pick<EngineVersion, "version" | "build" | "kernel">;

/** The software's name before its number, where the protocol's own name is not enough or the number stands alone. */
const softwareOf: Record<string, string> = { hysteria2: "Hysteria ", vless: "Xray ", mist: "Mist " };
/** Ours, a part of the node's program: no number of their own, they go by the node's version. */
const inNode = new Set(["trusttunnel", "mtproto"]);

/** A node's version the way its releases are called: "v0.2.4". */
export const agentTag = (version: string) => (/^\d/.test(version) ? `v${version}` : version);

/** The day of a build ("2026-12-22") in the reader's order: 22.12.2026. English spells the month: 12/22 and 22/12 are both read there. */
export function buildDay(day: string, t: Tx): string {
  const at = new Date(`${day}T00:00:00Z`);
  if (Number.isNaN(at.getTime())) return "";
  return at.toLocaleDateString(t.locale, { timeZone: "UTC", ...(t.lang === "en" ? { dateStyle: "medium" } : { day: "2-digit", month: "2-digit", year: "numeric" }) });
}

/**
 * What a node runs a protocol with, in full. `short` leaves out the name the row already has (the node's own list: "Hysteria2 — 2.14.1").
 * `idle`: AmneziaWG says what it runs on only once it has run, so with nothing said it is not running, not unknown.
 */
export function engineText(protocol: string, e: Engine | undefined, t: Tx, o: { agent?: string; short?: boolean; idle?: boolean } = {}): string {
  if (inNode.has(protocol)) return o.agent ? t("pf.v.inNode", { v: agentTag(o.agent) }) : t("pf.v.inNodeBare");
  const { version = "", build = "", kernel = false } = e ?? {};
  if (protocol === "awg") return kernel ? t("pf.v.kernel") : version ? `amneziawg-go ${version}` : t(o.idle ? "pf.v.notRun" : "pf.v.unknown");
  if (protocol === "dnstunnel") return build ? t("pf.v.dns", { build }) : t("pf.v.unknown");
  // a node of the time before Mist said its number
  if (!version) return protocol === "mist" && !o.short ? "Mist" : t("pf.v.unknown");
  const day = build && buildDay(build, t);
  const name = o.short && protocol !== "vless" ? "" : (softwareOf[protocol] ?? "");
  return `${name}${version}${day ? ` · ${t("pf.v.build", { date: day })}` : ""}`;
}

/** The profile's nodes run it with more than one version: only Hysteria, Xray and Mist are ever compared (the panel sends no others). */
export const isMixed = (p: Pick<ProfileSummary, "engines">) => p.engines.length > 1;
/** This node runs the profile with an older version than another of its nodes. */
export const isBehind = (p: Pick<ProfileSummary, "engines">, nodeId: string) => p.engines.slice(1).some((e) => e.nodeIds.includes(nodeId));

export type Line = { /** Before the version: "Hysteria2 ", "VLESS · ". */ head: string; version: string; mixed: boolean; /** The settings: " · UDP 443 · Salamander". */ tail: string };

/** What the profile's own words say under its name, in three parts so that the version can stand out: "VLESS · ", "Xray 26.11.9", " · TCP 8443 · REALITY". */
export function lineOf(p: Pick<ProfileSummary, "protocol" | "summary" | "engines"> & { awgVersion?: string }, info: Pick<ProtocolInfo, "displayName"> | undefined, t: Tx): Line {
  const name = protocolLabel(shownAs(p), info?.displayName, t);
  // the summary of plain WireGuard names it too ("UDP 51842 · WireGuard"): once is enough
  const parts = summaryParts(p.summary).filter((x) => x !== name);
  const tailOf = (list: string[]) => list.map((x) => ` · ${x}`).join("");
  if (p.protocol === "awg") {
    // people know AmneziaWG by 3.1 or 2.0, a setting of the profile: the summary has it as "AWG 3.1"
    const own = parts.find((x) => /^AWG \d/.test(x));
    if (own) return { head: "AWG ", version: own.slice(4), mixed: false, tail: tailOf(parts.filter((x) => x !== own)) };
  }
  const tail = tailOf(parts);
  if (isMixed(p)) return { head: `${name} · `, version: "", mixed: true, tail };
  const v = p.engines[0]?.version ?? "";
  if (!v) return { head: name, version: "", mixed: false, tail };
  return p.protocol === "vless" ? { head: `${name} · `, version: `Xray ${v}`, mixed: false, tail } : { head: `${name} `, version: v, mixed: false, tail };
}

/** The same as one string: a tooltip, the opened row. */
export const lineText = (l: Line, t: Tx) => `${l.head}${l.mixed ? t("pf.v.mixed") : l.version}${l.tail}`;

/** Which version is on which nodes: up to three by name, more as a count. */
export function versionRows(p: Pick<ProfileSummary, "engines">, nodeName: (id: string) => string | undefined, t: Tx): { version: string; where: string }[] {
  return p.engines.map((e) => {
    const names = e.nodeIds.map(nodeName);
    const named = names.length <= 3 && names.every(Boolean);
    return { version: e.version, where: named ? t("pf.v.on", { nodes: new Intl.ListFormat(t.locale, { type: "conjunction" }).format(names as string[]) }) : t.n("pf.v.onCount", names.length) };
  });
}

/**
 * The line under a profile's name. "Different versions" is a button: its tooltip (hover, keyboard focus, and its name for a screen reader)
 * says which version is where, and a press leads to the nodes, which is what a finger has instead of a tooltip.
 */
export function ProfileLine({ line, rows, onMixed, expanded, t }: { line: Line; rows: { version: string; where: string }[]; /** Without it the words are plain (the order is being edited). */ onMixed?: () => void; expanded?: boolean; t: Tx }) {
  const mixed = t("pf.v.mixed");
  return (
    <span className="vr-w">
      {line.head}
      {line.version && <bdi className="vr-n">{line.version}</bdi>}
      {line.mixed &&
        (onMixed ? (
          <Tip
            label={
              <span className="vr-tip">
                {rows.map((r) => (
                  <span key={r.version}>
                    <bdi>{r.version}</bdi>
                    <span>{r.where}</span>
                  </span>
                ))}
              </span>
            }
          >
            <button type="button" className="vr-mx" aria-expanded={expanded} aria-label={t("common.labeled", { label: mixed, value: rows.map((r) => `${r.version} ${r.where}`).join(", ") })} onClick={onMixed}>
              {mixed}
            </button>
          </Tip>
        ) : (
          <span className="vr-n">{mixed}</span>
        ))}
      {line.tail}
    </span>
  );
}

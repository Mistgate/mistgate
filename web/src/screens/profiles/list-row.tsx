import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useId, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import type { Node } from "@/gen/mistgate/admin/v1/node_pb";
import type { ProfileSummary, ProtocolInfo } from "@/gen/mistgate/admin/v1/profile_pb";
import { Fresh } from "@/components/fx/fresh";
import { Button, buttonClass } from "@/components/ui/button";
import { Flag } from "@/components/ui/flag";
import { useT } from "@/i18n";
import { cx } from "@/lib/cx";
import { useFmt } from "@/lib/format";
import { inboundErrorText } from "@/lib/inbound-error";
import type { Plain } from "@/lib/plain";
import { shownAs } from "@/lib/series";
import { G } from "@/screens/users/user-bits";
import type { Tx } from "@/screens/users/t";
import type { OrderList } from "../inline-order";
import { DnsTunnelTags } from "./dnstunnel";
import { isDnsTunnel } from "./dnstunnel-model";
import { engineText, isBehind, lineOf, lineText, ProfileLine, versionRows } from "./engine";
import { dropsOf, dropWords, keysOnly } from "./formats";
import { warnText, type GroupRef } from "./list-issues";
import { colorOf, Gl, kindOf, Mark, stateWord } from "./pf-bits";
import { profileDetailQuery, type Servers } from "./profiles-data";
import { serverRows, type CellKind, type PCell, type ServerRow } from "./profiles-model";
import { isMist } from "./protocol-meta";

const Lnk = Link as unknown as (props: Record<string, unknown>) => ReactNode;

export type NodeRef = Plain<Node>;

/** The formats that leave a profile out, where that is news: not AmneziaWG's keys, and not the DNS tunnel or Mist, which no format carries by design (the Mistgate app alone takes them). */
const formatDrops = (p: ProfileSummary) => (isDnsTunnel(p.protocol) || isMist(p.protocol) ? [] : dropsOf(p.formats).filter((d) => !keysOnly([d])));

/** What the opened row says of the profile in one line: its words in full, what the formats leave out, and the one app of the DNS tunnel. */
export function settingsLine(p: ProfileSummary, info: ProtocolInfo | undefined, t: Tx): string {
  return [lineText(lineOf(p, info, t), t), ...formatDrops(p).map((d) => dropWords(d, t).text), ...(isDnsTunnel(p.protocol) ? [t("pf.d.app")] : [])].join(" · ");
}

// ---- the nodes of a row, as many as fit

// what needs a look is first: the row may have no room for the rest
const chipRank: Record<CellKind, number> = { bad: 0, gone: 1, part: 2, busy: 3, ok: 4, off: 5 };
const chipWord = (c: PCell, t: Tx) => (c.kind === "ok" ? (c.checked ? String(c.ms) : "") : t(({ bad: "pf.chip.bad", gone: "pf.chip.gone", part: "pf.chip.part", busy: "pf.chip.busy", off: "pf.chip.off" } as const)[c.kind]));

/** The room "+12" takes at the end of the line, with its gap. */
const MORE_PX = 44;

/** The nodes of a profile with their latency, in one line: as many as the column holds, "+3" for the rest (the opened row has them all). */
function NodeChips({ cells, t }: { cells: readonly PCell[]; t: Tx }) {
  const list = [...cells].sort((a, b) => chipRank[a.kind] - chipRank[b.kind] || a.nodeName.localeCompare(b.nodeName));
  const box = useRef<HTMLSpanElement>(null);
  const [fit, setFit] = useState(list.length);
  const key = list.map((c) => `${c.nodeName} ${chipWord(c, t)}`).join("|");
  useLayoutEffect(() => {
    const el = box.current;
    if (!el) return;
    const measure = () => {
      const room = el.clientWidth;
      if (!room) return; // no layout to measure (a hidden panel, a test): every node is drawn
      const gap = parseFloat(getComputedStyle(el).columnGap) || 0;
      const widths = [...el.querySelectorAll<HTMLElement>("[data-chip]")].map((c) => c.offsetWidth);
      let used = 0;
      let n = 0;
      while (n < widths.length && used + widths[n]! + (n < widths.length - 1 ? MORE_PX : 0) <= room) used += widths[n++]! + gap;
      setFit(Math.max(1, n));
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    // the names grow a little when the page's own font arrives
    for (const c of el.querySelectorAll("[data-chip]")) ro.observe(c);
    return () => ro.disconnect();
    // eslint-disable-next-line react-hooks/exhaustive-deps -- what is drawn, as a key: other words have another width
  }, [key]);
  const rest = list.slice(fit);
  return (
    <span className="pq-n" ref={box}>
      {list.map((c, i) => (
        // the ones without room stay to be measured, out of sight and out of the reading order
        <span key={c.nodeId} data-chip className={cx(c.kind, i >= fit && "x")} title={`${c.nodeName} · ${stateWord(c.kind, t)}${c.kind === "ok" && c.checked ? ` · ${t("pf.cell.ms", { ms: c.ms })}` : ""}`}>
          <Flag code={c.countryCode} size={11} />
          <b className="mono">{c.nodeName}</b>
          <em>{chipWord(c, t)}</em>
        </span>
      ))}
      {rest.length > 0 && (
        <span className="pq-mr mono" title={rest.map((c) => c.nodeName).join(", ")}>
          +{rest.length}
        </span>
      )}
    </span>
  );
}

function Nodes({ p, cells, servers, t }: { p: ProfileSummary; cells: readonly PCell[]; servers: Servers; t: Tx }) {
  if (p.nodeCount === 0 && cells.length === 0)
    return (
      <span className="pq-n">
        <span className="pq-no">{t("pf.row.none")}</span>
      </span>
    );
  if (servers.ready) return <NodeChips cells={cells} t={t} />;
  // the checks have not come (or failed): the profile's own count says how many nodes, the names wait for them
  return (
    <span className="pq-n">
      {servers.checks.isPending ? (
        <>
          <i className="pf-sk p" />
          <i className="pf-sk p" />
        </>
      ) : (
        <span className="pq-no">{t.n("pf.row.nodesCount", p.nodeCount)}</span>
      )}
    </span>
  );
}

// ---- the row

/**
 * One profile as a row of the board's table: the mark and the name over its words with the version, the nodes with their latency, the
 * connections of the day, the people and their groups. The name leads to the profile; the rest of the row, or its button, opens it on the
 * servers of the nodes. While the order is edited it has the grip and the arrows instead, and opens nothing.
 */
export function Row({ p, t, info, groups, servers, nodes, owner, order, index, open, onToggle }: { p: ProfileSummary; t: Tx; info?: ProtocolInfo; groups: readonly GroupRef[]; servers: Servers; nodes: ReadonlyMap<string, NodeRef>; owner: boolean; order: OrderList<ProfileSummary> | null; index: number; open: boolean; onToggle: () => void }) {
  const fmt = useFmt();
  const panel = useId();
  const kind = kindOf(shownAs(p));
  const cells = servers.cells(p.id);
  const line = lineOf(p, info, t);
  const conns = cells.reduce((n, c) => n + (servers.connOf.get(c.inboundId)?.connects ?? 0), 0);
  const earlier = order?.previousPosition(p, index);
  const name = order ? (
    <b>{p.name}</b>
  ) : (
    <Lnk to="/profiles/$id" params={{ id: p.id }} aria-label={t("pf.row.open", { name: p.name })} className="pq-lnk">
      <b>{p.name}</b>
    </Lnk>
  );
  return (
    <Fresh kind="profile" id={p.id} role="listitem" data-order-row={order ? p.id : undefined} className={cx("pq-w", open && "open", order?.rowClass(index))}>
      {/* the button at the end does the same for the keyboard and a screen reader */}
      <div className="pq-r" onClick={order ? undefined : (e) => !(e.target as Element).closest("a, button") && !window.getSelection()?.toString() && onToggle()}>
        <span className="pv-n">
          {order && (
            <span className="flex flex-col items-center gap-0.5">
              {order.grip(p, index)}
              <span className={cx("font-mono text-xs tabular-nums", earlier === undefined ? "text-muted" : "font-semibold text-accent-text")}>
                <span className="sr-only">{t("nv.order.position", { n: index + 1 })}</span>
                <span aria-hidden>{index + 1}</span>
              </span>
            </span>
          )}
          <Mark k={kind} />
          <span>
            {kind === "dn" ? (
              // the DNS tunnel is marked at once: its tags ride the name's line (one small tag where the table is narrow)
              <span className="dt-name">
                {name}
                <DnsTunnelTags fold />
              </span>
            ) : (
              name
            )}
            <ProfileLine line={line} rows={versionRows(p, (id) => nodes.get(id)?.name, t)} onMixed={order ? undefined : onToggle} expanded={open} t={t} />
            {earlier !== undefined && <small className="mt-0.5 w-fit rounded-chip border border-accent-line bg-accent-soft px-1.5 text-xs whitespace-nowrap text-accent-text">{t("nv.order.was", { n: earlier })}</small>}
          </span>
        </span>
        <Nodes p={p} cells={cells} servers={servers} t={t} />
        <span className="pq-c" title={t("pf.day")}>
          <b className="mono">{conns > 0 ? fmt.num(conns, 0) : "—"}</b>
        </span>
        <span className="pq-g">
          {groups.length === 0 ? (
            <span className="pq-no">{t("pf.row.nobody")}</span>
          ) : (
            <>
              <b>{p.userCount > 0 ? t.n("pf.sum.people", p.userCount) : t("pf.row.noneYet")}</b>
              <span title={groups.map((g) => g.name).join(", ")}>
                {groups.slice(0, 2).map((g) => (
                  <span key={g.id}>
                    <i className="ug-d" style={{ background: colorOf(g) }} aria-hidden />
                    <span>{g.name}</span>
                  </span>
                ))}
                {groups.length > 2 && <em className="mono">+{groups.length - 2}</em>}
              </span>
            </>
          )}
        </span>
        {order ? (
          order.arrows(p, index, "pq-ud")
        ) : (
          <button type="button" className="pf-ic pq-x" aria-expanded={open} aria-controls={open ? panel : undefined} aria-label={t("pf.row.more", { name: p.name })} onClick={onToggle}>
            <G d="M6 9l6 6 6-6" size={16} stroke={1.5} />
          </button>
        )}
      </div>
      {open && !order && <Opened id={panel} p={p} info={info} servers={servers} nodes={nodes} owner={owner} t={t} />}
    </Fresh>
  );
}

// ---- the opened row

/** The profile on its nodes: what each runs it with, how it answers, the day's connections; then the panel's remarks and the settings in one line. */
function Opened({ id, p, info, servers, nodes, owner, t }: { id: string; p: ProfileSummary; info?: ProtocolInfo; servers: Servers; nodes: ReadonlyMap<string, NodeRef>; owner: boolean; t: Tx }) {
  // the server's own version (AmneziaWG's back end, the build of the DNS tunnel) is only in the profile's own answer
  const detail = useQuery({ ...profileDetailQuery(p.id), enabled: p.nodeCount > 0 });
  const rows = detail.data ? serverRows(detail.data.inbounds, [...nodes.values()], servers.cells(p.id)) : [];
  const mixedNow = detail.data?.profile ?? p;
  const remarks = p.warnings.filter((w) => w.code !== "inbound_failed");
  return (
    <div className="pq-d" id={id} role="region" aria-label={p.name}>
      {p.nodeCount > 0 &&
        (detail.data ? (
          <div className="vd">
            {rows.map((r) => (
              <NodeRow key={r.inbound.id} r={r} node={nodes.get(r.nodeId)} behind={isBehind(mixedNow, r.nodeId)} servers={servers} owner={owner} t={t} />
            ))}
          </div>
        ) : detail.isError ? (
          <p className="vd-err" role="alert">
            {t("pf.d.err")}
            <Button onClick={() => void detail.refetch()}>{t("pf.err.retry")}</Button>
          </p>
        ) : (
          <div className="vd" aria-busy="true" aria-label={t("ps.sv.loading")}>
            {Array.from({ length: p.nodeCount }, (_, i) => (
              <div key={i} className="vd-r">
                <i className="pf-sk" style={{ width: 96 }} />
                <i className="pf-sk" style={{ width: 120 }} />
              </div>
            ))}
          </div>
        ))}
      {remarks.length > 0 && (
        <ul className="pq-rm">
          {remarks.map((w, i) => (
            <li key={i}>
              <Gl k="part" />
              {warnText(w, t)}
            </li>
          ))}
        </ul>
      )}
      <div className="pq-da">
        <p>{[settingsLine(p, info, t), ...(shownAs(p) === "wg" && detail.data?.awgKeys ? [t.n("pf.d.keys", detail.data.awgKeys)] : [])].join(" · ")}</p>
        <span>
          {owner && nodes.size > p.nodeCount && (
            <Lnk className={buttonClass("secondary", "md")} to="/profiles/$id" params={{ id: p.id }} search={{ tab: "servers", put: true }}>
              {t("pf.fix.put")}
            </Lnk>
          )}
          <Lnk className={buttonClass("secondary", "md")} to="/profiles/$id" params={{ id: p.id }}>
            {t("pf.fix.openProfile")}
          </Lnk>
        </span>
      </div>
    </div>
  );
}

/** What a server of a node says of its version: the words, whether they are quiet (a guess or a memory), and what its node can do about it. */
export function versionOf(r: ServerRow, node: Pick<NodeRef, "status" | "agentVersion"> | undefined, behind: boolean, t: Tx): { text: string; quiet: boolean; behind: boolean; updating: boolean } {
  const { protocol, engine, awg } = r.inbound;
  const known = !!(engine?.version || engine?.build || engine?.kernel);
  const text = engineText(protocol, engine, t, { agent: node?.agentVersion, idle: !awg && r.kind !== "ok" && r.kind !== "part" });
  const away = r.kind === "gone";
  // a node out of touch is not told to update: it cannot, and what it runs is a memory
  return { text: away && known ? t("pf.v.last", { v: text }) : text, quiet: away || text === t("pf.v.unknown"), behind: behind && !away, updating: behind && node?.status === NodeStatus.UPDATING };
}

/** "Update node" goes to the Updates page and starts nothing itself; who may not update sees no button. While the node is being updated it says so instead. */
export function UpdateNode({ v, node, owner, t }: { v: ReturnType<typeof versionOf>; node: string; owner: boolean; t: Tx }) {
  if (v.updating)
    return (
      <span className="vr-up">
        <span className="an-sp" aria-hidden />
        {t("pf.v.updating")}
      </span>
    );
  if (!v.behind || !owner) return null;
  return (
    <Lnk className={buttonClass("secondary", "md")} to="/updates" search={{ tab: "agents" }} aria-label={t("pf.v.updateOf", { node })}>
      {t("pf.v.update")}
    </Lnk>
  );
}

function NodeRow({ r, node, behind, servers, owner, t }: { r: ServerRow; node?: NodeRef; behind: boolean; servers: Servers; owner: boolean; t: Tx }) {
  const tt = useT();
  const v = versionOf(r, node, behind, t);
  const conns = servers.connOf.get(r.inbound.id)?.connects ?? 0;
  const via = servers.via.get(r.inbound.id) ?? [];
  const said =
    r.kind === "bad"
      ? inboundErrorText(tt, r.inbound.lastError, { port: r.inbound.port, protocol: r.inbound.protocol, awgVersion: r.inbound.awgVersion })
      : [conns > 0 ? t.n("pf.d.conns", conns) : t("pf.d.none"), ...(via.length ? [t("pf.d.via", { nodes: via.join(", ") })] : [])].join(" · ");
  return (
    <div className={cx("vd-r", r.kind)}>
      <span className="vd-n">
        <Flag code={r.countryCode} size={11} />
        <Lnk className="mono" to="/nodes/$id" params={{ id: r.nodeId }} search={{ tab: "profiles" }}>
          {r.nodeName}
        </Lnk>
        {node?.location && <span>{node.location}</span>}
      </span>
      <span className={cx("vd-v", v.quiet && "no")}>
        <bdi>{v.text}</bdi>
        {v.behind && <em>{t("pf.v.older")}</em>}
      </span>
      <span className="vd-s">
        <Gl k={r.gl} />
        {r.kind === "ok" && r.cell?.checked ? t("pf.cell.ms", { ms: r.cell.ms }) : stateWord(r.kind, t)}
      </span>
      <span className="vd-c" title={r.kind === "bad" ? undefined : t("pf.day")}>
        {said}
      </span>
      <span className="vd-a">
        <UpdateNode v={v} node={r.nodeName} owner={owner} t={t} />
      </span>
    </div>
  );
}

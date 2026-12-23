import { Link } from "@tanstack/react-router";
import { useState, type ReactNode } from "react";
import type { ProfileSummary } from "@/gen/mistgate/admin/v1/profile_pb";
import { Button, buttonClass } from "@/components/ui/button";
import type { T } from "@/i18n";
import { inboundErrorText } from "@/lib/inbound-error";
import type { Tx } from "@/screens/users/t";
import { colorOf, Gl } from "./pf-bits";
import { PfMenu, PfMenuItem } from "./pf-frame";
import type { Servers } from "./profiles-data";
import type { Gk } from "./profiles-model";
import { useGroupChange } from "./use-group-change";

const Lnk = Link as unknown as (props: Record<string, unknown>) => ReactNode;

export type GroupRef = { id: string; name: string; color: string };

/** The remark of a server the panel sent with the profile, in words; a code this build does not know is shown as it is. */
export const warnText = (w: { code: string; params: Record<string, string> }, t: Tx) => t.opt(`profiles.warn.${w.code}`, w.params) ?? w.code.replaceAll("_", " ");

/** A check asks for a hand from its second failed round in a row, as the alert does: one lost round is often only the way there. */
const failing = (c: { kind: string; streak: number }) => c.kind === "part" && c.streak >= 2;

/** Something of the profile asks for a hand. Different versions do not: that is how nodes look while they are updated in turn. */
export const hasIssue = (p: ProfileSummary, inGroups: number, servers: Pick<Servers, "cells">) =>
  p.warnings.length > 0 || p.nodeCount === 0 || inGroups === 0 || servers.cells(p.id).some((c) => c.kind === "bad" || c.kind === "gone" || failing(c));

export type Issue = { key: string; rank: number; g: Gk; title: string; sub: string } & (
  | { act: "servers" | "profile" | "put" | "group"; profileId: string }
  | { act: "node"; nodeId: string }
  | { act: "look"; cell: string }
);

/**
 * What to fix, the worst first: a server that did not start, a node out of touch (once, with the profiles it takes down), a check that
 * keeps failing, a profile nobody has, one that is on no node, then the panel's other remarks.
 */
export function issuesOf(profiles: readonly ProfileSummary[], groupsOf: (id: string) => readonly GroupRef[], servers: Pick<Servers, "cells" | "connOf">, t: Tx, tt: T): Issue[] {
  const out: Issue[] = [];
  const quoted = (name: string) => t("common.quoted", { name });
  const gone = new Map<string, { node: string; names: string[] }>();
  for (const p of profiles) {
    const profile = quoted(p.name);
    const groups = groupsOf(p.id);
    p.warnings.forEach((w, i) => {
      if (w.code === "inbound_failed") out.push({ key: `bad|${p.id}|${w.params.node ?? i}`, rank: 0, g: "bad", title: t("pf.fix.bad", { profile, node: w.params.node ?? "" }), sub: inboundErrorText(tt, w.params.error ?? "", { protocol: p.protocol, awgVersion: p.awgVersion }), act: "servers", profileId: p.id });
      else out.push({ key: `warn|${p.id}|${i}`, rank: 5, g: "part", title: profile, sub: warnText(w, t), act: "profile", profileId: p.id });
    });
    for (const c of servers.cells(p.id)) {
      if (c.kind === "gone") {
        const at = gone.get(c.nodeId) ?? { node: c.nodeName, names: [] };
        at.names.push(profile);
        gone.set(c.nodeId, at);
      } else if (failing(c)) {
        const conns = servers.connOf.get(c.inboundId)?.connects ?? 0;
        // people who still connect say the check, not the server, may be at fault
        out.push({ key: `part|${c.inboundId}`, rank: 2, g: "part", title: t("pf.fix.part", { profile, node: c.nodeName }), sub: t.n("pf.fix.partSub", c.streak) + (conns > 0 ? ` · ${t.n("pf.fix.partConns", conns)}` : ""), act: "look", cell: `${p.id}|${c.nodeId}` });
      }
    }
    if (p.nodeCount === 0) out.push({ key: `none|${p.id}`, rank: 4, g: "none", title: t("pf.fix.none", { profile }), sub: groups.length ? t.n("pf.fix.noneWait", groups.length, { groups: groups.map((g) => quoted(g.name)).join(", ") }) : t("pf.fix.noneNobody"), act: "put", profileId: p.id });
    else if (groups.length === 0) out.push({ key: `nogr|${p.id}`, rank: 3, g: "part", title: t("pf.fix.nogr", { profile }), sub: t("pf.fix.nogrSub"), act: "group", profileId: p.id });
  }
  for (const [nodeId, { node, names }] of gone) {
    const shown = names.slice(0, 2).join(", ");
    out.push({ key: `gone|${nodeId}`, rank: 1, g: "bad", title: t("pf.fix.gone", { node }), sub: t.n("pf.fix.goneSub", names.length, { profiles: names.length > 2 ? t("pf.fix.goneMore", { names: shown, n: names.length - 2 }) : shown }), act: "node", nodeId });
  }
  return out.sort((a, b) => a.rank - b.rank);
}

const FIRST = 3;

/** The board's "What to fix" over the list: three at first, each with the one button that leads to its cure (or does it: a group is given right here). */
export function IssuesCard({ issues, groups, owner, canGroups, onLook, t }: { issues: readonly Issue[]; groups: readonly GroupRef[]; owner: boolean; canGroups: boolean; onLook: (cell: string) => void; t: Tx }) {
  const [all, setAll] = useState(false);
  if (issues.length === 0) return null;
  const more = issues.length - FIRST;
  return (
    <section className="card pq-at" aria-label={t("pf.fix.title")}>
      <header>
        <h2>{t("pf.fix.title")}</h2>
        <span className="mono">{issues.length}</span>
        {more > 0 && (
          <button type="button" className="an-lk" aria-expanded={all} onClick={() => setAll(!all)}>
            {all ? t("pf.fix.less") : t("pf.fix.more", { n: more })}
          </button>
        )}
      </header>
      <ul>
        {(all ? issues : issues.slice(0, FIRST)).map((r) => (
          <li key={r.key} className="pq-i">
            <span className="pq-it">
              <b>
                <Gl k={r.g} />
                <span>{r.title}</span>
              </b>
              <span title={r.sub}>{r.sub}</span>
            </span>
            <Cure r={r} groups={groups} owner={owner} canGroups={canGroups} onLook={onLook} t={t} />
          </li>
        ))}
      </ul>
    </section>
  );
}

/** What can be done about it, by right: only the owner puts a profile on nodes, a helper gives it to a group too, anyone may go and look. */
function Cure({ r, groups, owner, canGroups, onLook, t }: { r: Issue; groups: readonly GroupRef[]; owner: boolean; canGroups: boolean; onLook: (cell: string) => void; t: Tx }) {
  const change = useGroupChange();
  const link = (label: string, to: object) => (
    <Lnk className={buttonClass("secondary", "md")} aria-label={`${label}: ${r.title}`} {...to}>
      {label}
    </Lnk>
  );
  const profile = (search?: object) => ({ to: "/profiles/$id", params: { id: "profileId" in r ? r.profileId : "" }, ...(search && { search }) });
  let body: ReactNode = null;
  if (r.act === "node") body = link(t("pf.dr.openNode"), { to: "/nodes/$id", params: { id: r.nodeId } });
  else if (r.act === "look") body = <Button onClick={() => onLook(r.cell)}>{t("pf.fix.look")}</Button>;
  else if (r.act === "servers") body = link(t("pf.pg.vd.fix"), profile({ tab: "servers" }));
  else if (r.act === "profile") body = link(t("pf.fix.openProfile"), profile());
  else if (r.act === "put") body = owner ? link(t("pf.fix.put"), profile({ tab: "servers", put: true })) : null;
  else if (canGroups) {
    const give = (g: GroupRef) => change.mutate({ g, profileId: r.profileId, add: true });
    const dot = (g: GroupRef) => <i className="ug-d" style={{ background: colorOf(g) }} aria-hidden />;
    body =
      groups.length === 0 ? (
        link(t("pf.fix.openProfile"), profile({ tab: "people" }))
      ) : groups.length <= FIRST ? (
        groups.map((g) => (
          <Button key={g.id} disabled={change.isPending} aria-label={`${g.name}: ${r.title}`} onClick={() => give(g)}>
            {dot(g)}
            {g.name}
          </Button>
        ))
      ) : (
        <PfMenu narrow label={t("pf.fix.pick")} trigger={<Button disabled={change.isPending}>{t("pf.fix.pick")}</Button>}>
          {groups.map((g) => (
            <PfMenuItem key={g.id} onClick={() => give(g)}>
              {dot(g)}
              {g.name}
            </PfMenuItem>
          ))}
        </PfMenu>
      );
  }
  return body && <span className="pq-ia">{body}</span>;
}

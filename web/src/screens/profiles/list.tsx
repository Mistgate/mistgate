import { useQuery } from "@tanstack/react-query";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import type { ProfileSummary } from "@/gen/mistgate/admin/v1/profile_pb";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { Button } from "@/components/ui/button";
import { Segmented } from "@/components/ui/segmented";
import { useT } from "@/i18n";
import { cx } from "@/lib/cx";
import { useEffectsEnabled } from "@/lib/effects";
import { nodesQuery } from "@/lib/queries";
import { useMove } from "@/lib/paging";
import { shownAs } from "@/lib/series";
import { meQuery } from "@/lib/session";
import { useIsOwner } from "@/lib/updates";
import { G } from "@/screens/users/user-bits";
import { groupsQuery, protocolsQuery } from "@/screens/users/rpc";
import { useTx, type Tx } from "@/screens/users/t";
import { protocolLabel } from "./dnstunnel";
import { hasIssue, IssuesCard, issuesOf } from "./list-issues";
import { ProfilesMatrix } from "./list-matrix";
import { Row } from "./list-row";
import { D, kindOf, PK, RowsLoading, type Kind } from "./pf-bits";
import { sortProfiles, useProfileOrder } from "./profile-order";
import { profileSnapshotQuery, useServers } from "./profiles-data";
import { byProtocol, viaWarp } from "./protocol-meta";
import { facetIds, validateProfilesSearch, type FacetId } from "./search";
import { reveal } from "@/lib/private";
import "./profiles.css";
import "./profile-tabs.css";

/** What the dev kit starts the list with: the opened row, the matrix's open cell ("profile id|node id") and the state filter the URL would hold. The app starts with none. */
export type ProfilesDemo = { row?: string; open?: string; facet?: FacetId };

const ORDER = "M8 5v14M4.5 15.5L8 19l3.5-3.5M16 19V5M12.5 8.5L16 5l3.5 3.5";

/**
 * /profiles (the board's PnProfiles): what to fix, the protocols, the states beside the search and the view (the list, or the matrix "Where
 * it passes"), then the table whose rows open on their nodes. Every filter is in the URL (`protocol`, `q`, `state`, `view`); each count is
 * what that choice would show with the other filters kept.
 */
export function ProfilesScreen({ demo }: { demo?: ProfilesDemo } = {}) {
  const t = useTx();
  const tt = useT();
  const owner = useIsOwner(); // policy.go: only the owner makes, changes and deletes profiles; the rest read them
  const role = useQuery(meQuery).data?.admin?.role;
  const move = useMove();
  const navigate = useNavigate();
  const fx = useEffectsEnabled();
  const search = validateProfilesSearch(useSearch({ strict: false }) as Record<string, unknown>);
  const list = useQuery(profileSnapshotQuery);
  const protocols = useQuery(protocolsQuery);
  const groups = useQuery(groupsQuery);
  const nodeList = useQuery(nodesQuery);
  const orderButton = useRef<HTMLButtonElement>(null);
  const returnToOrderButton = useRef(false);
  const order = useProfileOrder(() => { returnToOrderButton.current = true; });
  const orderEdit = owner ? order.edit : null;
  const orderOpen = !!orderEdit;
  useLayoutEffect(() => {
    if (!orderOpen && returnToOrderButton.current) {
      returnToOrderButton.current = false;
      orderButton.current?.focus();
    }
  }, [orderOpen]);
  const servers = useServers(orderEdit?.rows ?? list.data?.profiles);
  // the box is the reader's own; the URL mirrors it (replace: no history entry per letter)
  const [q, setQ] = useState(search.q ?? "");
  const [open, setOpen] = useState(demo?.open ?? "");
  const [row, setRow] = useState(demo?.row ?? "");
  const protocol = search.protocol ?? "";
  const state = search.state ?? demo?.facet;
  const view = search.view === "where" ? "where" : "list";

  const snapshot = list.data;
  const all = snapshot?.profiles ?? [];
  const page = (body: ReactNode) => (
    <div className={cx("pf pv-page", fx && "pf-fx")}>
      <div className="pf-ph pv-ph">
        <h1>{t("profiles.title")}</h1>
        {owner && (
          <span className="pq-hb">
            {!orderOpen && snapshot && all.length > 1 && (
              <Button ref={orderButton} size="lg" onClick={() => (setRow(""), order.start(snapshot))}>
                <G d={ORDER} size={16} stroke={1.5} />
                {t("pf.order.edit")}
              </Button>
            )}
            {/* looking at one protocol, a new profile is most likely one more of it: its wizard opens at once on that protocol */}
            <Button variant="primary" size="lg" disabled={orderOpen} onClick={() => navigate({ to: "/profiles/new", search: protocol ? { protocol } : {} } as never)}>
              <G d={D.plus} size={16} stroke={1.5} />
              {t("profiles.create")}
            </Button>
          </span>
        )}
      </div>
      {body}
    </div>
  );

  // the groups and the protocol names decide the filters and the rows: the screen waits for them, so nothing jumps in later
  // (without the groups every profile would read "isn't given to anyone")
  if (!orderOpen && ((!snapshot && list.isError) || (!groups.data && groups.isError))) return page(<LoadError t={t} onRetry={() => void Promise.all([list.refetch(), groups.refetch()])} />);
  if (!orderOpen && (!snapshot || groups.isPending || protocols.isPending)) return page(<Loading t={t} where={view === "where"} />);
  if (!orderOpen && all.length === 0) return page(<Empty t={t} owner={owner} />);

  const protoOf = (id: string) => protocols.data?.find((x) => x.id === id);
  const protoName = (id: string) => protocolLabel(id, protoOf(id)?.displayName, t);
  const groupsOf = (id: string) => groups.data?.filter((g) => g.profileIds.includes(id)) ?? [];
  const nodes = new Map((nodeList.data?.nodes ?? []).map((n) => [n.id, n]));
  const has: Record<FacetId, (p: ProfileSummary) => boolean> = {
    warn: (p) => hasIssue(p, groupsOf(p.id).length, servers),
    idle: (p) => p.nodeCount === 0,
    nogroup: (p) => groupsOf(p.id).length === 0,
    warp: (p) => viaWarp(p.summary),
  };
  const needle = q.trim().toLocaleLowerCase();
  const found = (p: ProfileSummary) => !needle || [p.name, protoName(shownAs(p))].some((x) => reveal(x).toLocaleLowerCase().includes(needle)) || servers.cells(p.id).some((c) => reveal(c.nodeName).toLocaleLowerCase().startsWith(needle));
  const fits = (p: ProfileSummary, proto: string, st: FacetId | undefined) => found(p) && (!proto || shownAs(p) === proto) && (!st || has[st](p));
  const countOf = (proto: string, st: FacetId | undefined) => all.filter((p) => fits(p, proto, st)).length;
  // the matrix has no states of its own to filter by
  const st = view === "list" ? state : undefined;
  const shown = orderEdit?.rows ?? sortProfiles(all.filter((p) => fits(p, protocol, st)), snapshot?.savedProfileOrder);

  // only the protocols there are profiles of (and the one in the URL, so it can be left); a state only when something is in it
  const present = [...new Set([...all.map(shownAs), ...(protocol ? [protocol] : [])])].sort(byProtocol);
  const states = facetIds.filter((f) => f === state || all.some(has[f]));
  const reset = () => {
    setQ("");
    move({ protocol: undefined, q: undefined, state: undefined }, { replace: true });
  };
  const look = (cell: string) => {
    setOpen(cell);
    setQ("");
    // the cell must be there to be seen: the filters that could hide its row go
    move({ view: "where", protocol: undefined, q: undefined }, {});
  };

  return page(
    <>
      {!orderOpen && (
        <>
          <IssuesCard issues={issuesOf(sortProfiles([...all], snapshot?.savedProfileOrder), groupsOf, servers, t, tt)} groups={groups.data ?? []} owner={owner} canGroups={owner || role === Role.HELPER} onLook={look} t={t} />
          <div className="vp-p" role="group" aria-label={t("pf.proto")}>
            <Proto on={!protocol} onClick={() => move({ protocol: undefined }, { replace: true })} n={countOf("", st)}>
              {t("pf.allProtocols")}
            </Proto>
            {present.map((id) => (
              <Proto key={id} on={protocol === id} onClick={() => move({ protocol: protocol === id ? undefined : id }, { replace: true })} n={countOf(id, st)} kind={kindOf(id)}>
                {protoName(id)}
              </Proto>
            ))}
          </div>
          <div className="pq-bar">
            {view === "list" && states.length > 0 && (
              <Segmented
                variant="flat"
                aria-label={t("pf.state")}
                value={state ?? "all"}
                onValueChange={(v) => move({ state: v === "all" ? undefined : v }, { replace: true })}
                className="pq-st"
                options={(["all", ...states] as const).map((f) => ({
                  value: f,
                  label: (
                    <>
                      {f === "all" ? t("pf.all") : t(`pf.state.${f === "idle" ? "none" : f}`)}
                      <span className="mono">{countOf(protocol, f === "all" ? undefined : f)}</span>
                    </>
                  ),
                }))}
              />
            )}
            <div className="pq-br">
              <label className={cx("pv-q", q && "has")}>
                <G d={D.search} size={16} stroke={1.5} />
                <input
                  type="search"
                  data-find
                  aria-label={t("pf.search")}
                  placeholder={t("pf.search")}
                  value={q}
                  onChange={(e) => {
                    setQ(e.target.value);
                    move({ q: e.target.value.trim() || undefined }, { replace: true });
                  }}
                />
              </label>
              <Segmented
                variant="flat"
                aria-label={t("pf.view")}
                value={view}
                onValueChange={(v) => {
                  setOpen("");
                  move({ view: v === "where" ? "where" : undefined }, { replace: true });
                }}
                className="pv-seg"
                options={[
                  { value: "list", label: t("pf.view.list") },
                  { value: "where", label: t("pf.view.where") },
                ]}
              />
            </div>
          </div>
        </>
      )}

      {orderEdit || view === "list" ? (
        <section className={cx("card pq-tb", orderEdit && "ord border-accent-line ring-1 ring-accent-line")} aria-describedby={orderEdit?.titleId}>
          {orderEdit?.toolbar}
          <div className="pq-r pq-hd" aria-hidden>
            <span>{t("pf.col.profile")}</span>
            <span>{t("pf.col.nodes")}</span>
            <span title={t("pf.day")}>{t("pf.col.conns")}</span>
            <span>{t("pf.col.people")}</span>
            <span />
          </div>
          <div ref={orderEdit?.list} role="list" aria-label={t("profiles.title")}>
            {shown.map((p, index) => (
              <Row key={p.id} p={p} t={t} info={protoOf(p.protocol)} groups={groupsOf(p.id)} servers={servers} nodes={nodes} owner={owner} order={orderEdit} index={index} open={row === p.id} onToggle={() => setRow(row === p.id ? "" : p.id)} />
            ))}
          </div>
          {!orderOpen && shown.length === 0 && <NoFind t={t} onReset={reset} />}
        </section>
      ) : (
        <>
          {shown.length === 0 && (
            <section className="card pv-card-nf">
              <NoFind t={t} onReset={reset} />
            </section>
          )}
          <ProfilesMatrix profiles={shown} servers={servers} owner={owner} open={open} onOpen={setOpen} />
        </>
      )}
    </>,
  );
}

/** One protocol of the row over the table: its mark, its name and how many profiles it has. */
function Proto({ on, onClick, n, kind, children }: { on: boolean; onClick: () => void; n: number; kind?: Kind; children: ReactNode }) {
  return (
    <button type="button" aria-pressed={on} onClick={onClick}>
      {kind && <G d={PK[kind].d} size={16} stroke={1.75} className={cx("pv-t", kind)} />}
      <span>{children}</span>
      <span className="mono">{n}</span>
    </button>
  );
}

/** "Nothing fits these filters": what the list and the matrix say, and the way back. */
function NoFind({ t, onReset }: { t: Tx; onReset: () => void }) {
  return (
    <div className="pv-nf">
      <p>{t("pf.nf")}</p>
      <Button size="md" onClick={onReset}>
        {t("pf.nf.reset")}
      </Button>
    </div>
  );
}

/** The first state: no profile yet (the owner is offered the wizard, anyone else is told whose it is). */
function Empty({ t, owner }: { t: Tx; owner: boolean }) {
  const navigate = useNavigate();
  return (
    <section className="card pf-none">
      <span className="g" aria-hidden>
        <G d={D.stack} size={20} stroke={1.5} />
      </span>
      <b>{t("pf.empty.title")}</b>
      <span>{t("pf.empty.body")}</span>
      {owner ? (
        <Button variant="primary" size="lg" onClick={() => navigate({ to: "/profiles/new" } as never)}>
          <G d={D.plus} size={16} stroke={1.5} />
          {t("profiles.create")}
        </Button>
      ) : (
        <em className="pv-quiet">{t("pf.empty.owner")}</em>
      )}
    </section>
  );
}

/** The panel did not answer: what it says, and that nothing changed on the nodes. */
function LoadError({ t, onRetry }: { t: Tx; onRetry: () => void }) {
  return (
    <section className="card pf-none pv-qe" role="alert">
      <span className="g bad" aria-hidden>
        <G d={D.warn} size={20} stroke={1.5} />
      </span>
      <b>{t("pf.err.title")}</b>
      <span>{t("pf.err.body")}</span>
      <Button size="lg" onClick={onRetry}>
        {t("pf.err.retry")}
      </Button>
    </section>
  );
}

/** The load: the protocols, the bar and the table in grey, where they will stand. */
function Loading({ t, where }: { t: Tx; where: boolean }) {
  return (
    <>
      <i className="pf-sk" style={{ width: 640, maxWidth: "100%", height: 36, borderRadius: 10 }} aria-hidden />
      <div className="pq-bar" aria-hidden>
        <i className="pf-sk" style={{ width: 420, maxWidth: "100%", height: 34, borderRadius: 10 }} />
        <i className="pf-sk" style={{ width: 240, height: 34, borderRadius: 10 }} />
      </div>
      <RowsLoading mx={where} t={t} />
    </>
  );
}

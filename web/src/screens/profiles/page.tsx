import { Code } from "@connectrpc/connect";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate, useParams, useSearch } from "@tanstack/react-router";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { Menu, MenuItem, MenuLink } from "@/components/ui/menu";
import { Button, buttonClass } from "@/components/ui/button";
import { Tabs, type TabItem } from "@/components/ui/tabs";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import type { ProfileSummary } from "@/gen/mistgate/admin/v1/profile_pb";
import { cx } from "@/lib/cx";
import { useEffectsEnabled } from "@/lib/effects";
import { nodesQuery } from "@/lib/queries";
import { shownAs } from "@/lib/series";
import { meQuery } from "@/lib/session";
import { useIsOwner } from "@/lib/updates";
import { groupsQuery, isCode, protocolsQuery } from "@/screens/users/rpc";
import { useTx, type Tx } from "@/screens/users/t";
import { CopyBtn, G } from "@/screens/users/user-bits";
import { inboundErrorKind, inboundErrorText } from "@/lib/inbound-error";
import { lineOf, ProfileLine, versionRows } from "./engine";
import { PageDialogs } from "./page-dialogs";
import { useProfileForm, type FormSeed } from "./page-form";
import { PeopleTab } from "./page-people";
import { ServersTab } from "./page-servers";
import { SettingsTab } from "./page-settings";
import type { Dlg, PageData, TabCtx } from "./page-types";
import { certOfSettings, egressOf } from "./page-util";
import { D, Gl, kindOf, Mark } from "./pf-bits";
import { profileDetailQuery, useServers } from "./profiles-data";
import { serverRows, stateOf, type PState, type ServerRow } from "./profiles-model";
import { validateProfileSearch, type ProfileTab } from "./search";
import { useUnsaved } from "@/lib/unsaved";
import "./profiles.css";
import "./profile-page.css";

const Lnk = Link as unknown as (props: Record<string, unknown>) => ReactNode;
const PEOPLE = "M9 11a3.5 3.5 0 1 0 0-7 3.5 3.5 0 0 0 0 7zM3 20c0-3.3 2.7-5.5 6-5.5s6 2.2 6 5.5M16 4.5a3.5 3.5 0 0 1 0 6.5M17.5 14.8c2 .7 3.5 2.5 3.5 5.2";

/** What a scene fixes: the tab, the window and the state of the check's load (the app starts on the address). */
export type PageScene = { tab?: ProfileTab; dlg?: Dlg; stale?: boolean; gone?: boolean; seed?: FormSeed; saved?: boolean; /** The people whose keys the last save made stale. */ sent?: string[]; /** What the scene adds for a tab (its own demo state, named by the tab). */ variant?: string };

/**
 * /profiles/$id (the board's PnProfile): the saved profile on a page of three tabs, Settings, Servers on nodes and People. The page loads the
 * profile and the facts around it; while the form holds typed changes a version saved elsewhere waits behind "Reload" instead of replacing
 * what is on screen.
 */
export function ProfileEditorScreen() {
  const { id = "" } = useParams({ strict: false }) as { id?: string };
  const t = useTx();
  const qc = useQueryClient();
  const q = useQuery(profileDetailQuery(id));
  const protocols = useQuery(protocolsQuery);
  // The form starts from what the server holds and is redrawn when the saved version (or name) changes, but not under someone who is
  // typing: a version saved in another window waits behind "Reload" while the open form holds changes, and while a window or a server's
  // port is open on the page (`edits` counts them too), because the page is drawn anew with a new version.
  const [edits, setEdits] = useState(0);
  const [shown, setShown] = useState<{ key: string; data: PageData } | undefined>();
  // the id of the profile just deleted here (the palette goes to another one without remounting this)
  const [gone, setGone] = useState("");
  // the bar says "Saved" after a save; the page is drawn anew with the new version, so it is kept here
  const [saved, setSaved] = useState(false);
  // and so is whom to give new WireGuard files after that save, until the owner says it is done
  const [sent, setSent] = useState<{ id: string; names: string[] }>({ id: "", names: [] });
  const profile = q.data?.profile;
  const info = profile && protocols.data?.find((p) => p.id === profile.protocol);
  const live = q.data && profile && info ? { key: `${profile.id}:${profile.version}:${profile.name}`, data: { profile, info, inbounds: q.data.inbounds, initial: { name: profile.name, settingsJson: q.data.settingsJson }, awg: q.data } satisfies PageData } : undefined;
  if (live && (!shown || (shown.key !== live.key && (edits === 0 || shown.data.profile.id !== live.data.profile.id)))) setShown(live);
  const reload = () => {
    setEdits(0);
    if (live) setShown(live);
    void qc.invalidateQueries({ queryKey: ["profiles"] });
  };
  const retry = () => void q.refetch();

  if (gone && gone === id) return <Wrap><Gone t={t} wg={!!shown && shownAs(shown.data.profile) === "wg"} /></Wrap>;
  if (q.isPending || protocols.isPending) return <Wrap><Skeleton t={t} /></Wrap>;
  if (q.isError && isCode(q.error, Code.NotFound)) return <Wrap><NotFound t={t} /></Wrap>;
  // one answer that did not come does not take away the page, nor what is typed on it: the next one is seconds away
  if (q.isError && !q.data) return <Wrap><Failed t={t} onRetry={retry} /></Wrap>;
  if (protocols.isError && !protocols.data) return <Wrap><Failed t={t} onRetry={() => void protocols.refetch()} /></Wrap>;
  if (!info) return <Wrap><NotFound t={t} /></Wrap>;
  const on = shown ?? live!;
  // The form keeps the version it was opened on; what the servers do and what their nodes run is always the last answer, or a node that was
  // updated a minute ago would still read "older than on the others" under a half-typed form.
  const data = live && live.data.profile.id === on.data.profile.id ? { ...on.data, inbounds: live.data.inbounds, awg: live.data.awg, profile: withLive(on.data.profile, live.data.profile) } : on.data;
  return <ProfilePage key={on.key} data={data} behind={!!live && live.key !== on.key} onEdits={setEdits} saved={saved} onSaved={(v, names) => { setSaved(v); if (v) setEdits(0); if (names?.length) setSent({ id, names }); }} sent={sent.id === id ? sent.names : undefined} onSentDone={() => setSent({ id: "", names: [] })} onReload={reload} onGone={() => setGone(id)} />;
}

/** The saved profile the form stands on, with what changes by itself from the last answer: the versions, the nodes, the people, the warnings. */
const withLive = (shown: ProfileSummary, last: ProfileSummary): ProfileSummary => ({ ...shown, engines: last.engines, nodeCount: last.nodeCount, userCount: last.userCount, warnings: last.warnings });

/** The page's frame: the way back above whatever the page says. */
function Wrap({ children, fx }: { children: ReactNode; fx?: boolean }) {
  const t = useTx();
  const on = useEffectsEnabled();
  return (
    <div className={cx("pf pp-page", (fx ?? on) && "pf-fx")}>
      <Lnk className="nd-back" to="/profiles">
        <G d={D.back} size={16} stroke={1.5} />
        {t("pf.pg.back")}
      </Lnk>
      {children}
    </div>
  );
}

function Gone({ t, wg }: { t: Tx; wg: boolean }) {
  return (
    <section className="card up-gone" role="status">
      <span className="g" aria-hidden>
        <G d="M5 12.5l4.5 4.5L19 7.5" size={22} stroke={1.5} />
      </span>
      <b>{t("pf.pg.gone")}</b>
      <span>{t(wg ? "pf.pg.goneWg" : "pf.pg.goneBody")}</span>
      <Lnk className={buttonClass("secondary", "lg")} to="/profiles">
        {t("pf.pg.goneBack")}
      </Lnk>
    </section>
  );
}

function NotFound({ t }: { t: Tx }) {
  return (
    <section className="card pf-none pv-qe">
      <span className="g" aria-hidden>
        <G d={D.search} size={20} stroke={1.5} />
      </span>
      <b>{t("pf.pg.nf")}</b>
      <span>{t("pf.pg.nfBody")}</span>
      <Lnk className={buttonClass("secondary", "lg")} to="/profiles">
        {t("pf.pg.goneBack")}
      </Lnk>
    </section>
  );
}

function Failed({ t, onRetry }: { t: Tx; onRetry: () => void }) {
  return (
    <section className="card pf-none pv-qe" role="alert">
      <span className="g bad" aria-hidden>
        <G d={D.warn} size={20} stroke={1.5} />
      </span>
      <b>{t("pf.pg.err")}</b>
      <span>{t("pf.err.body")}</span>
      <Button size="lg" onClick={onRetry}>
        {t("pf.err.retry")}
      </Button>
    </section>
  );
}

/** After a save that made issued WireGuard keys stale (the board's .pp-sent): whose devices need the new file. It stays until the owner says it is done. */
function SentCard({ names, t, onDone }: { names: string[]; t: Tx; onDone: () => void }) {
  const list = names.join(", ");
  return (
    <section className="card pp-sent" role="status">
      <div className="pp-sh">
        <span className="pp-ic mint" aria-hidden>
          <G d={PEOPLE} size={15} stroke={1.5} />
        </span>
        <h3>{t("awg.wg.sentT")}</h3>
      </div>
      <p className="pp-rmk bad">
        <Gl k="bad" />
        <span>{t("awg.wg.sent", { names: list })}</span>
      </p>
      <div className="pp-sentf">
        <CopyBtn value={list} label={t("awg.wg.copyNames")} />
        <Button size="md" variant="primary" onClick={onDone}>
          {t("awg.wg.sentDone")}
        </Button>
      </div>
    </section>
  );
}

/** The load: the head, the tabs and two cards of grey bars, in the shape of the page. */
function Skeleton({ t }: { t: Tx }) {
  return (
    <div className="pp-skp" aria-busy="true" aria-label={t("pf.pg.loading")}>
      <div className="pp-skh">
        <i className="pf-sk sq l" />
        <span>
          <i className="pf-sk h" style={{ width: 260 }} />
          <i className="pf-sk s" style={{ width: 340 }} />
        </span>
        <i className="pf-sk" style={{ width: 168, height: 40 }} />
      </div>
      <div className="pp-skt">
        <i className="pf-sk" style={{ width: 84 }} />
        <i className="pf-sk" style={{ width: 132 }} />
        <i className="pf-sk" style={{ width: 52 }} />
      </div>
      <div className="pf-g pp-grid">
        <div className="col">
          <section className="card pp-skc">
            <i className="pf-sk" style={{ width: 140 }} />
            <i className="pf-sk b" />
            <i className="pf-sk b" />
            <i className="pf-sk b" />
          </section>
          <section className="card pp-skc">
            <i className="pf-sk" style={{ width: 196 }} />
            <i className="pf-sk b" />
            <i className="pf-sk b" />
          </section>
        </div>
        <aside className="col">
          <section className="card pp-skc">
            <i className="pf-sk" style={{ width: 150 }} />
            <i className="pf-sk b t" />
          </section>
        </aside>
      </div>
    </div>
  );
}

const stateWord = (s: { kind: PState; on: number; up: number }, t: Tx) =>
  s.kind === "part" ? t("pf.pst.part", { up: s.up, on: s.on }) : t(`pf.pst.${s.kind}` as "pf.pst.ok");

/** The verdict bar under the head: what keeps the profile from working, and the one button that puts it right (the board's .pp-vd2). */
function verdictOf(args: { st: ReturnType<typeof stateOf>; bad: ServerRow[]; owner: boolean; canGroups: boolean; t: Tx; processOf: (r: ServerRow) => string }) {
  const { st, bad, owner, canGroups, t } = args;
  if (bad.length > 0) {
    const r = bad[0]!;
    const text = inboundErrorText(t, r.inbound.lastError, { port: r.inbound.port, protocol: r.inbound.protocol, awgVersion: r.inbound.awgVersion, process: args.processOf(r) });
    const port = inboundErrorKind(r.inbound.lastError) === "port";
    return { tone: "bad", title: t("pf.pg.vd.bad", { node: r.nodeName }), line: text, more: bad.length > 1 ? t("pf.pg.vd.more", { n: bad.length - 1 }) : "", btn: owner ? (port ? t("pf.pg.vd.port", { node: r.nodeName }) : t("pf.pg.vd.fix")) : "", act: "edit" as const, row: r };
  }
  if (st.kind === "none") return { tone: "none", title: t("pf.pg.vd.none"), line: t("pf.pg.vd.noneBody"), more: "", btn: owner ? t("pf.pg.put") : "", act: "put" as const };
  if (st.kind === "nogr") return { tone: "part", title: t("pf.pg.vd.nogr"), line: t("pf.pg.vd.nogrBody"), more: "", btn: canGroups ? t("pf.pg.vd.addGroup") : "", act: "people" as const };
  if (st.kind === "off") return { tone: "none", title: t("pf.pg.vd.off"), line: t("pf.pg.vd.offBody"), more: "", btn: t("pf.pg.vd.toServers"), act: "servers" as const };
  return null;
}

/**
 * One profile on data it is given: the head (the protocol's mark, the name and its state, the words of the profile, the nodes and the
 * people, "Put on nodes" and the menu), the verdict, the three tabs. `scene` (the dev kit) fixes the tab and a window in the page's own
 * state, so a scene's address names them and a click on a tab does not leave the scene.
 */
export function ProfilePage({ data, behind, onEdits, saved = false, onSaved, sent, onSentDone, onReload, onGone, scene }: { data: PageData; behind?: boolean; onEdits?: (n: number) => void; saved?: boolean; onSaved?: (on: boolean, keyOwners?: string[]) => void; /** Whom to give new WireGuard files after a save. */ sent?: string[]; onSentDone?: () => void; onReload?: () => void; onGone?: () => void; scene?: PageScene }) {
  const t = useTx();
  const fx = useEffectsEnabled();
  const navigate = useNavigate();
  const search = validateProfileSearch(useSearch({ strict: false }) as Record<string, unknown>);
  const role = useQuery(meQuery).data?.admin?.role;
  const owner = useIsOwner();
  const canGroups = role === Role.OWNER || role === Role.HELPER;
  const { profile, info, inbounds } = data;
  const nodeList = useQuery(nodesQuery);
  const groupList = useQuery(groupsQuery);
  const checks = useServers([profile]);
  const [sceneTab, setSceneTab] = useState<ProfileTab>(scene?.tab ?? "settings");
  const tab: ProfileTab = scene ? sceneTab : (search.tab ?? "settings");
  const goTab = (next: ProfileTab) => (scene ? setSceneTab(next) : void navigate({ to: "/profiles/$id", params: { id: profile.id }, search: next === "settings" ? {} : { tab: next }, replace: true } as never));
  const [dlg, setDlg] = useState<Dlg>(scene?.dlg ?? (search.put ? "put" : ""));
  const closeDlg = () => {
    setDlg("");
    // the address asked for the window once: a reload or Back does not open it again
    if (search.put) goTab(tab);
  };
  const [edit, setEdit] = useState("");
  const [held, setHeld] = useState(false);
  const [stale, setStale] = useState(!!scene?.stale);
  const readOnly = !owner;
  const wg = shownAs(profile) === "wg";

  const form = useProfileForm(data, readOnly, () => setStale(true), (on, names) => onSaved?.(on, names), scene?.seed);
  useUnsaved(form.count > 0);
  const latest = useRef({ onEdits, onSaved });
  useEffect(() => {
    latest.current = { onEdits, onSaved };
  });
  const open = form.count + (dlg ? 1 : 0) + (held ? 1 : 0);
  useEffect(() => latest.current.onEdits?.(open), [open]);
  useEffect(() => {
    // typing after a save takes the "Saved" back
    if (form.count > 0) latest.current.onSaved?.(false);
  }, [form.count]);

  const servers = serverRows(inbounds, nodeList.data?.nodes ?? [], checks.cells(profile.id));
  const groups = groupList.data ?? [];
  const inGroups = groups.filter((g) => g.profileIds.includes(profile.id));
  const st = stateOf(servers, inGroups.length, servers.length);
  const bad = servers.filter((s) => s.kind === "bad");
  const kind = kindOf(shownAs(profile));
  const egress = egressOf(data.initial.settingsJson, form.fields.some((f) => f.id === "egress"));
  const cert = certOfSettings(info.id, form.base);
  const nodeCount = new Set(servers.map((s) => s.nodeId)).size;
  const canPut = owner && (nodeList.data?.nodes.length ?? 0) > nodeCount;

  const ctx: TabCtx = { data, wg, owner, canGroups, servers, groups, inGroups, cert, edits: form.count, egress, openDlg: setDlg, goTab, edit, onEdit: setEdit, onHold: setHeld, variant: scene?.variant ?? "" };
  const verdict = verdictOf({ st, bad, owner, canGroups, t, processOf: () => "" });
  const doVerdict = () => {
    if (!verdict) return;
    if (verdict.act === "edit") {
      setEdit(verdict.row!.inbound.id);
      goTab("servers");
    } else if (verdict.act === "put") setDlg("put");
    else goTab(verdict.act);
  };
  const nodeNames = new Map((nodeList.data?.nodes ?? []).map((n) => [n.id, n.name]));

  const qc = useQueryClient();
  const reload = onReload ?? (() => void qc.invalidateQueries({ queryKey: ["profiles"] }));
  // under the tabs, over whatever the tab says: a version saved elsewhere, and what a reader cannot do
  const lead = (
    <>
      {(stale || behind) && (
        <div className="pp-vd pp-vd2 part" role="alert">
          <span className="pp-vdi" aria-hidden>
            <Gl k="part" />
          </span>
          <span className="pp-vdt">
            <b>{t("pf.pg.stale")}</b>
            <em>{t("pf.pg.staleBody")}</em>
          </span>
          <Button size="md" onClick={reload}>
            {t("profiles.reload")}
          </Button>
        </div>
      )}
      {readOnly && <p className="pp-ro">{t("pf.pg.ro")}</p>}
    </>
  );
  const names = sent ?? scene?.sent ?? [];
  const sentCard = wg && names.length > 0 && <SentCard names={names} t={t} onDone={() => onSentDone?.()} />;
  const items: TabItem[] = [
    {
      value: "settings",
      label: (
        <>
          {t("pf.pg.tab.settings")}
          {form.count > 0 && <span className="pp-n dot">•</span>}
        </>
      ),
      content: (
        <>
          {lead}
          <SettingsTab ctx={ctx} form={form} readOnly={readOnly} saved={saved || !!scene?.saved} top={sentCard} />
        </>
      ),
    },
    {
      value: "servers",
      label: (
        <>
          {t("pf.pg.tab.servers")}
          {servers.length > 0 && <span className={cx("pp-n", bad.length > 0 ? "crit" : "mut")}>{bad.length > 0 ? bad.length : servers.length}</span>}
        </>
      ),
      content: (
        <>
          {lead}
          <ServersTab {...ctx} />
        </>
      ),
    },
    {
      value: "people",
      label: (
        <>
          {t("pf.pg.tab.people")}
          {profile.userCount > 0 && <span className="pp-n mut">{profile.userCount}</span>}
        </>
      ),
      content: (
        <>
          {lead}
          <PeopleTab {...ctx} top={sentCard} />
        </>
      ),
    },
  ];

  const twinWord = egress === "warp" ? t("pf.pg.twin.direct") : t("pf.pg.twin.warp");
  return (
    <Wrap fx={fx}>
      {scene?.gone ? <Gone t={t} wg={wg} /> : null}
      <header className="nd-h up-h pp-h">
        <Mark k={kind} className="pp-g" />
        <div className="nd-ht">
          <div className="nd-h1">
            <h1>{profile.name}</h1>
            <span className={cx("pv-pill pp-pill", st.kind)}>
              <Gl k={st.gl} />
              {stateWord(st, t)}
            </span>
            {info.experimental && (
              <span className="pv-pill part">
                <Gl k="part" />
                {t("pf.pg.exp")}
              </span>
            )}
          </div>
          <div className="nd-meta">
            {/* the versions are on the servers' tab, a line each: "different versions" leads there */}
            <ProfileLine line={lineOf(profile, info, t)} rows={versionRows(profile, (id) => nodeNames.get(id), t)} onMixed={() => goTab("servers")} t={t} />
            <span>
              {t.n("pf.row.nodesCount", nodeCount)} · {t.n("pf.sum.people", profile.userCount)}
            </span>
            {wg && data.awg && <span>{t.n("pf.d.keys", data.awg.awgKeys)}</span>}
          </div>
        </div>
        {owner && (
          <div className="nd-ha">
            {canPut && (
              <Button variant="primary" size="lg" onClick={() => setDlg("put")}>
                {t("pf.pg.put")}
              </Button>
            )}
            <Menu
              aria-label={t("pf.pg.more")}
              trigger={
                <Button size="lg" aria-label={t("pf.pg.more")} className="pp-more2">
                  <G d={D.dots} size={18} stroke={1.5} />
                </Button>
              }
            >
              {egress !== "" && (
                <MenuItem disabled={form.count > 0} title={form.count > 0 ? t("pf.pg.twin.dirty") : undefined} onClick={() => form.count === 0 && setDlg("twin")}>
                  {twinWord}
                </MenuItem>
              )}
              <MenuLink render={<Link to="/profiles" search={{ view: "where" }} />}>{t("pf.pg.showWhere")}</MenuLink>
              <MenuItem danger onClick={() => setDlg("del")}>
                {t("pf.pg.delete")}
              </MenuItem>
            </Menu>
          </div>
        )}
      </header>
      {verdict && (
        <div className={cx("pp-vd pp-vd2", verdict.tone)}>
          <span className="pp-vdi" aria-hidden>
            <Gl k={verdict.tone === "bad" ? "bad" : verdict.tone === "part" ? "part" : "none"} />
          </span>
          <span className="pp-vdt">
            <b>{verdict.title}</b>
            <em>{verdict.line}</em>
          </span>
          {verdict.more && (
            <button type="button" className="an-lk" onClick={() => goTab("servers")}>
              {verdict.more}
            </button>
          )}
          {verdict.btn && (
            <Button size="md" onClick={doVerdict}>
              {verdict.btn}
            </Button>
          )}
        </div>
      )}
      {wg && (
        <div className="wg-n wg-bar">
          <Mark k={kind} />
          <p>{t("awg.warn.wg_visible")}</p>
          {owner && (
            <Lnk className={buttonClass("secondary", "md")} to="/profiles/new" search={{ protocol: "awg" }}>
              {t("awg.swap.awg.do")}
            </Lnk>
          )}
        </div>
      )}
      <Tabs className="pp-tabs" aria-label={t("pf.pg.tabs")} items={items} value={tab} onValueChange={(v) => goTab(v as ProfileTab)} />
      <PageDialogs ctx={ctx} dlg={dlg} onClose={closeDlg} onGone={() => (onGone ? onGone() : undefined)} />
    </Wrap>
  );
}

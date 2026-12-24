import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useCallback, useRef, useState, type ReactNode } from "react";
import { CopyButton } from "@/components/copy-button";
import { buttonClass } from "@/components/ui/button";
import { Flag } from "@/components/ui/flag";
import { EmptyState } from "@/components/ui/notice";
import { Pending, QueryError } from "@/components/ui/query-error";
import { Switch } from "@/components/ui/switch";
import { NodeResolverMode, NodeResolverState } from "@/gen/mistgate/admin/v1/node_pb";
import { useT } from "@/i18n";
import { cx } from "@/lib/cx";
import { useEdition } from "@/lib/edition";
import { useFmt } from "@/lib/format";
import { ADDRESSES, answersNow, NODE_PRESET, queryShare, resolverDetail, resolverFleetQuery, resolverStateNow, resolverTone, resolverWhy, resolverWord, type ResolverFleet, type ResolverRow, type ResolverTone } from "@/lib/resolver";
import { useNow } from "@/lib/time";
import { useIsOwner } from "@/lib/updates";
import { Glyph, glyphs } from "@/screens/overview-parts";
import { dnsPresetsQuery } from "@/screens/subscriptions/queries";
import { Filled, infoPath, Names, PresetsLink, serverPath, shieldPath, StateMark, warnPath } from "./resolver-parts";
import { useResolverSwitch } from "./resolver-switch";
import "./resolver.css";

const repo = "https://github.com/Mistgate/mistgate-dns";
const S = NodeResolverState;

/**
 * DNS → Resolver: how the nodes' own resolver does, as a sentence, four numbers and a row for each node with its switch (the board's
 * PnRsRsv). The section shows the tab only where the panel collects this (useResolverTab).
 */
export function ResolverTab() {
  const t = useT();
  const q = useQuery(resolverFleetQuery);
  if (q.data) {
    if (q.data.nodes.length > 0) return <Fleet data={q.data} />;
    return (
      <section className="rsv-c">
        <EmptyState
          icon={<Glyph d={serverPath} size={20} stroke={1.5} />}
          title={t("nodes.emptyTitle")}
          action={
            <Link to="/nodes" className={buttonClass("secondary", "lg")}>
              {t("rsv.toNodes")}
            </Link>
          }
        >
          {t("rsv.empty")}
        </EmptyState>
      </section>
    );
  }
  if (q.isError) return <QueryError error={q.error} onRetry={() => void q.refetch()} />;
  return q.data === null ? null : <Pending />;
}

/** The order of the rows: what needs a look first, then the nodes it works on, then the ones it is off on. */
const byState = [S.DOWN, S.DEGRADED, S.FALLBACK, S.UNKNOWN, S.OK, S.UNSPECIFIED, S.OFF, S.AGENT_OLD];
const rank = (n: ResolverRow) => byState.indexOf(n.resolver?.state ?? S.UNSPECIFIED) * 2 + (n.resolver?.addressGiven ? 0 : 1);

function Fleet({ data }: { data: ResolverFleet }) {
  const t = useT();
  const owner = useIsOwner();
  const now = useNow();
  const dns = useQuery(dnsPresetsQuery).data;
  const presets = dns?.presets;
  const readiness = dns?.resolverReadiness;
  const nodePreset = presets?.find((p) => p.id === NODE_PRESET);
  const preset = !!nodePreset;
  // with the preset in use people move as soon as a node is switched on; one that may still carry an address leaves nothing to promise
  const inUse = (nodePreset?.userCount ?? 0) > 0;
  const given = data.nodes.some((n) => n.resolver?.addressGiven);
  const nobody = inUse ? t("rsv.inUse") : given ? t("rsv.nolog") : [t("rsv.nobody"), ...(preset ? [t("rsv.nobody.preset")] : [])].join(t("rsv.sep"));
  // the order the tab opened with: a row that jumps away after its switch was turned would put another node's switch under the pointer
  const [order] = useState(() => [...data.nodes].sort((a, b) => rank(a) - rank(b)).map((n) => n.nodeId));
  const place = (id: string) => (order.includes(id) ? order.indexOf(id) : order.length);
  const nodes = [...data.nodes].sort((a, b) => place(a.nodeId) - place(b.nodeId));
  const answer = answerOf(nodes);
  const { quiet } = answer;
  // "Learn more" on a node's page leads to the addresses, and their card is drawn only after the answers of the panel: too late for the
  // router's own scroll. Once: the card goes and comes back with the switches, and the page must not jump under the hand then
  const arrived = useRef(false);
  const arrive = useCallback((card: HTMLElement | null) => {
    if (!card || arrived.current || location.hash !== `#${ADDRESSES}`) return;
    arrived.current = true;
    card.scrollIntoView?.({ block: "center" });
  }, []);

  return (
    <div className="rsv-tab">
      <section className="rsv-c rsv-fleet" aria-labelledby="rsv-title">
        <Answer answer={answer} total={nodes.length} preset={preset} />
        {quiet ? <Reasons /> : <Numbers data={data} />}
        <div className="rsv-t" role="table" aria-label={t("rsv.table")}>
          <div className="rsv-r rsv-th" role="row">
            <span role="columnheader">{t("rsv.col.node")}</span>
            <span role="columnheader">{t("rsv.col.state")}</span>
            {/* with the resolver off everywhere there is nothing to count: the columns keep their place, without a name */}
            <span role="columnheader" className="rsv-q">
              {!quiet && t("rsv.qpm")}
            </span>
            <span role="columnheader" className="rsv-k">
              {!quiet && t("rsv.col.cache")}
            </span>
            <span role="columnheader" className="rsv-z">
              {!quiet && t("rsv.blocked")}
            </span>
            <span role="columnheader">{!quiet && t("rsv.col.ver")}</span>
            <span role="columnheader" className="rsv-a">
              {owner && t("rsv.col.on")}
            </span>
          </div>
          {nodes.map((n) => (
            <Row key={n.nodeId} n={n} owner={owner} now={now} />
          ))}
        </div>
        <p className="rsv-log">
          <Glyph d={quiet ? infoPath : shieldPath} size={16} stroke={1.5} />
          {/* until the presets are read nobody knows whom a switch moves */}
          <span>{quiet && presets ? nobody : t("rsv.nolog")}</span>
          {quiet && preset && <PresetsLink />}
        </p>
      </section>
      {!owner && <p className="rsv-ro">{t("rsv.ownerOnly")}</p>}
      {answer.on > 0 && readiness?.address && <Addresses shown={arrive} plain={readiness.address} block={readiness.blockAddress} nodes={nodes.filter((n) => answersNow(n.resolver, n.enabled)).map((n) => n.name)} />}
      {!quiet && preset && <WhoGets />}
      <p className="rsv-src">
        <span>{t("rsv.src")}</span>
        <a className="rsv-lk" href={repo} target="_blank" rel="noreferrer">
          {t("rsv.src.repo")}
        </a>
        {/* the repository has no releases page and no changelog file: its list of changes is the commits */}
        <a className="rsv-lk" href={`${repo}/commits`} target="_blank" rel="noreferrer">
          {t("rsv.src.log")}
        </a>
      </p>
    </div>
  );
}

/** What the rows say together: the names in each state that matters and whether there is anything to count at all. */
function answerOf(nodes: readonly ResolverRow[]) {
  const inState = (state: NodeResolverState) => nodes.filter((n) => resolverStateNow(n.resolver, n.enabled) === state);
  const named = (state: NodeResolverState) => inState(state).map((n) => n.name);
  const working = inState(S.OK);
  const down = named(S.DOWN);
  const awg = named(S.DEGRADED);
  const fallback = named(S.FALLBACK);
  const on = nodes.filter((n) => n.enabled).length;
  return {
    down,
    awg,
    fallback,
    unknown: named(S.UNKNOWN),
    old: named(S.AGENT_OLD),
    on,
    working: working.length,
    /** Every node it works on finds the names itself (not through the servers the owner gave the node). */
    alone: working.every((n) => n.resolver?.mode === NodeResolverMode.SELF),
    /** Nothing is on and nothing is wrong: the tab says what the resolver is for. */
    quiet: on === 0 && down.length + awg.length + fallback.length === 0,
  };
}

type NamesKey = "rsv.h.down" | "rsv.h.downMany" | "rsv.h.awg" | "rsv.h.fallback" | "rsv.h.unknown" | "rsv.s.fallback" | "rsv.s.fallbackMany" | "rsv.s.old" | "rsv.s.oldMany";

/** The answer in words. The worst goes to the title; under it what else is wrong, then on how many nodes it is on. */
function Answer({ answer: a, total, preset }: { answer: ReturnType<typeof answerOf>; total: number; preset: boolean }) {
  const t = useT();
  const say = (key: NamesKey, names: readonly string[], or?: boolean) => (
    <Filled say={(hole) => t(key, { names: hole })}>
      <Names names={names} or={or} />
    </Filled>
  );
  const awg = a.awg.length > 0 && say("rsv.h.awg", a.awg);
  const fallback = a.fallback.length > 0 && say(a.fallback.length > 1 ? "rsv.s.fallbackMany" : "rsv.s.fallback", a.fallback);
  const count = t.n("rsv.s.count", total, { on: a.on });

  let tone: ResolverTone = "off";
  let title: ReactNode;
  let under: ReactNode[];
  if (a.quiet) {
    title = t("rsv.h.off");
    under = [t("rsv.h.offSub")];
  } else if (a.down.length > 0) {
    tone = "bad";
    title = say(a.down.length > 1 ? "rsv.h.downMany" : "rsv.h.down", a.down);
    under = [awg, fallback, count];
  } else if (awg) {
    tone = "bad";
    title = awg;
    under = [fallback, count];
  } else if (fallback) {
    tone = "warn";
    title = say("rsv.h.fallback", a.fallback);
    under = [fallback, count];
  } else {
    const works = a.working > 0;
    const unknown = a.unknown.length > 0 && say("rsv.h.unknown", a.unknown);
    // who is still on the fallback servers matters only once somebody can get the resolver's address
    const old = preset && a.old.length > 0 && say(a.old.length > 1 ? "rsv.s.oldMany" : "rsv.s.old", a.old, true);
    tone = works ? "ok" : "off";
    title = works ? t.n("rsv.h.works", total, { on: a.working }) : unknown || count;
    under = works ? [unknown, old, a.alone && !unknown && !old && t("rsv.ex.self")] : [unknown && count, old];
  }
  const lines = under.filter(Boolean);
  return (
    <div className="rsv-h">
      <span className={cx("rsv-ic", tone)} aria-hidden>
        <Glyph d={tone === "ok" ? glyphs.check : tone === "off" ? serverPath : warnPath} size={20} stroke={1.5} />
      </span>
      <div>
        <h2 id="rsv-title">{title}</h2>
        {lines.length > 0 && (
          <p>
            {lines.map((line, i) => (
              <span key={i}>
                {i > 0 && t("rsv.sep")}
                {line}
              </span>
            ))}
          </p>
        )}
      </div>
    </div>
  );
}

function Reasons() {
  const t = useT();
  return (
    <ul className="rsv-why">
      {(["roots", "ads", "nolog"] as const).map((k) => (
        <li key={k}>
          <Glyph d={glyphs.check} size={14} stroke={1.5} />
          {t(`rsv.plus.${k}`)}
        </li>
      ))}
    </ul>
  );
}

/** The four numbers of the fleet: the rate now, the shares of the day, and which version the nodes run. */
function Numbers({ data }: { data: ResolverFleet }) {
  const t = useT();
  const fmt = useFmt();
  const sum = data.total;
  const queries = sum?.queries ?? 0;
  const on = data.nodes.filter((n) => n.enabled);
  const count = new Map<string, number>();
  for (const n of on) if (n.resolverVersion) count.set(n.resolverVersion, (count.get(n.resolverVersion) ?? 0) + 1);
  // several versions, or nodes that have not said theirs: the one most nodes run, and on how many of them
  const [version, have] = [...count].sort((a, b) => b[1] - a[1] || b[0].localeCompare(a[0], "en", { numeric: true }))[0] ?? ["—", 0];
  return (
    <dl className="rsv-n">
      <div>
        <dt>{t("rsv.qpm")}</dt>
        <dd className="v">{fmt.num(sum?.queriesPerMin ?? 0, 0)}</dd>
        <dd>{t("rsv.qpm.sub")}</dd>
      </div>
      <div>
        <dt>{t("rsv.cache")}</dt>
        <dd className="v">{queryShare(t, fmt, sum?.cacheHits ?? 0, queries)}</dd>
        <dd>{t("rsv.cache.sub")}</dd>
      </div>
      <div>
        <dt>{t("rsv.blocked")}</dt>
        <dd className="v">{queryShare(t, fmt, sum?.blocked ?? 0, queries)}</dd>
        <dd>{t("rsv.blocked.sub")}</dd>
      </div>
      <div>
        <dt>{t("rsv.ver")}</dt>
        <dd className="v">{version}</dd>
        <dd>{have === 0 ? t("rsv.st.unknown") : have === on.length ? t("rsv.ver.all") : t("rsv.ver.some", { on: have, n: on.length })}</dd>
      </div>
    </dl>
  );
}

function Row({ n, owner, now }: { n: ResolverRow; owner: boolean; now: number }) {
  const t = useT();
  const fmt = useFmt();
  const sw = useResolverSwitch({ id: n.nodeId, name: n.name, countryCode: n.countryCode, enabled: n.enabled });
  const state = resolverStateNow(n.resolver, sw.on);
  const r = n.resolver && { ...n.resolver, state };
  const tone = resolverTone(state);
  const detail = resolverDetail(t, fmt, r);
  const old = state === S.AGENT_OLD;
  const counted = state === S.OK || state === S.FALLBACK;
  const day = r?.day;
  const queries = day?.queries ?? 0;
  return (
    <div className={cx("rsv-r", tone, !counted && "say")} role="row" data-node={n.name}>
      <span role="rowheader" className="rsv-nm" title={n.name}>
        <Flag code={n.countryCode} size={14} className="h-3.5 w-5 rounded-[3px]" />
        <b className="rsv-m">{n.name}</b>
      </span>
      <span role="cell" className={cx("rsv-s", tone)}>
        <StateMark tone={tone} />
        <b>{resolverWord(t, state, sw.on)}</b>
        {detail && <em>{detail}</em>}
      </span>
      {counted ? (
        <>
          <span role="cell" className="rsv-q">
            <i>{t("rsv.lb.qpm")}</i>
            <span className="rsv-m">{fmt.num(day?.queriesPerMin ?? 0, 0)}</span>
          </span>
          <span role="cell" className="rsv-k">
            <i>{t("rsv.lb.cache")}</i>
            {queries > 0 && (
              <span className="bar" aria-hidden>
                <u style={{ width: `${(100 * (day?.cacheHits ?? 0)) / queries}%` }} />
              </span>
            )}
            <span className="rsv-m">{queryShare(t, fmt, day?.cacheHits ?? 0, queries)}</span>
          </span>
          <span role="cell" className="rsv-z">
            <i>{t("rsv.lb.blocked")}</i>
            <span className="rsv-m">{queryShare(t, fmt, day?.blocked ?? 0, queries)}</span>
          </span>
          <span role="cell" className="rsv-v">
            {n.resolverVersion && (
              <>
                <i>{t("rsv.lb.ver")}</i>
                <span className="rsv-m">{n.resolverVersion}</span>
              </>
            )}
          </span>
        </>
      ) : (
        <span role="cell" aria-colspan={4} className="rsv-x">
          {resolverWhy(t, fmt, r, { enabled: sw.on, country: n.countryCode, now })}
        </span>
      )}
      <span role="cell" className="rsv-a">
        {(tone === "bad" || tone === "warn") && (
          <Link to="/nodes/$id" params={{ id: n.nodeId }} search={{ tab: "doctor" }} className="rsv-lk">
            {t("rsv.doctor", { node: n.name })}
          </Link>
        )}
        {old && owner && (
          <Link to="/updates" className="rsv-lk">
            {t("rsv.update")}
          </Link>
        )}
        {/* an old agent cannot be told to start; one that already runs the resolver can still be told to stop */}
        {owner && <Switch checked={sw.on} onCheckedChange={sw.press} disabled={old && !sw.on} aria-label={t("rsv.sw", { node: n.name })} />}
        {sw.dialog}
      </span>
    </div>
  );
}

/** The resolver's addresses for a person who types the DNS server by hand, and where they answer at this moment (the board's PnRsAdr). */
function Addresses({ shown, plain, block, nodes }: { shown: (card: HTMLElement | null) => void; plain: string; block: string; nodes: readonly string[] }) {
  const t = useT();
  const edition = useEdition();
  const list = [["plain", plain] as const, ...(edition.off("node_blocking") ? [] : [["block", block] as const])];
  const none = nodes.length === 0;
  return (
    <section ref={shown} id={ADDRESSES} className="rsv-c" aria-labelledby="rsv-adr">
      <h3 id="rsv-adr" className="rsv-wh">
        {t("rsv.adr.title")}
      </h3>
      <p className="rsv-as">{t("rsv.adr.sub")}</p>
      <div className="rsv-al">
        {list.map(([k, address]) => (
          <div key={k} role="group" aria-labelledby={`rsv-adr-${k}`}>
            <span id={`rsv-adr-${k}`}>{t(`rsv.adr.${k}`)}</span>
            <bdi className="rsv-m">{address}</bdi>
            <CopyButton value={address} />
          </div>
        ))}
      </div>
      <p className="rsv-ah">{t("rsv.adr.how")}</p>
      <div className={cx("rsv-warn", none && "bad")}>
        <Glyph d={warnPath} size={16} stroke={1.5} />
        <div>
          <b>
            {none ? (
              t("rsv.adr.none")
            ) : (
              <Filled say={(hole) => t("rsv.adr.now", { nodes: hole })}>
                <Names names={nodes} />
              </Filled>
            )}
          </b>
          <span>{t(none ? "rsv.adr.noneText" : "rsv.adr.nowText")}</span>
        </div>
      </div>
    </section>
  );
}

function WhoGets() {
  const t = useT();
  return (
    <section className="rsv-c" aria-labelledby="rsv-who">
      <h3 id="rsv-who" className="rsv-wh">
        {t("rsv.who")}
      </h3>
      {(["link", "key", "none"] as const).map((k) => (
        <div className="rsv-w" key={k}>
          <b>{t(`rsv.who.${k}`)}</b>
          <span>{t(`rsv.who.${k}.apps`)}</span>
          <p>{t(`rsv.who.${k}.text`)}</p>
        </div>
      ))}
      <p className="rsv-ft">{t("rsv.who.ready")}</p>
    </section>
  );
}

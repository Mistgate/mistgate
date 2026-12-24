import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useRef, useState, type ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { Modal } from "@/components/ui/modal";
import { NodeResolverState as S } from "@/gen/mistgate/admin/v1/node_pb";
import { cx } from "@/lib/cx";
import { errorText } from "@/lib/errors";
import { resolverFleetQuery, resolverStateNow, resolverTone, resolverWord, type ResolverRow } from "@/lib/resolver";
import { Glyph } from "@/screens/overview-parts";
import { describePreset, presetName, providerName, shortAddress, type Catalog, type DnsData, type Preset } from "@/screens/subscriptions/model";
import { path } from "@/screens/subscriptions/parts";
import type { Key, Tx } from "@/screens/users/t";
import { Filled, infoPath, Names, serverPath, StateMark, warnPath } from "./resolver-parts";
import "./node-preset.css";

// The preset that hands out the node's own resolver (DnsPreset.node_resolver) on DNS → Presets: its card under the default, what its row says
// in place of the servers, and the question before it goes to everyone. Ready and switched on are two things: a node is ready when it can answer
// on the resolver's address, the owner's switch says whether it may be the reason to give that address out.

/** How many nodes there are, how many are ready and on; `nodes` only where the panel lists them. */
export type Readiness = { total: number; ready: number; on: number; nodes?: ResolverRow[] };

/** The preset and its nodes. The nodes are asked for only where there is such a preset; without their list the counts of ListDnsPresets stand in. */
export function useNodePreset(data: DnsData | undefined): { preset: Preset | undefined; ready: Readiness | undefined } {
  const preset = data?.presets.find((p) => p.nodeResolver);
  const nodes = useQuery({ ...resolverFleetQuery, enabled: !!preset }).data?.nodes;
  const c = data?.resolverReadiness;
  if (nodes) return { preset, ready: { total: nodes.length, ready: nodes.filter((n) => n.resolver?.ready).length, on: nodes.filter((n) => n.enabled).length, nodes } };
  return { preset, ready: c && { total: c.nodesTotal, ready: c.nodesReady, on: c.nodesOn } };
}

const stateOf = (n: ResolverRow) => resolverStateNow(n.resolver, n.enabled);
const isOld = (n: ResolverRow) => stateOf(n) === S.AGENT_OLD;
/** Switched off, with nothing else to say of it. */
const isIdle = (n: ResolverRow) => !n.enabled && (stateOf(n) === S.OFF || stateOf(n) === S.UNSPECIFIED);
/** Switched on, but no report says yet that it answers on the resolver's address (just switched on). */
const isWaiting = (n: ResolverRow) => n.enabled && !n.resolver?.ready && !isOld(n);
/** The names of the nodes that `is` picks. */
const pick = (nodes: readonly ResolverRow[], is: (n: ResolverRow) => boolean) => nodes.filter(is).map((n) => n.name);
/** A sentence about nodes, their names in mono. */
const about = (t: Tx, key: Key, names: readonly string[]) => (
  <Filled say={(hole) => t(key, { names: hole })}>
    <Names names={names} />
  </Filled>
);
const countOf = (t: Tx, r: Readiness) => t.n("np.count", r.total, { ready: r.ready });

/** The most nodes the card names; the rest are on the Resolver tab. Those that need a look come first. */
const CHIPS = 8;
const weight = { bad: 0, warn: 1, off: 2, ok: 2 } as const;

function NodeChip({ n, t, owner }: { n: ResolverRow; t: Tx; owner: boolean }) {
  const state = stateOf(n);
  const ready = !!n.resolver?.ready;
  const idle = isIdle(n);
  const word = ready && state === S.OK ? t("np.ready") : ready && idle ? t("np.readyOff") : resolverWord(t, state, n.enabled);
  const act = owner && (idle ? "np.turnOn" : state === S.AGENT_OLD ? "rsv.update" : null);
  const label = act ? t("common.labeled", { label: t(act), value: n.name }) : "";
  return (
    <li>
      <StateMark tone={resolverTone(state)} />
      <bdi className="rsv-m">{n.name}</bdi>
      <span>{word}</span>
      {act === "np.turnOn" && (
        <Link to="/dns" search={{ tab: "resolver" }} className="rsv-lk" aria-label={label}>
          {t(act)}
        </Link>
      )}
      {act === "rsv.update" && (
        <Link to="/updates" className="rsv-lk" aria-label={label}>
          {t(act)}
        </Link>
      )}
    </li>
  );
}

/** What stands between the nodes and the people, in sentences. */
function ReadyNote({ r, t }: { r: Readiness; t: Tx }) {
  if (r.total === 0) return <p className="np-note">{t("rsv.empty")}</p>;
  const nodes = r.nodes ?? [];
  const idle = pick(nodes, (n) => isIdle(n) && !n.resolver?.ready);
  const old = pick(nodes, isOld);
  const lines: ReactNode[] = r.on === 0 ? [t("np.s.none")] : [t("np.s.rule"), idle.length > 0 && about(t, "np.s.self", idle), old.length > 0 && about(t, "np.s.old", old)];
  return (
    <p className="np-note">
      {lines.filter(Boolean).map((line, i) => (
        <span key={i}>
          {i > 0 && t("rsv.sep")}
          {line}
        </span>
      ))}
    </p>
  );
}

/** The card under the default. Once the preset is everyone's there is nothing to offer: only the nodes stay. */
export function NodePresetCard({ preset, ready, isDef, t, owner, onAsk }: { preset: Preset; ready: Readiness | undefined; isDef: boolean; t: Tx; owner: boolean; onAsk?: (() => void) | undefined }) {
  if (isDef && !ready) return null;
  const nodes = [...(ready?.nodes ?? [])].sort((a, b) => weight[resolverTone(stateOf(a))] - weight[resolverTone(stateOf(b))]);
  const name = presetName(preset, t.lang);
  return (
    <section className="card np-card" aria-label={name} tabIndex={-1}>
      {!isDef && (
        <div className="np-h">
          <span className="pp-ic sky" aria-hidden="true">
            <Glyph d={serverPath} size={20} stroke={1.5} />
          </span>
          <div>
            <span>{t("np.new")}</span>
            <h2>{name}</h2>
            <p>{describePreset(preset.description, t.lang)}</p>
          </div>
          {onAsk && (
            <Button className="sb-btn" aria-haspopup="dialog" onClick={onAsk}>
              {t("sx.dns.mkDef")}
            </Button>
          )}
        </div>
      )}
      {ready && (
        <div className="np-r">
          {ready.total > 0 && (
            <div className="np-l">
              <span>{t("np.readiness")}</span>
              {nodes.length > 0 && (
                <ul>
                  {nodes.slice(0, CHIPS).map((n) => (
                    <NodeChip key={n.nodeId} n={n} t={t} owner={owner} />
                  ))}
                  {nodes.length > CHIPS && (
                    <li className="more">
                      <Link to="/dns" search={{ tab: "resolver" }} className="rsv-lk">
                        {t("np.more", { n: nodes.length - CHIPS })}
                      </Link>
                    </li>
                  )}
                </ul>
              )}
              <b>{countOf(t, ready)}</b>
            </div>
          )}
          <ReadyNote r={ready} t={t} />
        </div>
      )}
    </section>
  );
}

/** What a server of the preset is known by in its row: the address (of a catalog server, the first one). */
const addressOf = (s: Preset["servers"][number], catalog: Catalog) => (s.address ? shortAddress(s.kind, s.address) : (catalog.get(s.providerVariant)?.variant.ipv4[0] ?? s.providerVariant));

/** The address the preset hands out: the second one while its own switch "block ads" is on (dns.proto, DnsPreset.node_resolver). */
export const nodeAddress = (data: DnsData | undefined, blockAds: boolean): string => (blockAds ? data?.resolverReadiness?.blockAddress : data?.resolverReadiness?.address) ?? "";

/** The servers' column of its row: the node answers, how many are ready, and the preset's servers in reserve. */
export function NodeServers({ p, address, ready, catalog, t }: { p: Preset; address: string; ready: Readiness | undefined; catalog: Catalog; t: Tx }) {
  const spare = p.servers.map((s) => addressOf(s, catalog)).join(t("cn.sep"));
  return (
    <span className="dq-s np-s">
      <span className="np-a">
        <Glyph d={serverPath} size={14} stroke={1.5} />
        <span>
          <Filled say={(hole) => t("np.answers", { address: hole })}>
            <bdi className="mono">{address}</bdi>
          </Filled>
        </span>
      </span>
      {ready && ready.total > 0 && (
        <span className="np-c">
          {ready.total <= CHIPS && (
            <span className="np-pips" aria-hidden="true">
              {Array.from({ length: ready.total }, (_, i) => (
                <i key={i} className={i < ready.ready ? "on" : undefined} />
              ))}
            </span>
          )}
          {countOf(t, ready)}
        </span>
      )}
      {spare && (
        <span className="np-f">
          <Filled say={(hole) => t("np.spare", { list: hole })}>
            <bdi className="mono">{spare}</bdi>
          </Filled>
        </span>
      )}
    </span>
  );
}

function Warn({ bad, title, children }: { bad?: boolean; title: ReactNode; children: ReactNode }) {
  return (
    <div className={cx("rsv-warn", bad && "bad")}>
      <Glyph d={warnPath} size={16} stroke={1.5} />
      <div>
        <b>{title}</b>
        <span>{children}</span>
      </div>
    </div>
  );
}

const TabLink = ({ t }: { t: Tx }) => (
  <Link to="/dns" search={{ tab: "resolver" }} className="rsv-lk">
    {t("np.w.openTab")}
  </Link>
);

/** What the nodes will not give yet, the worst first. With the resolver on nowhere that is the whole story. */
function NodeWarnings({ r, t, owner }: { r: Readiness; t: Tx; owner: boolean }) {
  const { nodes } = r;
  if (r.on === 0)
    return (
      <Warn title={t("np.w.none")}>
        {t("np.w.noneText")}
        {nodes && nodes.length > 0 && (
          <>
            {t("rsv.sep")}
            <TabLink t={t} />
          </>
        )}
      </Warn>
    );
  if (!nodes)
    return r.ready < r.total || r.on < r.total ? (
      <Warn title={t("np.w.part", { ready: r.ready, n: r.total, on: r.on })}>{t("np.s.rule")}</Warn>
    ) : null;
  const down = pick(nodes, (n) => stateOf(n) === S.DOWN);
  const awg = pick(nodes, (n) => stateOf(n) === S.DEGRADED);
  const waiting = pick(nodes, isWaiting);
  const old = pick(nodes, isOld);
  const off = pick(nodes, (n) => !n.enabled && !isOld(n));
  return (
    <>
      {down.length > 0 && (
        <Warn bad title={about(t, down.length > 1 ? "rsv.h.downMany" : "rsv.h.down", down)}>
          {t("np.w.downText")}
        </Warn>
      )}
      {awg.length > 0 && (
        <Warn bad title={about(t, "rsv.h.awg", awg)}>
          {t("np.w.awgText")}
        </Warn>
      )}
      {waiting.length > 0 && <Warn title={about(t, "rsv.h.unknown", waiting)}>{t("np.s.rule")}</Warn>}
      {old.length > 0 && (
        <Warn title={about(t, "np.w.old", old)}>
          {t("np.w.oldText")}
          {owner && (
            <>
              {t("rsv.sep")}
              <Link to="/updates" className="rsv-lk">
                {t("rsv.update")}
              </Link>
            </>
          )}
        </Warn>
      )}
      {off.length > 0 && (
        <Warn title={about(t, "np.w.off", off)}>
          {t("np.w.offText")}
          {t("rsv.sep")}
          <TabLink t={t} />
        </Warn>
      )}
    </>
  );
}

/**
 * The question before the preset goes to everyone: what changes and what to know first. `was` is the preset everyone has now ("" for none).
 * `onConfirm` saves and closes the window; a refusal stays in it, and the same press can be tried again.
 */
export function NodePresetAsk({ preset, was, ready, catalog, t, owner, onClose, onConfirm }: { preset: Preset; was: string; ready: Readiness | undefined; catalog: Catalog; t: Tx; owner: boolean; onClose: () => void; onConfirm: () => Promise<void> }) {
  // the name the window opened with: the lists are read again before the save is over, and "was" would turn into the new one
  const [from] = useState(was || t("sx.dns.noDef"));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const sent = useRef(false); // a second press comes before the button is drawn disabled
  const list = new Intl.ListFormat(t.locale, { type: "conjunction" }).format([...new Set(preset.servers.map((s) => providerName(s, catalog)))]);
  async function go() {
    if (sent.current) return;
    sent.current = true;
    setBusy(true);
    setError("");
    try {
      await onConfirm();
    } catch (e) {
      sent.current = false;
      setBusy(false);
      setError(errorText(e, t));
    }
  }
  const rows = [
    ["np.w.who", "np.w.node"],
    ["np.w.mihomo", "np.w.mihomoNow"],
  ] as const;
  return (
    <Modal
      open
      onOpenChange={(o) => !o && !busy && onClose()}
      title={t("np.w.title", { name: presetName(preset, t.lang) })}
      closeLabel={t("common.close")}
      shot="node-preset"
      className="md:max-w-[560px]!"
      footer={
        <>
          {error ? (
            <span role="alert" className="me-auto basis-full text-[13px] leading-5 text-danger-text">
              {error}
            </span>
          ) : (
            <span className="flex-1 text-xs leading-5 text-balance text-muted max-[560px]:basis-full">{t("np.w.note")}</span>
          )}
          <Button size="lg" disabled={busy} onClick={onClose} className="max-[480px]:flex-1">
            {t("common.cancel")}
          </Button>
          <Button size="lg" variant="primary" disabled={busy} onClick={() => void go()} className="max-[480px]:flex-1">
            {t("sx.dns.mkDef")}
          </Button>
        </>
      }
    >
      <p className="text-sm leading-5 text-pretty text-sec">{t("np.w.text")}</p>
      <dl className="np-ch">
        {rows.map(([label, now]) => (
          <div key={label}>
            <dt>{t(label)}</dt>
            <dd>{from}</dd>
            <dd>
              <Glyph d={path.arrowR} size={14} stroke={1.5} />
              <b>{t(now, { list })}</b>
            </dd>
          </div>
        ))}
      </dl>
      <div className="np-ws">
        {ready && <NodeWarnings r={ready} t={t} owner={owner} />}
        <Warn title={t("np.w.keys")}>
          {t("np.w.keysText")}
          {(!ready || ready.ready < ready.total || ready.on < ready.total || ready.nodes?.some((n) => stateOf(n) === S.DEGRADED)) && (
            <>
              {t("rsv.sep")}
              {t("np.w.keysLater")}
            </>
          )}
        </Warn>
        <p>
          <Glyph d={infoPath} size={16} stroke={1.5} />
          <span>{t("np.w.singbox")}</span>
        </p>
      </div>
    </Modal>
  );
}

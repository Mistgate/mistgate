import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useState, type ReactNode } from "react";
import { Flag } from "@/components/ui/flag";
import { Pending, QueryError } from "@/components/ui/query-error";
import { useT } from "@/i18n";
import { cx } from "@/lib/cx";
import { useFmt } from "@/lib/format";
import { useNow } from "@/lib/time";
import { fleetChecksQuery, lastFinished, type FleetRow } from "@/lib/nodecheck";
import type { CheckSection } from "@/screens/node/tabs";
import "./checks.css";
import { verdictOf, type Dot } from "./model";
import { StateDot } from "./parts";

const chips = ["all", "country", "stale", "port"] as const;
type Chip = (typeof chips)[number];

const mismatch = (r: FleetRow) => r.geoAnswered > 0 && !!r.consensusCountry && !!r.declaredCountry && r.consensusCountry.toUpperCase() !== r.declaredCountry.toUpperCase();
const stale = (r: FleetRow) => r.states.some((s) => s.state === "stale");
// a node in the country has no verdict of its own: what is cut on its way out counts there
const portCut = (r: FleetRow) => r.tspuVerdict === "partial" || r.tspuVerdict === "bad" || (r.tspuAnswered === 0 && r.dpiCuts > 0);
const test: Record<Chip, (r: FleetRow) => boolean> = { all: () => true, country: mismatch, stale, port: portCut };

/** Nodes -> Checks: the table of nodes by checks (the board's fleet view). A cell opens the check on the node's page. */
export function FleetChecks() {
  const t = useT();
  const fmt = useFmt();
  const q = useQuery(fleetChecksQuery);
  const [chip, setChip] = useState<Chip>("all");
  const nowMs = useNow();
  if (q.isError && !q.data) return <QueryError error={q.error} onRetry={() => void q.refetch()} />;
  if (q.isPending) return <Pending />;
  const rows = q.data?.rows ?? [];
  const counts: Record<Chip, number> = { all: rows.length, country: rows.filter(mismatch).length, stale: rows.filter(stale).length, port: rows.filter(portCut).length };
  const shown = rows.filter(test[chip]);
  const labels: Record<Chip, string> = { all: t("ck.fl.all"), country: t("ck.fl.country"), stale: t("ck.fl.stale"), port: t("ck.fl.port") };
  return (
    <div className="ck-page">
      <div className="ck-fbar">
        <div className="ck-chips" role="group" aria-label={t("ck.fl.filter")}>
          {chips.map((c) => (
            <button key={c} type="button" aria-pressed={chip === c} onClick={() => setChip(c)}>
              {labels[c]}
              <span className="mono">{counts[c]}</span>
            </button>
          ))}
        </div>
      </div>
      <div className="ck-ft" role="table" aria-label={t("ck.fl.title")}>
        <div className="ck-tr hd" role="row">
          {(["node", "country", "services", "sites", "port", "dpi", "speed", "loss", "at"] as const).map((k) => (
            <span key={k} role="columnheader" className={k === "dpi" || k === "speed" ? "r" : undefined}>
              {t(`ck.fl.h.${k}`)}
            </span>
          ))}
        </div>
        {shown.length === 0 && (
          <div className="ck-tr" role="row" style={{ gridTemplateColumns: "1fr" }}>
            <span className="mu">{rows.length === 0 ? t("ck.fl.none") : t("ck.fl.noneHere")}</span>
          </div>
        )}
        {shown.map((r) => (
          <FleetLine key={r.nodeId} r={r} nowMs={nowMs} fmt={fmt} t={t} />
        ))}
      </div>
      <p className="ck-meta">{t("ck.fl.note")}</p>
    </div>
  );
}

type Tx = ReturnType<typeof useT>;

// the same rounding as the Speed section: no decimals from 100 up, one below
const rate = (fmt: ReturnType<typeof useFmt>, v: number) => fmt.num(v, v >= 100 ? 0 : 1);

function Cell({ r, to, children }: { r: FleetRow; to: CheckSection; children: ReactNode }) {
  return (
    <Link to="/nodes/$id" params={{ id: r.nodeId }} search={{ tab: "checks", ck: to }} className="ck-c2" role="cell">
      {children}
    </Link>
  );
}

function FleetLine({ r, nowMs, fmt, t }: { r: FleetRow; nowMs: number; fmt: ReturnType<typeof useFmt>; t: Tx }) {
  const bad = mismatch(r) || portCut(r) || stale(r);
  const none = <span className="ck-v mu">-</span>;
  const flagsBad = r.flags.filter((f) => f.good === "bad").length;
  const v = verdictOf(r.tspuVerdict);
  const at = lastFinished(r.states);
  const sitesRu = r.ruSitesAnswered > 0;
  const sitesGeo = r.geoSitesAnswered > 0;
  return (
    <div className={cx("ck-tr", bad && "on")} role="row">
      <Link to="/nodes/$id" params={{ id: r.nodeId }} search={{ tab: "checks" }} className="ck-nn" role="cell">
        <Flag code={r.declaredCountry} size={16} />
        <b>{r.nodeName}</b>
      </Link>
      <Cell r={r} to="country">
        {r.geoAnswered > 0 && r.consensusCountry ? (
          <>
            <span className={cx("ck-v", mismatch(r) && "warn")}>
              <Flag code={r.consensusCountry} size={14} />
              {fmt.country(r.consensusCountry)}
            </span>
            <small className={mismatch(r) ? "warn" : undefined}>{mismatch(r) ? t("ck.fl.declared", { country: fmt.country(r.declaredCountry) }) : t("ck.ts.votes", { votes: r.geoVotes, answered: r.geoAnswered })}</small>
          </>
        ) : r.geoAnswered > 0 ? (
          <span className="ck-v warn">{t("ck.tv.tie")}</span>
        ) : (
          <span className="ck-v mu">{t("ck.tv.none")}</span>
        )}
      </Cell>
      <Cell r={r} to="country">
        {r.flags.length === 0 ? none : <span className={cx("ck-v", flagsBad > 0 && "warn")}>{flagsBad > 0 ? t("ck.fl.flags", { n: flagsBad }) : t("ck.fl.flagsOk")}</span>}
      </Cell>
      <Cell r={r} to="sites">
        {sitesGeo || sitesRu ? (
          <>
            <span className="ck-v">{t("ck.fl.geo", { a: r.geoSitesAvailable, n: r.geoSitesAnswered })}</span>
            <small>{t("ck.fl.ru", { a: r.ruSitesAvailable, n: r.ruSitesAnswered })}</small>
          </>
        ) : (
          none
        )}
      </Cell>
      <Cell r={r} to="port">
        {r.tspuAnswered > 0 ? (
          <>
            <span className={cx("ck-v", v.tone)}>
              <StateDot kind={v.dot as Dot} />
              {t(v.tile)}
            </span>
            <small>{t("ck.ts.port", { open: r.tspuOpen, n: r.tspuAnswered })}</small>
          </>
        ) : (
          none
        )}
      </Cell>
      <Cell r={r} to="port">
        <span className={cx("ck-v r", r.dpiCuts > 0 && "crit")}>{r.tspuAnswered > 0 ? r.dpiCuts : "-"}</span>
      </Cell>
      <Cell r={r} to="speed">
        {r.speedAtUnix > 0 ? (
          <span className="ck-v r" title={`${t("ck.speed.up")} ${rate(fmt, r.speedUpMbitS)} ${t("unit.mbit")} · ${t("ck.speed.ping")} ${rate(fmt, r.speedPingMs)} ${t("hl.ms")}`}>
            <bdi dir="ltr">{rate(fmt, r.speedDownMbitS)}</bdi>
          </span>
        ) : (
          <span className="ck-v mu r">-</span>
        )}
      </Cell>
      <Cell r={r} to="loss">
        {r.worstLossGroup ? (
          <>
            <span className={cx("ck-v", r.worstLossPct >= 10 ? "crit" : r.worstLossPct > 0 ? "warn" : undefined)}>{fmt.num(r.worstLossPct)}%</span>
            <small>{t("ck.fl.lossTo", { to: t(`ck.to.${["ru", "neighbors", "europe", "world"].includes(r.worstLossGroup) ? r.worstLossGroup : "world"}` as "ck.to.world") })}</small>
          </>
        ) : (
          none
        )}
      </Cell>
      <Cell r={r} to="country">
        {at > 0 ? (
          <>
            <span className="ck-v se">{fmt.ago(at, nowMs)}</span>
            {stale(r) && <small className="warn">{t("ck.fl.stale1")}</small>}
          </>
        ) : (
          none
        )}
      </Cell>
    </div>
  );
}

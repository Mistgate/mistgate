import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useState, type CSSProperties } from "react";
import { Segmented } from "@/components/ui/segmented";
import { latencyQuery, latencyWindows, type LatencyGroup, type LatencyWindow } from "@/lib/nodecheck";
import { CheckCard, Ico, Note, Reading, paths, readOf } from "./parts";
import { groupIn, groupTo, isGroup, neverRun, scaleOf } from "./model";
import { Body, type Env } from "./sections";

const order = ["ru", "neighbors", "europe", "world"];

export function LatencySection({ env }: { env: Env }) {
  const { t } = env.c;
  const [hours, setHours] = useState<LatencyWindow>(24);
  const q = useQuery(latencyQuery(env.nodeId, env.c.family, hours));
  const read = readOf(q);
  const labels: Record<LatencyWindow, string> = { 1: t("ck.lat.h1"), 24: t("ck.lat.h24"), 168: t("ck.lat.d7") };
  return (
    <CheckCard
      label={t("ck.tile.loss")}
      title={t("ck.lat.title")}
      actions={
        <Segmented variant="inset" aria-label={t("ck.lat.window")} value={String(hours)} onValueChange={(v) => setHours(Number(v) as LatencyWindow)} options={latencyWindows.map((h) => ({ value: String(h), label: labels[h] }))} />
      }
      foot={t("ck.lat.foot")}
    >
      <Reading read={read}>
        {(l) => {
          const head = l?.head ?? neverRun("ping_map", env.c.family);
          const groups = [...(l?.groups ?? [])].sort((a, b) => order.indexOf(a.id) - order.indexOf(b.id));
          const lossy = groups.filter((g) => !g.noPoints && (g.lossyPoints > 0 || g.lossPct > 0)).sort((a, b) => b.lossPct - a.lossPct);
          const w = lossy[0];
          return (
            <Body env={env} head={head} hasData={groups.length > 0}>
              <div className="flex flex-col gap-5">
                {w && (
                  <Note tone="warn" icon={paths.warn} title={t("ck.lat.warn.t", { in: t(groupIn(w.id)) })} role="status">
                    {t("ck.lat.warn.s", { n: w.lossyPoints, m: w.points, name: w.worst?.name ?? "-", loss: env.c.fmt.num(w.worst?.lossPct ?? w.lossPct) })}
                  </Note>
                )}
                <Rows env={env} groups={groups} />
              </div>
            </Body>
          );
        }}
      </Reading>
    </CheckCard>
  );
}

function Rows({ env, groups }: { env: Env; groups: LatencyGroup[] }) {
  const { t, fmt } = env.c;
  const { max, ticks } = scaleOf(groups);
  const pct = (ms: number) => `${Math.min(100, (ms / max) * 100)}%`;
  return (
    <div className="ck-pm" role="table" aria-label={t("ck.lat.title")}>
      <div className="ck-pr hd" role="row">
        <span>{t("ck.lat.h.to")}</span>
        <span>{t("ck.lat.h.range")}</span>
        <span>{t("ck.lat.h.avg")}</span>
        <span>{t("ck.lat.h.loss")}</span>
        <span>{t("ck.lat.h.note")}</span>
      </div>
      {groups.map((g) => {
        const name = t(groupTo(isGroup(g.id) ? g.id : "world"));
        if (g.noPoints)
          return (
            <div className="ck-pr np" key={g.id} role="row">
              <div className="ck-pn">
                <b>{name}</b>
              </div>
              <div className="ck-pe">
                <span>{t("ck.lat.empty")}</span>
                <Link to="/reachability" search={{ tab: "sources" }} className="inline-flex items-center gap-1 text-fg hover:underline">
                  {t("ck.lat.add")}
                  <Ico d={paths.chev} className="rtl:rotate-180" />
                </Link>
              </div>
            </div>
          );
        const lossy = g.lossPct > 0 || g.lossyPoints > 0;
        return (
          <div className="ck-pr" key={g.id} role="row">
            <div className="ck-pn">
              <b>{name}</b>
              <span>{t.n("ck.lat.points", g.points)}</span>
            </div>
            <div className="ck-rg" role="img" aria-label={t("ck.lat.range", { min: g.rttMinMs, max: g.rttMaxMs })} style={{ "--a": pct(g.rttMinMs), "--w": `max(4px, ${pct(Math.max(0, g.rttMaxMs - g.rttMinMs))})`, "--m": pct(g.rttAvgMs) } as CSSProperties}>
              <i className="ln" />
              <i className="av" />
            </div>
            <div className="ck-pv">
              {t("ck.lat.ms", { n: g.rttAvgMs })}
              <small>
                {g.rttMinMs}-{g.rttMaxMs}
              </small>
            </div>
            <div className={`ck-pv ${lossy ? "warn" : ""}`}>
              {fmt.num(g.lossPct)}%
              <small>{lossy ? t("ck.lat.lossy", { n: g.lossyPoints, m: g.points }) : ""}</small>
            </div>
            <div className="ck-pw">{lossy ? t("ck.lat.worst", { name: g.worst?.name ?? "-" }) : t("ck.lat.fine")}</div>
          </div>
        );
      })}
      <div className="ck-pr ck-sc2" aria-hidden="true">
        <span />
        <div className="ck-scale">
          {ticks.map((x) => (
            <span key={x}>{x}</span>
          ))}
        </div>
      </div>
    </div>
  );
}

import { useQueries } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useState, type CSSProperties } from "react";
import { Button } from "@/components/ui/button";
import { Flag } from "@/components/ui/flag";
import { Pending } from "@/components/ui/query-error";
import { Segmented } from "@/components/ui/segmented";
import { StatusPill } from "@/components/ui/status";
import { useT } from "@/i18n";
import { countryIn } from "@/lib/health";
import { latencyQuery, matrixQuery, type Vantage } from "@/lib/nodecheck";
import { Legend, Strip } from "./port";
import { Ico, Note, StateDot, paths } from "./parts";
import { kindWord, portKey, REACH_COUNTRY, roleName, sourceWord, strip, udpLosses, verdictOf, type Cell, type Dot } from "./model";
import "./checks.css";

type NodeLite = { id: string; name: string; countryCode: string };
const udpKey = "udp";
const dotOf = (c: Cell | null): Dot => (c === null ? "off" : c === "" ? "ok" : c === "dpi" ? "crit" : c === "pu" ? "off" : c === "unc" ? "sky" : "warn");
const cellWord = { "": "ck.cell.open", dpi: "ck.cell.dpi", to: "ck.cell.to", ref: "ck.cell.ref", pu: "ck.cell.pu", unc: "ck.cell.unc" } as const;
const vkey = (v: Vantage) => `${v.source}|${v.asn}|${v.city}|${v.kind}`;

/** Reachability -> Sites: who in the country sees the nodes' ports, per node, and the networks where at least one node did not open. */
export function ReachPorts({ nodes }: { nodes: NodeLite[] }) {
  const t = useT();
  const [pick, setPick] = useState("");
  const [all, setAll] = useState(false);
  const mats = useQueries({ queries: nodes.map((n) => matrixQuery(n.id, 4)) });
  const key = pick;
  const ms = nodes.map((n, i) => ({ n, m: mats[i]?.data ?? null }));
  const udpOn = pick === udpKey;
  const lats = useQueries({ queries: nodes.map((n) => ({ ...latencyQuery(n.id, 4, 24), enabled: udpOn })) });

  if (mats.some((q) => q.isPending) && nodes.length > 0) return <Pending />;

  // the ports named by any node: TCP one by one, UDP as one
  const seen = new Map<string, string>();
  for (const { m } of ms)
    for (const p of m?.summary ?? []) {
      const k = p.proto === "udp" ? udpKey : portKey(p);
      const word = roleName(p.role);
      const had = seen.get(k);
      seen.set(k, p.proto === "udp" ? (had ? (had.split(", ").includes(word) ? had : `${had}, ${word}`) : word) : (had ?? word));
    }
  const options = [...seen].sort(([a], [b]) => (a === udpKey ? 1 : b === udpKey ? -1 : parseInt(a) - parseInt(b))).map(([k, role]) => ({ value: k, label: k === udpKey ? `UDP · ${role}` : `${k}${role ? ` · ${role}` : ""}` }));
  const cur = options.some((o) => o.value === key) ? key : options.some((o) => o.value === "443/tcp") ? "443/tcp" : (options[0]?.value ?? "");
  const isUdp = cur === udpKey;
  const country = REACH_COUNTRY;

  if (options.length === 0)
    return (
      <section className="rp-card">
        <div className="rp-h">
          <div>
            <h3>{t("ck.rp.title", { country: countryIn(t, country) })}</h3>
            <p>{t("ck.rp.empty")}</p>
          </div>
        </div>
      </section>
    );

  const port = { port: parseInt(cur), proto: "tcp" };
  const rows = ms.map(({ n, m }, i) => {
    const sum = m?.summary.find((p) => portKey(p) === cur);
    return { n, m, sum, cells: m && !isUdp ? strip(m.sites, port) : [], lat: lats[i]?.data ?? null };
  });
  const allCells = rows.flatMap((r) => r.cells);

  // the networks: every vantage of any node, with what each node saw
  const nets = new Map<string, { v: Vantage; per: (Cell | null)[] }>();
  rows.forEach((r, i) => {
    for (const x of r.cells) {
      const k = vkey(x.v);
      const e = nets.get(k) ?? { v: x.v, per: ms.map(() => null as Cell | null) };
      e.per[i] = x.cell;
      nets.set(k, e);
    }
  });
  const list = [...nets.values()];
  const failing = list.filter((e) => e.per.some((c) => c !== null && c !== ""));
  const shown = all ? list : failing;

  return (
    <>
      <section className="rp-card" aria-label={t("ck.rp.title", { country: countryIn(t, country) })}>
        <div className="rp-h">
          <div>
            <h3>{t("ck.rp.title", { country: countryIn(t, country) })}</h3>
            <p>{t("ck.rp.sub")}</p>
          </div>
          <Segmented variant="inset" aria-label={t("ck.port.pick")} value={cur} onValueChange={setPick} options={options} wrap className="max-w-full" />
        </div>
        {isUdp && (
          <Note tone="sky" title={t("ck.udp.t", { country: countryIn(t, country) })}>
            {t("ck.udp.s")}
          </Note>
        )}
        <div className="rp-mx" role="table" aria-label={t("ck.rp.title", { country: countryIn(t, country) })}>
          {rows.map(({ n, m, sum, cells, lat }) =>
            m?.outbound ? (
              <div className="rp-mr rp-ru" role="row" key={n.id}>
                <span className="rp-node">
                  <Flag code={n.countryCode} size={16} />
                  <b>{n.name}</b>
                </span>
                <span className="rp-rut">{t("ck.rp.ru", { name: n.name })}</span>
                <Link to="/nodes/$id" params={{ id: n.id }} search={{ tab: "checks", ck: "port" }} className="inline-flex items-center gap-1 text-fg hover:underline">
                  {t("ck.rp.ruGo", { name: n.name })}
                  <Ico d={paths.chev} className="rtl:rotate-180" />
                </Link>
              </div>
            ) : (
              <div className="rp-mr" role="row" key={n.id}>
                <span className="rp-node">
                  <Flag code={n.countryCode} size={16} />
                  <b>{n.name}</b>
                </span>
                {isUdp ? (
                  <span className="rp-rut">{udpLine(t, lat)}</span>
                ) : (
                  <Strip cells={cells} label={t("ck.port.strip", { port: cur })} />
                )}
                {isUdp ? <span /> : <span className="rp-n">{sum && sum.answered > 0 ? <>{sum.open}<small>{t("ck.rp.of", { n: sum.answered })}</small></> : "-"}</span>}
                <span className="rp-v">
                  {isUdp ? null : sum && sum.answered > 0 ? <StatusPill sm kind={verdictOf(sum.verdict).kind} label={t(verdictOf(sum.verdict).word, { pct: sum.pct })} /> : <StatusPill sm kind="off" label={t("ck.tv.none")} />}
                </span>
              </div>
            ),
          )}
        </div>
        {!isUdp && <Legend cells={allCells} />}
      </section>

      {!isUdp && (
        <section className="rp-card" aria-label={t("ck.rp.nets.title")}>
          <div className="rp-h">
            <div>
              <h3>{all ? t("ck.rp.nets.all", { n: list.length }) : t("ck.rp.nets.title")}</h3>
              <p>{t("ck.rp.nets.sub")}</p>
            </div>
          </div>
          <div className="ck-tb rp-tb" role="table" style={{ "--cols": rows.length } as CSSProperties}>
            <div className="ck-tr hd" role="row">
              <span>{t("ck.h.city")}</span>
              <span>{t("ck.h.net")}</span>
              <span>{t("ck.h.type")}</span>
              <span>{t("ck.h.from")}</span>
              {rows.map((r) => (
                <span key={r.n.id} className="r mono">
                  {r.n.name}
                </span>
              ))}
            </div>
            {shown.length === 0 && (
              <div className="ck-tr" role="row" style={{ gridTemplateColumns: "1fr" }}>
                <span className="mu">{t("ck.rp.nets.none")}</span>
              </div>
            )}
            {shown.map((e) => (
              <div className="ck-tr" role="row" key={vkey(e.v)}>
                <span>{e.v.city || e.v.region || "-"}</span>
                <span className="se">{e.v.org ? `${e.v.org}${e.v.asn ? ` · AS${e.v.asn}` : ""}` : e.v.asn ? `AS${e.v.asn}` : "-"}</span>
                <span className="se">{t(kindWord[e.v.kind] ?? kindWord.unknown!)}</span>
                <span className="se">{sourceWord(t, e.v.source)}</span>
                {e.per.map((c, i) => (
                  <span key={rows[i]!.n.id} className="r ck-v" style={{ justifySelf: "end" }} title={c === null ? t("ck.rp.notAsked") : t(cellWord[c])}>
                    <StateDot kind={dotOf(c)} />
                    <span className="sr-only">{c === null ? t("ck.rp.notAsked") : t(cellWord[c])}</span>
                  </span>
                ))}
              </div>
            ))}
          </div>
          {list.length > failing.length && (
            <div>
              <Button size="md" variant="ghost" onClick={() => setAll(!all)} aria-expanded={all}>
                {all ? t("ck.port.fold") : t("ck.port.all", { n: list.length })}
              </Button>
            </div>
          )}
          <p className="rp-foot">{t("ck.rp.foot")}</p>
        </section>
      )}
    </>
  );
}

function udpLine(t: ReturnType<typeof useT>, lat: Parameters<typeof udpLosses>[0]) {
  const l = udpLosses(lat);
  return l.length === 0 ? t("ck.rp.udp.none") : l.map((x) => t("ck.rp.udp.loss", { name: x.name, loss: x.loss })).join("; ");
}

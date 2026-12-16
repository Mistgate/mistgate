import { Link } from "@tanstack/react-router";
import { useState, type CSSProperties } from "react";
import { Button } from "@/components/ui/button";
import { Segmented } from "@/components/ui/segmented";
import { StatusPill } from "@/components/ui/status";
import { useT } from "@/i18n";
import { countryIn } from "@/lib/health";
import type { Latency, Matrix, Vantage } from "@/lib/nodecheck";
import { Ico, Note, StateDot, paths, CheckCard, Reading, type Read } from "./parts";
import { cellOf, countCells, kindWord, neverRun, portKey, roleName, sourceWord, strip, udpLosses, verdictOf, type Cell } from "./model";
import { Body, type Env } from "./sections";

const cellWord = { "": "ck.cell.open", dpi: "ck.cell.dpi", to: "ck.cell.to", ref: "ck.cell.ref", pu: "ck.cell.pu", unc: "ck.cell.unc" } as const;

/** A strip of the sites' cells for one port (the board's `.ck-cl`): one cell for a site, the colour is what it saw. */
export function Strip({ cells, label }: { cells: readonly { cell: Cell; v: Vantage }[]; label: string }) {
  const t = useT();
  return (
    <div className="ck-cl" role="img" aria-label={label} style={{ "--n": Math.max(1, cells.length) } as CSSProperties}>
      {cells.map((x, i) => (
        <i key={i} className={x.cell} title={`${x.v.city || x.v.org} · ${t(cellWord[x.cell])}`} />
      ))}
    </div>
  );
}

/** The key of the strip: only the colours that are there. */
export function Legend({ cells, extra }: { cells: readonly { cell: Cell }[]; extra?: string }) {
  const t = useT();
  const kinds: Cell[] = ["", "dpi", "to", "ref", "pu", "unc"];
  return (
    <div className="ck-lg">
      {kinds.map((k) => (k === "" || countCells(cells, k) > 0) && (
        <span key={k || "ok"}>
          <i className={k} />
          {t(cellWord[k])}
        </span>
      ))}
      {extra && <span className="ck-lgn">{extra}</span>}
    </div>
  );
}

const udpKey = "udp";

export function PortSection({ env, read, latency }: { env: Env; read: Read<Matrix | null>; latency: Read<Latency | null> }) {
  const t = useT();
  return (
    <CheckCard label={t("ck.tile.port", { country: countryIn(t, env.c.country) })} title={t("ck.port.title", { country: countryIn(t, env.c.country) })} foot={t("ck.port.foot")}>
      <Reading read={read}>{(m) => <PortBody env={env} m={m} latency={latency.data ?? null} />}</Reading>
    </CheckCard>
  );
}

function PortBody({ env, m, latency }: { env: Env; m: Matrix | null; latency: Latency | null }) {
  const { c } = env;
  const { t } = c;
  const [pick, setPick] = useState("");
  const head = m?.head ?? neverRun("tspu_reach", c.family);
  const summary = m?.summary ?? [];
  const tcp = summary.filter((p) => p.proto === "tcp");
  const udp = summary.filter((p) => p.proto === "udp");
  const keys = [...tcp.map(portKey), ...(udp.length > 0 ? [udpKey] : [])];
  const key = keys.includes(pick) ? pick : keys.includes("443/tcp") ? "443/tcp" : (keys[0] ?? "");
  const has = summary.length > 0 && (m?.sites.length ?? 0) > 0;
  const options = [
    ...tcp.map((p) => ({ value: portKey(p), label: <bdi dir="ltr">{`${portKey(p)}${p.role ? ` · ${roleName(p.role)}` : ""}`}</bdi> })),
    ...(udp.length > 0 ? [{ value: udpKey, label: <bdi dir="ltr">{`UDP · ${[...new Set(udp.map((p) => roleName(p.role)))].join(", ")}`}</bdi> }] : []),
  ];
  return (
    <Body env={env} head={head} hasData={has}>
      {options.length > 1 && <Segmented variant="inset" aria-label={t("ck.port.pick")} value={key} onValueChange={setPick} options={options} className="mb-5 max-w-full overflow-x-auto" wrap />}
      {key === udpKey ? <UdpView env={env} m={m!} latency={latency} /> : <TcpView env={env} m={m!} port={tcp.find((p) => portKey(p) === key) ?? tcp[0]!} />}
    </Body>
  );
}

function TcpView({ env, m, port }: { env: Env; m: Matrix; port: Matrix["summary"][number] }) {
  const { t, fmt } = env.c;
  const [all, setAll] = useState(false);
  const cells = strip(m.sites, port);
  const v = verdictOf(port.verdict);
  const unusable = countCells(cells, "pu");
  const kinds = { home: 0, mobile: 0, dc: 0 };
  for (const x of cells) if (x.cell === "" && x.v.kind in kinds) kinds[x.v.kind as keyof typeof kinds]++;
  const rows = all ? cells : cells.filter((x) => x.cell !== "");
  const list: [string, number][] = [
    [t("ck.port.l.dpi"), port.dpiCut],
    [t("ck.port.l.to"), port.timeout],
    [t("ck.port.l.ref"), port.refused],
    [t("ck.port.l.pu"), unusable],
  ];
  return (
    <div className="flex flex-col gap-5">
      <div className="ck-pv2">
        <div className="ck-pvm">
          <span className="ck-bv">{t("ck.port.of", { open: port.open, n: port.answered })}</span>
          <div>
            <StatusPill kind={v.kind} label={port.verdict === "ok" ? t(v.word, { pct: port.pct }) : t(v.word)} />
          </div>
        </div>
        <ul className="ck-pvl">
          {list
            .filter(([, n]) => n > 0)
            .map(([label, n]) => (
              <li key={label}>
                <StateDot kind={label === t("ck.port.l.dpi") ? "crit" : label === t("ck.port.l.pu") ? "off" : "warn"} />
                <span>
                  {label}: <b>{n}</b>
                </span>
              </li>
            ))}
          {list.every(([, n]) => n === 0) && (
            <li>
              <StateDot kind="ok" />
              <span>{t("ck.port.l.none")}</span>
            </li>
          )}
        </ul>
      </div>
      <div className="ck-cells">
        <Strip cells={cells} label={t("ck.port.strip", { port: portKey(port) })} />
        <Legend
          cells={cells}
          extra={port.confidence === "dc_only" ? t("ck.port.dcOnly") : t("ck.port.kinds", { home: kinds.home, mobile: kinds.mobile, dc: kinds.dc })}
        />
      </div>
      {port.verdict !== "unknown" && port.confidence === "conflict" && (
        <Note tone="warn" icon={paths.warn} title={t("ck.port.conflict.t")}>
          {t("ck.port.conflict.s")}
        </Note>
      )}
      <div className="ck-go">
        <span>{t("ck.port.go", { country: countryIn(t, env.c.country) })}</span>
        <Link to="/reachability" search={{ tab: "ports" }} className="inline-flex items-center gap-1 text-fg hover:underline">
          {t("ck.port.goBtn")}
          <Ico d={paths.chev} className="rtl:rotate-180" />
        </Link>
      </div>
      <div className="flex flex-col gap-3">
        <div className="ck-tb vant" role="table" aria-label={t("ck.port.sites")}>
          <div className="ck-tr hd" role="row">
            <span>{t("ck.h.city")}</span>
            <span>{t("ck.h.net")}</span>
            <span>{t("ck.h.type")}</span>
            <span>{t("ck.h.from")}</span>
            <span>{t("ck.h.state")}</span>
            <span className="r">{t("ck.h.rtt")}</span>
          </div>
          {rows.length === 0 && (
            <div className="ck-tr" role="row" style={{ gridTemplateColumns: "1fr" }}>
              <span className="mu">{t("ck.port.allOpen")}</span>
            </div>
          )}
          {rows.map((x, i) => {
            const p = x.v.ports.find((q) => q.port === port.port && q.proto === port.proto);
            return (
              <div className="ck-tr" key={i} role="row">
                <span>{x.v.city || x.v.region || "-"}</span>
                <span className="se">{x.v.org ? `${x.v.org}${x.v.asn ? ` · AS${x.v.asn}` : ""}` : x.v.asn ? `AS${x.v.asn}` : "-"}</span>
                <span className="se">{t(kindWord[x.v.kind] ?? kindWord.unknown!)}</span>
                <span className="se">{sourceWord(t, x.v.source)}</span>
                <span className={`ck-v ${x.cell === "dpi" ? "crit" : x.cell === "" ? "" : x.cell === "pu" ? "mu" : "warn"}`}>
                  <StateDot kind={x.cell === "dpi" ? "crit" : x.cell === "" ? "ok" : x.cell === "pu" ? "off" : x.cell === "unc" ? "sky" : "warn"} />
                  {t(cellWord[x.cell])}
                </span>
                <span className="r mono">{p?.rttMs ? fmt.num(p.rttMs) : "-"}</span>
              </div>
            );
          })}
        </div>
        {cells.some((x) => x.cell === "") && (
          <div>
            <Button size="md" variant="ghost" onClick={() => setAll(!all)} aria-expanded={all}>
              {all ? t("ck.port.fold") : t("ck.port.all", { n: cells.length })}
            </Button>
          </div>
        )}
      </div>
    </div>
  );
}

/** UDP: Globalping and the people's networks cannot be asked for it; what there is, is the fleet's own datagrams and the sites that say they can. */
function UdpView({ env, m, latency }: { env: Env; m: Matrix; latency: Latency | null }) {
  const { t } = env.c;
  const udpSites = m.sites.flatMap((v) => v.ports.filter((p) => p.proto === "udp" && cellOf(p.state) !== null));
  const loss = udpLosses(latency);
  const first = loss[0];
  return (
    <div className="flex flex-col gap-5">
      <Note tone="sky" title={t("ck.udp.t", { country: countryIn(t, env.c.country) })}>
        {t("ck.udp.s")}
      </Note>
      <div className="ck-big">
        <div>
          <span className={`ck-bv ${first ? (first.loss >= 10 ? "crit" : first.loss > 0 ? "warn" : "") : "mu"}`}>{first ? `${env.c.fmt.num(first.loss)}%` : "-"}</span>
          <span className="ck-bl">{first ? t("ck.udp.loss", { name: first.name }) : t("ck.udp.lossNone")}</span>
          <span className="ck-bs">{first ? t("ck.udp.lossSub") : t("ck.udp.lossNoneSub")}</span>
        </div>
        <div>
          <span className={`ck-bv ${udpSites.length === 0 ? "mu" : ""}`}>{udpSites.length}</span>
          <span className="ck-bl">{t("ck.udp.sites")}</span>
          <span className="ck-bs">{t("ck.udp.sitesSub")}</span>
        </div>
        <div>
          <span className={`ck-bv ${udpSites.length === 0 ? "mu" : ""}`}>{udpSites.filter((p) => p.state === "open").length}</span>
          <span className="ck-bl">{t("ck.udp.open")}</span>
          <span className="ck-bs">{t("ck.udp.ownSub")}</span>
        </div>
      </div>
    </div>
  );
}

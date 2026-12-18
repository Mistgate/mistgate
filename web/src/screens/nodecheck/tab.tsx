import { useQuery } from "@tanstack/react-query";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { useEffect, useRef, useState } from "react";
import { Flag } from "@/components/ui/flag";
import { Segmented } from "@/components/ui/segmented";
import { useToast } from "@/components/ui/toast";
import { Pending } from "@/components/ui/query-error";
import type { GetNodeResponse } from "@/gen/mistgate/admin/v1/node_pb";
import { useT } from "@/i18n";
import type { MessageKey } from "@/i18n/en";
import { errorText } from "@/lib/errors";
import { useFmt } from "@/lib/format";
import { agentLinked } from "@/lib/node-status";
import { ipRegionQuery, lastFinished, latencyQuery, matrixQuery, nodeSpeedQuery, siteAccessQuery, useRunCheck, type Family, type RunnableCheck } from "@/lib/nodecheck";
import type { Plain } from "@/lib/plain";
import { useNow } from "@/lib/time";
import { useIsOwner } from "@/lib/updates";
import type { NodeSearch } from "@/screens/node/tabs";
import { cx } from "@/lib/cx";
import "./checks.css";
import { LatencySection } from "./latency";
import { answerOf, firstSection, REACH_COUNTRY, tilesOf, type Ctx, type Reads, type Tile } from "./model";
import { Disc, StateDot, paths, readOf } from "./parts";
import { PortSection } from "./port";
import { RussiaSection } from "./russia";
import { CountrySection } from "./country";
import { SitesSection } from "./sites";
import type { Env } from "./sections";
import { SpeedSection } from "./speed";

const runErrors: Record<string, MessageKey> = {
  busy: "ck.err.busy",
  node_offline: "ck.err.offline",
  agent_too_old: "ck.err.agent",
  unsupported_check: "ck.err.unsupported",
  sources_off: "ck.err.off",
  no_target: "ck.err.notarget",
  target_offline: "ck.err.targetoff",
};

/** The family of the read the page shows: IPv4 unless the address says `ip=6`. */
export const familyOf = (s: { ip?: unknown }): Family => (String(s.ip) === "6" ? 6 : 4);

/** The numbers the node page's tab badge counts: the remarks of the answer, from the same reads as the tab. */
export function useChecksCtx(node: NonNullable<Plain<GetNodeResponse>["node"]>, family: Family): Ctx {
  const t = useT();
  const fmt = useFmt();
  const now = useNow();
  return {
    t,
    fmt,
    nowS: Math.floor(now / 1000),
    family,
    country: REACH_COUNTRY,
    declared: node.countryCode,
    name: node.name,
    agentVersion: node.agentVersion,
    linked: agentLinked(node.status),
    noIpv6: node.ipv6?.unavailableReason === "no_ipv6",
  };
}

/** The reads of the tab, and what they say: the tiles and the answer. The tab and its badge use the same queries (one request each). */
export function useChecks(node: NonNullable<Plain<GetNodeResponse>["node"]>, family: Family) {
  const c = useChecksCtx(node, family);
  const ip = useQuery(ipRegionQuery(node.id));
  const sites = useQuery(siteAccessQuery(node.id));
  const matrix = useQuery(matrixQuery(node.id, family));
  const latency = useQuery(latencyQuery(node.id, family, 24));
  const speed = useQuery(nodeSpeedQuery(node.id));
  const reads: Reads = { ip: ip.data, sites: sites.data, matrix: matrix.data, latency: latency.data, speed: speed.data };
  const tiles = tilesOf(c, reads);
  const answer = answerOf(c, reads, tiles);
  return { c, ip, sites, matrix, latency, speed, tiles, answer };
}

/** The badge of the Checks tab on the node page: how many remarks the five checks have (IPv4, the family the tab opens on). */
export function useChecksBadge(node: NonNullable<Plain<GetNodeResponse>["node"]>, enabled: boolean): number {
  const c = useChecksCtx(node, 4);
  const q = { enabled };
  const ip = useQuery({ ...ipRegionQuery(node.id), ...q });
  const sites = useQuery({ ...siteAccessQuery(node.id), ...q });
  const matrix = useQuery({ ...matrixQuery(node.id, 4), ...q });
  const latency = useQuery({ ...latencyQuery(node.id, 4, 24), ...q });
  const reads: Reads = { ip: ip.data, sites: sites.data, matrix: matrix.data, latency: latency.data };
  return enabled ? answerOf(c, reads, tilesOf(c, reads)).items.length : 0;
}

/** The Checks tab of a node: what it looks like from outside, as a sentence, five tiles and the open question (the board's PnChk). */
export function ChecksTab({ data }: { data: Plain<GetNodeResponse> }) {
  const node = data.node!;
  const t = useT();
  const toast = useToast();
  const navigate = useNavigate();
  const search = useSearch({ strict: false }) as NodeSearch;
  const owner = useIsOwner();
  const family = familyOf(search);
  const { c, ip, sites, matrix, latency, speed, tiles, answer } = useChecks(node, family);
  const section = search.ck ?? firstSection(tiles);
  const go = (next: { ck?: NodeSearch["ck"]; ip?: "6" }) => void navigate({ to: "/nodes/$id", params: { id: node.id }, search: { tab: "checks", ...next }, replace: true });

  const run = useRunCheck(node.id);
  const [running, setRunning] = useState<RunnableCheck | null>(null);
  const [retryS, setRetryS] = useState<Partial<Record<RunnableCheck, number>>>({});
  const timers = useRef<number[]>([]);
  useEffect(() => () => timers.current.forEach(clearTimeout), []);
  const onRun = (check: RunnableCheck) => {
    setRunning(check);
    run.mutate(check, {
      onSuccess: (r) => {
        if (r.error === "too_soon") {
          setRetryS((p) => ({ ...p, [check]: r.retryAfterS }));
          timers.current.push(window.setTimeout(() => setRetryS((p) => ({ ...p, [check]: 0 })), Math.max(1, r.retryAfterS) * 1000));
        } else if (r.error) toast.error(t(runErrors[r.error] ?? "ck.err.unsupported"));
        else toast(t("ck.run.started"));
      },
      onError: (e) => toast.error(errorText(e, t)),
      onSettled: () => setRunning(null),
    });
  };

  const env: Env = { c, nodeId: node.id, owner, run: onRun, running, retryS };

  const finished = lastFinished([ip.data?.results[0]?.head, matrix.data?.head, latency.data?.head]);
  const pending = ip.isPending && sites.isPending && matrix.isPending && latency.isPending;
  if (pending) return <Pending />;

  return (
    <div className="ck-page">
      <div className="ck-top">
        <span className="ck-tt">
          {t("ck.top.auto")}
          {finished > 0 && ` ${t("ck.top.last", { ago: c.fmt.ago(finished, c.nowS * 1000) })}`}
        </span>
        <Segmented
          variant="inset"
          aria-label={t("ck.family")}
          value={String(family)}
          onValueChange={(v) => go({ ck: search.ck, ...(v === "6" ? { ip: "6" as const } : {}) })}
          options={[
            { value: "4", label: "IPv4" },
            { value: "6", label: "IPv6" },
          ]}
        />
      </div>

      <section className="ck-ans" aria-label={answer.title}>
        <div className="ck-ah">
          <h3>
            <Disc kind={answer.items.length === 0 ? "ok" : answer.items.some((i) => i.tone === "crit") ? "crit" : "bad"} mark={answer.items.length === 0 ? "ok" : "bad"} />
            {answer.title}
          </h3>
          <span>{answer.sub}</span>
        </div>
        {answer.items.map((i) => (
          <button key={i.id} type="button" className="ck-ai" onClick={() => go({ ck: i.section, ...(family === 6 ? { ip: "6" as const } : {}) })}>
            <Disc kind={i.tone} mark={i.tone === "crit" ? "no" : "bad"} />
            <span className="ck-ait">
              <b>{i.title}</b>
              <span>{i.sub}</span>
            </span>
            <span className="ck-aig">
              {i.go}
              <svg viewBox="0 0 24 24" aria-hidden="true" className="rtl:rotate-180">
                <path d={paths.chev} />
              </svg>
            </span>
          </button>
        ))}
        {answer.ok && (
          <div className="ck-aok">
            <Disc kind="ok" mark="ok" />
            <span>{answer.ok}</span>
          </div>
        )}
      </section>

      <div className="ck-sum" role="group" aria-label={t("ck.tiles")}>
        {tiles.map((x) => (
          <TileButton key={x.id} tile={x} on={x.id === section} onPick={() => go({ ck: x.id, ...(family === 6 ? { ip: "6" as const } : {}) })} />
        ))}
      </div>

      {section === "country" && <CountrySection env={env} read={readOf(ip)} />}
      {section === "sites" && <SitesSection env={env} read={readOf(sites)} />}
      {section === "port" && (matrix.data?.outbound ? <RussiaSection env={env} read={readOf(matrix)} /> : <PortSection env={env} read={readOf(matrix)} latency={readOf(latency)} />)}
      {section === "speed" && <SpeedSection env={env} read={readOf(speed)} />}
      {section === "loss" && <LatencySection env={env} />}
    </div>
  );
}

function TileButton({ tile, on, onPick }: { tile: Tile; on: boolean; onPick: () => void }) {
  return (
    <button type="button" className={cx("ck-tl", tile.tone)} aria-pressed={on} onClick={onPick}>
      <span className="ck-tlh">{tile.label}</span>
      <span className="ck-tlv">
        {tile.flag ? <Flag code={tile.flag} size={16} className="ck-fl" /> : <StateDot kind={tile.dot} />}
        {tile.word}
      </span>
      <span className={cx("ck-tls", tile.subTone)}>{tile.sub}</span>
    </button>
  );
}

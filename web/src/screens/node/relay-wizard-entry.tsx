import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useEffect, useId, useRef, useState, type CSSProperties, type ReactNode } from "react";
import { originOf, playWave } from "@/components/fx/wave";
import { Button, buttonClass } from "@/components/ui/button";
import { Flag } from "@/components/ui/flag";
import { Modal } from "@/components/ui/modal";
import { useToast } from "@/components/ui/toast";
import { NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import type { GetNodeResponse } from "@/gen/mistgate/admin/v1/node_pb";
import { useT, type T } from "@/i18n";
import { cx } from "@/lib/cx";
import { useEffectsEnabled } from "@/lib/effects";
import { useFmt } from "@/lib/format";
import { checksQuery, countryColumn } from "@/lib/health";
import type { Plain } from "@/lib/plain";
import { nodesQuery } from "@/lib/queries";
import { candidatesQuery, isCut, relaysQuery, viaLabel } from "@/lib/relay";
import { shownAs } from "@/lib/series";
import { hintOf, type WayId } from "@/lib/ways";
import { settingsQuery } from "@/screens/subscriptions/queries";
import { batchKey, batchOf, batchStats, dismissBatch, isWatched, partJob, reachesPeople, retryItem, startBatch, stopBatch, useBatch, watch, type Batch, type BatchPart } from "./relay-job";
import type { Entry } from "./relay-run";
import { Cb, info, portOf, serverRows, tick, type Row } from "./relay-servers";
import { waysDemo } from "./ways-demo";
import "./relay-wizard.css";
import "./relay-wizard-entry.css";

// "Carry more nodes through {entry}" (the board's PnEz, issue #47): the wizard of an entry's page. Three steps in one window: Nodes (the exits people may
// reach through this entry, several at once, with what is known of each), What people get (their servers that go, a port that is taken by another chosen
// server, who gets what), Done (the queue of exits, server by server). The run is not the window's: it is a queue in relay-job.ts (`startBatch`), the exits
// one after another, so the window may be closed over it; the strip over the ways (relay-strip.tsx) shows how far it is, and the end is a toast.
// `?add=from:<entry>` opens at the nodes, or at the run when there is one. The exit's own wizard is relay-wizard.tsx; the rows of servers are shared (relay-servers.tsx).

type Data = Plain<GetNodeResponse>;
type Step = 1 | 2 | 3;

/** What a scene of the dev kit starts the wizard from; the real page never gets one. */
export type EntryDemo = { /** The node whose page it is for. */ node: string; step?: Step; /** The nodes ticked. */ picks?: string[]; /** The read hangs or fails, whatever the data. */ state?: "load" | "err" };

export function RelayWizardEntry({ data, start: asked, onClose }: { data: Data; start?: string; onClose: (way?: WayId) => void }) {
  // a scene of the dev kit is for one node: a page of another (an earlier scene's, still on screen) is not asked to open it
  const demo = waysDemo.current?.entry?.node === data.node?.id ? waysDemo.current?.entry : undefined;
  // `?add=from:<id>` opens it on the page of that node only; another node's page (the address was not changed with it) gets none, and its own state
  const mine = !!data.node && asked !== undefined && String(asked) === `from:${data.node.id}`;
  if (!mine && !demo) return null;
  return <Body key={data.node?.id} data={data} demo={demo} onClose={onClose} />;
}

type Reach = "ok" | "bridge" | "part" | "bad" | "none";
type Pick = {
  node: { id: string; name: string; countryCode: string; location?: string; hasMetrics?: boolean; cpuPct?: number };
  rows: Row[];
  bridge: boolean;
  /** Servers on already, and all of them. */
  k: number;
  m: number;
  /** There is nothing of it left to add now (every server is on, not supported or not allowed). */
  full: boolean;
  /** Every server it can have is on already. */
  all: boolean;
  cut: boolean;
  reach: Reach;
  hint: { text: string; tone: "mut" | "warn" } | null;
};

const reachGlyph: Record<Reach, string> = { ok: "ok", bridge: "part", part: "part", bad: "bad", none: "" };

/** The batch's end in words: what the window's last step and the toast say. */
function endOf(t: T, b: Batch): { text: string; sub: string; part: boolean; failed: string[]; skipped: string[] } {
  const { exitsOn } = batchStats(b);
  // a node that did not start (it had a run of its own going) is not counted among the ones that went, and is named
  const skipped = b.parts.filter((p) => b.skipped.includes(p.exit.id)).map((p) => p.exit.name);
  const n = b.parts.length - skipped.length || b.parts.length;
  const failed = b.parts.filter((_, i) => (partJob(b, i)?.on ?? 0) === 0 && partJob(b, i)).map((p) => p.exit.name);
  if (b.state === "stopped") return { text: t.n("wy.ez.res.part", n, { entry: b.entry.name, k: exitsOn }), sub: t("wy.ez.res.stopS"), part: true, failed, skipped };
  if (exitsOn === n && skipped.length === 0) return { text: t.n("wy.ez.res.ok", exitsOn, { entry: b.entry.name }), sub: b.parts.some((_, i) => reachesPeople(partJob(b, i))) ? t("wy.ez.res.okS") : "", part: false, failed, skipped };
  return { text: t.n("wy.ez.res.part", n, { entry: b.entry.name, k: exitsOn }), sub: t("wy.ez.res.partS"), part: true, failed, skipped };
}

function Body({ data, demo, onClose }: { data: Data; demo?: EntryDemo; onClose: (way?: WayId) => void }) {
  const t = useT();
  const fmt = useFmt();
  const toast = useToast();
  const qc = useQueryClient();
  const fx = useEffectsEnabled();
  const node = data.node!;
  const entry: Entry = { id: node.id, name: node.name, cc: node.countryCode };
  const batch = useBatch(entry.id);
  const hours = useQuery(settingsQuery).data?.settings.updateIntervalHours || 12;
  const [step, setStep] = useState<Step>(demo?.step ?? (batch ? 3 : 1));
  const [sel, setSel] = useState<Record<string, boolean>>(() => Object.fromEntries((demo?.picks ?? []).map((id) => [id, true])));
  const [offs, setOffs] = useState<Record<string, boolean>>({});
  const uid = useId();

  // ---- the nodes: every other node and what the entry's candidates say of its servers
  const nodesQ = useQuery(nodesQuery);
  const cands = useQuery(candidatesQuery(entry.id));
  const everyRelay = useQuery(relaysQuery("")).data ?? [];
  const fleet = countryColumn(useQuery(checksQuery("")).data?.countryChecks);
  const loading = demo?.state === "load" || (!demo?.state && (nodesQ.isPending || cands.isPending));
  const failed = demo?.state === "err" || (!loading && ((!!nodesQ.error && !nodesQ.data) || (!!cands.error && !cands.data)));
  const others = (nodesQ.data?.nodes ?? []).filter((n) => n.id !== entry.id && n.status !== NodeStatus.RETIRED);
  const picks: Pick[] = others.map((n) => {
    const { rows, bridge } = serverRows(
      t,
      (cands.data?.candidates ?? []).filter((c) => c.nodeId === n.id),
      everyRelay,
    );
    const k = rows.filter((r) => r.live).length;
    const full = rows.every((r) => r.off);
    // "all go already" only when that is the whole reason: a server that is blocked or unsupported is not on, and the node is not "done"
    const all = k > 0 && rows.every((r) => r.live || r.c.unsupported);
    const rep = (rows.find((r) => !r.c.unsupported) ?? rows[0])?.c;
    const v = rep?.reach?.verdict;
    const reach: Reach = !rep ? "none" : v === "reach" ? "ok" : v === "partial" ? "part" : v === "blocked" ? (bridge ? "bridge" : "bad") : "none";
    const sameCountry = !!n.countryCode && n.countryCode === entry.cc;
    const hint: Pick["hint"] = full
      ? { text: all ? t("wy.ez.all", { entry: entry.name }) : t("wy.ez.nothing", { entry: entry.name }), tone: "mut" }
      : reach === "none" && rep
        ? { text: t("wy.ez.noProbe", { entry: entry.name, exit: n.name }), tone: "mut" }
        : sameCountry
          ? { text: t("wy.ez.sameCountry", { entry: entry.name }), tone: "warn" }
          : null;
    return { node: n, rows, bridge, k, m: rows.length, full, all, cut: isCut(hintOf(fleet?.byNode.get(n.id))), reach, hint };
  });
  // the nodes people cannot open directly first (the way through the entry matters most to them), the rest after; by name inside
  const groups = [
    { id: "cut", title: t("wy.ez.g.cut"), sub: t("wy.ez.g.cutSub", { entry: entry.name }), rows: picks.filter((p) => p.cut) },
    { id: "rest", title: t("wy.ez.g.rest"), sub: "", rows: picks.filter((p) => !p.cut) },
  ]
    .map((g) => ({ ...g, rows: g.rows.sort((a, b) => a.node.name.localeCompare(b.node.name)) }))
    .filter((g) => g.rows.length > 0);
  const isOn = (p: Pick) => !!sel[p.node.id] && !p.full;
  const chosen = groups.flatMap((g) => g.rows).filter(isOn);
  const everyAll = picks.length > 0 && picks.every((p) => p.all);
  const anyFree = picks.some((p) => !p.full);

  // ---- what people get: the servers of the chosen nodes; two that ask for one port of the entry, the second is told the panel picks another
  // the ports of the entry that its relays hold already (on or off, of any node) are taken too, except the relays this run takes over itself
  const goes = (r: Row) => !r.off && !offs[r.c.inboundId];
  const taking = new Set(chosen.flatMap((p) => p.rows.filter((r) => goes(r) && r.relay).map((r) => r.relay!.id)));
  const used = new Set(everyRelay.filter((r) => r.viaNodeId === entry.id && !taking.has(r.id)).map((r) => `${r.network || "tcp"}/${r.port}`));
  const plan = chosen.map((p) => ({
    p,
    srv: p.rows.map((r) => {
      const on = goes(r);
      // a server with a relay of its own already asks for that relay's port on the entry, not for the exit's
      const key = r.relay ? `${r.relay.network || r.c.network || "tcp"}/${r.relay.port}` : portOf(r.c);
      const clash = on && used.has(key);
      if (on) used.add(key);
      return { r, on, clash };
    }),
  }));
  const goN = plan.reduce((a, g) => a + g.srv.filter((x) => x.on).length, 0);
  // plain WireGuard does not come to people by itself: only its keys that need a new file are told of
  const comesItself = (r: Row) => shownAs(r.c) !== "wg";
  const onlyWg = goN > 0 && !plan.some((g) => g.srv.some((x) => x.on && comesItself(x.r)));
  // "a way to each node" is not true of a node that sends only plain WireGuard
  const wgNode = plan.some((g) => g.srv.some((x) => x.on) && !g.srv.some((x) => x.on && comesItself(x.r)));
  const nodesN = plan.filter((g) => g.srv.some((x) => x.on)).length;

  // ---- the run: in the store, not here
  const over = batch?.state === "finished" || batch?.state === "stopped";
  const retrying = !!batch && batch.parts.some((_, i) => partJob(batch, i)?.state === "running");
  const done = !!batch && over && !retrying;
  useEffect(() => (step === 3 ? watch(`batch:${entry.id}`) : undefined), [step, entry.id]);
  const next = useRef<HTMLButtonElement>(null);
  const was = useRef(batch?.state);
  const allOk = !!batch && batch.state === "finished" && !retrying && batchStats(batch).exitsOn === batch.parts.length && batch.skipped.length === 0;
  useEffect(() => {
    if ((was.current === "running" || was.current === "stopping") && batch?.state === "finished" && allOk) playWave(originOf(next.current), { light: document.documentElement.dataset.theme === "light" });
    was.current = batch?.state;
  }, [batch?.state, allOk]);

  // the window is closed when the queue ends: the toast is how the owner hears of it
  const told = (b: Batch) => {
    if (isWatched(`batch:${entry.id}`)) return;
    const e = endOf(t, b);
    const more = [e.failed.length > 0 ? t.n("wy.ez.toast.bad", e.failed.length, { nodes: e.failed.join(", ") }) : "", e.skipped.length > 0 ? t.n("wy.ez.toast.skip", e.skipped.length, { nodes: e.skipped.join(", ") }) : ""].filter(Boolean);
    toast([e.text, ...more].join(" · "), { ms: 8000 });
    dismissBatch(entry.id);
  };
  const ctx = { t, qc, entry, hours, way: "auto" as const };
  const launch = () => {
    const parts: BatchPart[] = plan.flatMap((g) => {
      const items = g.srv.filter((x) => x.on).map((x) => ({ c: x.r.c, ...(x.r.relay ? { existing: x.r.relay } : {}) }));
      return items.length > 0 ? [{ exit: { id: g.p.node.id, name: g.p.node.name, cc: g.p.node.countryCode }, items, bridge: g.p.bridge }] : [];
    });
    if (parts.length === 0) return;
    startBatch(ctx, parts, told);
    setStep(3);
  };
  // a queue that is over goes with the window, unless a server of it is run again: `dismissBatch` leaves it, and the end of that run (`told`) says the news
  const close = () => {
    const b = batchOf(entry.id);
    if (b && (b.state === "finished" || b.state === "stopped")) dismissBatch(entry.id);
    onClose();
  };

  const labels = [t("wy.ez.s1"), t("wy.wz.s3"), t("wy.wz.s4")];
  const stepDone = (i: number) => step > i || (i === 3 && done);
  const canNext = (step === 1 && chosen.length > 0) || (step === 2 && goN > 0) || step === 3;
  const foot =
    step === 3
      ? done || batch?.state === "stopping"
        ? ""
        : t("wy.ez.f3run")
      : step === 1 && !loading && !failed && picks.length > 0 && anyFree
        ? chosen.length > 0
          ? t.n("wy.ez.picked", chosen.length)
          : t("wy.ez.pick0")
        : t("wy.ez.foot", { entry: entry.name });

  const th = (
    <div className="wy-ez-hd" aria-hidden>
      <span />
      <span>{t("wy.ez.th.node")}</span>
      <span>{t("wy.ez.th.exit")}</span>
      <span>{t("wy.ez.th.reach", { entry: entry.name })}</span>
      <span>{t("wy.ez.th.load")}</span>
      <span>{t("wy.ez.th.used", { entry: entry.name })}</span>
    </div>
  );
  const stateBox = (bad: boolean, d: string, title: string, sub: string, action?: ReactNode) => (
    <div className={cx("wy-ez-st", bad && "bad")} role={bad ? "alert" : "status"}>
      <span className="wy-ez-si" aria-hidden>
        <svg className="i" viewBox="0 0 24 24">
          <path d={d} />
        </svg>
      </span>
      <div>
        <b>{title}</b>
        <span>{sub}</span>
      </div>
      {action}
    </div>
  );

  const step1 = (
    <div className="wy-wb wy-ez-b">
      <div className="wy-ez-lead">
        <b>{t("wy.ez.lead1", { entry: entry.name })}</b>
        <span>{t("wy.ez.sub1")}</span>
      </div>
      {loading ? (
        <div className="wy-ez-tb" aria-busy="true" aria-label={t("wy.ez.loading")} role="group">
          {th}
          {[0, 1, 2, 3, 4, 5].map((i) => (
            <div key={i} className="wy-ez-n wy-ez-skr" aria-hidden>
              <i className="wy-sk s0" />
              <i className="wy-sk" style={{ width: 56 + (i % 3) * 8 }} />
              <i className="wy-sk" style={{ width: 72 + (i % 2) * 16 }} />
              <i className="wy-sk" style={{ width: 64 + (i % 3) * 16 }} />
              <i className="wy-sk s1" />
              <i className="wy-sk" style={{ width: 72 }} />
            </div>
          ))}
        </div>
      ) : failed ? (
        stateBox(
          true,
          "M12 4.5 3.5 19h17zM12 10v4.5M12 16.8v.01",
          t("wy.ez.err.t"),
          t("wy.ez.err.s"),
          <Button
            size="sm"
            onClick={() => {
              void nodesQ.refetch();
              void cands.refetch();
            }}
          >
            {t("common.retry")}
          </Button>,
        )
      ) : picks.length === 0 ? (
        stateBox(
          false,
          "M12 5v14M5 12h14",
          t("wy.ez.none.t"),
          t("wy.ez.none.s"),
          <Link to="/nodes" className={buttonClass("secondary", "sm")}>
            {t("wy.ez.none.add")}
          </Link>,
        )
      ) : everyAll ? (
        stateBox(false, "M5 12.5l4.5 4.5L19 7.5", t("wy.ez.allDone.t", { entry: entry.name }), t("wy.ez.allDone.s", { entry: entry.name }))
      ) : (
        <div className="wy-ez-tb" role="group" aria-label={t("wy.ez.s1")}>
          {th}
          {groups.map((g) => (
            <div key={g.id} className="contents">
              <div className="wy-ez-gh">
                <b>{g.title}</b>
                <span>{g.sub}</span>
              </div>
              {g.rows.map((p) => {
                const on = isOn(p);
                const id = `${uid}${p.node.id}`;
                const load = p.node.hasMetrics ? Math.round(p.node.cpuPct ?? 0) : null;
                return (
                  <label key={p.node.id} className={cx("wy-ez-n", on && "on", p.full && "dis")}>
                    <input
                      type="checkbox"
                      className="sr-only"
                      checked={on}
                      disabled={p.full}
                      aria-labelledby={`${id}-n`}
                      aria-describedby={[`${id}-c`, `${id}-r`, load !== null ? `${id}-l` : "", `${id}-k`, p.hint ? `${id}-h` : ""].filter(Boolean).join(" ")}
                      onChange={() => setSel((s) => ({ ...s, [p.node.id]: !on }))}
                    />
                    <Cb on={on} />
                    <span className="wy-ez-nm" id={`${id}-n`}>
                      <Flag code={p.node.countryCode} size={14} className="rounded-[3px]" />
                      <b className="mono">{p.node.name}</b>
                      <em>{p.node.location}</em>
                    </span>
                    <span className="wy-ez-cc" id={`${id}-c`}>
                      {fmt.country(p.node.countryCode)}
                    </span>
                    <span id={`${id}-r`} className={cx("wy-ez-rc", p.reach === "part" || p.reach === "bridge" ? "part" : p.reach)}>
                      <i className={cx("wy-gl", reachGlyph[p.reach])} aria-hidden />
                      {t(`wy.ez.rc.${p.reach}`)}
                    </span>
                    <span id={`${id}-l`} className={cx("wy-ez-ld", load !== null && load >= 85 && "warn")}>
                      {load !== null ? (
                        <>
                          <b className="mono">{load} %</b>
                          <i style={{ "--w": `${Math.min(100, load)}%` } as CSSProperties} aria-hidden />
                        </>
                      ) : (
                        <b>—</b>
                      )}
                    </span>
                    <span className="wy-ez-k" id={`${id}-k`}>
                      {t.n("wy.ez.k", p.m, { k: p.k })}
                    </span>
                    {p.hint && (
                      <span id={`${id}-h`} className={cx("wy-ez-hn", p.hint.tone)}>
                        {p.hint.text}
                      </span>
                    )}
                  </label>
                );
              })}
            </div>
          ))}
        </div>
      )}
    </div>
  );

  const step2 = (
    <div className="wy-wb wy-ez-b">
      <div className="wy-ez-lead">
        <b>{t("wy.ez.lead2")}</b>
        <span>{t("wy.ez.sub2", { entry: entry.name })}</span>
      </div>
      {plan.map(({ p, srv }) => {
        const k = srv.filter((x) => x.on).length;
        const own = srv.filter((x) => x.on && comesItself(x.r));
        const people = Math.max(0, ...own.map((x) => x.r.c.audience?.people ?? 0));
        // the keys that need a new file: AmneziaVPN's, and plain WireGuard's under its own name
        const keysOf = (wg: boolean) => srv.reduce((a, x) => a + (x.on && (shownAs(x.r.c) === "wg") === wg ? (x.r.c.audience?.staticAwgDevices ?? 0) : 0), 0);
        const awg = keysOf(false);
        const wg = keysOf(true);
        return (
          <div key={p.node.id} className={cx("wy-pl wy-ez-pl", k === 0 && "none")}>
            <div className="h">
              <Flag code={p.node.countryCode} size={14} className="rounded-[3px]" />
              <b className="mono">{p.node.name}</b>
              <span className="wy-ez-ph">{p.node.location}</span>
              <em>{t.n("wy.ez.k", srv.length, { k })}</em>
            </div>
            {srv.map(({ r, on, clash }) => (
              <label key={r.c.inboundId} className={cx("wy-ps", r.off && "off")}>
                <input type="checkbox" className="sr-only" checked={on} disabled={r.off} onChange={() => setOffs((o) => ({ ...o, [r.c.inboundId]: on }))} />
                <Cb on={on} />
                <b>{r.c.profileName}</b>
                <span className={cx("mono", clash && "clash")}>{r.off ? portOf(r.c) : clash ? t("wy.ez.port", { entry: entry.name }) : `${portOf(r.c)} ${t("wy.wz.on", { entry: entry.name })}`}</span>
                <em className={cx(r.warn && "warn")}>{r.why}</em>
              </label>
            ))}
            {(k === 0 || own.length > 0 || wg > 0) && (
              <div className="wy-ez-get">
                {(k === 0 || own.length > 0) && (
                  <p className={cx(k === 0 && "mut")}>
                    <i className={cx("wy-gl", k > 0 && "ok")} aria-hidden />
                    <span>
                      {k === 0
                        ? t("wy.ez.get.none", { exit: p.node.name })
                        : people > 0
                          ? t.n("wy.ez.get", people, { exit: p.node.name, entry: entry.name })
                          : t("wy.ez.get.nobody", { exit: p.node.name, entry: entry.name })}
                    </span>
                  </p>
                )}
                {awg > 0 && (
                  <p className="up-nt">
                    {info}
                    <span>{t.n("wy.wz.get.awg", awg, { via: viaLabel(t, entry.cc) })}</span>
                  </p>
                )}
                {wg > 0 && (
                  <p className="up-nt">
                    {info}
                    <span>{t.n("wy.wz.get.wg", wg, { via: viaLabel(t, entry.cc) })}</span>
                  </p>
                )}
              </div>
            )}
          </div>
        );
      })}
      <div className="wy-ez-sum">
        <b>{t("wy.ez.sum", { entry: entry.name, servers: t.n("ways.servers", goN), nodes: t.n("wy.pass.nodes", nodesN) })}</b>
        {!wgNode && (
          <p>
            <i className="wy-gl ok" aria-hidden />
            <span>{t("wy.ez.auto", { entry: entry.name })}</span>
          </p>
        )}
        {!onlyWg && (
          <p>
            <i className="wy-gl" aria-hidden />
            <span>{t("wy.ez.manual")}</span>
          </p>
        )}
      </div>
      <p className="wy-nt">
        {info}
        <span>{t("wy.foot.sees", { entry: entry.name })}</span>
      </p>
    </div>
  );

  const step3 = batch ? (
    <Run
      batch={batch}
      relays={everyRelay}
      over={over}
      retrying={retrying}
      onTake={(exitId, inboundId, port, relayId) => retryItem(ctx, batchKey(entry.id, exitId), inboundId, port, () => batchOf(entry.id) && told(batchOf(entry.id)!), relayId ? everyRelay.find((r) => r.id === relayId) : undefined)}
    />
  ) : null;

  return (
    <Modal
      open
      wide
      className="wy-wz wy-ez relative"
      onOpenChange={(o) => !o && close()}
      closeLabel={t("common.close")}
      title={t("wy.ez.title", { entry: entry.name })}
      footer={
        <>
          <span className="wy-wf">{foot}</span>
          {step === 2 && (
            <Button variant="ghost" size="md" onClick={() => setStep(1)}>
              {t("ways.new.back")}
            </Button>
          )}
          <Button
            ref={next}
            variant={step === 3 && !done ? "secondary" : "primary"}
            size="md"
            disabled={!canNext}
            onClick={() => {
              if (step === 1) setStep(2);
              else if (step === 2) launch();
              else close();
            }}
          >
            {step === 1 ? t("wy.ez.next") : step === 2 ? t("relay.dlg.checkOn") : done ? t("common.done") : t("common.close")}
          </Button>
        </>
      }
    >
      <div data-fx={fx ? "1" : undefined} data-testid="relay-wizard-entry" data-step={step}>
        {fx && allOk && (
          <>
            <div className="wy-wv" aria-hidden>
              <i />
            </div>
            <span className="wy-eg a" aria-hidden />
            <span className="wy-eg b" aria-hidden />
          </>
        )}
        <ol className="wy-steps">
          {labels.map((l, i) => (
            <li key={l} className={cx(stepDone(i + 1) ? "done" : step === i + 1 ? "cur" : "")} aria-current={step === i + 1 ? "step" : undefined}>
              <i>
                {tick}
                <span className="mono">{i + 1}</span>
              </i>
              {l}
            </li>
          ))}
        </ol>
        {step === 1 ? step1 : step === 2 ? step2 : step3}
      </div>
    </Modal>
  );
}

/** The last step: the queue's progress, then each node's servers, and what came of it. */
function Run({ batch, relays, over, retrying, onTake }: { batch: Batch; relays: readonly { id: string; inboundId: string; viaNodeId: string; port: number }[]; over: boolean; retrying: boolean; onTake: (exitId: string, inboundId: string, port: string, relayId?: string) => void }) {
  const t = useT();
  const { n, done } = batchStats(batch);
  const entry = batch.entry.name;
  const stopped = batch.state === "stopped";
  const w = n ? Math.min(100, Math.round((done / n) * 100)) : 0;
  const end = over && !retrying ? endOf(t, batch) : null;
  // the buttons of the step go away when pressed (the one that was pressed is gone or disabled): the focus goes to the heading, not to the page behind the window
  const head = useRef<HTMLElement>(null);
  const take: typeof onTake = (...a) => {
    head.current?.focus();
    onTake(...a);
  };
  const allOk = end !== null && !end.part;
  const title = stopped ? t("wy.wz.run.stop", { k: done, n }) : over && !retrying ? t("wy.wz.run.fin", { k: done, n }) : t("wy.wz.run.t", { k: done, n });
  return (
    <div className="wy-wb wy-ez-b" data-testid="wizard-run">
      <div className="wy-rh">
        <b ref={head} tabIndex={-1}>
          {title}
        </b>
        {!over && (
          <Button
            size="md"
            disabled={batch.state === "stopping"}
            onClick={() => {
              head.current?.focus();
              stopBatch(batch.entry.id);
            }}
          >
            {batch.state === "stopping" ? t("wy.wiz.stopping") : t("wy.wiz.stop")}
          </Button>
        )}
      </div>
      <i
        className={cx("wy-pg", end && !allOk && !stopped && "soon")}
        style={{ "--pgw": `${w}%` } as CSSProperties}
        role="progressbar"
        aria-label={title}
        aria-valuenow={w}
        aria-valuemin={0}
        aria-valuemax={100}
      />
      {batch.state === "stopping" && <p className="wy-ez-stn">{t("wy.ez.stopNote")}</p>}
      {batch.parts.map((p, i) => {
        const job = partJob(batch, i);
        const exit = p.exit.name;
        const skipped = batch.skipped.includes(p.exit.id);
        return (
          <div key={p.exit.id} className="wy-rn" role="group" aria-label={exit}>
            <span>
              <Flag code={p.exit.cc} size={14} className="rounded-[3px]" />
              <b className="mono">{exit}</b>
            </span>
            <div>
              {p.items.map((it) => {
                const r = job?.runs[it.c.inboundId];
                const ended = r?.tone !== undefined;
                const started = !!r && r.leg !== "waiting";
                const state = ended ? (r.tone === "ok" ? "ok" : "bad") : started ? "busy" : "none";
                const relay = relays.find((x) => x.inboundId === it.c.inboundId && x.viaNodeId === batch.entry.id);
                const bridged = r?.bridge === "ok" || r?.bridge === "running" || r?.reach === "running" || (p.bridge && !ended);
                const said =
                  state === "ok"
                    ? r?.bridge === "ok"
                      ? t("wy.ez.r.okBr", { entry, exit })
                      : relay && relay.port !== it.c.port
                        ? t("wy.ez.r.okFree", { port: `${it.c.network || "tcp"}/${relay.port}`, entry })
                        : t("wy.ez.r.ok", { port: portOf(it.c), entry })
                    : state === "bad"
                      ? (r?.text ?? "")
                      : state === "busy"
                        ? bridged
                          ? t("wy.wz.r.busyBr", { entry, exit })
                          : t("wy.ez.r.busy", { entry, exit, port: portOf(it.c) })
                        : stopped || skipped
                          ? t("wy.wz.r.skip")
                          : t("wy.wz.r.wait");
                const canRetry = state === "bad" && over && job?.state === "finished" && !retrying;
                return (
                  <div key={it.c.inboundId} className={state} data-state={state} role="group" aria-label={`${exit}: ${it.c.profileName}`}>
                    <i className={cx("wy-gl", state === "busy" ? "busy" : state)} aria-hidden />
                    <span>
                      <b>{it.c.profileName}:</b> {said}
                    </span>
                    {canRetry && r?.free ? (
                      <Button size="xs" onClick={() => take(p.exit.id, it.c.inboundId, String(r.free))}>
                        {t("node.check.port.take", { port: r.free })}
                      </Button>
                    ) : canRetry ? (
                      <Button size="xs" onClick={() => take(p.exit.id, it.c.inboundId, "", relay?.id)}>
                        {t("wy.ez.recheck")}
                      </Button>
                    ) : null}
                  </div>
                );
              })}
            </div>
          </div>
        );
      })}
      {end && (
        <>
          <p className={cx("wy-res wy-ez-res", end.part && "part")} role="status">
            {end.text}
          </p>
          {end.sub && <p className="wy-lead">{end.sub}</p>}
        </>
      )}
    </div>
  );
}

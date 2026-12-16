import { useState } from "react";
import { Button } from "@/components/ui/button";
import { useT } from "@/i18n";
import type { MessageKey } from "@/i18n/en";
import { cx } from "@/lib/cx";
import { minutesText } from "@/lib/format";
import type { Head, Speed, SpeedRun } from "@/lib/nodecheck";
import { speedHead, speedTargetName, type Ctx } from "./model";
import { CheckCard, Reading, RunButton, type Read } from "./parts";
import { Body, type Env } from "./sections";

// The speed (the board's "Скорость", PnChkSpeed): what the node gets to the fleet's own node in Russia, measured once a week with no public
// server. A summary of the newest good run (download, upload, ping, jitter), the weeks before it, and the owner's button, which asks first:
// a run moves traffic. The data is one GetNodeSpeedResponse; the target is named, never addressed.

const SCHEDULE_S = 7 * 86400;
const runErrors: Record<string, MessageKey> = {
  timeout: "ck.speed.e.timeout",
  unreachable: "ck.speed.e.unreachable",
  no_route: "ck.speed.e.no_route",
};
/** How many runs of the history are open before "Show all". */
const FOLDED = 6;

export function SpeedSection({ env, read }: { env: Env; read: Read<Speed | null> }) {
  const t = useT();
  const { c } = env;
  const s = read.data ?? null;
  const head = speedHead(s);
  const last = s?.last;
  const [ask, setAsk] = useState(false);
  // the wait: what the panel says (the button is paused for an hour after any run) and what the last press answered ("too soon")
  const wait = Math.max(head.retryAfterS, env.retryS.node_speed ?? 0);
  const noPoint = head.state === "no_target" || s?.target === "no_target" || s?.target === "target_offline";
  const going = head.state === "queued" || head.state === "running";
  const off = head.state === "node_offline" || head.state === "unsupported";
  const why = wait > 0 ? t("ck.st.retry.t", { n: Math.max(1, Math.ceil(wait / 60)) }) : noPoint ? t("ck.speed.noPoint") : undefined;
  const meta = [last ? c.fmt.ago(last.atUnix, c.nowS * 1000) : "", t("ck.speed.weekly"), wait > 0 ? t("ck.speed.again", { in: minutesText(t, Math.ceil(wait / 60)) }) : ""].filter(Boolean).join(" · ");
  const confirm = () => {
    setAsk(false);
    env.run("node_speed");
  };
  return (
    <CheckCard
      label={t("ck.tile.speed")}
      title={t("ck.speed.title")}
      meta={meta}
      actions={env.owner && <RunButton onRun={() => setAsk(true)} busy={env.running === "node_speed"} disabled={wait > 0 || noPoint || going || off} title={why} />}
      foot={t("ck.speed.foot")}
      footEnd={t("unit.mbit")}
    >
      <Reading read={read}>
        {() => (
          <Body
            env={env}
            head={head}
            hasData={!!last}
            check="node_speed"
            onRun={() => setAsk(true)}
            target={{ state: s?.target ?? "", name: speedTargetName(s) }}
            lead={ask && env.owner && <Ask c={c} last={s?.last} head={head} onCancel={() => setAsk(false)} onGo={confirm} />}
          >
            {s && last && <Result c={c} s={s} last={last} />}
          </Body>
        )}
      </Reading>
    </CheckCard>
  );
}

/** The question before a run (the board's `.ck-ask`): what it costs, how long it takes and when the next one comes by itself. */
function Ask({ c, last, head, onCancel, onGo }: { c: Ctx; last: SpeedRun | undefined; head: Head; onCancel: () => void; onGo: () => void }) {
  const { t, fmt } = c;
  const next = head.state === "done" && head.finishedUnix > 0 ? head.finishedUnix + SCHEDULE_S - c.nowS : 0;
  const parts = [
    last && last.volumeMb > 0 ? t("ck.speed.ask.mb", { size: fmt.bytes(last.volumeMb * 1048576, 1024, 0) }) : t("ck.speed.ask.traffic"),
    last && last.durationMs > 0 ? t("ck.speed.ask.time", { s: Math.max(1, Math.round(last.durationMs / 1000)) }) : "",
    next > 0 ? t("ck.speed.ask.next", { in: minutesText(t, Math.ceil(next / 60)) }) : "",
  ].filter(Boolean);
  return (
    <div className="ck-ask" role="group" aria-label={t("ck.speed.ask.t")}>
      <span>
        <b>{t("ck.speed.ask.t")}</b> {parts.join(". ")}
      </span>
      <Button size="md" variant="secondary" onClick={onCancel}>
        {t("ck.speed.ask.no")}
      </Button>
      <Button size="md" variant="primary" onClick={onGo}>
        {t("ck.speed.ask.go")}
      </Button>
    </div>
  );
}

/** A rate or a time as a number with the unit small beside it: 412 Mbit/s, 38 ms. */
const num = (c: Ctx, v: number) => c.fmt.num(v, v >= 100 ? 0 : 1);

function Big({ id, label, v, unit, sub }: { id: string; label: string; v: string; unit: string; sub: string }) {
  return (
    <div data-metric={id}>
      <span className="ck-bl">{label}</span>
      <span className="ck-bv">
        <bdi dir="ltr">{v}</bdi>
        <small>{unit}</small>
      </span>
      <span className="ck-bs">{sub}</span>
    </div>
  );
}

function Result({ c, s, last }: { c: Ctx; s: Speed; last: SpeedRun }) {
  const { t, fmt } = c;
  const to = speedTargetName(s);
  const mbit = t("unit.mbit");
  const ms = t("hl.ms");
  return (
    <div className="flex flex-col gap-5">
      <div className="ck-sec">
        <div className="ck-sh">
          <h4>{to ? t("ck.speed.to", { name: to }) : t("ck.speed.to0")}</h4>
          <span>{[fmt.dateTime(last.atUnix), last.volumeMb > 0 ? t("ck.speed.moved", { size: fmt.bytes(last.volumeMb * 1048576, 1024, 0) }) : ""].filter(Boolean).join(" · ")}</span>
        </div>
        <div className="ck-big c4">
          <Big id="down" label={t("ck.speed.down")} v={num(c, last.downMbitS)} unit={mbit} sub={t("ck.speed.down.s")} />
          <Big id="up" label={t("ck.speed.up")} v={num(c, last.upMbitS)} unit={mbit} sub={t("ck.speed.up.s")} />
          <Big id="ping" label={t("ck.speed.ping")} v={num(c, last.pingMs)} unit={ms} sub={t("ck.speed.ping.s")} />
          <Big id="jitter" label={t("ck.speed.jitter")} v={num(c, last.jitterMs)} unit={ms} sub={t("ck.speed.jitter.s")} />
        </div>
      </div>
      <History c={c} runs={s.history} />
    </div>
  );
}

/** The weeks before: every run of the last weeks, newest first, a failed one with what went wrong. A single run is the summary above and is not repeated. */
function History({ c, runs }: { c: Ctx; runs: SpeedRun[] }) {
  const { t, fmt } = c;
  const [all, setAll] = useState(false);
  if (runs.length < 2) return null;
  const shown = all ? runs : runs.slice(0, FOLDED);
  return (
    <div className="ck-sec">
      <div className="ck-sh">
        <h4>{t("ck.speed.hist")}</h4>
        <span>{t("ck.speed.hist.s")}</span>
      </div>
      <div className="ck-tb spd" role="table" aria-label={t("ck.speed.hist")}>
        <div className="ck-tr hd" role="row">
          <span role="columnheader">{t("ck.speed.h.when")}</span>
          <span className="r" role="columnheader">
            {t("ck.speed.down")}
          </span>
          <span className="r" role="columnheader">
            {t("ck.speed.up")}
          </span>
          <span className="r" role="columnheader">
            {t("ck.speed.ping")}
          </span>
          <span className="r" role="columnheader">
            {t("ck.speed.jitter")}
          </span>
        </div>
        {shown.map((r) => {
          const bad = r.state !== "done";
          return (
            <div className={cx("ck-tr", bad && "dim")} role="row" key={r.atUnix} data-run={r.state}>
              <span className="ck-wh" role="cell">
                {fmt.dateTime(r.atUnix)}
                {r.trigger === "button" && <small>{t("ck.speed.byButton")}</small>}
              </span>
              {bad ? (
                <span className="r why" role="cell">
                  {t(runErrors[r.error] ?? "ck.speed.e.failed")}
                </span>
              ) : (
                <>
                  <span className="r mono" role="cell">
                    <i className="ar" aria-hidden="true">
                      ↓
                    </i>
                    <bdi dir="ltr">{num(c, r.downMbitS)}</bdi>
                  </span>
                  <span className="r mono" role="cell">
                    <i className="ar" aria-hidden="true">
                      ↑
                    </i>
                    <bdi dir="ltr">{num(c, r.upMbitS)}</bdi>
                  </span>
                  <span className="r mono mu" role="cell">
                    <bdi dir="ltr">{`${num(c, r.pingMs)} ${t("hl.ms")}`}</bdi>
                  </span>
                  <span className="r mono mu" role="cell">
                    <bdi dir="ltr">{`${num(c, r.jitterMs)} ${t("hl.ms")}`}</bdi>
                  </span>
                </>
              )}
            </div>
          );
        })}
        {runs.length > FOLDED && (
          <button type="button" className="ck-more" aria-expanded={all} onClick={() => setAll((v) => !v)}>
            {all ? t("ck.sites.less") : t("ck.speed.all", { n: runs.length })}
          </button>
        )}
      </div>
    </div>
  );
}

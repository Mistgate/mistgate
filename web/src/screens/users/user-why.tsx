import { useQuery } from "@tanstack/react-query";
import { useEffect, useRef, useState, type CSSProperties, type ReactNode, type Ref } from "react";
import { Button, buttonClass } from "@/components/ui/button";
import { IconButton } from "@/components/ui/icon-button";
import { AlertKind, AlertSeverity } from "@/gen/mistgate/admin/v1/health_pb";
import { LinkDeviceLimit } from "@/gen/mistgate/admin/v1/subscription_pb";
import { cx } from "@/lib/cx";
import { useEdition } from "@/lib/edition";
import { useFmt } from "@/lib/format";
import { alertIsAbout, alertTitle, alertWhy, alertsQuery, checksQuery, countryColumn, useCan, type Alert } from "@/lib/health";
import { shortNodes } from "@/lib/private";
import { settingsQuery } from "@/screens/subscriptions/queries";
import { nowSec } from "./format";
import { hearsLogs } from "./link-devices";
import type { DetailN } from "./model";
import { AppLink } from "./nav";
import { userCauseQuery } from "./rpc";
import { useTx } from "./t";
import { G, P } from "./user-bits";
import { alsoLines, becauseLines, causeSay, gapLine, stops, type Cause, type Go } from "./user-why-words";

const shownAtOnce = 3; // lines of "Also noticed"; the rest behind "Show more"

/** The open alerts about the person (their access, connection, places, torrents), warnings before info: the query Health asks. */
function useOpenAlerts(userId: string): Alert[] {
  return (useQuery(alertsQuery).data?.active ?? []).filter((a) => alertIsAbout(a, userId)).sort((a, b) => b.severity - a.severity);
}

function Lines({ kind, title, children }: { kind: "so" | "al" | "ms"; title: string; children: ReactNode }) {
  return (
    <div className={cx("wy-l", kind)}>
      <span>{title}</span>
      {children}
    </div>
  );
}

/** "Also noticed": the open alerts first, each with its explanation, then what else the panel saw. */
function Also({ alerts, lines = [] }: { alerts: readonly Alert[]; lines?: readonly string[] }) {
  const t = useTx();
  const fmt = useFmt();
  const [all, setAll] = useState(false);
  const next = useRef<HTMLLIElement>(null);
  useEffect(() => {
    if (all) next.current?.focus(); // the pressed button is gone: on to what it showed
  }, [all]);
  const rows = [...alerts.map((a) => ({ key: a.id, text: shortNodes(alertTitle(t, a)), why: shortNodes(alertWhy(t, fmt, a)), crit: a.severity >= AlertSeverity.CRITICAL })), ...lines.map((text) => ({ key: text, text, why: "", crit: false }))];
  if (rows.length === 0) return null;
  const more = rows.length - shownAtOnce;
  return (
    <Lines kind="al" title={t("up.why.also")}>
      <ul>
        {(all ? rows : rows.slice(0, shownAtOnce)).map((r, i) => (
          <li key={r.key} ref={i === shownAtOnce ? next : undefined} tabIndex={i === shownAtOnce ? -1 : undefined} className={cx(r.crit && "crit")}>
            {r.text}
            {r.why && <p>{r.why}</p>}
          </li>
        ))}
      </ul>
      {!all && more > 0 && (
        <button type="button" className="wy-more" onClick={() => setAll(true)}>
          {t("up.why.more", { n: more })}
        </button>
      )}
    </Lines>
  );
}

const Because = ({ lines }: { lines: readonly string[] }) => {
  const t = useTx();
  return (
    <Lines kind="so" title={t("up.why.because")}>
      <ul>
        {lines.map((x) => (
          <li key={x}>{x}</li>
        ))}
      </ul>
    </Lines>
  );
};

/** What the card shows: the quiet line, the check on its way, its failure, or the answer. */
export type WhyState = "quiet" | "busy" | "failed" | Cause;
type Tab = "devices" | "access" | "logs";
type ViewProps = {
  state: WhyState;
  alerts: readonly Alert[];
  data: DetailN;
  onTab: (tab: Tab) => void;
  onCheck: () => void;
  /** The country the panel checks a node from ("" while it is not known). */
  countryOf?: (nodeId: string) => string;
  /** The height the card had: it is kept while the check runs. */
  height?: number;
  box?: Ref<HTMLElement>;
  head?: Ref<HTMLHeadingElement>;
};

/** The button of a cause: it opens a screen of the panel and changes nothing. */
function GoButton({ go, onTab }: { go: Go; onTab: (tab: Tab) => void }) {
  const t = useTx();
  if ("tab" in go)
    return (
      <Button size="lg" className="wy-b" onClick={() => onTab(go.tab)}>
        {t(go.word)}
      </Button>
    );
  return (
    <AppLink to={go.to} params={go.params} search={go.search} className={cx(buttonClass("secondary", "lg"), "wy-b")}>
      {t(go.word)}
    </AppLink>
  );
}

/** The card on what it is given (the dev kit draws every state of it). */
export function WhyView({ state, alerts, data, onTab, onCheck, countryOf = () => "", height, box, head }: ViewProps) {
  const t = useTx();
  const fmt = useFmt();
  const can = useCan();
  const { edge } = useEdition();
  const answer = typeof state === "string" ? undefined : state;
  const section = (children: ReactNode) => (
    <section ref={box} className="up-card wy" aria-label={t("up.why.title")} aria-live="polite" aria-busy={state === "busy"} style={state === "busy" && height ? { minHeight: height } : undefined} data-testid="why">
      {children}
    </section>
  );
  if (state === "quiet")
    return section(
      <div className="wy-q">
        <span className="g">
          <G d={P.pulse} />
        </span>
        <span>{t("up.why.ask")}</span>
        <Button onClick={onCheck}>{t("up.why.check")}</Button>
      </div>,
    );

  const c = { t, fmt, data, now: nowSec() };
  const found = causeSay(c, answer?.cause);
  const say = found && { ...found, title: shortNodes(found.title), line: found.line && shortNodes(found.line) };
  const silent = !!answer && !answer.cause && (answer.noCause === "never_connected" || answer.noCause === "no_attempts");
  const because = becauseLines(t, answer?.because ?? []);
  const also = [...new Set(answer?.also.flatMap((x) => alsoLines(c, x)).map(shortNodes))];
  const gaps = [...new Set(answer?.notChecked.map((g) => gapLine(c, g, can.fix, countryOf(g.nodeId))))].filter((s) => s !== null).map(shortNodes);
  const go = say?.go && (say.go.owner ? can.fix : can.run) ? say.go : undefined;

  let body: { tone: "crit" | "warn" | "none"; label?: string; title: string; line?: string; tip?: string; icon: string; button?: ReactNode };
  if (say) body = { tone: answer!.certain ? "crit" : "warn", label: t(answer!.certain ? "up.why.certain" : "up.why.likely"), ...say, button: go && <GoButton go={go} onTab={onTab} /> };
  else if (silent)
    body = {
      tone: "none", title: t("up.why.none"), line: t("up.why.noneLine"), tip: t("up.why.noneTip"), icon: P.search,
      button: (
        <Button size="lg" className="wy-b" onClick={onCheck}>
          {t("up.why.again")}
        </Button>
      ),
    };
  else {
    // logs for support are the owner's, from the Mistgate app, on the edition that has them
    const logs = answer?.noCause === "no_sign" && can.fix && !edge && data.devices.some(hearsLogs);
    // "nodes work, connections go through" is said only when nothing the panel saw or missed speaks against it, worded here or not
    const clear = alerts.length === 0 && !answer?.also.length && !answer?.notChecked.length;
    const line = answer?.noCause === "no_sign" ? t(logs ? (clear ? "up.why.unseenReport" : "up.why.unseenReportOnly") : clear ? "up.why.unseenAsk" : "up.why.unseenAskOnly") : answer?.noCause === "incomplete" ? t("up.why.partly") : undefined;
    body = { tone: "none", title: t("up.why.unseen"), line, icon: P.search, button: logs && <GoButton go={{ word: "up.why.toLogs", tab: "logs" }} onTab={onTab} /> };
  }

  return section(
    <>
      <div className="wy-h">
        <h3 ref={head} tabIndex={-1}>
          {t("up.why.title")}
        </h3>
        {answer && <span>{t("up.why.checked", { time: fmt.clock(answer.nowUnix) })}</span>}
        {answer && !silent && (
          <IconButton aria-label={t("up.why.again")} title={t("up.why.again")} onClick={onCheck}>
            <G d={P.replace} />
          </IconButton>
        )}
      </div>
      {state === "busy" && (
        <div className="wy-c load" aria-hidden>
          <i />
          <div>
            <i style={{ "--w": "88px" } as CSSProperties} />
            <i style={{ "--w": "52%" } as CSSProperties} />
            <i style={{ "--w": "76%" } as CSSProperties} />
          </div>
        </div>
      )}
      {state === "failed" && (
        <div className="wy-e">
          <b>{t("up.why.failed")}</b>
          <Button onClick={onCheck}>{t("common.retry")}</Button>
        </div>
      )}
      {answer && (
        <div className={cx("wy-c", body.tone)}>
          <span className="wy-d" aria-hidden />
          <span className="g">
            <G d={body.icon} size={20} />
          </span>
          <div>
            {body.label && <span className="l">{body.label}</span>}
            <b>{body.title}</b>
            {body.line && <p>{body.line}</p>}
            {body.tip && <p className="n">{body.tip}</p>}
          </div>
          {body.button}
        </div>
      )}
      {because.length > 0 && <Because lines={because} />}
      {alerts.length + also.length + gaps.length > 0 && (
        <div className="wy-f">
          <Also alerts={alerts} lines={also} />
          {gaps.length > 0 && (
            <Lines kind="ms" title={t("up.why.gaps")}>
              <ul>
                {gaps.map((x) => (
                  <li key={x}>{x}</li>
                ))}
              </ul>
            </Lines>
          )}
        </div>
      )}
    </>,
  );
}

/**
 * "Why it doesn't work" (the board's PnWhy), in the left column of the Overview. It asks the panel once by itself; until the answer, and when
 * there is nothing to say, it is one quiet line with "Check". A cause or an open alert about the person opens it, and it stays open; the
 * alerts do not wait for the answer. A check asked by hand never shows the answer before it. `full`: the banner above says that every place
 * is taken.
 */
export function WhyCard({ data, full, onTab }: { data: DetailN; full?: boolean; onTab: (tab: Tab) => void }) {
  const q = useQuery(userCauseQuery(data.user.id));
  const alerts = useOpenAlerts(data.user.id);
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [height, setHeight] = useState(0);
  const box = useRef<HTMLElement>(null);
  const head = useRef<HTMLHeadingElement>(null);
  const limit = useQuery(settingsQuery).data?.settings.linkDeviceLimit;
  const refuses = limit === LinkDeviceLimit.ENFORCE || limit === LinkDeviceLimit.STRICT; // else the places are only counted, and an idle device loses nothing
  const got = q.isError ? undefined : q.data; // a check that failed leaves the older answer in the query
  const answer = got && !refuses ? { ...got, also: got.also.filter((x) => x.code !== "device_idle") } : got;
  // what the banner says: that every place is taken, together with its alert
  const opens = (!!answer?.cause && !(full && answer.cause.code === "device_limit_reached")) || alerts.some((a) => !(full && a.kind === AlertKind.DEVICE_LIMIT));
  if (opens && !open) setOpen(true);

  // the answer does not name the country of a check that is out of date: the checks do
  const checks = useQuery({ ...checksQuery(""), enabled: !!answer?.notChecked.some((g) => g.what === "country"), refetchInterval: false }).data;
  const countryOf = (id: string) => countryColumn(checks?.countryChecks)?.byNode.get(id)?.country ?? "";

  useEffect(() => {
    if (busy) head.current?.focus({ preventScroll: true }); // the pressed button is gone
  }, [busy]);
  async function check() {
    setHeight(open ? (box.current?.offsetHeight ?? 0) : 0);
    setOpen(true);
    setBusy(true);
    await q.refetch();
    setBusy(false);
  }
  return <WhyView state={!open ? "quiet" : busy || q.isPending ? "busy" : (answer ?? "failed")} alerts={alerts} data={data} onTab={onTab} onCheck={() => void check()} countryOf={countryOf} height={height} box={box} head={head} />;
}

/**
 * The banner that names the cause itself (disabled, the term, the quota) goes on downwards on the Overview: what follows from it, and the
 * open alerts about the person, which have no card of their own then.
 */
export function WhyBanner({ data }: { data: DetailN }) {
  const t = useTx();
  const q = useQuery(userCauseQuery(data.user.id, true));
  const alerts = useOpenAlerts(data.user.id);
  const because = q.data && stops.includes(q.data.cause?.code ?? "") ? becauseLines(t, q.data.because) : [];
  if (because.length + alerts.length === 0) return null;
  return (
    <div className="wy-bn">
      {because.length > 0 && <Because lines={because} />}
      <Also alerts={alerts} />
    </div>
  );
}

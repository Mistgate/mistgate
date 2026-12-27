import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { isStepUpCancelled, useStepUp } from "@/components/step-up";
import { Button, buttonClass } from "@/components/ui/button";
import { QueryError, Skeleton } from "@/components/ui/query-error";
import { useToast } from "@/components/ui/toast";
import type { GetRouterLoginResponse, RouterLogin as LoginMessage } from "@/gen/mistgate/routergate/v1/routergate_pb";
import { routerGate } from "@/lib/api";
import { cx } from "@/lib/cx";
import { errorText, routerLoginWhy } from "@/lib/errors";
import type { Plain } from "@/lib/plain";
import { useNow } from "@/lib/time";
import { slots } from "@/screens/settings-pages/sx-bits";
import { AppLink } from "./nav";
import { Mono, useMoment } from "./router-card";
import { loginOpen, routerLoginQuery, routerQuery } from "./rpc";
import { useTx, type Tx } from "./t";
import { CopyBtn, G, P } from "./user-bits";

type Login = Plain<LoginMessage>;
type Answer = Plain<GetRouterLoginResponse>;

/** What the link lives from the moment the sign-in is ready, and the longest a sign-in lasts from then (the router ends it). */
const LINK_S = 5 * 60;
const MAX_S = 4 * 3600;
/** An answer older than this is not fresh: the poll asks every 3 s, so the panel does not answer or the tab was asleep. */
const FRESH_MS = 15_000;

/**
 * Remote sign-in to the page of the router, for the owner (only the owner may even read it): what stands in the way, a sign-in on its way with
 * whom it waits for, the link, how the last one ended. `level` is what the router's owner lets the panel do.
 */
export function RouterLogin({ deviceId, name, level }: { deviceId: string; name: string; level: string }) {
  const t = useTx();
  const toast = useToast();
  const qc = useQueryClient();
  const guard = useStepUp();
  const q = useQuery(routerLoginQuery(deviceId));
  const [busy, setBusy] = useState(false);
  // a second press comes before the first one is drawn
  const running = useRef(false);
  const heading = useRef<HTMLHeadingElement>(null);
  const pressed = useRef(false);

  async function run(call: () => Promise<unknown>) {
    if (running.current) return;
    running.current = true;
    setBusy(true);
    let failed = false;
    try {
      await call();
    } catch (e) {
      failed = true;
      pressed.current = false;
      if (!isStepUpCancelled(e)) toast.error(errorText(e, t));
    }
    // after a refusal too: what is on the screen was behind
    void qc.invalidateQueries({ queryKey: routerQuery(deviceId).queryKey });
    const read = q.refetch();
    // but the button is there again at once: with no network the read would hold it
    if (!failed) await read;
    running.current = false;
    setBusy(false);
  }

  const login = q.data?.login;
  const open = loginOpen(login);
  const drawn = useRef(open);
  // the button that was pressed goes away with its state: the focus must not fall out of the card
  useEffect(() => {
    if (drawn.current === open) return;
    drawn.current = open;
    if (pressed.current && document.activeElement === document.body) heading.current?.focus({ preventScroll: true });
    pressed.current = false;
  }, [open]);
  const press = (call: () => Promise<unknown>) => () => {
    pressed.current = true;
    void run(call);
  };

  return (
    <section className="up-card rt-login" aria-labelledby="rt-login">
      <div className="up-chd">
        <h2 id="rt-login" ref={heading} tabIndex={-1}>{t("rtr.login.title")}</h2>
        {q.data && q.isError && <p className="old">{t("rtr.login.stale")}</p>}
      </div>
      {!q.data ? (
        q.isError ? (
          <div className="rt-login-er">
            <b>{t("rtr.login.failed")}</b>
            <QueryError compact error={q.error} onRetry={() => void q.refetch()} />
          </div>
        ) : (
          <div className="rt-cmd" role="status" aria-busy="true" aria-label={t("common.loading")}>
            <Skeleton className="size-10" />
            <div className="flex flex-col gap-2">
              <Skeleton className="w-48" />
              <Skeleton className="w-72 max-w-full" />
            </div>
          </div>
        )
      ) : login && open ? (
        <Progress
          login={login}
          consent={level === "consent"}
          failed={q.isError}
          readAt={q.dataUpdatedAt}
          finish={
            <Button focusableWhenDisabled disabled={busy} onClick={press(() => routerGate.closeRouterLogin({ deviceId, loginId: login.id }))}>
              {t("rtr.login.finish")}
            </Button>
          }
        />
      ) : (
        <>
          {login && <Ended login={login} />}
          {q.data.blocked[0] ? (
            <Blocked answer={q.data} onCheck={() => q.refetch()} />
          ) : (
            <Line glyph={P.router} tone="mint" title={t("rtr.login.can.t")} line={t(level === "full" ? "rtr.login.can.full" : "rtr.login.can.consent")}>
              <Button variant="primary" focusableWhenDisabled disabled={busy} onClick={press(() => guard(() => routerGate.openRouterLogin({ deviceId }), t("rtr.login.ask", { name })))}>
                {t("rtr.login.can.btn")}
              </Button>
            </Line>
          )}
        </>
      )}
    </section>
  );
}

/** One state of the card: the glyph, what it is, who has to do what, and the action. */
function Line({ glyph, tone, title, line, live, children }: { glyph: string; tone: string; title: ReactNode; line?: ReactNode; live?: boolean; children?: ReactNode }) {
  return (
    <div className="rt-cmd">
      <span aria-hidden className="g" data-tone={tone}>
        <G d={glyph} size={20} />
      </span>
      <div role={live ? "status" : undefined}>
        <b>{title}</b>
        {line && <span>{line}</span>}
      </div>
      {children && <div className="acts">{children}</div>}
    </div>
  );
}

/** The first thing that stands in the way, and what to do about it. */
function Blocked({ answer, onCheck }: { answer: Answer; onCheck: () => Promise<unknown> }) {
  const t = useTx();
  const [checking, setChecking] = useState(false);
  const code = answer.blocked[0]!;
  const { title, line } = routerLoginWhy(t, code);
  // the record to add and those to remove are put right in one go
  const records = [
    ...(code === "needs_caa" && answer.caaRecord ? [{ todo: t("rtr.login.caa.add"), lines: [answer.caaRecord] }] : []),
    ...((code === "needs_caa" || code === "caa_extra") && answer.caaExtra.length ? [{ todo: t("rtr.login.caa.remove"), lines: answer.caaExtra }] : []),
  ];
  const check = () => {
    setChecking(true);
    void onCheck().finally(() => setChecking(false));
  };
  return (
    <>
      <Line glyph={code === "not_set_up" ? P.router : P.lock} tone="sand" title={title} line={line}>
        {(code === "not_set_up" || code === "gate_down") && (
          <AppLink to="/settings/$section" params={{ section: "domains" }} className={buttonClass("secondary")}>
            {t(code === "not_set_up" ? "rtr.login.setUp" : "rtr.login.toSettings")}
          </AppLink>
        )}
        {code.includes("caa") && (
          <Button focusableWhenDisabled disabled={checking} aria-busy={checking || undefined} onClick={check}>
            {t("set.domains.mirror.checkAgain")}
          </Button>
        )}
      </Line>
      {records.map(({ todo, lines }, at) => (
        <div key={todo} className="rt-login-recs">
          <b>{todo}</b>
          {at > 0 && <p>{t("rtr.login.no.caa_extra.b")}</p>}
          {lines.map((record, i) => (
            <div key={i} className="rt-login-rec">
              <code dir="ltr">{record}</code>
              <CopyBtn value={record} label={t("common.copy")} />
            </div>
          ))}
        </div>
      ))}
    </>
  );
}

const steps = ["preparing", "asking", "waiting_consent", "connecting", "certificate", "ready"] as const;
/** Whom each step waits for: a person at home, or a machine that is at work. */
const glyphs: Record<string, string> = { waiting_consent: P.person, ready: P.key, active: P.check, certificate: P.shield };

/** A sign-in on its way or open. `failed`: the panel did not answer the last time; `readAt`: when it did. */
function Progress({ login, consent, failed, readAt, finish }: { login: Login; consent: boolean; failed: boolean; readAt: number; finish: ReactNode }) {
  const t = useTx();
  const moment = useMoment();
  const { state } = login;
  const at = steps.findIndex((s) => s === state);
  const again = login.readyUnix > 0 && (state === "connecting" || state === "certificate");
  const told = at >= 0 || state === "active";
  const title = again ? t("rtr.login.at.again.t") : told ? t(`rtr.login.at.${state as "active"}.t`) : t("rtr.login.at.other.t");
  const line = again
    ? t("rtr.login.at.again.b")
    : state === "active"
      ? slots(t("rtr.login.at.active.b"), { time: <bdi>{moment((login.readyUnix || login.createdUnix) + MAX_S)}</bdi> })
      : state === "ready"
        ? undefined
        : told
          ? t(`rtr.login.at.${state as "asking"}.b`)
          : slots(t("rtr.login.at.other.b"), { code: <Mono>{state}</Mono> });
  // at "full access" nobody is asked at home
  const shown = steps.filter((s) => s !== "waiting_consent" || consent || state === s);
  return (
    <>
      {state === "ready" ? <Ready login={login} title={title} failed={failed} readAt={readAt} finish={finish} /> : (
        <Line live glyph={glyphs[state] ?? P.clock} tone={state === "waiting_consent" || again ? "sand" : state === "active" ? "mint" : "sky"} title={title} line={line}>
          {finish}
        </Line>
      )}
      {at >= 0 && !again && (
        <ol className="rt-steps" aria-label={t("rtr.login.steps")}>
          {shown.map((s) => {
            const i = steps.indexOf(s);
            const look = i < at || state === "ready" ? "on" : i > at ? "" : state === "waiting_consent" ? "hold" : "run";
            return (
              // a step not reached yet is a hollow dot to the eye; read aloud, its word would say that it was
              <li key={s} className={look} aria-hidden={look === "" || undefined} aria-current={i === at ? "step" : undefined}>
                {t(`rtr.login.step.${s}`)}
              </li>
            );
          })}
        </ol>
      )}
      {!login.caaPresent && (
        <p className="rt-login-caa">
          <G d={P.warn} size={16} />
          <span>{t("rtr.login.noCaa")}</span>
        </p>
      )}
    </>
  );
}

/**
 * The link that signs in. It is a secret that works once: it stands only in the button, only while the panel has just confirmed it, and only for
 * its five minutes. Those are counted by this computer's clock if it agreed with the panel's when the link came; else the panel alone ends them.
 */
function Ready({ login, title, failed, readAt, finish }: { login: Login; title: string; failed: boolean; readAt: number; finish: ReactNode }) {
  const t = useTx();
  const now = useNow(1000);
  const end = login.readyUnix + LINK_S;
  const atRead = end - readAt / 1000;
  const counted = atRead > 0 && atRead <= LINK_S + 5;
  const left = Math.min(LINK_S, Math.ceil(end - now / 1000));
  const fresh = !failed && now - readAt < FRESH_MS;
  const over = !login.url || (counted && left <= 0);
  const url = fresh && !over ? login.url : "";
  const clock = `${Math.floor(left / 60)}:${String(left % 60).padStart(2, "0")}`;
  const line = over
    ? t("rtr.login.link.gone")
    : failed
      ? t("rtr.login.link.hidden")
      : !fresh
        ? t("rtr.login.link.check")
        : counted
          ? slots(t("rtr.login.link.left"), { time: <span dir="ltr" className="inline-block"><Mono>{clock}</Mono></span> })
          : t("rtr.login.link.once");
  return (
    <Line glyph={P.key} tone="mint" title={<span role="status">{title}</span>} line={line}>
      {url && (
        <a href={url} target="_blank" rel="noopener noreferrer" className={buttonClass("primary")}>
          {t("rtr.login.link")}
          <G d={P.external} size={16} />
        </a>
      )}
      {finish}
    </Line>
  );
}

/** Endings that somebody chose or that the rules bring: nothing broke. */
const calm = ["ended_home", "ended_remote", "ended_panel", "idle", "max_time", "ticket_expired", "wrong_password", "level_changed", "switch_off", "device_removed"];

/** Why a sign-in ended: its own words, those of a command the router refused, or the code itself. */
export function endText(t: Tx, code: string): ReactNode {
  return t.opt(`rtr.login.end.${code}`) ?? t.opt(`rtr.fail.${code || "failed"}`) ?? slots(t("rtr.login.end.other"), { code: <Mono>{code}</Mono> });
}

function Ended({ login }: { login: Login }) {
  const t = useTx();
  const moment = useMoment();
  const was = login.readyUnix > 0;
  const quiet = calm.includes(login.code);
  return (
    <div className={cx("rt-login-end", !quiet && (was ? "warn" : "bad"))} role="status">
      <b>{t(quiet ? "rtr.login.ended" : was ? "rtr.login.broke" : "rtr.login.unopened")}</b>
      {login.closedUnix > 0 && <time dateTime={new Date(login.closedUnix * 1000).toISOString()}>{moment(login.closedUnix)}</time>}
      <p>{endText(t, login.code)}</p>
    </div>
  );
}

import { useQueryClient } from "@tanstack/react-query";
import { useRef, useState, type ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { useToast } from "@/components/ui/toast";
import type { RouterCommand, RouterStatus } from "@/gen/mistgate/admin/v1/router_pb";
import { routers } from "@/lib/api";
import { cx } from "@/lib/cx";
import { errorText } from "@/lib/errors";
import type { Plain } from "@/lib/plain";
import { slots } from "@/screens/settings-pages/sx-bits";
import { Mono, useMoment } from "./router-card";
import { endText } from "./router-login";
import { routerQuery } from "./rpc";
import { useTx, type Key, type Tx } from "./t";
import { useReadonly } from "./user-actions";
import { G, P } from "./user-bits";

type Router = Plain<RouterStatus>;
type Command = Plain<RouterCommand>;

const REFRESH = "subs.refresh";
/** Sent by the card of the remote sign-in (router-login.tsx): it is not kept for a day, and its refusals have words of their own. */
const LOGIN = "login.open";
/** How many of the sent commands stand open; the rest come by a button. */
const SHOWN = 5;

/** Why the router would not take a command now, as the server refuses it and in its order; null: it would. */
function refusalOf(router: Router | null, commands: Command[], act: string): Key | null {
  // before its first request its level and its trust are not its own words yet
  if (!router?.seenUnix) return "err.router_not_linked";
  if (!router.trusted) return "err.router_untrusted";
  if (router.level !== "full" && router.level !== "consent") return "err.router_level";
  // an empty list is a router that did not say what it knows: it answers for itself
  if (router.state?.acts.length && !router.state.acts.includes(act)) return "err.router_unsupported";
  if (commands.some((c) => c.act === act && c.closedUnix === 0)) return "err.router_command_open";
  return null;
}

/**
 * What the panel can ask of a router, and what came of what it asked. An observer has only the second. `stale`: the panel does not answer any
 * more, so whether the router asks it now is not known.
 */
export function RouterCommands({ deviceId, router, commands, stale }: { deviceId: string; router: Router | null; commands: Command[]; stale: boolean }) {
  const t = useTx();
  const toast = useToast();
  const qc = useQueryClient();
  const readonly = useReadonly();
  const [busy, setBusy] = useState(false);
  // a second press comes before the first one is drawn
  const running = useRef(false);

  async function run(call: () => Promise<unknown>, done: string) {
    if (running.current) return;
    running.current = true;
    setBusy(true);
    try {
      await call();
      toast(done);
    } catch (e) {
      toast.error(errorText(e, t));
    }
    // after a refusal too: what is on the screen was behind
    await qc.invalidateQueries({ queryKey: routerQuery(deviceId).queryKey });
    running.current = false;
    setBusy(false);
  }

  const refusal = refusalOf(router, commands, REFRESH);
  const canArrive = !refusal || refusal === "err.router_command_open";
  const silent = !stale && !!router && !router.online;
  const wait = silent && !refusal;
  // nothing was ever sent to a router that is not linked, and nothing can be
  const sent = router !== null || commands.length > 0;
  if (readonly && !sent) return null;
  return (
    <div className={cx("rt-cmds", (readonly || !sent) && "one")}>
      {!readonly && (
        <section className="up-card" aria-labelledby="rt-cmds">
          <div className="up-chd">
            <h2 id="rt-cmds">{t("rtr.cmds")}</h2>
            {!stale && router?.online && canArrive && <p>{t("rtr.eta")}</p>}
          </div>
          <div className="rt-cmd">
            <span aria-hidden className="g" data-tone="lavender">
              <G d={P.replace} size={20} />
            </span>
            <div>
              <b id="rt-refresh">{t("rtr.act.subs.refresh")}</b>
              <span>{t("rtr.refresh.line")}</span>
              {(refusal || wait) && (
                <span id="rt-refresh-why" className="why">
                  {t(refusal ?? "rtr.offline")}
                </span>
              )}
            </div>
            {/* the focus stays on a button that has just been pressed, and reaches the reason of one that cannot be */}
            <Button
              focusableWhenDisabled
              disabled={busy || !!refusal}
              aria-labelledby="rt-refresh"
              aria-describedby={refusal || wait ? "rt-refresh-why" : undefined}
              onClick={() => void run(() => routers.sendRouterCommand({ deviceId, act: REFRESH }), t("rtr.cmd.sentToast"))}
            >
              {t("rtr.refresh.btn")}
            </Button>
          </div>
        </section>
      )}
      {sent && (
        <SentList
          commands={commands}
          silent={silent}
          untrusted={router?.trusted === false}
          busy={busy}
          onCancel={readonly ? undefined : (id) => void run(() => routers.cancelRouterCommand({ deviceId, commandId: id }), t("rtr.cmd.cancelledToast"))}
        />
      )}
    </div>
  );
}

function SentList({ commands, silent, untrusted, busy, onCancel }: { commands: Command[]; silent: boolean; untrusted: boolean; busy: boolean; onCancel?: (id: string) => void }) {
  const t = useTx();
  const moment = useMoment();
  const [all, setAll] = useState(false);
  return (
    <section className="up-card rt-sent" aria-labelledby="rt-sent">
      <div className="up-chd">
        <h2 id="rt-sent">{t("rtr.sentList")}</h2>
      </div>
      {commands.length === 0 && (
        <div className="rt-nosent">
          <b>{t("rtr.empty")}</b>
          <span>{t("rtr.emptyBody")}</span>
        </div>
      )}
      <ul>
        {commands.slice(0, all ? undefined : SHOWN).map((c) => {
          const { steps, line } = storyOf(c, silent, untrusted, t);
          return (
            <li key={c.id}>
              <div>
                <b>{t.opt(`rtr.act.${c.act}`) ?? <Mono>{c.act}</Mono>}</b>
                {c.state === "queued" && onCancel && !c.act.startsWith("login.") && (
                  <Button size="sm" variant="ghost" focusableWhenDisabled disabled={busy} onClick={() => onCancel(c.id)}>
                    {t("rtr.cmd.cancel")}
                  </Button>
                )}
              </div>
              <ol className="rt-steps">
                {steps.map((s, i) => (
                  // a step not reached yet is a hollow dot to the eye; read aloud, its word would say that it was
                  <li key={i} className={s.look} aria-hidden={s.look === "" || undefined}>
                    {s.word}
                    {s.at ? <time dateTime={new Date(s.at * 1000).toISOString()}>{moment(s.at)}</time> : null}
                  </li>
                ))}
              </ol>
              {line && <p>{line}</p>}
            </li>
          );
        })}
      </ul>
      {!all && commands.length > SHOWN && (
        <div className="rt-all">
          <Button size="sm" variant="ghost" onClick={() => setAll(true)}>
            {t("rp.showAll")}
          </Button>
        </div>
      )}
    </section>
  );
}

/** on: passed; run: it is here now; hold: somebody has to come or answer; bad, warn, off: how it ended; "": not reached. */
type Step = { word: ReactNode; at?: number; look: "on" | "run" | "hold" | "bad" | "warn" | "off" | "" };

/** A command as three steps (sent, delivered, how it ended) and the line under them. `silent`: the router does not ask the panel now; `untrusted`: the panel gives it nothing. */
function storyOf(c: Command, silent: boolean, untrusted: boolean, t: Tx): { steps: Step[]; line?: ReactNode } {
  const sent: Step = { word: t("rtr.cmd.sent"), at: c.createdUnix, look: "on" };
  const taken: Step = c.takenUnix > 0 ? { word: t("rtr.cmd.taken"), at: c.takenUnix, look: "on" } : { word: t("rtr.cmd.taken"), look: "" };
  const ahead: Step = { word: t("rtr.cmd.done"), look: "" };
  const last = (word: ReactNode, look: Step["look"]): Step[] => [sent, taken, { word, at: c.closedUnix, look }];
  switch (c.state) {
    case "queued":
      return { steps: [sent, { word: t("rtr.cmd.queued"), look: silent || untrusted ? "hold" : "run" }, ahead], line: t(untrusted ? "err.router_untrusted" : silent ? (c.act === LOGIN ? "rtr.login.cmdOffline" : "rtr.offline") : "rtr.line.queued") };
    case "given":
      return { steps: [sent, { word: t("rtr.cmd.given"), look: "run" }, ahead], line: t("rtr.line.given") };
    case "waiting":
      return { steps: last(t("rtr.cmd.waiting"), "hold"), line: t(silent ? "rtr.line.stale" : "rtr.line.waiting") };
    case "started":
      return { steps: last(t("rtr.cmd.started"), silent ? "hold" : "run"), line: silent && t("rtr.line.stale") };
    case "done":
      return { steps: last(t("rtr.cmd.done"), "on") };
    case "failed":
      // cut off half-way: nobody knows whether it was carried out
      if (c.code === "interrupted") return { steps: last(t("rtr.cmd.unknown"), "warn"), line: t("rtr.line.interrupted") };
      if (c.act === LOGIN) return { steps: last(t("rtr.cmd.failed"), "bad"), line: endText(t, c.code) };
      return { steps: last(t("rtr.cmd.failed"), "bad"), line: t.opt(`rtr.fail.${c.code || "failed"}`) ?? slots(t("rtr.line.whyOther"), { code: <Mono>{c.code}</Mono> }) };
    case "expired":
      return { steps: last(t("rtr.cmd.expired"), "off"), line: t("rtr.line.expired") };
    case "cancelled":
      return { steps: last(t("rtr.cmd.cancelled"), "off") };
    case "unknown":
      return { steps: last(t("rtr.cmd.unknown"), "warn"), line: t("rtr.line.unknown") };
    default:
      return { steps: last(<Mono>{c.state}</Mono>, "warn"), line: t("rtr.line.newState") };
  }
}

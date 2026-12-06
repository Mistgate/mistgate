import { useQuery } from "@tanstack/react-query";
import { useState, type FormEvent, type ReactNode } from "react";
import { isStepUpCancelled } from "@/components/step-up";
import { Button, buttonClass } from "@/components/ui/button";
import { Segmented } from "@/components/ui/segmented";
import { StatusPill } from "@/components/ui/status";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { useLang, useT } from "@/i18n";
import { cx } from "@/lib/cx";
import { minutesText, useFmt } from "@/lib/format";
import { meQuery } from "@/lib/session";
import { useNow } from "@/lib/time";
import { looksLikeBotToken } from "@/lib/telegram";
import {
  errorCodeOf,
  noticeSamplesQuery,
  noticeSettingsQuery,
  peopleBotQuery,
  peopleNotifyErrorText,
  usePeopleNotifyActions,
  type IncidentSettings,
  type NoticeSettings,
  type PeopleBot,
} from "@/lib/usernotify";
import { G } from "@/screens/users/user-bits";
import { NoticeKinds, NT, NtSec, NumIn } from "./people-notify-kinds";
import { Row, Rows, slots, Spin, SxGate } from "./sx-bits";
import { SxWindow } from "./sx-dlg";
import "./people-notify.css";

/**
 * Settings -> People notifications (PnNt, view "set", states b0-b5): the people's bot (connect it in three steps, or its state in one line
 * with the next step beside it), its counts of the week, what people get (people-notify-kinds.tsx), the failures, the general limits and
 * the dangerous switch-off at the bottom. Everything is saved the moment it changes. Only the owner changes anything; the others look.
 * `demo` is for the dev-kit scenes: a kind opened, a window open, the hint of a test that found no chat.
 */
export type PeopleNotifyDemo = { open?: string; dialog?: "replace" | "clear"; notStarted?: boolean };

export function PeopleNotifyPage({ demo = {} }: { demo?: PeopleNotifyDemo }) {
  const t = useT();
  const me = useQuery(meQuery);
  const bot = useQuery(peopleBotQuery);
  const settings = useQuery(noticeSettingsQuery);
  const owner = me.data?.admin?.role === Role.OWNER;
  const b = bot.data;
  const s = settings.data;
  return (
    <SxGate pending={bot.isPending || settings.isPending} error={(bot.isError && !b) || (settings.isError && !s)} onRetry={() => void Promise.all([bot.refetch(), settings.refetch()])}>
      {b && s && (
        <div className="nt-page">
          <div className="nt-lead">
            <p>{t("pn.lead")}</p>
            {!b.configured && <p className="nt-hint">{t("pn.lead.nobot")}</p>}
          </div>
          <BotCard bot={b} owner={owner} demo={demo} recheck={() => void bot.refetch()} rechecking={bot.isFetching} />
          <NoticeKinds settings={s} owner={owner} botName={b.username || t("pn.bot.title")} initialOpen={demo.open} />
          <Incidents settings={s} owner={owner} />
          <General settings={s} bot={b} owner={owner} />
          {owner && b.configured && <Danger bot={b} open={demo.dialog === "clear"} />}
        </div>
      )}
    </SxGate>
  );
}

type BotLook = "none" | "same" | "ok" | "unauthorized" | "unreachable" | "conflict";
const lookOf = (b: PeopleBot): BotLook => (!b.configured ? "none" : b.state === "same_as_owner" ? "same" : b.state === "unauthorized" || b.state === "unreachable" || b.state === "conflict" ? b.state : "ok");

/** The token field and its button; what went wrong is said under it (the shape before the call, the server's refusal after). */
function TokenForm({ initialError, onCancel, onDone }: { initialError?: string; onCancel?: () => void; onDone?: () => void }) {
  const t = useT();
  const { setBot } = usePeopleNotifyActions();
  const [token, setToken] = useState("");
  const [error, setError] = useState(initialError ?? "");
  const busy = setBot.isPending;
  function submit(e: FormEvent) {
    e.preventDefault();
    if (busy) return;
    if (!looksLikeBotToken(token)) return setError(t("pn.err.token_invalid"));
    setError("");
    setBot.mutate(token.trim(), {
      onSuccess: () => onDone?.(),
      onError: (err) => !isStepUpCancelled(err) && setError(peopleNotifyErrorText(err, t)),
      // the token leaves the field and the mutation cache however the call ended (done, refused, step-up cancelled)
      onSettled: () => {
        setToken("");
        setBot.reset();
      },
    });
  }
  return (
    <form onSubmit={submit} noValidate>
      <div className="nt-tok">
        <input
          className={cx("an-i mono", error && "nt-bad")}
          type="password"
          autoComplete="off"
          spellCheck={false}
          dir="ltr"
          value={token}
          placeholder={t("tg.bot.token.ph")}
          aria-label={t("pn.tok.aria")}
          aria-invalid={!!error || undefined}
          onChange={(e) => setToken(e.target.value)}
        />
        {onCancel && (
          <Button size="lg" disabled={busy} onClick={onCancel}>
            {t("common.cancel")}
          </Button>
        )}
        <Button type="submit" size="lg" variant="primary" disabled={busy}>
          {busy && <Spin />}
          {t(busy ? "pn.tok.busy" : "pn.tok.go")}
        </Button>
      </div>
      {error && (
        <p className="nt-err" role="alert">
          <G d={NT.warn} size={16} />
          {error}
        </p>
      )}
    </form>
  );
}

/** The card's head: the glyph in the state's tone, the bot's name with its state, the line under it, the buttons at the end. */
function BotHead({ tone, name, mono, pill, line, actions }: { tone: string; name: string; mono?: boolean; pill: ReactNode; line: ReactNode; actions?: ReactNode }) {
  return (
    <div className="nt-bh">
      <span className={cx("pp-ic nt-bic", tone)} aria-hidden>
        <G d={NT.plane} size={20} stroke={1.5} />
      </span>
      <div className="nt-bt">
        <div className="nt-bn">
          <b className={cx(mono && "mono")} dir={mono ? "ltr" : undefined}>{name}</b>
          {pill}
        </div>
        <p>{line}</p>
      </div>
      {actions && <div className="nt-ba">{actions}</div>}
    </div>
  );
}

function BotCard({ bot, owner, demo, recheck, rechecking }: { bot: PeopleBot; owner: boolean; demo: PeopleNotifyDemo; recheck: () => void; rechecking: boolean }) {
  const t = useT();
  const fmt = useFmt();
  const now = useNow();
  const { testBot } = usePeopleNotifyActions();
  const [asking, setAsking] = useState(demo.dialog === "replace");
  const [replacing, setReplacing] = useState(false);
  const [notStarted, setNotStarted] = useState(!!demo.notStarted);
  const look = lookOf(bot);
  const week = bot.week ?? { sent: 0, failed: 0, blocked: 0, queued: 0 };
  const name = `@${bot.username}`;
  const sep = t("pn.sep");

  if (look === "none" || look === "same") {
    const same = look === "same";
    return (
      <section className="card nt-bot">
        <div className="nt-bot0">
          <BotHead tone="none" name={t("pn.bot.title")} pill={<span className="pill nt-pn">{t("pn.bot.off")}</span>} line={t(same ? "pn.bot.aboutShort" : "pn.bot.about")} />
          {!owner ? (
            <p className="nt-hint nt-own">{t("pn.ownerOnly")}</p>
          ) : same ? (
            <ol className="nt-steps one">
              <li>
                <b>{t("pn.step2.t")}</b>
                <span>{t("pn.step2.dSame")}</span>
                <TokenForm initialError={t("pn.err.user_bot_same_as_owner")} />
              </li>
            </ol>
          ) : (
            <ol className="nt-steps">
              <li>
                <b>{t("pn.step1.t")}</b>
                <span>{t("pn.step1.d")}</span>
              </li>
              <li>
                <b>{t("pn.step2.t")}</b>
                <span>{t("pn.step2.d")}</span>
                <TokenForm />
              </li>
              <li>
                <b>{t("pn.step3.t")}</b>
                <span>{t("pn.step3.d")}</span>
              </li>
            </ol>
          )}
        </div>
      </section>
    );
  }

  const linked = t.n("pn.ok.linked", bot.linkedPeople);
  const replaceBtn = owner && (
    <Button size="md" onClick={() => setAsking(true)}>
      {t("pn.replace")}
    </Button>
  );
  const retryBtn = (
    <Button size="md" disabled={rechecking} onClick={recheck}>
      {rechecking && <Spin />}
      {t("pn.retry")}
    </Button>
  );
  const waiting = week.queued > 0;
  const head = {
    ok: (
      <BotHead
        tone="mint"
        name={name}
        mono
        pill={<StatusPill kind="ok" label={t("pn.st.ok")} />}
        line={`${bot.lastSentUnix ? t("pn.ok.sent", { ago: fmt.ago(bot.lastSentUnix, now) }) : t("pn.ok.never")} · ${linked}`}
        actions={
          owner && (
            <>
              <Button
                size="md"
                disabled={testBot.isPending}
                onClick={() => {
                  setNotStarted(false);
                  testBot.mutate(undefined, { onError: (e) => setNotStarted(errorCodeOf(e) === "telegram_not_started") });
                }}
              >
                {testBot.isPending && <Spin />}
                {t(testBot.isPending ? "pn.testing" : "pn.test")}
              </Button>
              {replaceBtn}
            </>
          )
        }
      />
    ),
    unauthorized: (
      <BotHead tone="rose" name={name} mono pill={<StatusPill kind="bad" label={t("pn.st.unauthorized")} />} line={t("pn.bad.body") + (waiting ? t.n("pn.bad.wait", week.queued) : "")} />
    ),
    unreachable: (
      <BotHead
        tone="sand"
        name={name}
        mono
        pill={<StatusPill kind="warn" label={t("pn.st.unreachable")} />}
        line={[
          bot.lastOkUnix ? t("pn.down.for", { time: minutesText(t, (now / 1000 - bot.lastOkUnix) / 60) }) : t("pn.down.now"),
          t("pn.down.why"),
          ...(waiting ? [t.n("pn.down.wait", week.queued)] : []),
        ].join(sep)}
        actions={
          <>
            {retryBtn}
            <a className={buttonClass("secondary", "md")} href={t("pn.proxy.url")} target="_blank" rel="noopener noreferrer">
              {t("pn.proxy")}
            </a>
          </>
        }
      />
    ),
    conflict: (
      <BotHead
        tone="sand"
        name={name}
        mono
        pill={<StatusPill kind="warn" label={t("pn.st.conflict")} />}
        line={t("pn.conflict.body")}
        actions={
          <>
            {retryBtn}
            {replaceBtn}
          </>
        }
      />
    ),
  }[look];

  return (
    <section className="card nt-bot">
      {head}
      {notStarted && (
        <p className="nt-err" role="alert">
          <G d={NT.warn} size={16} />
          <span>
            {slots(t("pn.notStarted"), {
              bot: (
                <a className="an-lk" href={`https://t.me/${bot.username}`} target="_blank" rel="noopener noreferrer">
                  {name}
                </a>
              ),
            })}
          </span>
        </p>
      )}
      {owner && (look === "unauthorized" || replacing) && <TokenForm onCancel={replacing ? () => setReplacing(false) : undefined} onDone={() => setReplacing(false)} />}
      {look !== "conflict" && (
        <div className="nt-cnt" role="group" aria-label={t("pn.cnt.aria")}>
          <span className="nt-cl">{t("pn.cnt.title")}</span>
          <div>
            <b className="mono">{week.sent}</b>
            <span>{t("pn.cnt.sent")}</span>
          </div>
          <div className={cx(waiting && "warn")}>
            <b className="mono">{week.queued}</b>
            <span>{t("pn.cnt.queued")}</span>
          </div>
          <div>
            <b className="mono">{week.failed}</b>
            <span>{t("pn.cnt.failed")}</span>
          </div>
          <div>
            <b className="mono">{week.blocked}</b>
            <span>{t("pn.cnt.blocked")}</span>
          </div>
        </div>
      )}
      {asking && (
        <SxWindow
          open
          onOpenChange={(o) => !o && setAsking(false)}
          title={t("pn.dRep.t")}
          shot="pn-replace"
          footer={
            <>
              <Button size="lg" onClick={() => setAsking(false)}>
                {t("common.cancel")}
              </Button>
              <Button
                size="lg"
                variant="primary"
                onClick={() => {
                  setAsking(false);
                  setReplacing(true);
                }}
              >
                {t("pn.dRep.go")}
              </Button>
            </>
          }
        >
          <p className="sx-dp">{bot.linkedPeople > 0 ? t.n("pn.dRep.body", bot.linkedPeople) : t("pn.dRep.body0")}</p>
        </SxWindow>
      )}
    </section>
  );
}

/** The failures: when one opens and closes, how often, who hears of it, the owner's draft, the text and how it reads before and after. */
function Incidents({ settings, owner }: { settings: NoticeSettings; owner: boolean }) {
  const t = useT();
  const lang = useLang();
  const { setIncidents, setDrafts } = usePeopleNotifyActions();
  const samples = useQuery(noticeSamplesQuery(lang)).data ?? {};
  const inc = settings.incidents!;
  const dr = settings.drafts!;
  const [own, setOwn] = useState<string | null>(null);
  const [ownBad, setOwnBad] = useState(false);
  const put = (p: Partial<IncidentSettings>) => setIncidents.mutate(p);
  const templates = ["incident_all_down", "incident_template_2", "incident_template_3"].map((k) => samples[k] ?? "");
  const ownText = own ?? inc.own;
  const saveOwn = () => {
    if (own === null) return;
    const v = own.trim();
    if (v.length > 300 || /https?:\/\/|www\.|t\.me\/|tg:\/\//i.test(v)) return setOwnBad(true);
    setOwnBad(false);
    setOwn(null);
    if (v !== inc.own) put({ own: v });
  };
  return (
    <NtSec tone="sand" d={NT.bolt} title={t("pn.inc.title")} lead={t("pn.inc.lead")}>
      <Rows className="nt-rows">
        <Row label={t("pn.inc.open.l")}>
          <span className="nt-inl">{slots(t("pn.inc.open.phrase"), { n: <NumIn value={inc.openAfterMin} min={1} max={240} disabled={!owner} onCommit={(n) => put({ openAfterMin: n })} /> })}</span>
        </Row>
        <Row label={t("pn.inc.rec.l")}>
          <span className="nt-inl">{slots(t("pn.inc.rec.phrase"), { n: <NumIn value={inc.recoverMin} min={0} max={60} disabled={!owner} onCommit={(n) => put({ recoverMin: n })} /> })}</span>
        </Row>
        <Row label={t("pn.inc.cool.l")}>
          <span className="nt-inl">{slots(t("pn.inc.cool.phrase"), { n: <NumIn value={inc.cooldownMin} min={0} max={1440} disabled={!owner} onCommit={(n) => put({ cooldownMin: n })} /> })}</span>
        </Row>
        <Row label={t("pn.inc.scope.l")}>
          <Segmented
            className="nt-seg"
            aria-label={t("pn.inc.scope.l")}
            value={inc.scope as "affected" | "group" | "all"}
            disabled={!owner}
            onValueChange={(scope) => put({ scope })}
            options={(["affected", "group", "all"] as const).map((v) => ({ value: v, label: t(`pn.scope.${v}`) }))}
          />
        </Row>
        <Row label={t("pn.inc.draft.l")}>
          <div className="nt-col">
            <span className="nt-inl">
              {slots(t("pn.draft.phrase"), { n: <NumIn value={dr.ttlMin} min={1} max={1440} disabled={!owner} onCommit={(ttlMin) => setDrafts.mutate({ ttlMin })} /> })}
            </span>
            <Segmented
              className="nt-seg"
              aria-label={t("pn.draft.aria")}
              value={dr.autoSend ? "send" : "burn"}
              disabled={!owner}
              onValueChange={(v) => setDrafts.mutate({ autoSend: v === "send" })}
              options={[
                { value: "burn", label: t("pn.draft.burn") },
                { value: "send", label: t("pn.draft.send") },
              ]}
            />
            <span className="nt-hint">{t(dr.autoSend ? "pn.draft.sendHint" : "pn.draft.burnHint")}</span>
          </div>
        </Row>
        <Row label={t("pn.inc.text.l")} hint={t("pn.inc.text.hint")}>
          <div className="nt-tpl" role="radiogroup" aria-label={t("pn.tpl.aria")}>
            {templates.map((text, i) => (
              <button key={i} type="button" role="radio" className="nt-tp" aria-checked={inc.template === i + 1} disabled={!owner} onClick={() => put({ template: i + 1 })}>
                <i aria-hidden />
                <span>{text}</span>
              </button>
            ))}
          </div>
          <div className="nt-add">
            <input
              className={cx("an-i", ownBad && "nt-bad")}
              maxLength={300}
              dir="auto"
              value={ownText}
              disabled={!owner}
              placeholder={t("pn.own.ph")}
              aria-label={t("pn.own.aria")}
              aria-invalid={ownBad || undefined}
              onChange={(e) => setOwn(e.target.value)}
              onBlur={saveOwn}
              onKeyDown={(e) => e.key === "Enter" && e.currentTarget.blur()}
            />
            {ownBad && (
              <p className="nt-err" role="alert">
                <G d={NT.warn} size={16} />
                {t("pn.own.bad")}
              </p>
            )}
          </div>
          <div className="nt-edit">
            <div className="nt-bub sm">
              <span className="nt-bf">{t("pn.edit.first")}</span>
              <div dir="auto">{ownText.trim() || templates[inc.template - 1]}</div>
            </div>
            <G d={NT.arrow} size={16} className="nt-arr" />
            <div className="nt-bub sm">
              <span className="nt-bf">{t("pn.edit.after")}</span>
              <div dir="auto">{samples.incident_fixed}</div>
            </div>
          </div>
        </Row>
      </Rows>
    </NtSec>
  );
}

/** The limit of chats of everybody, the journal's retention and the pause between the owner's broadcasts (0 is none). */
function General({ settings, bot, owner }: { settings: NoticeSettings; bot: PeopleBot; owner: boolean }) {
  const t = useT();
  const { setLimit, setJournal, setGap } = usePeopleNotifyActions();
  const jr = settings.journal!;
  const bc = settings.broadcast;
  return (
    <NtSec tone="none" d={NT.lines} title={t("pn.gen.title")}>
      <Rows className="nt-rows">
        <Row label={t("pn.lim.l")}>
          <span className="nt-inl">{slots(t("pn.lim.phrase"), { n: <NumIn value={bot.chatLimit} min={1} max={10} disabled={!owner} onCommit={(n) => setLimit.mutate(n)} /> })}</span>
        </Row>
        <Row label={t("pn.jr.l")}>
          <span className="nt-inl">{slots(t("pn.jr.phrase"), { n: <NumIn value={jr.days} min={7} max={365} disabled={!owner} onCommit={(days) => setJournal.mutate({ days })} /> })}</span>
        </Row>
        {bc && (
          <Row label={t("pn.gap.l")}>
            <span className="nt-inl">{slots(t("pn.gap.phrase"), { n: <NumIn value={bc.gapMin} min={0} max={1440} disabled={!owner} onCommit={(gapMin) => setGap.mutate({ gapMin })} /> })}</span>
          </Row>
        )}
      </Rows>
    </NtSec>
  );
}

/** The switch-off at the bottom, apart from the rest: how many people it cuts off and what happens after, asked once more in a window. */
function Danger({ bot, open }: { bot: PeopleBot; open: boolean }) {
  const t = useT();
  const { clearBot } = usePeopleNotifyActions();
  const [asking, setAsking] = useState(open);
  const body = t.n("pn.dng.body", bot.linkedPeople);
  return (
    <section className="card nt-dng">
      <div>
        <b>{t("pn.dng.t")}</b>
        <span>{body}</span>
      </div>
      <Button size="lg" className="nt-dbtn" onClick={() => setAsking(true)}>
        {t("pn.dng.go")}
      </Button>
      {asking && (
        <SxWindow
          open
          onOpenChange={(o) => !o && !clearBot.isPending && setAsking(false)}
          title={t("pn.dng.ask")}
          shot="pn-clear"
          footer={
            <>
              <Button size="lg" disabled={clearBot.isPending} onClick={() => setAsking(false)}>
                {t("common.cancel")}
              </Button>
              <Button size="lg" variant="primary" className="sx-dng" disabled={clearBot.isPending} onClick={() => clearBot.mutate(undefined, { onSuccess: () => setAsking(false) })}>
                {clearBot.isPending && <Spin />}
                {t("pn.dng.go")}
              </Button>
            </>
          }
        >
          <p className="sx-dp">{body}</p>
        </SxWindow>
      )}
    </section>
  );
}

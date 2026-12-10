import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { Fragment, useEffect, useState, type ReactNode } from "react";
import { QrCode } from "@/components/qr-code";
import { Button, buttonClass } from "@/components/ui/button";
import { Modal } from "@/components/ui/modal";
import { QueryError } from "@/components/ui/query-error";
import { Segmented } from "@/components/ui/segmented";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { DeviceKind } from "@/gen/mistgate/admin/v1/user_pb";
import { cx } from "@/lib/cx";
import { dayLabel, useFmt, type Fmt } from "@/lib/format";
import { meQuery } from "@/lib/session";
import { useNow } from "@/lib/time";
import {
  APP,
  noticeSettingsQuery,
  peopleBotQuery,
  personChatsQuery,
  personHistoryQuery,
  personOffQuery,
  TG,
  usePersonNotifyActions,
  type HistoryFilter,
  type HistoryItem,
  type PersonChats,
  type PersonLink,
} from "@/lib/usernotify";
import { slots } from "@/screens/settings-pages/sx-bits";
import { NT } from "@/screens/settings-pages/people-notify-kinds";
import { deviceName, platformGlyph } from "./link-devices";
import type { DeviceN, UserN } from "./model";
import { AppLink } from "./nav";
import { useTx, type Key, type Tx } from "./t";
import { ConfirmModal, Check } from "./ui";
import { CopyBtn, G, P } from "./user-bits";
import "./user-notify.css";

/**
 * The person's tab "Notifications" (the board's PnNt, view "user", states u0-u4): the two channels side by side (Telegram: no bot, not
 * linked, waiting for the link, the chats; the Mistgate app: which devices get the events), the history of what went to the person and
 * how each one ended, and what is set for this person alone. The owner and a helper hand out links and look after the chats; only the
 * owner changes the person's own settings; an observer reads. `demo` is for the dev-kit scenes: a link in memory, a filter, a window.
 */
export type UserNotifyDemo = { link?: PersonLink; filter?: HistoryFilter; dialog?: "limit" | "add" | "unlink" };

/** The kinds in the order of the table of the settings (the server's order). */
const KINDS = ["expiry_soon", "expired", "quota_warn", "quota_over", "restored", "link_rotated", "device_removed", "awg_reconfig", "tg_key_changed", "device_limit", "incident_all_down", "incident_key_down", "incident_primary_down", "torrent"];
/** What the app shows by itself (spec §6a), so the panel does not send it there: the noun of the line that says so. */
const APP_KNOWS: Record<string, Key> = { expiry_soon: "un.o.appTerm", expired: "un.o.appTerm", quota_warn: "un.o.appTraffic", quota_over: "un.o.appTraffic", restored: "un.o.appSelf", link_rotated: "un.o.appSelf", device_removed: "un.o.appSelf", awg_reconfig: "un.o.appSelf", tg_key_changed: "un.o.appSelf", device_limit: "un.o.appSelf" };

const kindTitle = (t: Tx, kind: string) => t.opt(`pn.k.${kind}.t`) ?? kind;

export function UserNotifyTab({ user, devices, demo = {} }: { user: UserN; devices: DeviceN[]; demo?: UserNotifyDemo }) {
  const role = useQuery(meQuery).data?.admin?.role;
  const owner = role === Role.OWNER;
  const readonly = role === Role.READONLY;
  // a pending link is watched closely: the card turns into the chat the moment the person opens it
  const chats = useQuery({ ...personChatsQuery(user.id), refetchInterval: (q) => (q.state.data?.pendingExpiresUnix ? 3000 : 30_000) });
  return (
    <div className="nt-tab">
      <div className="nt-chg2">
        <TelegramCard user={user} q={chats} owner={owner} canLink={!readonly} demo={demo} />
        <AppCard devices={devices} />
      </div>
      <div className="nt-ug">
        <div className="nt-col1">
          <History user={user} devices={devices} initialFilter={demo.filter} />
        </div>
        <div className="nt-col2">
          <Overrides user={user} chats={chats.data} owner={owner} demo={demo} />
        </div>
      </div>
    </div>
  );
}

/** A card's head: the tinted glyph, the title and the state at the end. */
function Head({ tone, d, title, pill }: { tone: string; d: string; title: string; pill?: ReactNode }) {
  return (
    <div className="nt-chh">
      <span className={cx("nt-ic", tone)} aria-hidden>
        <G d={d} size={15} stroke={1.5} />
      </span>
      <h3>{title}</h3>
      {pill}
    </div>
  );
}

const Pill = ({ tone, children }: { tone?: "ok" | "warn"; children: ReactNode }) => (
  <span className={cx("up-pill nt-chp", tone)}>
    <i aria-hidden />
    {children}
  </span>
);

/** "today", "yesterday" or the date: the three ways the chat lines say a day. */
function dayOf(unix: number, now: Date): "today" | "yesterday" | null {
  const d = new Date(unix * 1000);
  const same = (a: Date, b: Date) => a.getFullYear() === b.getFullYear() && a.getMonth() === b.getMonth() && a.getDate() === b.getDate();
  if (same(d, now)) return "today";
  if (same(d, new Date(now.getFullYear(), now.getMonth(), now.getDate() - 1))) return "yesterday";
  return null;
}
const longDate = (fmt: Fmt, unix: number) => new Date(unix * 1000).toLocaleDateString(fmt.locale, { day: "numeric", month: "long" });

function chatLine(t: Tx, fmt: Fmt, linked: number, last: number) {
  const now = new Date();
  const l = dayOf(linked, now);
  const since = l === "today" ? t("un.tg.sinceToday") : l === "yesterday" ? t("un.tg.sinceYesterday") : t("un.tg.since", { date: longDate(fmt, linked) });
  const s = last > 0 ? dayOf(last, now) : null;
  const lastText = last === 0 ? t("un.tg.lastNever") : s === "today" ? t("un.tg.lastToday", { time: fmt.clock(last) }) : s === "yesterday" ? t("un.tg.lastYesterday", { time: fmt.clock(last) }) : t("un.tg.last", { date: longDate(fmt, last) });
  return `${since} · ${lastText}`;
}

const langName = (fmt: Fmt, code: string) => {
  try {
    return new Intl.DisplayNames(fmt.locale, { type: "language" }).of(code) ?? code;
  } catch {
    return code;
  }
};

function TelegramCard({ user, q, owner, canLink, demo }: { user: UserN; q: { data?: PersonChats; isPending: boolean; isError: boolean; error: unknown; refetch: () => unknown }; owner: boolean; canLink: boolean; demo: UserNotifyDemo }) {
  const t = useTx();
  const fmt = useFmt();
  const act = usePersonNotifyActions(user.id);
  const [link, setLink] = useState<(PersonLink & { seen?: boolean }) | null>(demo.link ?? null);
  const [asking, setAsking] = useState<string | null>(demo.dialog === "unlink" ? (q.data?.chats[0]?.id ?? null) : null);
  const c = q.data;
  const name = user.name;
  // The code lives in this card alone, and only for the server's own pending link (the same expiry). Once the list has shown that link
  // (it may lag the answer by a render), any other answer drops the code for good: used, withdrawn, run out or another admin's new link.
  const ours = !!link && !!c && c.pendingExpiresUnix === link.expiresUnix;
  if (link && ours && !link.seen) setLink({ ...link, seen: true });
  if (link?.seen && c && !ours) setLink(null);

  if (!c) {
    return (
      <section className="up-card nt-chc">
        <Head tone="sky" d={NT.plane} title={t("un.tg.title")} />
        {q.isError ? <QueryError error={q.error} onRetry={() => void q.refetch()} compact /> : <p className="nt-hint">{t("common.loading")}</p>}
      </section>
    );
  }
  if (!c.botConfigured) {
    return (
      <section className="up-card nt-chc">
        <Head tone="" d={NT.plane} title={t("un.tg.title")} />
        <div className="nt-empty">
          <p>{t("un.tg.nobot")}</p>
          {owner && (
            <AppLink to="/settings/$section" params={{ section: "notify" }} className={buttonClass("secondary", "md")}>
              {t("un.tg.nobotGo")}
            </AppLink>
          )}
        </div>
      </section>
    );
  }

  const n = c.chats.length;
  const limit = c.chatLimit;
  const shown = ours ? link : null;
  const waiting = shown ? "live" : c.pendingExpiresUnix > 0 ? "made" : null;
  // the answer is taken out of the mutation at once, so the code is kept nowhere else; a failure is told by the toast
  const begin = () =>
    act.beginLink.mutateAsync().then(
      (l) => {
        setLink(l);
        act.beginLink.reset();
      },
      () => {},
    );
  const cancel = () => act.cancelLink.mutate(undefined, { onSuccess: () => setLink(null) });
  const busy = act.beginLink.isPending || act.cancelLink.isPending;
  const pill = n > 0 ? <Pill tone="ok">{t("un.tg.count", { n, limit })}</Pill> : waiting ? <Pill tone="warn">{t("un.tg.waiting")}</Pill> : <Pill>{t("un.tg.off")}</Pill>;
  const expired = () => {
    setLink(null);
    void q.refetch();
  };
  const wait = waiting && <LinkWait name={name} link={shown} until={c.pendingExpiresUnix} canLink={canLink} busy={busy} onAgain={begin} onCancel={cancel} onExpired={expired} />;
  const asked = c.chats.find((x) => x.id === asking);

  return (
    <section className="up-card nt-chc">
      <Head tone="sky" d={NT.plane} title={t("un.tg.title")} pill={pill} />
      {n === 0 ? (
        (wait ?? (
          <div className="nt-empty">
            <p>{t(canLink ? "un.tg.none" : "un.tg.noneRo", { name })}</p>
            {canLink && (
              <Button variant="primary" size="lg" disabled={busy} onClick={begin}>
                {t("un.tg.create", { name })}
              </Button>
            )}
            <p className="nt-priv">
              <G d={P.lock} size={14} />
              {t("un.tg.priv", { name })}
            </p>
          </div>
        ))
      ) : (
        <>
          <div className="nt-chats">
            {c.chats.map((ch) => (
              <div className="nt-cr" key={ch.id} data-chat={ch.id}>
                <span className="nt-lc2 mono">{ch.lang.toUpperCase()}</span>
                <div className="nt-crt">
                  <b>{t("un.tg.chat", { lang: langName(fmt, ch.lang) })}</b>
                  <span>{chatLine(t, fmt, ch.linkedUnix, ch.lastSentUnix)}</span>
                  {ch.muted && <span className="up-tag nt-mtag">{t("un.tg.muted")}</span>}
                </div>
                {canLink && (
                  <div className="nt-cra">
                    <Button size="md" disabled={act.testChat.isPending && act.testChat.variables === ch.id} onClick={() => act.testChat.mutate(ch.id)}>
                      {t("un.tg.test")}
                    </Button>
                    <Button size="md" className="nt-ghost" onClick={() => setAsking(ch.id)}>
                      {t("un.tg.unlink")}
                    </Button>
                  </div>
                )}
              </div>
            ))}
          </div>
          {wait ||
            (canLink && (
              <div className="nt-cf">
                <span>{n < limit ? t("un.tg.more", { n: limit - n }) : t("un.tg.full", { n, limit, name })}</span>
                <Button size="md" disabled={n >= limit || busy} onClick={begin}>
                  <G d={P.link} size={16} />
                  {t("un.tg.link")}
                </Button>
              </div>
            ))}
        </>
      )}
      <ConfirmModal
        open={!!asked}
        onOpenChange={(o) => !o && setAsking(null)}
        title={t("un.tg.unlinkAsk")}
        description={t("un.tg.unlinkBody", { name })}
        confirmLabel={t("un.tg.unlink")}
        danger
        onConfirm={() => act.unlink.mutateAsync(asking ?? "")}
      />
    </section>
  );
}

/** "14:32": minutes and seconds left. */
const mmss = (s: number) => `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;

/**
 * The link handed out (u2): its QR, the link to copy, the time left and that it works once, whom to send it to. After a reload the link is
 * gone (the panel keeps only a hash of its code): the card says until when the one made still works, and offers to make it again.
 */
function LinkWait({ name, link, until, canLink, busy, onAgain, onCancel, onExpired }: { name: string; link: PersonLink | null; until: number; canLink: boolean; busy: boolean; onAgain: () => void; onCancel: () => void; onExpired: () => void }) {
  const t = useTx();
  const fmt = useFmt();
  const now = Math.floor(useNow(1000) / 1000);
  const left = Math.max(0, (link?.expiresUnix ?? until) - now);
  useEffect(() => {
    if (left === 0) onExpired();
    // only the end of the time matters, not a new callback
    // oxlint-disable-next-line react-hooks/exhaustive-deps
  }, [left === 0]);
  const cancelBtn = canLink && (
    <button type="button" className="nt-lk" disabled={busy} onClick={onCancel}>
      {t("un.tg.cancel")}
    </button>
  );
  const live = (
    <p className="nt-live">
      <i aria-hidden />
      {t("un.tg.live", { name })}
    </p>
  );
  if (!link) {
    return (
      <div className="nt-wait bare">
        <div className="nt-wt">
          {live}
          <p className="nt-tm">
            <G d={P.clock} size={16} />
            <span>{slots(t("un.tg.made"), { time: <b className="mono">{fmt.clock(until)}</b> })}</span>
          </p>
          <p className="nt-hint">{t("un.tg.madeHint")}</p>
          {canLink && (
            <div className="nt-cra">
              <Button size="md" variant="primary" disabled={busy} onClick={onAgain}>
                {t("un.tg.again")}
              </Button>
              <Button size="md" className="nt-ghost" disabled={busy} onClick={onCancel}>
                {t("un.tg.cancel")}
              </Button>
            </div>
          )}
        </div>
      </div>
    );
  }
  // the code is shown shortened (the board's "?start=7Qk2…mZ9"); the button copies it whole and the QR holds it whole
  const shown = link.deepLink.replace(/^https?:\/\//, "").replace(/(start=)(\w{4})\w+(\w{3})$/, "$1$2…$3");
  return (
    <div className="nt-wait">
      <QrCode value={link.deepLink} label={t("un.tg.qr", { name })} size={176} />
      <div className="nt-wt">
        {live}
        <div className="nt-url">
          <code className="mono" dir="ltr">
            {shown}
          </code>
          <CopyBtn value={link.deepLink} label={t("un.tg.copy")} />
        </div>
        <p className="nt-tm">
          <G d={P.clock} size={16} />
          <span>{slots(t("un.tg.left"), { time: <b className="mono">{mmss(left)}</b> })}</span>
        </p>
        <p className="nt-hint">{t("un.tg.hint", { name })}</p>
        {cancelBtn}
      </div>
    </div>
  );
}

type AppLook = "ok" | "warn" | "mut" | "none";
const appLook = (d: DeviceN): AppLook => (!d.enrolled ? "none" : d.appNotify === "on" ? "ok" : d.appNotify === "off" ? "warn" : "mut");
const ORDER: Record<AppLook, number> = { ok: 0, warn: 1, mut: 2, none: 3 };

/** The Mistgate app: how many of the person's devices with the app get the events, and each device with its state. */
function AppCard({ devices }: { devices: DeviceN[] }) {
  const t = useTx();
  const app = devices.filter((d) => d.enrolled);
  const on = app.filter((d) => d.appNotify === "on").length;
  const rows = [...devices].sort((a, b) => ORDER[appLook(a)] - ORDER[appLook(b)]);
  const pill = app.length === 0 ? <Pill>{t("un.app.none")}</Pill> : <Pill tone={on === app.length ? "ok" : "warn"}>{t("un.app.count", { n: on, all: app.length })}</Pill>;
  const status = (d: DeviceN, look: AppLook) =>
    look === "ok" ? t("un.app.on") : look === "warn" ? t(d.platform === "ios" || d.platform === "android" ? "un.app.offPhone" : "un.app.off") : look === "mut" ? t("un.app.old") : t("un.app.no");
  return (
    <section className="up-card nt-chc">
      <Head tone="lav" d={NT.phone} title={t("un.app.title")} pill={pill} />
      {rows.length === 0 ? (
        <p className="nt-hint">{t("un.app.empty")}</p>
      ) : (
        <div className="nt-devs">
          {rows.map((d) => {
            const look = appLook(d);
            return (
              <div key={d.id} className={cx("nt-dv", look)}>
                <span className="nt-dvi" aria-hidden>
                  <G d={d.kind === DeviceKind.KEY ? P.key : platformGlyph(d)} size={14} />
                </span>
                <b>{deviceName(d, t)}</b>
                <span className="nt-dvs">
                  <i aria-hidden />
                  {status(d, look)}
                </span>
              </div>
            );
          })}
        </div>
      )}
      <p className="nt-chn">{t("un.app.note")}</p>
    </section>
  );
}

/** The first sentence of a text, cut at `max`, with "…" when there is more (`more` false: only when the sentence itself was cut). */
export function excerpt(text: string, max = 90, more = true): string {
  const s = text.trim();
  const m = /^(.+?)(?:[.!?](?:\s|$)|[。！？])/su.exec(s);
  let x = m ? m[1]! : s;
  const cut = x.length > max;
  if (cut) x = x.slice(0, max - 1).trimEnd();
  return cut || (more && x.length < s.replace(/[.。]$/, "").length) ? `${x}…` : x;
}

type Chip = { tone: "" | "ok" | "bad" | "mut"; text: string };

/**
 * How one notice ended, in plain words for each channel (the board's chips under an event) and the tone of its dot. A row the app alone
 * carried (#122) reads as the app's, never as "not delivered". `withApp` is how many of the person's devices have the app now.
 */
export function outcomeOf(it: HistoryItem, t: Tx, fmt: Fmt, withApp: number): { tone: "" | "bad" | "mut"; chips: Chip[] } {
  const n = it.notice!;
  const tg = (n.channels & TG) !== 0;
  const app = (n.channels & APP) !== 0;
  if (n.approval === "pending") return { tone: "", chips: [{ tone: "", text: t("un.o.pending") }] };
  if (n.result === "dismissed") return { tone: "mut", chips: [{ tone: "mut", text: t("un.o.dismissed") }] };
  if (n.result === "expired") return { tone: "mut", chips: [{ tone: "mut", text: t("un.o.expired") }] };
  if (n.result === "skipped_stale") return { tone: "mut", chips: [{ tone: "mut", text: t("un.o.stale") }] };
  const chips: Chip[] = [];
  let bad = false;
  if (tg) {
    if (n.result === "") chips.push({ tone: "", text: t("un.o.tgWait") });
    else if (n.result === "sent") {
      if (it.restoredUnix > 0) chips.push({ tone: "ok", text: t("un.o.tgEdited", { time: fmt.clock(it.restoredUnix) }) });
      else chips.push({ tone: "ok", text: n.telegramSent > 0 ? t.n("un.o.tg", n.telegramSent) : t("un.o.tgSent") });
    } else if (n.result === "dropped") {
      bad = true;
      chips.push({ tone: "bad", text: n.attempts > 0 ? t.n("un.o.tgDropped", n.attempts) : t("un.o.tgDropped0") });
    } else if (n.result === "unlinked") {
      bad = true;
      chips.push({ tone: "bad", text: t("un.o.tgUnlinked") });
    }
  } else if (it.wantedChannels & TG) chips.push({ tone: "mut", text: t("un.o.tgNone") });
  // what the app shows by itself it may not take from the panel: said so, unless a device did take it
  const knows = APP_KNOWS[n.kind];
  if (app && n.appTaken > 0) chips.push({ tone: "ok", text: n.appTaken >= withApp ? t("un.o.app") : t.n("un.o.appTaken", n.appTaken, { m: withApp }) });
  else if ((app || it.wantedChannels & APP) && knows) chips.push({ tone: "mut", text: t(knows) });
  else if (app) chips.push({ tone: "mut", text: t("un.o.appNone") });
  else if (it.wantedChannels & APP) chips.push({ tone: "mut", text: t("un.o.appNo") });
  // what reached the person first, the quiet lines after (the board)
  return { tone: bad ? "bad" : "", chips: [...chips.filter((c) => c.tone !== "mut"), ...chips.filter((c) => c.tone === "mut")] };
}

/** The title of an event: the kind, a failure with its nodes, a broadcast with the start of its text. */
export function titleOf(it: HistoryItem, t: Tx): string {
  const n = it.notice!;
  if (n.kind === "broadcast") return t("un.h.cast", { text: t("un.h.q", { text: excerpt(it.text, 40, false) }) });
  if (n.kind.startsWith("incident_") && it.nodes.length > 0) return t("un.h.inc", { nodes: it.nodes.join(", ") });
  return kindTitle(t, n.kind);
}

const QUIET = new Set(["dismissed", "expired", "skipped_stale"]);
/** The board's mark before each chip: a tick, a cross, a dash; a clock for what is still under way. */
const CHIP_GLYPH: Record<Chip["tone"], string> = { ok: P.check, bad: "M7 7l10 10M17 7 7 17", mut: P.minus, "": P.clock };

/** What went to the person, by day, newest first: "All" or "Not delivered · N", 30 at a time. */
function History({ user, devices, initialFilter }: { user: UserN; devices: DeviceN[]; initialFilter?: HistoryFilter }) {
  const t = useTx();
  const fmt = useFmt();
  const [filter, setFilter] = useState<HistoryFilter>(initialFilter ?? "");
  const q = useInfiniteQuery(personHistoryQuery(user.id, filter, t.lang));
  const days = useQuery(noticeSettingsQuery).data?.journal?.days || 30;
  const items = q.data?.pages.flatMap((p) => p.items) ?? [];
  const nd = q.data?.pages[0]?.notDelivered ?? 0;
  const withApp = devices.filter((d) => d.enrolled).length; // an old app takes broadcasts too (the board: "2 devices of 3")
  const empty = q.isSuccess && filter === "" && items.length === 0;
  const now = new Date(useNow(60_000));

  // one day heading over the events of that day
  const groups: { day: string; rows: HistoryItem[] }[] = [];
  for (const it of items) {
    const day = dayLabel(t, fmt, it.notice!.createdUnix, now);
    if (groups.at(-1)?.day === day) groups.at(-1)!.rows.push(it);
    else groups.push({ day, rows: [it] });
  }

  return (
    <section className="up-card nt-hist" data-testid="notice-history">
      <div className="nt-hh">
        <div>
          <h3>{t("un.h.title")}</h3>
          <p>{empty ? t("un.h.empty") : t.n("un.h.lead", days, { name: user.name })}</p>
        </div>
        {!empty && (
          <Segmented
            className="nt-seg"
            aria-label={t("un.h.filter")}
            value={filter}
            onValueChange={setFilter}
            options={[
              { value: "", label: t("un.h.all") },
              { value: "not_delivered", label: t("un.h.nd", { n: nd }) },
            ]}
          />
        )}
      </div>
      {q.isError && <QueryError error={q.error} onRetry={() => void q.refetch()} compact />}
      {q.isPending && <p className="nt-hint">{t("common.loading")}</p>}
      {q.isSuccess && !empty && items.length === 0 && <p className="nt-hint">{t("un.h.allOk")}</p>}
      {groups.length > 0 && (
        <div className="nt-tl">
          {groups.map((g) => (
            <Fragment key={g.day}>
              <p className="nt-day">{g.day}</p>
              {g.rows.map((it) => {
                const n = it.notice!;
                const o = outcomeOf(it, t, fmt, withApp);
                const quiet = QUIET.has(n.result);
                return (
                  <div key={n.id} className={cx("nt-ev", o.tone)} data-notice={n.id}>
                    <span className="nt-evt mono">{fmt.clock(n.createdUnix)}</span>
                    <i className="nt-evd" aria-hidden />
                    <div className="nt-evb">
                      <b>{titleOf(it, t)}</b>
                      {it.text && n.kind !== "broadcast" && !quiet && <p dir="auto">{t("un.h.q", { text: excerpt(it.text) })}</p>}
                      <div className="nt-evc">
                        {o.chips.map((c) => (
                          <span key={c.text} className={cx("nt-och", c.tone)}>
                            <G d={CHIP_GLYPH[c.tone]} size={12} stroke={2} />
                            {c.text}
                          </span>
                        ))}
                      </div>
                    </div>
                  </div>
                );
              })}
            </Fragment>
          ))}
        </div>
      )}
      {q.hasNextPage && (
        <Button size="md" className="nt-more" disabled={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()}>
          {t("un.h.more")}
        </Button>
      )}
    </section>
  );
}

/** "Only for alice": the person's own chat limit and the kinds switched off for them alone. The owner changes them. */
function Overrides({ user, chats, owner, demo }: { user: UserN; chats?: PersonChats; owner: boolean; demo: UserNotifyDemo }) {
  const t = useTx();
  const name = user.name;
  const act = usePersonNotifyActions(user.id);
  // until the list is read, nothing changes it: a save sends the whole list, and an unread one would wipe what is off
  const offQ = useQuery(personOffQuery(user.id));
  const off = offQ.data?.off;
  const global = useQuery({ ...peopleBotQuery, refetchInterval: false }).data?.chatLimit ?? chats?.chatLimit ?? 3;
  const [dialog, setDialog] = useState<"limit" | "add" | null>(demo.dialog === "limit" || demo.dialog === "add" ? demo.dialog : null);
  const own = chats?.chatLimitOverride ?? 0;
  return (
    <section className="up-card nt-ovc">
      <h3>{t("un.ov.title", { name })}</h3>
      <div className="nt-ov">
        <div>
          <b>{t("un.ov.limit")}</b>
          <span>
            <span className="mono">{chats?.chatLimit ?? global}</span> {own > 0 ? t("un.ov.own", { n: global }) : t("un.ov.same")}
          </span>
        </div>
        {owner && (
          <button type="button" className="nt-lk" onClick={() => setDialog("limit")}>
            {t("un.ov.edit")}
          </button>
        )}
      </div>
      <div className="nt-ov">
        <div>
          <b>{t("un.ov.off", { name })}</b>
          <span className="nt-chips">
            {offQ.isError && <QueryError error={offQ.error} onRetry={() => void offQ.refetch()} compact />}
            {!off && !offQ.isError && <span className="text-muted">{t("common.loading")}</span>}
            {off?.length === 0 && <span className="text-muted">{t("un.ov.offNone")}</span>}
            {off?.map((k) => (
              <span key={k} className="up-tag" data-kind={k}>
                {kindTitle(t, k)}
                {owner && (
                  <button type="button" aria-label={t("un.ov.back")} title={t("un.ov.back")} disabled={act.setOff.isPending || !offQ.isSuccess} onClick={() => act.setOff.mutate(off!.filter((x) => x !== k))}>
                    ×
                  </button>
                )}
              </span>
            ))}
          </span>
        </div>
        {owner && off && off.length < KINDS.length && (
          <button type="button" className="nt-lk" disabled={!offQ.isSuccess} onClick={() => setDialog("add")}>
            {t("un.ov.add")}
          </button>
        )}
      </div>
      <p className="nt-chn">{t("un.ov.note")}</p>
      {dialog === "limit" && <LimitDialog name={name} value={own || global} own={own} global={global} onClose={() => setDialog(null)} onSave={(n) => act.setLimit.mutateAsync(n)} />}
      {dialog === "add" && off && <AddOffDialog name={name} off={off} onClose={() => setDialog(null)} onSave={(picked) => act.setOff.mutateAsync(KINDS.filter((k) => off.includes(k) || picked.includes(k)))} />}
    </section>
  );
}

/** "Change": the number of chats this person may link, 1 to 10, or back to the limit of everybody. */
function LimitDialog({ name, value, own, global, onClose, onSave }: { name: string; value: number; own: number; global: number; onClose: () => void; onSave: (n: number) => Promise<unknown> }) {
  const t = useTx();
  const [draft, setDraft] = useState(String(value));
  const [busy, setBusy] = useState(false);
  const n = Number(draft.trim());
  const ok = /^\d+$/.test(draft.trim()) && n >= 1 && n <= 10;
  const save = async (v: number) => {
    setBusy(true);
    try {
      await onSave(v);
      onClose();
    } catch {
      // the toast says why; the window stays
    } finally {
      setBusy(false);
    }
  };
  return (
    <Modal
      open
      onOpenChange={(o) => !o && !busy && onClose()}
      title={t("un.dl.t", { name })}
      closeLabel={t("common.close")}
      footer={
        <>
          {own > 0 && (
            <Button variant="ghost" disabled={busy} onClick={() => void save(0)}>
              {t("un.dl.same", { n: global })}
            </Button>
          )}
          <Button variant="ghost" disabled={busy} onClick={onClose}>
            {t("users.cancel")}
          </Button>
          <Button variant="primary" disabled={busy || !ok} onClick={() => void save(n)}>
            {t("un.dl.save")}
          </Button>
        </>
      }
    >
      <div className="nt-dlg">
        <p>{t("un.dl.body", { name, n: global })}</p>
        <input
          className="an-i mono nt-num h-10 rounded-field border border-line bg-surface px-3 text-center"
          inputMode="numeric"
          dir="ltr"
          aria-label={t("un.dl.field")}
          aria-invalid={!ok || undefined}
          value={draft}
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => e.key === "Enter" && ok && void save(n)}
        />
        <p className={cx("nt-hint", !ok && "text-danger-text")}>{t("un.dl.field")}</p>
      </div>
    </Modal>
  );
}

/** "Add": the kinds not yet off for this person, to tick and switch off for them alone; onSave gets the ticked ones. */
function AddOffDialog({ name, off, onClose, onSave }: { name: string; off: string[]; onClose: () => void; onSave: (kinds: string[]) => Promise<unknown> }) {
  const t = useTx();
  const [picked, setPicked] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const flip = (k: string) => setPicked((p) => (p.includes(k) ? p.filter((x) => x !== k) : [...p, k]));
  const save = async () => {
    setBusy(true);
    try {
      await onSave(picked);
      onClose();
    } catch {
      // the toast says why; the window stays
    } finally {
      setBusy(false);
    }
  };
  return (
    <Modal
      open
      onOpenChange={(o) => !o && !busy && onClose()}
      title={t("un.da.t", { name })}
      closeLabel={t("common.close")}
      footer={
        <>
          <Button variant="ghost" disabled={busy} onClick={onClose}>
            {t("users.cancel")}
          </Button>
          <Button variant="primary" disabled={busy || picked.length === 0} onClick={() => void save()}>
            {t("un.da.go")}
          </Button>
        </>
      }
    >
      <div className="nt-dlg">
        <p>{t("un.da.body", { name })}</p>
        <div className="nt-kl">
          {KINDS.filter((k) => !off.includes(k)).map((k) => (
            // the row is a larger target for the pointer; the box itself is the control a keyboard reaches
            // oxlint-disable-next-line jsx-a11y/click-events-have-key-events, jsx-a11y/no-static-element-interactions
            <div key={k} className="nt-kr2 flex min-h-9 cursor-pointer items-center gap-3 rounded-lg px-2 text-[13px] hover:bg-step" onClick={() => flip(k)}>
              <Check checked={picked.includes(k)} onCheckedChange={() => flip(k)} label={kindTitle(t, k)} />
              <span>{kindTitle(t, k)}</span>
            </div>
          ))}
        </div>
      </div>
    </Modal>
  );
}

import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { useMemo, useState } from "react";
import { DefaultMark } from "@/components/brand";
import { Button } from "@/components/ui/button";
import { Modal } from "@/components/ui/modal";
import { Segmented } from "@/components/ui/segmented";
import { Select } from "@/components/ui/select";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { UserSort } from "@/gen/mistgate/admin/v1/user_pb";
import { users as usersApi } from "@/lib/api";
import { cx } from "@/lib/cx";
import { useFmt } from "@/lib/format";
import { meQuery } from "@/lib/session";
import { useNow } from "@/lib/time";
import {
  APP,
  BROADCAST_MAX,
  broadcastCheckQuery,
  countedOf,
  broadcastQuery,
  errorCodeOf,
  noticeSettingsQuery,
  peopleBotQuery,
  textProblem,
  trimText,
  TG,
  useSendBroadcast,
  type Audience,
  type BroadcastSummary,
} from "@/lib/usernotify";
import { NT } from "@/screens/settings-pages/people-notify-kinds";
import { Row, Rows, SxRoot } from "@/screens/settings-pages/sx-bits";
import { usersPageN } from "./model";
import { AppLink } from "./nav";
import { groupsQuery } from "./rpc";
import { useTx, type Tx } from "./t";
import { Check, useDebounced } from "./ui";
import { G, P } from "./user-bits";
import { useUnsaved } from "@/lib/unsaved";
import "@/screens/settings-pages/people-notify.css";
import "./user.css";
import "./broadcast.css";

/**
 * Users -> Broadcast to people (/users/broadcast; the board's PnNt view "cast", states c0-c5): to whom (everybody, a group, chosen people),
 * by which channels (each with the people it reaches, and apart the people none of them reaches), with a sound or silent, the text with its
 * count and what is wrong with it, and the preview in Telegram and in the app beside it. The button says how many people get it, and why it
 * cannot go when it cannot (the pause, the text, nobody). After the send the progress in Telegram, then the result by channel. Only the owner
 * sends; the others see the numbers. `demo` is for the dev-kit scenes: a text, a choice, a broadcast just sent, the window of the chosen.
 */
export type BroadcastDemo = { text?: string; audience?: Audience; groupId?: string; picked?: [string, string][]; channels?: number; loud?: boolean; sent?: Sent; picking?: boolean };
type Sent = { id: string; who: string };

const short = (s: string, n: number) => ([...s].length > n ? `${[...s].slice(0, n - 1).join("")}…` : s);

export function BroadcastScreen({ demo = {} }: { demo?: BroadcastDemo }) {
  const t = useTx();
  const fmt = useFmt();
  const nowSec = Math.floor(useNow() / 1000);
  const owner = useQuery(meQuery).data?.admin?.role === Role.OWNER;
  const groups = useQuery(groupsQuery).data ?? [];
  const gap = useQuery(noticeSettingsQuery).data?.broadcast?.gapMin;
  const botName = useQuery(peopleBotQuery).data?.username || "bot";

  const [text, setText] = useState(demo.text ?? "");
  const [audience, setAudience] = useState<Audience>(demo.audience ?? "all");
  const [groupId, setGroupId] = useState(demo.groupId ?? "");
  const [picked, setPicked] = useState(() => new Map(demo.picked ?? []));
  const [picking, setPicking] = useState(!!demo.picking);
  const [channels, setChannels] = useState(demo.channels ?? TG | APP);
  const [loud, setLoud] = useState(!!demo.loud);
  const [sent, setSent] = useState<Sent | null>(demo.sent ?? null);
  // the server found a link the screen did not: said under the text until the text changes
  const [serverLink, setServerLink] = useState(false);
  useUnsaved(!sent && (audience !== "all" || groupId !== "" || picked.size > 0 || channels !== (TG | APP) || loud));

  const group = groups.find((g) => g.id === groupId) ?? groups[0];
  const ids = audience === "group" ? (group ? [group.id] : []) : audience === "users" ? [...picked.keys()] : [];
  // one object while nothing in it changes: the debounce below takes a new one as a change, and would render again every 300 ms
  const idsKey = ids.join("\n");
  const draft = useMemo(() => ({ text, audience, ids: idsKey ? idsKey.split("\n") : [], channels, loud }), [text, audience, idsKey, channels, loud]);
  const asked = useDebounced(draft, 300);
  const ready = audience === "all" || ids.length > 0;
  const check = useQuery({ ...broadcastCheckQuery(asked), enabled: ready });
  // only an answer for the people and channels on screen now: switching "Chosen" (2) to "Everybody" must not send to all on the 2's count
  const reach = ready && check.data?.counted === countedOf(draft) ? check.data : undefined;
  // the last broadcast gives the pause (and how far it got); one just sent is followed by its own id
  const last = useQuery(broadcastQuery("")).data;
  const live: Sent | null = sent ?? (last?.pending ? { id: last.id, who: "" } : null);
  const followed = useQuery({ ...broadcastQuery(live?.id ?? ""), enabled: !!live }).data;
  const going = !!live && (!followed || followed.pending > 0);
  const done = !!sent && !going;
  const send = useSendBroadcast();

  const next = Math.max(reach?.nextAllowedUnix ?? 0, last?.nextAllowedUnix ?? 0, followed?.nextAllowedUnix ?? 0);
  const paused = next > nowSec;
  const problem = textProblem(text, channels) || (serverLink || reach?.validationError === "link" ? "link" : "");
  const n = reach?.reach ?? 0;

  // why the button does not send, in the order the owner can do something about it; else who gets it
  let why = "";
  let can = false;
  if (!owner) why = t("bc.why.owner");
  else if (going) why = t("bc.why.going");
  else if (done) why = paused ? t("bc.why.next", { time: fmt.clock(next) }) : "";
  else if (paused) {
    const was = last?.sentUnix || next - (gap ?? 0) * 60;
    why = t.n("bc.why.pause", Math.max(0, Math.floor((nowSec - was) / 60)), { time: fmt.clock(next), gap: gap ?? Math.round((next - was) / 60) });
  } else if (problem === "empty") why = t("bc.why.empty");
  else if (problem === "too_long") why = t("bc.why.long");
  else if (problem === "link") why = t("bc.why.link");
  else if (!ready) why = t("bc.why.pick");
  else if (reach?.validationError === "audience_invalid") why = t("pn.err.audience_invalid");
  else if (!reach) why = "";
  else if (n === 0) why = t("bc.why.nobody");
  else {
    can = true;
    why = audience === "group" && group ? t.n("bc.reach.group", n, { name: group.name }) : audience === "users" ? t.n("bc.reach.users", n) : t.n("bc.reach.all", n);
  }
  const who = audience === "group" && group ? t("bc.who.group", { name: group.name }) : audience === "users" ? t.n("bc.who.users", picked.size) : t("bc.who.all");

  const go = () => {
    if (done) {
      setSent(null);
      setText("");
      return;
    }
    if (!can || send.isPending) return;
    send.mutate(draft, {
      onSuccess: (r) => setSent({ id: r.id, who }),
      onError: (e) => errorCodeOf(e) === "link" && setServerLink(true),
    });
  };
  const runes = [...trimText(text)].length;
  const toggle = (bit: number) => setChannels((c) => (c & bit && c !== bit ? c & ~bit : c | bit));

  return (
    <SxRoot className="nt-page bc-page">
      <AppLink to="/users" className="up-back">
        <G d={P.back} size={16} />
        {t("up.back")}
      </AppLink>
      <header className="sb-h">
        <h1>{t("bc.title")}</h1>
        <p>{gap ? `${t("bc.lead")}. ${t.n("bc.lead.gap", gap)}` : t("bc.lead")}</p>
      </header>
      <div className="nt-cg">
        <div className="nt-col1">
          <section className="card pp-sec nt-sec">
            <Rows className="nt-rows nt-cast">
              <Row label={t("bc.to")}>
                <Segmented
                  className="us-seg"
                  aria-label={t("bc.to")}
                  value={audience}
                  onValueChange={(a) => {
                    setAudience(a);
                    if (a === "users" && picked.size === 0) setPicking(true);
                  }}
                  options={[
                    { value: "all", label: t("bc.to.all") },
                    { value: "group", label: t("bc.to.group") },
                    { value: "users", label: t("bc.to.users") },
                  ]}
                />
                {audience === "group" && group && (
                  <Select compact className="nt-dd" aria-label={t("bc.group")} value={group.id} onValueChange={setGroupId} options={groups.map((g) => ({ value: g.id, label: g.name }))} />
                )}
                {audience === "users" && (
                  <Button size="md" onClick={() => setPicking(true)}>
                    {picked.size > 0 ? `${t.n("bc.picked", picked.size)} · ${t("bc.pick.change")}` : t("bc.pick.open")}
                  </Button>
                )}
              </Row>
              <Row label={t("bc.where")}>
                <div className="nt-ch big">
                  {(
                    [
                      [TG, "pn.ch.tg", NT.plane, reach?.tg],
                      [APP, "bc.ch.app", NT.phone, reach?.app],
                    ] as const
                  ).map(([bit, key, d, has]) => {
                    const on = (channels & bit) !== 0;
                    // the last channel on cannot go off: a broadcast goes somewhere
                    return (
                      <button key={bit} type="button" className="nt-cb" aria-pressed={on} disabled={on && channels === bit} onClick={() => toggle(bit)}>
                        <G d={d} size={14} />
                        {t(key)}
                        {on && has !== undefined && <em>{t.n("bc.has", has)}</em>}
                      </button>
                    );
                  })}
                </div>
                {reach && reach.noChannel > 0 && <span className="nt-hint">{t.n(channels === TG ? "bc.none.tg" : channels === APP ? "bc.none.app" : "bc.none.both", reach.noChannel)}</span>}
              </Row>
              <Row label={t("bc.sound")}>
                <Segmented
                  className="us-seg"
                  aria-label={t("bc.sound")}
                  value={loud ? "loud" : "quiet"}
                  onValueChange={(v) => setLoud(v === "loud")}
                  options={[
                    { value: "loud", label: t("bc.loud") },
                    { value: "quiet", label: t("bc.quiet") },
                  ]}
                />
              </Row>
              <Row label={t("bc.text")}>
                <div className={cx("nt-ta", (problem === "link" || problem === "too_long") && "bad")}>
                  <textarea
                    className="an-i nt-tx"
                    dir="auto"
                    aria-label={t("bc.text.aria")}
                    placeholder={t("bc.text.ph")}
                    value={text}
                    readOnly={going}
                    onChange={(e) => {
                      setText(e.target.value);
                      setServerLink(false);
                    }}
                  />
                  <div className="nt-tab">
                    <span className={cx("nt-cnt2 mono", runes > BROADCAST_MAX && "bad")} dir="ltr">
                      {runes} / {BROADCAST_MAX}
                    </span>
                  </div>
                </div>
                {problem === "link" && (
                  <p className="nt-err" role="alert">
                    <G d={NT.warn} size={14} />
                    {t("bc.err.link")}
                  </p>
                )}
                {problem === "too_long" && (
                  <p className="nt-err" role="alert">
                    <G d={NT.warn} size={14} />
                    {t("bc.err.long", { max: BROADCAST_MAX, n: runes - BROADCAST_MAX })}
                  </p>
                )}
              </Row>
            </Rows>
            <div className="nt-send">
              <div className="nt-sl" aria-live="polite">
                {why}
              </div>
              <Button size="lg" variant="primary" aria-disabled={!(can || done) || send.isPending || undefined} className={cx(!(can || done) && "bc-off")} onClick={go}>
                {going ? t("bc.sending") : done ? t("bc.new") : reach ? t.n("bc.send", n) : t("bc.send.any")}
              </Button>
            </div>
          </section>
          {live && followed && (going ? <Progress s={followed} t={t} /> : sent && <Result s={followed} who={sent.who || who} t={t} />)}
        </div>
        <div className="nt-col2">
          <Preview text={trimText(text)} channels={channels} loud={loud} botName={botName} t={t} />
        </div>
      </div>
      {picking && (
        <PickDialog
          initial={picked}
          onClose={() => {
            setPicking(false);
            if (picked.size === 0) setAudience("all");
          }}
          onDone={(m) => {
            setPicked(m);
            setPicking(false);
            if (m.size === 0) setAudience("all");
          }}
        />
      )}
    </SxRoot>
  );
}

/** c4: Telegram sends at its own pace; the bar is the people done (sent, blocked or dropped) of those it goes to by Telegram. */
function Progress({ s, t }: { s: BroadcastSummary; t: Tx }) {
  const done = s.sent + s.blocked + s.dropped;
  return (
    <section className="card pp-sec nt-sec" aria-busy="true">
      <div className="nt-go">
        <div className="nt-gh">
          <b>{t("bc.go.title")}</b>
          <span className="mono">{t("bc.go.tg", { done, total: s.tgPeople })}</span>
        </div>
        <i className="nt-bar" style={{ ["--w" as string]: `${s.tgPeople ? Math.round((done / s.tgPeople) * 100) : 0}%` }} aria-hidden />
        <p className="nt-hint">{t("bc.go.hint")}</p>
      </div>
    </section>
  );
}

/** c5: when it went, the start of its text and to whom, and what came of it by channel; the app takes it at its next sync, and that is said. */
function Result({ s, who, t }: { s: BroadcastSummary; who: string; t: Tx }) {
  const fmt = useFmt();
  const now = useNow();
  const today = new Date(s.sentUnix * 1000).toDateString() === new Date(now).toDateString();
  const cells: [string, string][] = [];
  if (s.tgPeople > 0) cells.push([String(s.sent), t("bc.res.sent")]);
  if (s.blocked > 0) cells.push([String(s.blocked), t.n("bc.res.blocked", s.blocked)]);
  if (s.dropped > 0) cells.push([String(s.dropped), t("bc.res.dropped")]);
  if (s.appPeople > 0) cells.push([t("bc.of", { a: s.appTaken, b: s.appPeople }), t(s.appTaken < s.appPeople ? "bc.res.app" : "bc.res.appAll")]);
  return (
    <section className="card pp-sec nt-sec">
      <div className="pp-sh nt-sh">
        <span className="pp-ic mint" aria-hidden>
          <G d="M5 12.5l4.5 4.5L19 7.5" size={15} stroke={1.5} />
        </span>
        <div className="nt-sht">
          <h3>{today ? t("bc.done.title", { time: fmt.clock(s.sentUnix) }) : t("bc.done.titleDay", { date: fmt.date(s.sentUnix), time: fmt.clock(s.sentUnix) })}</h3>
          <p>{[t("common.quoted", { name: short(s.text, 40) }), who].filter(Boolean).join(" · ")}</p>
        </div>
      </div>
      <div className="nt-res">
        {cells.map(([b, l]) => (
          <div key={l}>
            <b className="mono">{b}</b>
            <span>{l}</span>
          </div>
        ))}
      </div>
    </section>
  );
}

/** The text as it arrives, changed as it is typed: a bubble of the people's bot, and the app's notification. A channel that is off has none. */
function Preview({ text, channels, loud, botName, t }: { text: string; channels: number; loud: boolean; botName: string; t: Tx }) {
  const fmt = useFmt();
  const now = Math.floor(useNow() / 1000);
  const shown = text || t("bc.pv.empty");
  return (
    <div className="nt-pvc">
      {(channels & TG) !== 0 && (
        <>
          <p className="nt-pvl">{t("bc.pv.tg")}</p>
          <div className="nt-tgw big">
            <div className={cx("nt-bub", !text && "bc-ph")} data-testid="bc-tg">
              <span className="nt-bf">{botName}</span>
              {/* the text takes its own direction: on the whole bubble the bot's Latin name would decide it, and a Persian text would run left to right */}
              <div dir="auto">{shown}</div>
              <em>{fmt.clock(now)}</em>
            </div>
            <p className="nt-pvs">
              <G d={loud ? NT.bell : NT.quiet} size={14} />
              {t(loud ? "bc.pv.loud" : "bc.pv.quiet")}
            </p>
          </div>
        </>
      )}
      {(channels & APP) !== 0 && (
        <>
          <p className="nt-pvl">{t("bc.pv.app")}</p>
          <div className="nt-appn" data-testid="bc-app">
            <span className="nt-ai" aria-hidden>
              <DefaultMark size={32} />
            </span>
            <div>
              <b>Mistgate</b>
              <span dir="auto" className={cx(!text && "bc-ph")}>
                {short(shown, 90)}
              </span>
            </div>
            <em>{t("bc.pv.now")}</em>
          </div>
        </>
      )}
    </div>
  );
}

const PICK = 100;

/** "Chosen": the people found by name, ticked one by one; the choice is kept across searches. */
function PickDialog({ initial, onClose, onDone }: { initial: Map<string, string>; onClose: () => void; onDone: (m: Map<string, string>) => void }) {
  const t = useTx();
  const [find, setFind] = useState("");
  const query = useDebounced(find.trim(), 250);
  const [ticked, setTicked] = useState(() => new Map(initial));
  const list = useQuery({
    queryKey: ["users", "broadcast-pick", query],
    queryFn: async ({ signal }) => usersPageN(await usersApi.listUsers({ query, pageSize: PICK, sort: UserSort.NAME }, { signal })),
    placeholderData: keepPreviousData,
  });
  const people = list.data?.users ?? [];
  const tick = (id: string, name: string, on: boolean) =>
    setTicked((m) => {
      const next = new Map(m);
      if (on) next.set(id, name);
      else next.delete(id);
      return next;
    });
  return (
    <Modal
      open
      onOpenChange={(o) => !o && onClose()}
      title={t("bc.pick.title")}
      closeLabel={t("common.close")}
      shot="bc-pick"
      footer={
        <>
          <Button size="lg" onClick={onClose}>
            {t("common.cancel")}
          </Button>
          <Button size="lg" variant="primary" onClick={() => onDone(ticked)}>
            {ticked.size > 0 ? `${t("bc.pick.ok")} · ${t.n("bc.picked", ticked.size)}` : t("bc.pick.ok")}
          </Button>
        </>
      }
    >
      <input className="an-i bc-find" type="search" data-find aria-label={t("bc.pick.find")} placeholder={t("bc.pick.ph")} autoComplete="off" value={find} onChange={(e) => setFind(e.target.value)} />
      <div className="bc-list" role="group" aria-label={t("bc.pick.title")}>
        {people.length === 0 && !list.isPending && <p className="nt-hint">{t("bc.pick.none")}</p>}
        {people.map((u) => (
          <label key={u.id} className="bc-pp">
            <Check checked={ticked.has(u.id)} onCheckedChange={(on) => tick(u.id, u.name, on)} label={u.name} />
            <b className="mono">{u.name}</b>
            <span>{u.groupName}</span>
          </label>
        ))}
      </div>
      {list.data?.nextPageToken && <p className="nt-hint">{t("bc.pick.more", { n: PICK })}</p>}
    </Modal>
  );
}

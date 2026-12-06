import { useQuery } from "@tanstack/react-query";
import { Fragment, useState, type ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { Segmented } from "@/components/ui/segmented";
import { Switch } from "@/components/ui/switch";
import { useToast } from "@/components/ui/toast";
import { langShort, useLang, useT, type Lang, type T } from "@/i18n";
import type { MessageKey } from "@/i18n/en";
import { cx } from "@/lib/cx";
import { useFmt } from "@/lib/format";
import { useNow } from "@/lib/time";
import { APP, noticeSamplesQuery, TG, usePeopleNotifyActions, type IncidentSettings, type KindPatch, type NoticeKind, type NoticeSettings, type NoticeValues } from "@/lib/usernotify";
import { G } from "@/screens/users/user-bits";
import { slots, type Tone } from "./sx-bits";

// "What people get" of Settings -> People notifications (PnNt, view "set"): the 13 kinds in four groups, each with its mode, sound,
// channels and condition, a row that opens to its thresholds and the exact text a person gets. Every change is saved at once.

/** The board's glyphs (24 grid). */
export const NT = {
  plane: "M20.5 4 3.5 10.5l6 2.5M20.5 4 17 19.5 9.5 13M20.5 4 9.5 13v5.5l3.2-2.7",
  bell: "M6 16v-5a6 6 0 0 1 12 0v5l1.5 2h-15zM10 20.5a2 2 0 0 0 4 0",
  quiet: "M6 16v-5a6 6 0 0 1 9.5-4.9M18 11v5l1.5 2H8M10 20.5a2 2 0 0 0 4 0M4 4l16 16",
  phone: "M8 3h8a1 1 0 0 1 1 1v16a1 1 0 0 1-1 1H8a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1zM11 18h2",
  chev: "M6 9l6 6 6-6",
  warn: "M12 4l9 16H3zM12 10v4M12 17v.5",
  bolt: "M13 3 5 14h6l-1 7 8-11h-6z",
  lines: "M4 7h10M4 12h16M4 17h7",
  arrow: "M5 12h14M13 6l6 6-6 6",
} as const;

/** A card of the page (card pp-sec nt-sec): the tinted glyph, a title with its lead under it, and what stands at the end. */
export function NtSec({ tone, d, title, lead, aside, children }: { tone: Tone; d: string; title: ReactNode; lead?: ReactNode; aside?: ReactNode; children: ReactNode }) {
  return (
    <section className="card pp-sec nt-sec">
      <div className="pp-sh nt-sh">
        <span className={cx("pp-ic", tone)} aria-hidden>
          <G d={d} size={15} stroke={1.5} />
        </span>
        <div className="nt-sht">
          <h2>{title}</h2>
          {lead && <p>{lead}</p>}
        </div>
        {aside && <div className="nt-sha">{aside}</div>}
      </div>
      {children}
    </section>
  );
}

/**
 * A number inside a sentence ("longer than [10] min"): saved on blur or Enter, never while typing. A value out of `min`..`max` says the range
 * and goes back to the stored one. `onEmpty` makes an emptied field mean something (a term taken out), and is called for a new field left empty.
 */
export function NumIn({ value, min, max, onCommit, onEmpty, disabled, autoFocus }: { value: number | null; min: number; max: number; onCommit: (n: number) => void; onEmpty?: () => void; disabled?: boolean; autoFocus?: boolean }) {
  const t = useT();
  const toast = useToast();
  const [draft, setDraft] = useState<string | null>(null);
  const commit = () => {
    if (draft === null) {
      if (value === null) onEmpty?.();
      return;
    }
    setDraft(null);
    const s = draft.trim();
    if (s === "" && onEmpty) return onEmpty();
    const n = Number(s);
    if (!/^\d+$/.test(s) || n < min || n > max) return toast.error(t("pn.range", { min, max }));
    if (n !== value) onCommit(n);
  };
  return (
    <input
      className="an-i mono nt-num"
      inputMode="numeric"
      dir="ltr"
      aria-label={t("pn.num.aria")}
      value={draft ?? (value === null ? "" : String(value))}
      disabled={disabled}
      // the new term's field takes the caret itself: the owner pressed "Add a term" to type into it
      // oxlint-disable-next-line jsx-a11y/no-autofocus
      autoFocus={autoFocus}
      onChange={(e) => setDraft(e.target.value)}
      onBlur={commit}
      onKeyDown={(e) => e.key === "Enter" && e.currentTarget.blur()}
    />
  );
}

/** The channels of a kind as two toggles: glyphs in the row, words in the opened row. The last one on cannot go off (a kind goes somewhere or is off). */
function Channels({ value, big, disabled, onChange }: { value: number; big?: boolean; disabled: boolean; onChange: (v: number) => void }) {
  const t = useT();
  const both: [number, MessageKey, string][] = [
    [TG, "pn.ch.tg", NT.plane],
    [APP, "pn.ch.app", NT.phone],
  ];
  return (
    <div className={cx("nt-ch", big && "big")}>
      {both.map(([bit, key, d]) => {
        const on = (value & bit) !== 0;
        return (
          <button
            key={bit}
            type="button"
            className={cx("nt-cb", !big && "ico")}
            aria-pressed={on}
            aria-label={big ? undefined : t(key)}
            title={big ? undefined : t(key)}
            disabled={disabled || (on && value === bit)}
            onClick={() => onChange(value ^ bit)}
          >
            <G d={d} size={14} />
            {big && t(key)}
          </button>
        );
      })}
    </div>
  );
}

const GROUPS = ["term_traffic", "access_devices", "failures", "violations"] as const;
type Ty = "days" | "pct" | "freq" | "inc" | "name" | "fixed" | "none";
const TY: Record<string, Ty> = {
  expiry_soon: "days",
  quota_warn: "pct",
  device_limit: "freq",
  torrent: "freq",
  incident_all_down: "inc",
  incident_primary_down: "inc",
  device_removed: "name",
  link_rotated: "fixed",
  awg_reconfig: "fixed",
};
const FIXED: Record<string, MessageKey> = { link_rotated: "pn.par.link", awg_reconfig: "pn.par.awg" };
const MODES = ["off", "ask", "auto"] as const;
export const PREVIEW_LANGS: Lang[] = ["ru", "en", "zh", "tr", "fa"];

const channelWords = (t: T, c: number) => t(c === TG ? "pn.chw.tg" : c === APP ? "pn.chw.app" : "pn.chw.both");

/** The condition of a kind in the row's last column: "3 and 1 days before", "from 80%", "longer than 10 min". */
function condition(t: T, kind: string, v: NoticeValues, inc: IncidentSettings) {
  switch (TY[kind] ?? "none") {
    case "days":
      return t("pn.par.days", { list: v.days.join(t("pn.and")) });
    case "pct":
      return t("pn.par.pct", { n: v.percent });
    case "freq":
      return v.perDay === 1 ? t("pn.par.freq1") : t.n("pn.par.freq", v.perDay);
    case "inc":
      return t("pn.par.inc", { n: inc.openAfterMin });
    case "fixed":
      return t(FIXED[kind]!);
    case "name":
      return t(v.deviceName ? "pn.par.name1" : "pn.par.name0");
    default:
      return t("pn.par.now");
  }
}

/** "Default: auto, loud, Telegram and the app" */
function defaults(t: T, kind: string, d: NoticeValues) {
  const parts = [t(`pn.modew.${d.mode}` as MessageKey), t(d.loud ? "pn.loud" : "pn.quiet"), channelWords(t, d.channels)];
  if (kind === "device_removed" && !d.deviceName) parts.push(t("pn.def.noname"));
  return t("pn.def", { what: parts.join(t("pn.comma")) });
}

/** What the person sees, under the bubble: whether it comes at all, through a draft first, with a sound or not. */
function previewStatus(t: T, v: NoticeValues) {
  if (v.mode === "off") return t("pn.pv.off");
  if (v.mode === "ask") return t(v.loud ? "pn.pv.askLoud" : "pn.pv.askQuiet");
  return t(v.loud ? "pn.pv.loud" : "pn.pv.quiet");
}

/** expiry_soon's terms: a field per term, "and" between them, and "Add a term" that opens an empty one (up to five). */
function DaysField({ days, owner, onChange }: { days: number[]; owner: boolean; onChange: (days: number[]) => void }) {
  const t = useT();
  const [adding, setAdding] = useState(false);
  const save = (next: number[]) => onChange([...new Set(next)].sort((a, b) => b - a));
  const fields: ReactNode[] = days.map((d, i) => (
    <NumIn key={`${i}-${d}`} value={d} min={1} max={365} disabled={!owner} onCommit={(n) => save(days.map((x, j) => (j === i ? n : x)))} onEmpty={days.length > 1 ? () => save(days.filter((_, j) => j !== i)) : undefined} />
  ));
  if (adding)
    fields.push(
      <NumIn
        key="new"
        value={null}
        min={1}
        max={365}
        autoFocus
        onEmpty={() => setAdding(false)}
        onCommit={(n) => {
          setAdding(false);
          save([...days, n]);
        }}
      />,
    );
  return (
    <span className="nt-inl">
      {slots(t("pn.days.phrase"), {
        days: fields.map((f, i) => (
          <Fragment key={i}>
            {i > 0 && t("pn.days.and")} {f}
          </Fragment>
        )),
      })}
      {owner && !adding && days.length < 5 && (
        <button type="button" className="an-lk" onClick={() => setAdding(true)}>
          {t("pn.days.add")}
        </button>
      )}
    </span>
  );
}

/** One opened row: its thresholds on the start side, the text the person gets on the end side. */
function KindDetail({ k, owner, botName, patch }: { k: NoticeKind; owner: boolean; botName: string; patch: (p: KindPatch) => void }) {
  const t = useT();
  const fmt = useFmt();
  const now = useNow();
  const lang = useLang();
  const [pl, setPl] = useState<Lang>(PREVIEW_LANGS.includes(lang) ? lang : "en");
  const samples = useQuery(noticeSamplesQuery(pl));
  const v = k.value!;
  const ty = TY[k.kind] ?? "none";
  const sample = samples.data?.[k.kind === "device_removed" && v.deviceName ? "device_removed_name" : k.kind] ?? "";
  return (
    <div className="nt-kx">
      <div className="nt-kxl">
        {ty === "days" && (
          <div className="nt-f">
            <b>{t("pn.f.when")}</b>
            <DaysField days={v.days} owner={owner} onChange={(days) => patch({ days })} />
          </div>
        )}
        {ty === "pct" && (
          <div className="nt-f">
            <b>{t("pn.f.when")}</b>
            <span className="nt-inl">{slots(t("pn.pct.phrase"), { n: <NumIn value={v.percent} min={1} max={99} disabled={!owner} onCommit={(percent) => patch({ percent })} /> })}</span>
          </div>
        )}
        {ty === "freq" && (
          <div className="nt-f">
            <b>{t("pn.f.often")}</b>
            <span className="nt-inl">{slots(t.n("pn.freq.phrase", v.perDay, { per: "{per}" }), { per: <NumIn value={v.perDay} min={1} max={24} disabled={!owner} onCommit={(perDay) => patch({ perDay })} /> })}</span>
          </div>
        )}
        {ty === "inc" && (
          <div className="nt-f">
            <b>{t("pn.f.when")}</b>
            <span className="nt-inl">{t("pn.inc.note")}</span>
          </div>
        )}
        {ty === "name" && (
          <div className="nt-f">
            <b>{t("pn.f.device")}</b>
            <span>{t("pn.dev.note")}</span>
            <div className="nt-sw">
              <span>{t("pn.dev.sw")}</span>
              <Switch checked={v.deviceName} disabled={!owner} onCheckedChange={(deviceName) => patch({ deviceName })} aria-label={t("pn.dev.sw")} />
            </div>
          </div>
        )}
        {ty === "fixed" && (
          <div className="nt-f">
            <b>{t("pn.f.cond")}</b>
            <span>{t(FIXED[k.kind]!)}</span>
          </div>
        )}
        <div className="nt-f">
          <b>{t("pn.f.where")}</b>
          <Channels big value={v.channels} disabled={!owner} onChange={(channels) => patch({ channels })} />
        </div>
        {k.default && <p className="nt-note">{defaults(t, k.kind, k.default)}</p>}
      </div>
      <div className="nt-kxr">
        <div className="nt-pvh">
          <span>{t("pn.pv.title")}</span>
          <Segmented className="nt-seg nt-pl" aria-label={t("pn.pv.lang")} value={pl} onValueChange={setPl} options={PREVIEW_LANGS.map((l) => ({ value: l, label: langShort[l] }))} />
        </div>
        <div className="nt-tgw">
          <div className="nt-bub" lang={pl} data-testid="pn-preview">
            <span className="nt-bf">{botName}</span>
            {/* the text takes its own direction: on the whole bubble the bot's Latin name would decide it, and a Persian text would run left to right */}
            <div dir="auto">{sample}</div>
            <em>{fmt.clock(Math.floor(now / 1000))}</em>
          </div>
          <p className="nt-pvs">
            <G d={v.loud ? NT.bell : NT.quiet} size={14} />
            {previewStatus(t, v)}
          </p>
        </div>
      </div>
    </div>
  );
}

/** The table of the kinds: the head, the four groups with their counts, a row per kind and the opened one under it. */
export function NoticeKinds({ settings, owner, botName, initialOpen = "" }: { settings: NoticeSettings; owner: boolean; botName: string; initialOpen?: string }) {
  const t = useT();
  const { setKind, resetKinds } = usePeopleNotifyActions();
  const [open, setOpen] = useState(initialOpen);
  const changed = settings.kinds.filter((k) => k.changed);
  const inc = settings.incidents!;
  return (
    <NtSec
      tone="lav"
      d={NT.bell}
      title={t("pn.kinds.title")}
      lead={t("pn.kinds.lead")}
      aside={
        owner &&
        changed.length > 0 && (
          <Button size="md" disabled={resetKinds.isPending} onClick={() => resetKinds.mutate(changed)}>
            {t("pn.kinds.reset", { n: changed.length })}
          </Button>
        )
      }
    >
      <div className="nt-kt">
        <div className="nt-kh" aria-hidden>
          <span>{t("pn.col.what")}</span>
          <span>{t("pn.col.mode")}</span>
          <span>{t("pn.col.sound")}</span>
          <span className="nt-khc">{t("pn.col.where")}</span>
          <span>{t("pn.col.when")}</span>
          <span />
        </div>
        {GROUPS.map((g) => {
          const rows = settings.kinds.filter((k) => k.group === g);
          return (
            <Fragment key={g}>
              <p className="nt-kg">
                <span>{t(`pn.g.${g}`)}</span>
                <span className="nt-kgn mono">{rows.length}</span>
              </p>
              {rows.map((k) => {
                const v = k.value!;
                const isOpen = open === k.kind;
                const toggle = () => setOpen(isOpen ? "" : k.kind);
                const patch = (p: KindPatch) => setKind.mutate({ kind: k.kind, patch: p });
                return (
                  <Fragment key={k.kind}>
                    <div className={cx("nt-kr", v.mode === "off" && "off", isOpen && "open")} data-kind={k.kind}>
                      <button type="button" className="nt-kn" aria-expanded={isOpen} onClick={toggle}>
                        <i className={cx("nt-chg", k.changed && "on")} role={k.changed ? "img" : undefined} aria-label={k.changed ? t("pn.changed") : undefined} />
                        <span>
                          <b>{t(`pn.k.${k.kind}.t` as MessageKey)}</b>
                          <em>{t(`pn.k.${k.kind}.w` as MessageKey)}</em>
                        </span>
                      </button>
                      <Segmented
                        className="nt-seg nt-mode"
                        aria-label={t("pn.mode.aria")}
                        value={v.mode}
                        disabled={!owner}
                        onValueChange={(mode) => patch({ mode })}
                        options={MODES.map((m) => ({ value: m, label: t(`pn.mode.${m}`) }))}
                      />
                      <button type="button" className={cx("nt-snd", v.loud && "loud")} aria-pressed={v.loud} aria-label={t("pn.snd.aria")} disabled={!owner} onClick={() => patch({ loud: !v.loud })}>
                        <G d={v.loud ? NT.bell : NT.quiet} size={14} />
                        {t(v.loud ? "pn.loud" : "pn.quiet")}
                      </button>
                      <Channels value={v.channels} disabled={!owner} onChange={(channels) => patch({ channels })} />
                      <span className="nt-par">{condition(t, k.kind, v, inc)}</span>
                      <button type="button" className="nt-ex" aria-label={t("pn.ex.aria")} aria-expanded={isOpen} onClick={toggle}>
                        <G d={NT.chev} size={16} />
                      </button>
                    </div>
                    {isOpen && <KindDetail k={k} owner={owner} botName={botName} patch={patch} />}
                  </Fragment>
                );
              })}
            </Fragment>
          );
        })}
      </div>
    </NtSec>
  );
}

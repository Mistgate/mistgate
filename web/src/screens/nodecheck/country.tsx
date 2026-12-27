import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useRef, useState } from "react";
import { Button, buttonClass } from "@/components/ui/button";
import { Flag } from "@/components/ui/flag";
import { useToast } from "@/components/ui/toast";
import { AlertKind } from "@/gen/mistgate/admin/v1/health_pb";
import { useT, type T } from "@/i18n";
import type { MessageKey } from "@/i18n/en";
import { nodes as nodesApi } from "@/lib/api";
import { cx } from "@/lib/cx";
import { errorText } from "@/lib/errors";
import { alertsQuery, useCan } from "@/lib/health";
import type { IpRegion } from "@/lib/nodecheck";
import { useMoveToRussia } from "@/screens/dns/resolver-switch";
import { useClose } from "@/screens/health/alerts-parts";
import { ipOf, sourceName, type Ctx } from "./model";
import { CheckCard, Disc, Note, OffIn, paths, Reading, RunButton, type Read } from "./parts";
import { Body, type Env } from "./sections";
import { reveal } from "@/lib/private";

// The country of the address and its reputation (the board's first card): the notes of a mismatch and of a split between the two families,
// the two groups of sources (address databases, the services themselves) with a vote bar and a row for each, the marks of the address
// and its reputation. The data is one IpRegionResult per family (GetIpRegion).

type Result = IpRegion["results"][number];
type Group = NonNullable<Result["geoDb"]>;
type Source = Group["sources"][number];

const whyKey = (reason: string): MessageKey => (["no_answer", "limited", "parser_broken", "unsupported_family", "disabled"].includes(reason) ? (`ck.cn.why.${reason}` as MessageKey) : "ck.cn.why.none");

const off = (s: Source) => s.reason === "disabled";
const answered = (s: Source) => s.country !== "" && (s.reason === "" || s.reason === "ok");
const agrees = (s: Source, g: Group) => answered(s) && g.consensus !== "" && s.country.toUpperCase() === g.consensus.toUpperCase();
const differs = (s: Source, g: Group) => answered(s) && g.consensus !== "" && !agrees(s, g);

export function CountrySection({ env, read }: { env: Env; read: Read<IpRegion | null> }) {
  const t = useT();
  const { c } = env;
  const { head, r } = ipOf(read.data, c.family);
  const i2l = !!r?.geoDb?.sources.some((s) => s.id === "ip2location_io" && s.reason !== "disabled");
  const secs = Math.max(1, Math.round(head.durationMs / 1000));
  const ago = head.finishedUnix > 0 ? c.fmt.ago(head.finishedUnix, c.nowS * 1000) : "";
  const meta = !ago ? undefined : head.durationMs > 0 ? t("ck.cn.meta", { family: `IPv${c.family}`, s: secs, ago }) : t("ck.cn.meta.n", { family: `IPv${c.family}`, ago });
  return (
    <CheckCard
      label={t("ck.tile.country")}
      title={t("ck.country.title")}
      meta={meta}
      actions={env.owner && head.state !== "sources_off" && <RunButton onRun={() => env.run("ip_region")} busy={env.running === "ip_region"} />}
      foot={t("ck.cn.foot")}
      footEnd={
        <>
          {/* the licence of the offline database (CC BY 4.0) asks for this credit, with the link */}
          <a href="https://db-ip.com" target="_blank" rel="noreferrer">
            IP Geolocation by DB-IP
          </a>
          {/* the terms of IP2Location.io ask for this credit, in English, while its answers are on the page */}
          {i2l && (
            <>
              {" · "}
              <a href="https://www.ip2location.io" target="_blank" rel="noreferrer">
                IP geolocation
              </a>
              {" by IP2Location.io"}
            </>
          )}
        </>
      }
    >
      <Reading read={read}>{(ip) => <CountryBody env={env} ip={ip} />}</Reading>
    </CheckCard>
  );
}

function CountryBody({ env, ip }: { env: Env; ip: IpRegion | null }) {
  const { c } = env;
  const { t } = c;
  const [open, setOpen] = useState(false);
  const { head, r } = ipOf(ip, c.family);
  const geo = r?.geoDb;
  const svc = r?.services;
  const has = !!r && ((geo?.answered ?? 0) > 0 || (svc?.answered ?? 0) > 0 || (geo?.sources.length ?? 0) > 0);
  return (
    <Body env={env} head={head} hasData={has} check="ip_region">
      {r && (
        <div className="flex flex-col gap-5">
          <Mismatch env={env} geo={geo} svc={svc} />
          <Split env={env} ip={ip!} />
          <div className="ck-two">
            <Sources c={c} group={geo} title={t("ck.cn.geo.t")} sub={t("ck.cn.geo.s", { m: geo?.answered ?? 0, t: geo?.total ?? 0 })} open={open} onToggle={() => setOpen((v) => !v)} />
            <Sources c={c} group={svc} title={t("ck.cn.svc.t")} sub={t("ck.cn.svc.s", { m: svc?.answered ?? 0, t: svc?.total ?? 0 })} open={open} onToggle={() => setOpen((v) => !v)} />
          </div>
          <Marks c={c} flags={r.flags} />
          <Reputation c={c} r={r} />
        </div>
      )}
    </Body>
  );
}

// ---------------------------------------------------------------------------------------------------------------------------------
// The notes

/** The databases name another country than the node is declared in: what it means, and the two things an owner can do about it. */
function Mismatch({ env, geo, svc }: { env: Env; geo: Group | undefined; svc: Group | undefined }) {
  const { c } = env;
  const { t, fmt } = c;
  const can = useCan();
  const toast = useToast();
  const qc = useQueryClient();
  const close = useClose();
  const mismatch = !!geo && geo.matchDeclared === "mismatch" && geo.consensus !== "" && c.declared !== "";
  const wantAlert = can.run && mismatch && !!geo?.alertOpen;
  const alerts = useQuery({ ...alertsQuery, enabled: wantAlert });
  const alert = wantAlert ? alerts.data?.active.find((a) => a.kind === AlertKind.IP_COUNTRY_MISMATCH && a.nodeId === env.nodeId && reveal(a.subject) === `v${c.family}`) : undefined;
  const refresh = () => {
    for (const key of [["node", env.nodeId], ["nodes"], ["overview"], ["nodecheck"], ["health"]]) void qc.invalidateQueries({ queryKey: key });
  };
  type Change = { code: string; undo?: boolean; confirmed?: boolean };
  const last = useRef<Change | null>(null);
  const move = useMoveToRussia({ name: c.name, owner: env.owner, confirm: () => last.current && change.mutate({ ...last.current, confirmed: true }) });
  const change = useMutation({
    mutationFn: ({ code, confirmed }: Change) => nodesApi.updateNode({ nodeId: env.nodeId, countryCode: code, ...(confirmed ? { nodeResolverCountryConfirmed: true } : {}) }),
    onSuccess: (_, v) => {
      refresh();
      if (!v.undo) toast(t("ck.cn.changed", { country: fmt.country(geo!.consensus) }), { undo: () => change.mutate({ code: c.declared, undo: true }) });
    },
    onError: (e, v) => {
      last.current = v;
      if (!move.refused(e)) toast.error(errorText(e, t));
    },
  });
  // the question stays when the note goes: undoing a change asks it too, and by then the databases may agree with the node
  if (!mismatch) return move.dialog || null;
  const seen = fmt.country(geo.consensus);
  const streak = geo.mismatchStreak;
  const streakText = streak >= 2 ? t.n("ck.cn.mis.streak", streak) : streak === 1 ? t("ck.cn.mis.first") : "";
  const same = !!svc && svc.consensus !== "" && svc.consensus.toUpperCase() === geo.consensus.toUpperCase();
  const sub = [`${t("ck.cn.mis.s", { votes: geo.votes, answered: geo.answered, code: geo.consensus })}${streakText ? `, ${streakText}` : ""}.`, same ? t("ck.cn.mis.svc", { country: seen }) : ""].filter(Boolean).join(" ");
  return (
    <Note
      tone="warn"
      icon={paths.warn}
      title={t("ck.cn.mis.t", { seen, declared: fmt.country(c.declared) })}
      actions={
        can.run && (
          <>
            {alert && (
              <Button size="md" variant="secondary" onClick={() => close([alert], refresh)}>
                {t("ck.cn.btn.ok")}
              </Button>
            )}
            <Button size="md" variant="secondary" onClick={() => change.mutate({ code: geo.consensus })} disabled={change.isPending} title={t("ck.cn.btn.change.title", { country: seen })}>
              {t("ck.cn.btn.change")}
            </Button>
          </>
        )
      }
    >
      {sub}
      {move.dialog}
    </Note>
  );
}

/** The two families name two countries: people on IPv6 see other versions of the services than people on IPv4. */
function Split({ env, ip }: { env: Env; ip: IpRegion }) {
  const { c } = env;
  const { t, fmt } = c;
  const named = (family: number) => {
    const g = ip.results.find((x) => x.head?.family === family);
    return g?.geoDb?.consensus || g?.services?.consensus || "";
  };
  const here = named(c.family);
  const other = named(c.family === 4 ? 6 : 4);
  if (ip.v4V6Split === 0 || !here || !other || here.toUpperCase() === other.toUpperCase()) return null;
  return (
    <Note
      tone="sky"
      icon={paths.info}
      title={t("ck.cn.split.t", { a: `IPv${c.family}`, x: fmt.country(here), b: `IPv${c.family === 4 ? 6 : 4}`, y: fmt.country(other) })}
      actions={
        <Link to="/nodes/$id" params={{ id: env.nodeId }} search={{ tab: "exit" }} className={buttonClass("secondary", "md")}>
          {t("ck.cn.split.btn")}
        </Link>
      }
    >
      {t.n("ck.cn.split.s", ip.v4V6Split)}
    </Note>
  );
}

// ---------------------------------------------------------------------------------------------------------------------------------
// The groups of sources

function Sources({ c, group, title, sub, open, onToggle }: { c: Ctx; group: Group | undefined; title: string; sub: string; open: boolean; onToggle: () => void }) {
  const { t } = c;
  if (!group) return null;
  const rows = group.sources;
  // a source switched off in Integrations is in no count: folded, it is only "N more switched off"; open, a muted row
  const asked = rows.filter((s) => !off(s));
  const offN = rows.length - asked.length;
  const shown = open ? rows : asked.filter((s) => !answered(s) || differs(s, group));
  // the bar: the ones that agree, then the others that answered, then the silent
  const bar = asked.map((s) => (agrees(s, group) ? "top" : answered(s) ? "" : "na")).sort((a, b) => ({ top: 0, "": 1, na: 2 })[a as "top"] - ({ top: 0, "": 1, na: 2 })[b as "top"]);
  return (
    <div className="ck-grp">
      <div className="ck-gh">
        <div className="ck-ght">
          <b>{title}</b>
          <span>{sub}</span>
        </div>
        <div className="ck-cons">
          {group.consensus ? (
            <>
              <Flag code={group.consensus} size={20} />
              {group.consensus}
            </>
          ) : (
            <span aria-label={t("ck.ts.tie", { n: group.answered })}>-</span>
          )}
          <small>{t("ck.cn.cons", { n: group.votes, m: group.answered })}</small>
        </div>
      </div>
      <div className="ck-votes" aria-hidden="true">
        {bar.map((k, i) => (
          <i key={i} className={k} />
        ))}
      </div>
      {!open && <p className="ck-rl">{shown.length > 0 ? t("ck.cn.lbl") : t("ck.cn.lbl.all")}</p>}
      {shown.length > 0 && (
        <div className="ck-rows">
          {shown.map((s) => (
            <Row key={s.id} c={c} s={s} group={group} />
          ))}
        </div>
      )}
      {!open && offN > 0 && <OffIn className="ck-offl" text={t.n("ck.off.more", offN, { link: "\u0000" })} />}
      {rows.length > shown.length || open ? (
        <button type="button" className="ck-more" aria-expanded={open} onClick={onToggle}>
          {open ? t("ck.cn.less") : t("ck.cn.more", { n: asked.length })}
        </button>
      ) : null}
    </div>
  );
}

function Row({ c, s, group }: { c: Ctx; s: Source; group: Group }) {
  const { t } = c;
  const ok = answered(s);
  const name = sourceName[s.id] ?? s.id;
  return (
    <div className={cx("ck-r", off(s) ? "off" : !ok && "na", s.reason === "parser_broken" && "brk")} data-source={s.id}>
      <span className="ck-rn">
        {name}
        {s.kind === "offline" && <span className="ck-rk">{t("ck.cn.k.offline")}</span>}
      </span>
      {off(s) ? (
        <OffIn className="ck-rw ck-ro" text={t("ck.off.in", { link: "\u0000" })} />
      ) : ok ? (
        <>
          <span className={cx("ck-rc", differs(s, group) && "dif")}>
            <Flag code={s.country} size={18} />
            {s.country}
          </span>
          <span className="ck-rm">{s.latencyMs > 0 && <bdi dir="ltr">{`${s.latencyMs} ${t("hl.ms")}`}</bdi>}</span>
        </>
      ) : (
        <span className="ck-rw">{t(whyKey(s.reason))}</span>
      )}
    </div>
  );
}

// ---------------------------------------------------------------------------------------------------------------------------------
// The marks and the reputation

/** How a mark's value reads: the word for each flag (a yes is not the same thing for a captcha as for YouTube Premium). */
const flagWords: Record<string, Record<string, MessageKey>> = {
  search_captcha: { yes: "ck.cn.v.has", no: "ck.cn.v.none" },
  youtube_premium: { yes: "ck.cn.v.avail", no: "ck.cn.v.unavail" },
  youtube_music: { yes: "ck.cn.v.avail", no: "ck.cn.v.unavail" },
  chatgpt: { yes: "ck.cn.v.avail", no: "ck.cn.v.closed" },
  reddit_guest: { yes: "ck.cn.v.open", no: "ck.cn.v.closed" },
  netflix: { yes: "ck.cn.v.full", originals_only: "ck.cn.v.originals", no: "ck.cn.v.closed" },
};

function Marks({ c, flags }: { c: Ctx; flags: Result["flags"] }) {
  const { t } = c;
  if (flags.length === 0) return null;
  const nameOf = (id: string) => (Object.hasOwn(flagWords, id) ? t(`ck.cn.fn.${id}` as MessageKey) : id);
  return (
    <div className="ck-sec">
      <div className="ck-sh">
        <h4>{t("ck.cn.fl.t")}</h4>
        <span>{t("ck.cn.fl.s")}</span>
      </div>
      <div className="ck-flags">
        {flags.map((f) => {
          const word = f.value ? flagWords[f.id]?.[f.value] : undefined;
          const text = f.value ? (word ? t(word) : f.value) : t(whyKey(f.reason));
          const tone = f.good === "good" ? "" : f.good === "bad" ? "bad" : "none";
          return (
            <div className={cx("ck-flr", tone)} key={f.id}>
              <Disc kind={f.good === "good" ? "ok" : f.good === "bad" ? "bad" : ""} mark={f.good === "good" ? "ok" : f.good === "bad" ? "no" : "nd"} />
              <span className="ck-fn">{nameOf(f.id)}</span>
              <span className="ck-fv">{text}</span>
            </div>
          );
        })}
      </div>
    </div>
  );
}

const yesNo = (t: T, v: string) => (v === "yes" ? t("ck.cn.y") : v === "no" ? t("ck.cn.n") : t("ck.cn.nd"));

function Reputation({ c, r }: { c: Ctx; r: Result }) {
  const { t } = c;
  const { asn, reputation: rep } = r;
  if (!asn && !rep) return null;
  const type = asn?.ipType ?? "";
  const typeKey = (["hosting", "residential", "mobile", "business"].includes(type) ? `ck.ip.${type}` : "ck.ip.unknown") as MessageKey;
  return (
    <div className="ck-sec">
      <div className="ck-sh">
        <h4>{t("ck.cn.rep.t")}</h4>
        <span>{t("ck.cn.rep.s")}</span>
      </div>
      <dl className="ck-kv">
        <div>
          <dt>{t("ck.cn.rep.type")}</dt>
          <dd>
            {t(typeKey)}
            <em>{t("ck.cn.rep.type.s")}</em>
          </dd>
        </div>
        <div>
          <dt>{t("ck.cn.rep.net")}</dt>
          <dd className="mono">
            {asn?.number ? `AS${asn.number}` : "-"}
            {asn?.org && <em>{asn.org}</em>}
          </dd>
        </div>
        {rep && (
          <>
            <div>
              <dt>{t("ck.cn.rep.anon")}</dt>
              <dd className={rep.anonymizer === "yes" ? "warn" : undefined}>
                {yesNo(t, rep.anonymizer)}
                <em>{t("ck.cn.rep.anon.s")}</em>
              </dd>
            </div>
            <div>
              <dt>{t("ck.cn.rep.black")}</dt>
              <dd className={rep.listsMatched > 0 ? "warn" : undefined}>
                {rep.listsMatched > 0 ? rep.listsMatched : rep.anonymizer === "" || rep.listsUnknown ? t("ck.cn.nd") : t("ck.cn.n")}
                {rep.listNames.length > 0 && <em>{rep.listNames.join(", ")}</em>}
              </dd>
            </div>
            <div>
              <dt>{t("ck.cn.rep.ru")}</dt>
              <dd className={rep.inRuBlocklists === "yes" ? "warn" : undefined}>{yesNo(t, rep.inRuBlocklists)}</dd>
            </div>
          </>
        )}
      </dl>
    </div>
  );
}

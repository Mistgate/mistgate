import type { ReactNode } from "react";
import { Flag } from "@/components/ui/flag";
import { useT } from "@/i18n";
import type { RunnableCheck, Head, IpRegion, SiteAccess } from "@/lib/nodecheck";
import { cx } from "@/lib/cx";
import { ipOf, sitesOf, type Ctx } from "./model";
import { CheckCard, Disc, Reading, RunButton, StateRow, type Read } from "./parts";
import { replacesBody, stateOf } from "./state";

/** What a section needs of the tab: the words, who is asking, and the way to start a check. */
export type Env = {
  c: Ctx;
  nodeId: string;
  owner: boolean;
  run: (check: RunnableCheck) => void;
  /** The check the owner has just started: its button turns round. */
  running: RunnableCheck | null;
  /** Seconds until a check may be asked again (a "too soon" answer). */
  retryS: Partial<Record<RunnableCheck, number>>;
};

/** The body of a card: the row of its state, and under it the result (a result that is old stays, dimmed; none of it when there is none). */
export function Body({ env, head, hasData, check, children }: { env: Env; head: Head; hasData: boolean; check?: RunnableCheck; children?: ReactNode }) {
  const view = stateOf(env.c, head, { owner: env.owner, runnable: !!check, retryS: check ? env.retryS[check] : 0 });
  return (
    <div className="ck-body">
      {view && <StateRow view={view} nodeId={env.nodeId} onRun={check ? () => env.run(check) : undefined} busy={!!check && env.running === check} />}
      {(!view || !replacesBody(view.code, hasData)) && hasData && <div className={cx("ck-res", view?.dim && "ck-dimmed")}>{children}</div>}
    </div>
  );
}

const sourceNote = (env: Env, head: Head) => (head.finishedUnix > 0 ? env.c.t("ck.meta.at", { ago: env.c.fmt.ago(head.finishedUnix, env.c.nowS * 1000) }) : null);

// ---------------------------------------------------------------------------------------------------------------------------------
// The country of the address

export function CountrySection({ env, read }: { env: Env; read: Read<IpRegion | null> }) {
  const t = useT();
  return (
    <CheckCard
      label={t("ck.tile.country")}
      title={t("ck.country.title")}
      actions={env.owner && <RunButton onRun={() => env.run("ip_region")} busy={env.running === "ip_region"} />}
      foot={t("ck.country.foot")}
    >
      <Reading read={read}>{(ip) => <CountryBody env={env} ip={ip} />}</Reading>
    </CheckCard>
  );
}

function CountryBody({ env, ip }: { env: Env; ip: IpRegion | null }) {
  const { c } = env;
  const { t, fmt } = c;
  const { head, r } = ipOf(ip, c.family);
  const geo = r?.geoDb;
  const svc = r?.services;
  const flags = r?.flags ?? [];
  const has = !!r && ((geo?.answered ?? 0) > 0 || (svc?.answered ?? 0) > 0);
  return (
    <Body env={env} head={head} hasData={has} check="ip_region">
      <div className="flex flex-col gap-5">
        <div className="ck-big">
          <div>
            <span className="ck-bv">{geo ? `${geo.votes}/${geo.answered}` : "-"}</span>
            <span className="ck-bl">{t("ck.country.geo")}</span>
            <span className="ck-bs">{geo?.consensus ? <Place code={geo.consensus} fmt={fmt} /> : t("ck.country.tie")}</span>
          </div>
          <div>
            <span className="ck-bv">{svc ? `${svc.votes}/${svc.answered}` : "-"}</span>
            <span className="ck-bl">{t("ck.country.svc")}</span>
            <span className="ck-bs">{svc?.consensus ? <Place code={svc.consensus} fmt={fmt} /> : t("ck.country.tie")}</span>
          </div>
          <div>
            <span className="ck-bv">{r?.asn?.number ? `AS${r.asn.number}` : "-"}</span>
            <span className="ck-bl">{r?.asn?.org || t("ck.country.asn")}</span>
            <span className="ck-bs">{r?.asn?.ipType ? t(`ck.ip.${["hosting", "residential", "mobile", "business"].includes(r.asn.ipType) ? r.asn.ipType : "unknown"}` as "ck.ip.unknown") : ""}</span>
          </div>
        </div>
        {flags.length > 0 && (
          <div className="ck-tb" role="table" aria-label={t("ck.country.flags")}>
            {flags.map((f) => (
              <div className="ck-tr" key={f.id} role="row" style={{ gridTemplateColumns: "20px minmax(0,1fr) auto" }}>
                <Disc kind={f.good === "good" ? "ok" : f.good === "bad" ? "bad" : ""} mark={f.good === "good" ? "ok" : f.good === "bad" ? "bad" : "nd"} />
                <span>{f.id}</span>
                <span className="mu">{f.reason || f.value}</span>
              </div>
            ))}
          </div>
        )}
        {sourceNote(env, head) && <span className="ck-meta">{sourceNote(env, head)}</span>}
      </div>
    </Body>
  );
}

function Place({ code, fmt }: { code: string; fmt: Ctx["fmt"] }) {
  return (
    <span className="inline-flex items-center gap-2">
      <Flag code={code} size={14} />
      {fmt.country(code)}
    </span>
  );
}

// ---------------------------------------------------------------------------------------------------------------------------------
// The sites

export function SitesSection({ env, read }: { env: Env; read: Read<SiteAccess | null> }) {
  const t = useT();
  return (
    <CheckCard
      label={t("ck.tile.sites")}
      title={t("ck.sites.title")}
      actions={env.owner && <RunButton onRun={() => env.run("site_reach")} busy={env.running === "site_reach"} />}
      foot={t("ck.sites.foot")}
    >
      <Reading read={read}>{(s) => <SitesBody env={env} s={s} />}</Reading>
    </CheckCard>
  );
}

function SitesBody({ env, s }: { env: Env; s: SiteAccess | null }) {
  const { t } = env.c;
  const { head, r } = sitesOf(s, env.c.family);
  const groups = r?.groups ?? [];
  const has = !!r && r.controlOk && groups.some((g) => g.answered > 0);
  return (
    <Body env={env} head={head} hasData={has} check="site_reach">
      <div className="ck-tb" role="table" aria-label={t("ck.sites.title")}>
        <div className="ck-tr hd" role="row" style={{ gridTemplateColumns: "minmax(0,1.6fr) 96px 96px 96px" }}>
          <span>{t("ck.sites.h.group")}</span>
          <span className="r">{t("ck.sites.h.open")}</span>
          <span className="r">{t("ck.sites.h.geo")}</span>
          <span className="r">{t("ck.sites.h.net")}</span>
        </div>
        {groups.map((g) => (
          <div className="ck-tr" key={g.id} role="row" style={{ gridTemplateColumns: "minmax(0,1.6fr) 96px 96px 96px" }}>
            <span>{t(g.id === "blocked_in_ru" ? "ck.sites.g.ru" : "ck.sites.g.geo")}</span>
            <span className="r mono">
              {g.available}/{g.answered}
            </span>
            <span className="r mono">{g.geoBlocked}</span>
            <span className="r mono">{g.blockedNetwork}</span>
          </div>
        ))}
      </div>
    </Body>
  );
}

// ---------------------------------------------------------------------------------------------------------------------------------
// The speed: the panel has no read of it yet, so the card keeps its place and says so

export function SpeedSection({ env }: { env: Env }) {
  const t = useT();
  return (
    <CheckCard label={t("ck.tile.speed")} title={t("ck.speed.title")} foot={t("ck.speed.foot")}>
      <div className="ck-body">
        <StateRow view={{ code: "never_run", dot: "off", title: t("ck.st.never.t"), sub: t("ck.speed.soon") }} nodeId={env.nodeId} />
      </div>
    </CheckCard>
  );
}

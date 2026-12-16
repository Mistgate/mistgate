import type { ReactNode } from "react";
import { useT } from "@/i18n";
import type { RunnableCheck, Head, SiteAccess } from "@/lib/nodecheck";
import { cx } from "@/lib/cx";
import { sitesOf, type Ctx } from "./model";
import { CheckCard, Reading, RunButton, StateRow, type Read } from "./parts";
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

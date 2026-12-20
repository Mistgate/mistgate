import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { buttonClass } from "@/components/ui/button";
import { useT } from "@/i18n";
import type { MessageKey } from "@/i18n/en";
import { cx } from "@/lib/cx";
import type { SiteAccess } from "@/lib/nodecheck";
import { siteLayer, siteLookOf, siteName, sitesOf, worseOnV6, type Ctx, type SiteGroup } from "./model";
import { CheckCard, Note, OffIn, paths, Reading, RunButton, StateDot, type Read } from "./parts";
import { Body, type Env } from "./sections";

// What opens from the node (the board's second card): the answer of the node's own address for two lists of sites, those that may be closed by
// the country and those that are blocked in Russia. Each group has its numbers; the table under them lists the sites that did not open, each
// with the layer it stopped at (DNS, TCP, TLS, HTTP), and the open ones are a click away. The data is one SiteReachResult per family.

const groupNames: Record<string, MessageKey> = { geo_restricted: "ck.sites.g.geo", blocked_in_ru: "ck.sites.g.ru" };
const order = ["geo_restricted", "blocked_in_ru"];

export function SitesSection({ env, read }: { env: Env; read: Read<SiteAccess | null> }) {
  const t = useT();
  const off = sitesOf(read.data, env.c.family).head.state === "sources_off";
  return (
    <CheckCard
      label={t("ck.tile.sites")}
      title={t("ck.sites.title")}
      actions={env.owner && !off && <RunButton onRun={() => env.run("site_reach")} busy={env.running === "site_reach"} />}
      foot={t("ck.sites.foot")}
    >
      <Reading read={read}>{(s) => <SitesBody env={env} s={s} />}</Reading>
    </CheckCard>
  );
}

function SitesBody({ env, s }: { env: Env; s: SiteAccess | null }) {
  const { c } = env;
  const { t } = c;
  const { head, r } = sitesOf(s, c.family);
  const groups = order.flatMap((id) => r?.groups.filter((g) => g.id === id) ?? []);
  // a result with its sites (or its counts) is drawn under the row of a state; a run that failed keeps the sites of the one before it
  const has = !!r && groups.some((g) => g.sites.length > 0 || g.answered > 0);
  const worse = c.family === 6 ? worseOnV6(s).length : 0;
  return (
    <Body env={env} head={head} hasData={has} check="site_reach">
      <div className="flex flex-col gap-5">
        <div className="ck-big c3">
          {order.map((id) => (
            <Big key={id} c={c} id={id} g={groups.find((g) => g.id === id)} />
          ))}
          <Control c={c} ok={!!r?.controlOk} />
        </div>
        {worse > 0 && (
          <Note
            tone="sky"
            icon={paths.info}
            title={t.n("ck.sites.v6.t", worse)}
            actions={
              <Link to="/nodes/$id" params={{ id: env.nodeId }} search={{ tab: "exit" }} className={buttonClass("secondary", "md")}>
                {t("ck.cn.split.btn")}
              </Link>
            }
          >
            {t("ck.sites.v6.s")}
          </Note>
        )}
        <SitesTable c={c} groups={groups} />
      </div>
    </Body>
  );
}

/** The numbers of a group: how many of the sites that answered opened, and what kept the others shut. A challenge is not a block and is not in the count. */
function Big({ c, id, g }: { c: Ctx; id: string; g: SiteGroup | undefined }) {
  const { t } = c;
  const challenge = g?.sites.filter((x) => x.verdict === "challenge").length ?? 0;
  const unclear = g?.sites.filter((x) => x.verdict === "unknown").length ?? 0;
  const off = g?.sites.filter((x) => x.verdict === "disabled").length ?? 0;
  const parts = g
    ? [
        g.geoBlocked > 0 && t.n("ck.sites.s.geo", g.geoBlocked),
        g.blockedNetwork > 0 && t.n("ck.sites.s.net", g.blockedNetwork),
        challenge > 0 && t.n("ck.sites.s.chal", challenge),
        unclear > 0 && t.n("ck.sites.s.unk", unclear),
        off > 0 && t.n("ck.sites.s.off", off),
      ].filter(Boolean)
    : [];
  const sub = parts.length > 0 ? parts.join(", ") : g && g.answered > 0 ? t("ck.sites.s.all") : "";
  return (
    <div data-group={id}>
      <span className="ck-bl">{t(groupNames[id]!)}</span>
      <span className={cx("ck-bv", !g && "mu")}>
        {g ? t("ck.sites.of", { a: g.available, n: g.answered }) : "-"}
        {g && <small>{t("ck.sites.avail")}</small>}
      </span>
      <span className="ck-bs">{sub}</span>
    </div>
  );
}

/** The control: sites open everywhere. Without one that opened, a node with no network of its own would look like a node that is shut out. */
function Control({ c, ok }: { c: Ctx; ok: boolean }) {
  const { t } = c;
  return (
    <div data-group="control">
      <span className="ck-bl">{t("ck.sites.ctl.l")}</span>
      <span className={cx("ck-bv", !ok && "crit")}>{t(ok ? "ck.sites.ctl.ok" : "ck.sites.ctl.no")}</span>
      <span className="ck-bs">{t(ok ? "ck.sites.ctl.ok.s" : "ck.sites.ctl.no.s")}</span>
    </div>
  );
}

function SitesTable({ c, groups }: { c: Ctx; groups: SiteGroup[] }) {
  const { t } = c;
  const [all, setAll] = useState(false);
  if (groups.every((g) => g.sites.length === 0)) return null;
  return (
    <div className="ck-tb site" role="table" aria-label={t("ck.sites.title")}>
      <div className="ck-tr hd" role="row">
        <span role="columnheader">{t("ck.sites.h.site")}</span>
        <span role="columnheader">{t("ck.sites.h.verdict")}</span>
        <span role="columnheader">{t("ck.sites.h.layer")}</span>
        <span className="r" role="columnheader">
          {t("ck.sites.h.time")}
        </span>
      </div>
      {groups
        .filter((g) => g.sites.length > 0)
        .map((g) => {
          // the open ones are folded: a group where all of them opened says so in its title
          const rows = all ? g.sites : g.sites.filter((x) => x.verdict !== "available");
          return (
            <GroupRows key={g.id} c={c} g={g} rows={rows} folded={!all && rows.length === 0} />
          );
        })}
      {groups.some((g) => g.sites.some((x) => x.verdict === "available")) && (
        <button type="button" className="ck-more" aria-expanded={all} onClick={() => setAll((v) => !v)}>
          {t(all ? "ck.sites.less" : "ck.sites.more")}
        </button>
      )}
    </div>
  );
}

function GroupRows({ c, g, rows, folded }: { c: Ctx; g: SiteGroup; rows: SiteGroup["sites"]; folded: boolean }) {
  const { t } = c;
  return (
    <>
      <div className="ck-tr sub" role="row" data-group={g.id}>
        <span className="ck-gp" role="cell">
          {`${t(groupNames[g.id] ?? "ck.sites.g.geo")} · ${g.total || g.sites.filter((x) => x.verdict !== "disabled").length}`}
          {folded && ` · ${t("ck.sites.allOpen")}`}
        </span>
      </div>
      {rows.map((x) => {
        const look = siteLookOf(x.verdict);
        const layer = siteLayer(t, x);
        return (
          <div className={cx("ck-tr", x.verdict === "disabled" && "off")} role="row" key={x.id} data-site={x.id} data-verdict={x.verdict}>
            <span className="min-w-0 truncate" role="cell">
              <bdi dir="ltr">{siteName(x.id)}</bdi>
            </span>
            <span className={cx("ck-v", look.tone)} role="cell">
              <StateDot kind={look.dot} />
              {t(look.word)}
            </span>
            {x.verdict === "disabled" ? (
              <OffIn className="se" role="cell" text={t("ck.off.in", { link: "\u0000" })} />
            ) : (
              <span className={cx("se", !layer && "none")} role="cell">
                {layer || "-"}
              </span>
            )}
            <span className="r mono mu" role="cell">
              {x.ms > 0 ? <bdi dir="ltr">{`${x.ms} ${t("hl.ms")}`}</bdi> : "-"}
            </span>
          </div>
        );
      })}
    </>
  );
}

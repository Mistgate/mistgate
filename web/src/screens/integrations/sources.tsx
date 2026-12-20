import { useQuery } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { useToast } from "@/components/ui/toast";
import { Spinner } from "@/components/windows";
import { useT, type T } from "@/i18n";
import { cx } from "@/lib/cx";
import { checkSourcesQuery, useSetCheckSource, type CheckSource } from "@/lib/nodecheck";
import { meQuery } from "@/lib/session";
import { siteName, sourceName } from "@/screens/nodecheck/model";
import { Dlg, ErrCard, Gl, Skeleton } from "../ai/bits";
import "./sources.css";

/**
 * Integrations -> Node checks (the board's PnIgSrc*): every outside service the nodes ask while they check themselves, with the owner's switch in
 * its row (GetCheckSources / SetCheckSource). Three cards: the address databases, the services (Cloudflare first: it is the check's canary), the
 * sites of the availability check with its controls. A switch saves at once with a spinner; only the two that stop a whole check on every node
 * (Cloudflare, the last control site that is on) ask first. Every admin reads it; only the owner switches. The VPS edition only.
 */

/** The marks of the IP region check by the brand they ask; the names of the sources and the sites are the checks tab's. */
const flagName: Record<string, string> = {
  search_captcha: "Google Search",
  youtube_premium: "YouTube Premium",
  youtube_music: "YouTube Music",
  chatgpt: "ChatGPT",
  reddit_guest: "Reddit",
  netflix: "Netflix",
};

const keyOf = (s: CheckSource) => `${s.check}:${s.id}`;
const isControl = (s: CheckSource) => s.check === "site_reach" && s.group === "controls";
const nameOf = (s: CheckSource) =>
  s.check === "site_reach" ? (isControl(s) ? s.host : siteName(s.id)) : s.group === "flags" ? (flagName[s.id] ?? s.id) : (sourceName[s.id] ?? s.id);
const onOf = (a: readonly CheckSource[]) => a.filter((s) => s.enabled).length;

/** The number of services switched off: the badge of the tab. */
export const offCount = (list: readonly CheckSource[] | undefined) => (list ? list.length - onOf(list) : 0);

export function SourcesTab({ owner }: { owner: boolean }) {
  const t = useT();
  const toast = useToast();
  const q = useQuery(checkSourcesQuery);
  const me = useQuery(meQuery).data;
  const set = useSetCheckSource();
  const [busy, setBusy] = useState<Record<string, boolean>>({});
  const [err, setErr] = useState("");
  const [ask, setAsk] = useState<CheckSource | null>(null);
  const [open, setOpen] = useState(false);

  const save = async (s: CheckSource, enabled: boolean) => {
    const k = keyOf(s);
    setBusy((b) => ({ ...b, [k]: true }));
    setErr((e) => (e === k ? "" : e));
    try {
      await set.mutateAsync({ check: s.check, id: s.id, enabled });
    } catch {
      // the switch was never moved: it shows what the panel still has
      setErr(k);
      toast.error(t("cks.toast.err"));
    } finally {
      setBusy((b) => {
        const n = { ...b };
        delete n[k];
        return n;
      });
    }
  };

  const all = q.data?.sources ?? [];
  const ipr = all.filter((s) => s.check === "ip_region");
  const geo = ipr.filter((s) => s.group === "geo_db" && !s.canary);
  const svc = [...ipr.filter((s) => s.canary), ...ipr.filter((s) => !s.canary && s.group !== "geo_db")];
  const ctl = all.filter(isControl);
  const sites = all.filter((s) => s.check === "site_reach" && !isControl(s));
  const allOff = q.isSuccess && onOf(geo) === 0 && onOf(svc) === 0;

  const flip = (s: CheckSource) => {
    if (!owner || busy[keyOf(s)]) return;
    // a control site still being switched off counts as off: two quick clicks must not drop the last one unasked
    const ctlLeft = ctl.filter((c) => c.enabled && !busy[keyOf(c)]).length;
    if (s.enabled && (s.canary || (isControl(s) && ctlLeft <= 1))) setAsk(s);
    else void save(s, !s.enabled);
  };
  const row = (s: CheckSource) => <Row key={keyOf(s)} t={t} s={s} owner={owner} busy={!!busy[keyOf(s)]} err={err === keyOf(s)} onFlip={() => flip(s)} />;
  // "Turn all on" leaves an opt-in service off: turning one on is the owner's own decision to let it see the addresses
  const allOn = () => [...geo, ...svc].filter((s) => !s.enabled && !s.optIn).forEach((s) => void save(s, true));

  const sitesOff = sites.filter((s) => !s.enabled);
  const sitesOn = sites.filter((s) => s.enabled);

  return (
    <div className="ir-tab is-tab">
      <div className="is-head">
        <div>
          <h2>{t("cks.title")}</h2>
          <p>{t("cks.lead")}</p>
        </div>
        {q.isSuccess && <span className="is-cnt">{t("cks.sum", { on: onOf(all), n: all.length })}</span>}
      </div>
      {!owner && <Nb icon="M7 11V8a5 5 0 0 1 10 0v3M5 11h14v9H5z" title={t("cks.guest.t")} sub={t("cks.guest.s", { name: me?.admin?.displayName ?? "" })} />}
      {allOff && (
        <Nb
          tone="warn"
          icon="M12 4v8M7.05 6.95a7 7 0 1 0 9.9 0"
          title={t("cks.alloff.t")}
          sub={t("cks.alloff.s")}
          action={
            owner && (
              <Button size="sm" onClick={allOn}>
                {t("cks.alloff.btn")}
              </Button>
            )
          }
        />
      )}
      {q.isPending ? (
        <Skeleton />
      ) : q.isError ? (
        <ErrCard onRetry={() => void q.refetch()} title={t("cks.err.t")} body={t("cks.err.s")} retry={t("cks.retry")} />
      ) : (
        <div className="is-grid">
          <Card t={t} title={t("cks.g.geo.t")} sub={t("cks.g.geo.s")} list={geo} none={onOf(geo) === 0 && !allOff ? t("cks.none.geo") : ""}>
            {geo.map(row)}
          </Card>
          <Card t={t} title={t("cks.g.svc.t")} sub={t("cks.g.svc.s")} list={svc} none={onOf(svc) === 0 && !allOff ? t("cks.none.svc") : ""}>
            {svc.map(row)}
          </Card>
          <Card
            t={t}
            wide
            title={t("cks.g.site.t")}
            sub={t("cks.g.site.s")}
            list={[...ctl, ...sites]}
            none={ctl.length > 0 && onOf(ctl) === 0 ? t("cks.none.ctl") : ""}
            after={
              <>
                {open && <div className="is-rows c2">{sites.map(row)}</div>}
                {(open || sitesOn.length > 0) && (
                  <button type="button" className="ir-fold is-fold" aria-expanded={open} onClick={() => setOpen(!open)}>
                    <span className="ir-fl">
                      {sitesOn.slice(0, 10).map((s) => (
                        <span key={s.id} className="ir-fc">
                          <i className="ck-d0 ok" aria-hidden="true" />
                          {nameOf(s)}
                        </span>
                      ))}
                    </span>
                    <span className="ir-fm">{open ? t("cks.less") : t("cks.more", { on: sitesOn.length, n: sites.length })}</span>
                  </button>
                )}
              </>
            }
          >
            <Sub title={t("cks.ctl.t")} sub={t("cks.ctl.s")} />
            {ctl.map(row)}
            <Sub title={t("cks.sites.t", { n: sites.length })} sub={open ? "" : sitesOff.length > 0 ? t("cks.sites.s.fold") : t("cks.sites.s.all")} />
            {!open && sitesOff.map(row)}
          </Card>
        </div>
      )}
      {ask && (
        <Dlg
          title={t(ask.canary ? "cks.cfm.cf.t" : "cks.cfm.ctl.t")}
          onClose={() => setAsk(null)}
          className="is-dlg"
          footer={
            <>
              <Button onClick={() => setAsk(null)}>{t("common.cancel")}</Button>
              <Button
                variant="danger"
                onClick={() => {
                  void save(ask, false);
                  setAsk(null);
                }}
              >
                {t("cks.cfm.ok")}
              </Button>
            </>
          }
        >
          <p>{t(ask.canary ? "cks.cfm.cf.s" : "cks.cfm.ctl.s")}</p>
        </Dlg>
      )}
    </div>
  );
}

/** A note over the cards (the board's .ck-nb): who may switch, or that the IP country check has nothing left to ask. */
function Nb({ tone, icon, title, sub, action }: { tone?: "warn"; icon: string; title: string; sub: string; action?: ReactNode }) {
  return (
    <div className={cx("is-nb", tone)} role="status">
      <Gl d={icon} />
      <div>
        <b>{title}</b>
        <span>{sub}</span>
      </div>
      {action}
    </div>
  );
}

function Card({ t, title, sub, list, none, wide, after, children }: { t: T; title: string; sub: string; list: readonly CheckSource[]; none: string; wide?: boolean; after?: ReactNode; children: ReactNode }) {
  return (
    <section className={cx("card is-g", wide && "wide")} aria-label={title}>
      <div className="ch">
        <div className="is-gt">
          <h3>{title}</h3>
          <span>{sub}</span>
        </div>
        <span className="ck-meta">{t("cks.sum", { on: onOf(list), n: list.length })}</span>
      </div>
      {none && <p className="is-gn">{none}</p>}
      <div className="is-rows">{children}</div>
      {after}
    </section>
  );
}

const Sub = ({ title, sub }: { title: string; sub: string }) => (
  <div className="is-sh">
    <b>{title}</b>
    {sub && <span>{sub}</span>}
  </div>
);

function Row({ t, s, owner, busy, err, onFlip }: { t: T; s: CheckSource; owner: boolean; busy: boolean; err: boolean; onFlip: () => void }) {
  const name = nameOf(s);
  const tags: [string, string][] = [];
  if (!s.v6) tags.push(["", t("cks.tag.v4")]);
  if (s.plain) tags.push(["warn", t("cks.tag.plain")]);
  if (s.optIn) tags.push(["", t("cks.tag.optin")]);
  return (
    <div className={cx("is-r", !s.enabled && "off", err && "err")} data-source={keyOf(s)}>
      <div className="is-rn">
        <div className="is-rt">
          <b>{name}</b>
          {s.host !== name && <bdi className="mono">{s.host}</bdi>}
          {tags.map(([tone, text]) => (
            <span key={text} className={cx("tag", tone)}>
              {text}
            </span>
          ))}
        </div>
        {s.canary && <p className="is-cap">{t("cks.cap.cf")}</p>}
        {/* the terms of IP2Location.io ask for this credit, in English, while the nodes ask it */}
        {s.id === "ip2location_io" && s.enabled && (
          <p className="is-at" dir="ltr">
            <a href="https://www.ip2location.io" target="_blank" rel="noreferrer">
              IP geolocation
            </a>{" "}
            by IP2Location.io
          </p>
        )}
        {err && <p className="is-er">{t(s.enabled ? "cks.rowErr.on" : "cks.rowErr.off")}</p>}
      </div>
      <div className="is-sw">
        {busy && (
          <>
            <Spinner />
            <span className="is-st">{t("cks.saving")}</span>
          </>
        )}
        <Switch checked={s.enabled} disabled={!owner || busy} aria-label={name} title={owner ? undefined : t("cks.guest.t")} onCheckedChange={onFlip} />
      </div>
    </div>
  );
}

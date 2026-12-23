import { queryOptions, useMutation, useQuery } from "@tanstack/react-query";
import { CopyButton } from "@/components/copy-button";
import { dnsGlyph } from "@/components/ui/protocol-glyphs";
import { Button } from "@/components/ui/button";
import { profiles } from "@/lib/api";
import { cx } from "@/lib/cx";
import { errorText } from "@/lib/errors";
import { useFmt } from "@/lib/format";
import { protocolName } from "@/lib/series";
import { useTx, type Tx } from "@/screens/users/t";
import { G } from "@/screens/users/user-bits";
import { isDnsTunnel, recordsVerdict, type DnsRecords, type RecordsVerdict } from "./dnstunnel-model";
import "./dnstunnel.css";

// The DNS tunnel (protocol "dnstunnel", experimental) wherever the panel shows it: the warning and the marks of the profile, the
// check of its domain as it is typed, the two DNS records of a server with their check, and who gets the channel. The classes
// (dt-) are in dnstunnel.css and stand on their own, so the same pieces sit in the wizard, on the profile page and on a node's page.

/** The name of a protocol as the profile screens write it: the plugin's own, but the DNS tunnel in the reader's language, and plain WireGuard (`shownAs`) under its own name. */
export const protocolLabel = (id: string, displayName: string | undefined, t: Tx) => (isDnsTunnel(id) ? t("dnst.name") : id === "wg" ? protocolName(id) : (displayName ?? id));

const warnGlyph = "M12 4l9 16H3zM12 10v4M12 17v.5";

// ---- the marks

/**
 * The profile's two tags: "experimental" and what it is for. `short` is the one small tag of a table or a phone (the whole text in
 * its tooltip); `fold` is a row of a list: the one word where there is room and the small tag where there is not (dnstunnel.css decides).
 */
export function DnsTunnelTags({ short, fold, className }: { short?: boolean; fold?: boolean; className?: string }) {
  const t = useTx();
  const whole = `${t("dnst.tag.exp")} · ${t("dnst.tag.for")}`;
  return (
    <span className={cx("dt-tags", fold && "fold", className)}>
      {!short && (
        <span className="dt-tag warn dt-full" title={fold ? whole : undefined}>
          {t("dnst.tag.exp")}
          {fold && <span className="sr-only"> · {t("dnst.tag.for")}</span>}
        </span>
      )}
      {!short && !fold && <span className="dt-tag">{t("dnst.tag.for")}</span>}
      {(short || fold) && (
        <span className="dt-tag warn dt-short" title={whole}>
          {t("dnst.tag.expShort")}
          <span className="sr-only"> · {t("dnst.tag.for")}</span>
        </span>
      )}
    </span>
  );
}

/** The warning over the profile's settings: what the channel is, and what it is not. */
export function DnsTunnelWarning({ className }: { className?: string }) {
  const t = useTx();
  return (
    <div className={cx("dt-warn", className)} role="note">
      <span className="dt-warn-g" aria-hidden>
        <G d={warnGlyph} size={20} stroke={1.5} />
      </span>
      <div>
        <b>{t("dnst.warn.title")}</b>
        <ul>
          <li>{t("dnst.warn.slow")}</li>
          <li>{t("dnst.warn.app")}</li>
          <li>{t("dnst.warn.ru")}</li>
          <li>{t("dnst.warn.domain")}</li>
        </ul>
      </div>
    </div>
  );
}

/** The dot of a state: a shape as well as a colour (found, half, crossed, a turning ring, an empty ring). */
function Dot({ k }: { k: "ok" | "part" | "bad" | "busy" | "none" }) {
  return <i className={cx("dt-dot", k)} aria-hidden />;
}

/**
 * Who gets the channel (the board's subscription preview): the Mistgate app does, the apps a subscription link feeds do not. The
 * names are the apps' own; subs/clientsync.go is where the server is given out.
 */
export function DnsTunnelApps({ className }: { className?: string }) {
  const t = useTx();
  const rows = [
    { l: "M", name: "Mistgate", sub: t("dnst.apps.mg"), gets: true },
    { l: "H", name: "Happ", sub: t("dnst.apps.happ"), gets: false },
    { l: "K", name: "Klick", sub: t("dnst.apps.klick"), gets: false },
    { l: "A", name: "AmneziaVPN", sub: t("dnst.apps.amnezia"), gets: false },
  ];
  return (
    <div className={cx("dt-apps", className)}>
      <p className="dt-lead">{t("dnst.apps.lead")}</p>
      <ul>
        {rows.map((r) => (
          <li key={r.name}>
            <span className="dt-lg" aria-hidden>
              {r.l}
            </span>
            <div>
              <b>{r.name}</b>
              <span>{r.sub}</span>
            </div>
            <span className={cx("dt-gs", r.gets ? "ok" : "no")}>
              <Dot k={r.gets ? "ok" : "none"} />
              {t(r.gets ? "dnst.apps.gets" : "dnst.apps.no")}
            </span>
          </li>
        ))}
      </ul>
      <p className="dt-fine">{t("dnst.apps.rest")}</p>
    </div>
  );
}

// ---- the records of one server

/** The records to add for a server's zone, without a lookup. One cache entry per server, shared by the card and a node's row. */
export const dnsRecordsQuery = (inboundId: string) =>
  queryOptions({
    queryKey: ["profiles", "dns-records", inboundId],
    queryFn: ({ signal }): Promise<DnsRecords> => profiles.getDnsTunnelRecords({ inboundId, check: false }, { signal }),
    staleTime: 30_000,
  });

const toneOf: Record<RecordsVerdict, "ok" | "warn" | "bad" | "quiet"> = { idle: "quiet", ok: "ok", one: "warn", none: "warn", wait: "quiet", taken: "bad", failed: "quiet", aaaa: "warn", notReached: "warn", noIp: "warn" };
const dotOf = { ok: "ok", warn: "part", bad: "bad", quiet: "none" } as const;

const stateLook: Record<string, { k: "ok" | "part" | "bad" | "none"; key: "dnst.st.found" | "dnst.st.missing" | "dnst.st.other_value" | "dnst.st.taken" | "dnst.st.lookup_failed" }> = {
  found: { k: "ok", key: "dnst.st.found" },
  missing: { k: "bad", key: "dnst.st.missing" },
  other_value: { k: "part", key: "dnst.st.other_value" },
  taken: { k: "bad", key: "dnst.st.taken" },
  lookup_failed: { k: "none", key: "dnst.st.lookup_failed" },
};

function footText(v: RecordsVerdict, d: DnsRecords, ago: string, t: Tx): string {
  switch (v) {
    case "ok":
      return t(d.reached === "yes" ? "dnst.ft.okReached" : "dnst.ft.ok", { ago });
    case "taken": {
      const node = d.records.find((r) => r.takenBy)?.takenBy ?? "";
      return node ? t("dnst.ft.taken", { node }) : t("dnst.ft.takenBare");
    }
    default:
      return t(`dnst.ft.${v}`);
  }
}

/** What a scene of the dev kit starts the card from: a check's answer already here, or the check still running. A real page has none. */
export type DnsRecordsDemo = { checked?: DnsRecords; checking?: boolean };
/** /dev-kit: the scene's own state of a server's card, by inbound id (as node/sni-scan's sniDemo). */
export const dnsDemo: { current: ((inboundId: string) => DnsRecordsDemo | undefined) | null } = { current: null };

/**
 * The two DNS records of one server (the zone's NS and the name server's A), each with its name and value to copy, and "Check", which
 * asks the public DNS what it holds now. The names and values read left to right in every language. Until the node has reported its
 * key the card says that the app does not get the server yet. `nodeName` in the title tells the cards of a profile apart.
 */
export function DnsRecordsCard({ inboundId, nodeName, className, demo = dnsDemo.current?.(inboundId) }: { inboundId: string; nodeName?: string; className?: string; demo?: DnsRecordsDemo }) {
  const t = useTx();
  const fmt = useFmt();
  // while the key is awaited the card looks again by itself, so the notice goes when the node reports
  const q = useQuery({ ...dnsRecordsQuery(inboundId), refetchInterval: (query) => (query.state.data && !query.state.data.publicReported ? 20_000 : false) });
  const check = useMutation({ mutationFn: (): Promise<DnsRecords> => profiles.getDnsTunnelRecords({ inboundId, check: true }) });
  const answer = demo?.checked ?? check.data;
  // a check of the zone the profile had before its domain was changed says nothing of the new one
  const data = answer && (!q.data || answer.zone === q.data.zone) ? answer : q.data;
  const busy = !!demo?.checking || check.isPending;

  const head = (
    <div className="dt-h">
      <span className="dt-ic" aria-hidden>
        <G d={dnsGlyph} size={16} stroke={1.5} />
      </span>
      <h3>
        {t("dnst.rec.title")}
        {/* a node's name is written as the owner wrote it, not in the title's capitals */}
        {nodeName && <span className="dt-node"> · {nodeName}</span>}
      </h3>
    </div>
  );
  if (!data) {
    return (
      <section className={cx("dt-card", className)} data-dns-records={inboundId} aria-busy={q.isPending || undefined}>
        {head}
        {q.isError ? (
          <div className="dt-ft">
            <span className="dt-ts bad" role="alert">
              <Dot k="bad" />
              {t("dnst.rec.loadErr")}
            </span>
            <Button size="md" onClick={() => void q.refetch()}>
              {t("pf.err.retry")}
            </Button>
          </div>
        ) : (
          <div className="dt-sk" aria-label={t("dnst.rec.loading")}>
            <i />
            <i />
          </div>
        )}
      </section>
    );
  }

  const v: RecordsVerdict = busy ? "idle" : recordsVerdict(data);
  const tone = toneOf[v];
  const keyHere = data.publicReported || !!q.data?.publicReported;
  return (
    <section className={cx("dt-card", className)} data-dns-records={inboundId} data-verdict={busy ? "checking" : v}>
      {head}
      {!keyHere && (
        <div className="dt-key" role="status">
          <Dot k="busy" />
          <div>
            <b>{t("dnst.key.title")}</b>
            <span>{t("dnst.key.body")}</span>
          </div>
        </div>
      )}
      <div className="dt-recs" role="list">
        <div className="dt-rec hd" aria-hidden>
          <span>{t("dnst.rec.col.type")}</span>
          <span>{t("dnst.rec.col.name")}</span>
          <span>{t("dnst.rec.col.value")}</span>
          <span />
        </div>
        {data.records.map((r) => {
          // while nothing is visible yet a missing record is no fault of the owner: its mark is quiet, as the foot is
          const look = busy ? undefined : v === "wait" ? { ...stateLook.missing!, k: "none" as const } : stateLook[r.state];
          return (
            <div key={r.type} className="dt-rec" role="listitem">
              <span className="dt-tag mono">{r.type}</span>
              <span className="dt-cell" data-l={t("dnst.rec.col.name")}>
                <code dir="ltr">{r.name}</code>
                <CopyButton value={r.name} iconOnly exact label={t("dnst.rec.copyName", { type: r.type })} />
              </span>
              <span className="dt-cell" data-l={t("dnst.rec.col.value")}>
                {r.value ? (
                  <>
                    <span className="dt-val">
                      <code dir="ltr">{r.value}</code>
                      {r.state === "other_value" && r.seen.length > 0 && !busy && (
                        <small>
                          {/* the addresses and names the lookup found read left to right, the word before them in the reader's direction */}
                          {t("dnst.rec.seen", { seen: "" })}
                          <bdi dir="ltr">{r.seen.join(", ")}</bdi>
                        </small>
                      )}
                    </span>
                    <CopyButton value={r.value} iconOnly exact label={t("dnst.rec.copyValue", { type: r.type })} />
                  </>
                ) : (
                  <em>{t("dnst.rec.noValue")}</em>
                )}
              </span>
              <span className={cx("dt-st", busy ? "busy" : look?.k)}>
                {busy ? (
                  <>
                    <Dot k="busy" />
                    {t("dnst.st.checking")}
                  </>
                ) : (
                  look && (
                    <>
                      <Dot k={look.k} />
                      {t(look.key)}
                    </>
                  )
                )}
              </span>
            </div>
          );
        })}
      </div>
      <div className="dt-ft">
        {busy ? (
          <span className="dt-ts quiet" role="status">
            {t("dnst.ft.checking")}
          </span>
        ) : check.isError && !demo ? (
          <span className="dt-ts bad" role="alert">
            <Dot k="bad" />
            {t("dnst.rec.checkErr", { why: errorText(check.error, t) })}
          </span>
        ) : (
          <span className={cx("dt-ts", tone)} role="status">
            {v !== "idle" && <Dot k={dotOf[tone]} />}
            {footText(v, data, fmt.ago(Number(data.checkedUnix)), t)}
          </span>
        )}
        <Button variant="primary" size="md" aria-disabled={busy || undefined} className="aria-disabled:cursor-default aria-disabled:opacity-60" onClick={() => !busy && check.mutate()}>
          {busy ? t("dnst.checking") : v === "idle" || v === "noIp" ? t("dnst.check") : t("dnst.again")}
        </Button>
      </div>
    </section>
  );
}

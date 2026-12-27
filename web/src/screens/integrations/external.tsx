import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { CopyButton } from "@/components/copy-button";
import { Button } from "@/components/ui/button";
import { SubscriptionHostState, type SubscriptionHost } from "@/gen/mistgate/subhost/v1/subhost_pb";
import { useT } from "@/i18n";
import type { MessageKey } from "@/i18n/en";
import { cx } from "@/lib/cx";
import { useFmt } from "@/lib/format";
import { instanceQuery } from "@/lib/instance";
import { subHostQuery } from "@/lib/queries";
import { telegramQuery } from "@/lib/telegram";
import type { IgRow } from "@/lib/igstatus";
import { OwnerOnly, ICONS } from "../ai/bits";
import { CodeBlock } from "./parts";
import { reveal, veilText } from "@/lib/private";

// "What to create outside" (PnIgExt): everything the owner has to make in a place the panel cannot reach: the DNS records of the subscription host at the
// registrar, and the values of the panel watcher (a Worker in the owner's Cloudflare). Nothing here is a secret: the bot's token is not shown by the panel, only the
// command that asks for it.

export type DnsKind = "found" | "missing" | "later" | "blind";
export type DnsRow = { type: string; name: string; value: string; why: MessageKey; kind: DnsKind };

/** The records the subscription host needs from the owner's DNS, with what the panel saw of them. Only the CAA record is the owner's to make (the host's A and AAAA are the node's own). */
export function dnsRows(host: Pick<SubscriptionHost, "state" | "domain" | "caaRecord" | "caaStatus" | "caaWaived"> | null | undefined): DnsRow[] {
  if (!host || host.state === SubscriptionHostState.OFF || host.state === SubscriptionHostState.UNSPECIFIED || !host.caaRecord) return [];
  // "sub.example.org. CAA 0 issue "letsencrypt.org"": the name, the type, the value
  const m = /^(\S+?)\.?\s+CAA\s+(.+)$/.exec(reveal(host.caaRecord));
  const kind: DnsKind = host.caaWaived || host.caaStatus === "account_pending" ? "later" : host.caaStatus === "present" ? "found" : host.caaStatus === "absent" ? "missing" : "blind";
  return [{ type: "CAA", name: m ? veilText(m[1]!) : host.domain, value: m ? veilText(m[2]!) : host.caaRecord, why: "igr.ext.dns.caa", kind }];
}

/** How many records the owner still has to create: the number on the tab. */
export const missingCount = (host: Parameters<typeof dnsRows>[0]) => dnsRows(host).filter((r) => r.kind === "missing").length;

const kindText: Record<DnsKind, MessageKey> = { found: "igr.ext.found", missing: "igr.ext.missing", later: "igr.ext.later", blind: "igr.ext.blind" };
const kindTone: Record<DnsKind, string> = { found: "", missing: "sky", later: "mu", blind: "mu" };
const kindDot: Record<DnsKind, string> = { found: "ok", missing: "sky", later: "off", blind: "off" };

export function ExternalTab({ owner, rows }: { owner: boolean; rows: IgRow[] }) {
  const t = useT();
  if (!owner) return <OwnerOnly title={t("igr.ext.owner")} icon={ICONS.lock} />;
  return (
    <div className="ir-tab">
      <DnsCard />
      <WatcherCard watcher={rows.find((r) => r.id === "panel_watcher")} />
    </div>
  );
}

function DnsCard() {
  const t = useT();
  const host = useQuery({ ...subHostQuery, refetchInterval: 60_000 });
  const list = dnsRows(host.data);
  return (
    <section className="card ir-ext" aria-label={t("igr.ext.dns.aria")}>
      <div className="ch">
        <h3>{t("igr.ext.dns.t")}</h3>
        <Button size="sm" disabled={host.isFetching} onClick={() => void host.refetch()}>
          {t("igr.ext.dns.check")}
        </Button>
      </div>
      <p>{t("igr.ext.dns.p")}</p>
      {list.length > 0 ? (
        <div className="ck-tb ir-tb">
          <div className="ck-tr hd">
            <span>{t("igr.ext.col.type")}</span>
            <span>{t("igr.ext.col.name")}</span>
            <span>{t("igr.ext.col.value")}</span>
            <span>{t("igr.ext.col.for")}</span>
            <span>{t("igr.ext.col.status")}</span>
            <span />
          </div>
          {list.map((r) => (
            <div className="ck-tr" key={`${r.type}-${r.name}`} data-kind={r.kind}>
              <span className="mono">{r.type}</span>
              <span className="mono">{r.name}</span>
              <span className="mono se">{r.value}</span>
              <span className="se">{t(r.why)}</span>
              <span className={cx("ck-v", kindTone[r.kind])}>
                <i className={cx("ck-d0", kindDot[r.kind])} aria-hidden="true" />
                {t(kindText[r.kind])}
              </span>
              <CopyButton value={`${r.name}. ${r.type} ${r.value}`} iconOnly label={t("igr.ext.dns.copy")} />
            </div>
          ))}
        </div>
      ) : (
        <p className="ir-empty">{t("igr.ext.dns.none")}</p>
      )}
      <p className="ir-empty">
        {t("igr.ext.dns.tunnel")}:{" "}
        <Link to="/profiles" className="ir-lk">
          {t("igr.w.tunnel")}
        </Link>
      </p>
    </section>
  );
}

function WatcherCard({ watcher }: { watcher?: IgRow }) {
  const t = useT();
  const fmt = useFmt();
  const url = useQuery(instanceQuery).data?.instance?.adminUrl ?? "";
  const chat = useQuery(telegramQuery).data?.mine?.chatId;
  const heard = watcher?.state === "ok" && watcher.lastOkUnix > 0;
  const vars = `[vars]\nHEALTH_URL = "${url}"`;
  const sec = [`echo ${chat ? veilText(String(chat)) : "<chat id>"} | wrangler secret put TELEGRAM_CHAT_ID`, "wrangler secret put TELEGRAM_BOT_TOKEN"].join("\n");
  const blind = (
    <span className="ck-v mu">
      <i className="ck-d0 off" aria-hidden="true" />
      {t("igr.ext.blind")}
    </span>
  );
  return (
    <section className="card ir-ext" aria-label={t("igr.ext.w.aria")}>
      <div className="ch">
        <h3>{t("igr.ext.w.t")}</h3>
        <span className="ck-meta">{heard ? t("igr.ext.w.heard", { when: fmt.ago(watcher.lastOkUnix) }) : t("igr.ext.w.meta")}</span>
      </div>
      <p>{t("igr.ext.w.p")}</p>
      <div className="ck-tb ir-tb sec">
        <div className="ck-tr hd">
          <span>{t("igr.ext.col.name")}</span>
          <span>{t("igr.ext.col.value")}</span>
          <span>{t("igr.ext.col.from")}</span>
          <span>{t("igr.ext.col.status")}</span>
          <span />
        </div>
        <div className="ck-tr" data-name="HEALTH_URL">
          <span className="mono">HEALTH_URL</span>
          <span className="mono se">{url || t("igr.ext.w.noUrl")}</span>
          <span className="se">{t("igr.ext.w.url")}</span>
          {blind}
          {url ? <CopyButton value={url} iconOnly label={t("igr.ext.w.copy")} /> : <span />}
        </div>
        <div className="ck-tr" data-name="TELEGRAM_CHAT_ID">
          <span className="mono">TELEGRAM_CHAT_ID</span>
          <span className="mono se">
            {chat ? (
              veilText(String(chat))
            ) : (
              <Link to={"/integrations" as never} search={{ tab: "telegram" } as never} className="ir-lk">
                {t("igr.ext.w.noChat")}
              </Link>
            )}
          </span>
          <span className="se">{t("igr.ext.w.chat")}</span>
          {blind}
          {chat ? <CopyButton value={veilText(String(chat))} iconOnly label={t("igr.ext.w.copy")} /> : <span />}
        </div>
        <div className="ck-tr" data-name="TELEGRAM_BOT_TOKEN">
          <span className="mono">TELEGRAM_BOT_TOKEN</span>
          <span className="se">{t("igr.ext.w.tok.v")}</span>
          <span className="se">{t("igr.ext.w.tok.f")}</span>
          {blind}
          <span />
        </div>
      </div>
      <div className="ir-code">
        <b>{t("igr.ext.w.vars")}</b>
        <CodeBlock text={vars} lang="wrangler.toml" />
        <b>{t("igr.ext.w.sec")}</b>
        <CodeBlock text={sec} lang="shell" />
      </div>
    </section>
  );
}

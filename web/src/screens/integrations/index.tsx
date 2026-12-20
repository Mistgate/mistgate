import { useQuery } from "@tanstack/react-query";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import { useT } from "@/i18n";
import { useEdition } from "@/lib/edition";
import { integrationStatusQuery } from "@/lib/igstatus";
import { checkSourcesQuery } from "@/lib/nodecheck";
import { subHostQuery } from "@/lib/queries";
import { useIsOwner } from "@/lib/updates";
import { ErrCard, Gl, Skeleton } from "../ai/bits";
import { ExternalTab, missingCount } from "./external";
import { RegistryTab, summaryOf } from "./registry";
import { offCount, SourcesTab } from "./sources";
import { igTabs, type IgTab } from "./tabs";
import { TelegramCard, type LinkCode } from "./telegram";
import "./registry.css";

/**
 * Integrations, as the board draws it (PnIg): the registry of every outside link of the panel with one status model, what to create outside (the
 * records at the registrar, the watcher's values) and the Telegram alerts of the admins, where every admin links their own chat. Every admin reads the
 * registry; a row that is the owner's to see comes as "owner only". MCP, the API tokens and the approval inbox are in the AI section (ADR 0014).
 */
export function IntegrationsScreen() {
  return <IntegrationsView />;
}

/** What a scene of the dev kit puts in place of what the page would find out by itself (the link code the chat waits on, the open tab and row). */
export type IntegrationsScene = { code?: LinkCode; tab?: IgTab; row?: string };

/** The tabs under the title; the number on one says how much waits there. */
function TabStrip({ tabs, value, label, onPick }: { tabs: { value: IgTab; label: string; n: number; mu?: boolean }[]; value: IgTab; label: string; onPick: (v: IgTab) => void }) {
  const pick = (i: number) => {
    const next = tabs[(i + tabs.length) % tabs.length];
    if (!next) return;
    onPick(next.value);
    document.getElementById(`igr-tab-${next.value}`)?.focus();
  };
  return (
    <div role="tablist" aria-label={label} className="sb-tabs">
      {tabs.map((x, i) => (
        <button
          key={x.value}
          id={`igr-tab-${x.value}`}
          type="button"
          role="tab"
          aria-selected={x.value === value}
          aria-controls="igr-tabpanel"
          tabIndex={x.value === value ? 0 : -1}
          onClick={() => onPick(x.value)}
          onKeyDown={(e) => {
            const step = e.key === "ArrowRight" || e.key === "ArrowDown" ? 1 : e.key === "ArrowLeft" || e.key === "ArrowUp" ? -1 : 0;
            if (step === 0) return;
            e.preventDefault();
            pick(i + step);
          }}
        >
          {x.label}
          {x.n > 0 && <span className={x.mu ? "bdg mu" : "bdg sky"}>{x.n}</span>}
        </button>
      ))}
    </div>
  );
}

export function IntegrationsView({ scene }: { scene?: IntegrationsScene }) {
  const t = useT();
  const owner = useIsOwner();
  const navigate = useNavigate();
  const search = useSearch({ strict: false }) as { tab?: IgTab; row?: string };
  const [local, setLocal] = useState<{ tab?: IgTab; row?: string }>({ tab: scene?.tab, row: scene?.row });
  const where = scene ? local : search;
  // the node checks are not in the Cloudflare edition: no tab of their switches there
  const checks = !useEdition().off("node_checks");
  const tab: IgTab = igTabs.includes(where.tab as IgTab) && (checks || where.tab !== "src") ? (where.tab as IgTab) : "all";
  const sources = useQuery({ ...checkSourcesQuery, enabled: checks });
  const status = useQuery(integrationStatusQuery);
  const host = useQuery({ ...subHostQuery, refetchInterval: 60_000, enabled: owner });
  const go = (next: { tab?: IgTab; row?: string }) => {
    const to = { ...(next.tab && next.tab !== "all" ? { tab: next.tab } : {}), ...(next.row ? { row: next.row } : {}) };
    if (scene) setLocal(next);
    else void navigate({ to: "/integrations", search: to, replace: true } as never);
  };

  const rows = status.data?.rows ?? [];
  const sum = status.isPending ? t("aip.sum.load") : status.isError && !status.data ? t("aip.sum.err") : summaryOf(t, rows);
  const tabs: { value: IgTab; label: string; n: number; mu?: boolean }[] = [
    { value: "all", label: t("igr.tab.all"), n: 0 },
    ...(checks ? [{ value: "src" as const, label: t("cks.tab"), n: tab === "src" ? 0 : offCount(sources.data?.sources), mu: true }] : []),
    { value: "ext", label: t("igr.tab.ext"), n: owner ? missingCount(host.data) : 0 },
    { value: "telegram", label: t("igr.tab.tg"), n: 0 },
  ];

  const body =
    tab === "telegram" ? (
      <TelegramCard
        owner={owner}
        initialCode={scene?.code}
        extra={
          owner && (
            <Link to="/ai" search={{ tab: "mcp" } as never} className="card ig-ai">
              <span>
                <b>{t("igp.ai.t")}</b>
                <em>{t("igp.ai.s")}</em>
              </span>
              <Gl d="M5 12h14M13 6l6 6-6 6" />
            </Link>
          )
        }
      />
    ) : tab === "src" ? (
      <SourcesTab owner={owner} />
    ) : tab === "ext" ? (
      <ExternalTab owner={owner} rows={rows} />
    ) : status.isPending ? (
      <Skeleton />
    ) : status.isError && !status.data ? (
      <ErrCard onRetry={() => void status.refetch()} title={t("igp.errT")} body={t("igp.errS")} retry={t("igp.retry")} />
    ) : (
      <RegistryTab rows={rows} checkedUnix={status.data?.checkedUnix ?? 0} rowId={where.row} onRow={(id) => go({ tab: "all", row: id ?? undefined })} />
    );

  return (
    <div className="aip igr igp">
      <div className="ir-h">
        <header className="sb-h">
          <h1>{t("int.title")}</h1>
          <p>{sum}</p>
        </header>
        <Button size="md" disabled={status.isFetching} onClick={() => void status.refetch()}>
          <Gl d="M20 12a8 8 0 1 1-2.3-5.6M20 4v4h-4" />
          {t("igr.checkAll")}
        </Button>
      </div>
      <TabStrip tabs={tabs} value={tab} label={t("igr.tabs")} onPick={(v) => go({ tab: v })} />
      <div id="igr-tabpanel" role="tabpanel" aria-labelledby={`igr-tab-${tab}`}>
        {body}
      </div>
    </div>
  );
}

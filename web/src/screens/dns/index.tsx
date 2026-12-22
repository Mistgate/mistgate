import { useQuery } from "@tanstack/react-query";
import { useBlocker, useNavigate, useSearch } from "@tanstack/react-router";
import { useCallback, useRef, useState, type ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { Modal } from "@/components/ui/modal";
import { AdblockListState } from "@/gen/mistgate/admin/v1/dns_pb";
import { adblockListsQuery } from "@/lib/adblock";
import { useResolverTab } from "@/lib/resolver";
import { DnsTab } from "@/screens/subscriptions/dns";
import { LeaveGuard } from "@/screens/subscriptions/guard";
import { SbTabs } from "@/screens/subscriptions/parts";
import { useTx } from "@/screens/users/t";
import { BlockingTab } from "./blocking";
import { ResolverTab } from "./resolver";
import { dnsTabs, type DnsTabId } from "./tabs";

/** /dns: the presets people's apps get, how the nodes' own resolver does and what it blocks. The dev kit's scene opens it on a tab of its own and keeps it there. */
export function DnsScreen({ demo }: { demo?: { tab: DnsTabId } }) {
  const t = useTx();
  const navigate = useNavigate();
  const search = useSearch({ strict: false }) as { tab?: unknown }; // as it stands in the address: an unknown tab too
  const [local, setLocal] = useState<DnsTabId>(demo?.tab ?? "presets");
  const resolver = useResolverTab();
  const listFailed = !!useQuery(adblockListsQuery).data?.lists.some((l) => l.state === AdblockListState.FAILED);
  const marks: Partial<Record<DnsTabId, boolean>> = { resolver: resolver.mark, blocking: listFailed };
  const asked = demo ? local : (dnsTabs.find((id) => id === search.tab) ?? "presets");
  // the Resolver tab is there once the panel says it collects this; a link to it opens it while that is not known yet
  const shown = resolver.shown ?? asked === "resolver";
  const tab = asked === "resolver" && !shown ? "presets" : asked;
  const go = (next: DnsTabId) => (demo ? setLocal(next) : void navigate({ to: "/dns", search: next === "presets" ? {} : { tab: next }, replace: true }));

  // The open tab says whether it holds changes that are not saved (useLeaveGuard). Whatever would take it away asks first: another tab, by
  // the strip or by a link from outside (the search window), another page, closing the window.
  const dirty = useRef(false);
  const setDirty = useCallback((d: boolean) => void (dirty.current = d), []);
  const blocker = useBlocker({
    shouldBlockFn: ({ current, next }) => dirty.current && (next.pathname !== current.pathname || (next.search as { tab?: string }).tab !== (current.search as { tab?: string }).tab),
    enableBeforeUnload: () => dirty.current,
    withResolver: true,
  });

  const bodies: Record<DnsTabId, ReactNode> = {
    presets: <DnsTab />,
    resolver: <ResolverTab />,
    blocking: <BlockingTab onPresets={() => go("presets")} />,
  };

  return (
    <LeaveGuard.Provider value={setDirty}>
      <div className="sbp" data-shot="dns-page">
        <header className="sb-h">
          <h1>{t("nav.dns")}</h1>
          <p>{t("section.dns.desc")}</p>
        </header>
        <SbTabs label={t("dn.tabs")} value={tab} onValueChange={(v) => go(v as DnsTabId)} items={dnsTabs.filter((id) => id !== "resolver" || shown).map((id) => ({ value: id, label: t(`dn.tab.${id}`), ...(marks[id] && { mark: t("dn.tab.mark") }) }))} />
        <div className="sb-tab" key={tab}>
          {bodies[tab]}
        </div>
      </div>
      <Modal
        open={blocker.status === "blocked"}
        onOpenChange={(o) => !o && blocker.reset?.()}
        title={t("sx.leave.title")}
        description={t("dn.leave.text")}
        closeLabel={t("common.close")}
        footer={
          <>
            <Button
              size="lg"
              onClick={() => {
                dirty.current = false; // a redirect on the way must not ask again
                blocker.proceed?.();
              }}
            >
              {t("sx.leave.go")}
            </Button>
            <Button size="lg" variant="primary" onClick={() => blocker.reset?.()}>
              {t("sx.leave.stay")}
            </Button>
          </>
        }
      />
    </LeaveGuard.Provider>
  );
}

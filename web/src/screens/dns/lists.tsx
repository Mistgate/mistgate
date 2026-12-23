import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { Button } from "@/components/ui/button";
import { QueryError } from "@/components/ui/query-error";
import { useToast } from "@/components/ui/toast";
import { Spinner } from "@/components/windows";
import { AdblockListState } from "@/gen/mistgate/admin/v1/dns_pb";
import { adblockListsQuery, adblockPollMs, adblockSources, isOldFailure, listName, listState, listWhy, type AdblockList } from "@/lib/adblock";
import { dns } from "@/lib/api";
import { cx } from "@/lib/cx";
import { errorText } from "@/lib/errors";
import { useFmt } from "@/lib/format";
import { useNow } from "@/lib/time";
import { Glyph, Svg } from "@/screens/subscriptions/parts";
import { useTx } from "@/screens/users/t";
import { bkPath } from "./parts";
import "./adblock.css";

/** How long the old failure is taken for "not looked at yet" after "Try again". The panel takes the next try a minute after the last one. */
const askedMs = 60_000;

/** "Try again" goes as soon as the download starts: the keyboard stays on its row then, and the page where it was scrolled to. */
const keepFocus = (b: HTMLButtonElement | null) => {
  const row = b?.closest("li");
  return () => {
    if (document.activeElement === b) row?.focus({ preventScroll: true });
  };
};

/**
 * The two lists the panel builds the blocking from, with how each of them stands. A panel that does not say so (older, or not answering)
 * has the names and the sources only. The owner can ask for another download of a list that failed (RetryAdblockLists, owner only): the
 * panel takes it up a moment later, so until it says something new the failure on the screen reads "retry requested", for a minute at most.
 */
export function ListsCard({ owner }: { owner: boolean }) {
  const t = useTx();
  const fmt = useFmt();
  const now = useNow();
  const toast = useToast();
  const qc = useQueryClient();
  const [asked, setAsked] = useState<AdblockList[] | null>(null); // the lists as they stood when "Try again" was pressed
  const q = useQuery({ ...adblockListsQuery, refetchInterval: (s) => adblockPollMs(s.state, asked) });
  useEffect(() => {
    if (!asked) return;
    const id = setTimeout(() => setAsked(null), askedMs);
    return () => clearTimeout(id);
  }, [asked]);
  const retry = useMutation({
    mutationFn: () => dns.retryAdblockLists({}),
    onError: (e) => {
      setAsked(null);
      toast.error(errorText(e, t));
    },
    onSettled: () => qc.invalidateQueries({ queryKey: adblockListsQuery.queryKey }),
  });

  const data = q.data;
  const unused = !!data && data.lists.every((l) => l.state === AdblockListState.NOT_NEEDED);
  const rows = (data?.lists ?? []).map((l) => {
    const waiting = isOldFailure(l, asked);
    return { l, waiting, name: listName(l.id), state: listState(t, fmt, l, waiting, now), why: waiting ? "" : listWhy(t, fmt, l, data!.builtNames > 0, now) };
  });
  const total = !data ? t("dn.bk.always") : data.builtNames > 0 ? t.n("dn.ls.total", data.builtNames, { n: fmt.num(data.builtNames, 0) }) : !unused && data.lists.every((l) => l.updatedUnix === 0) ? t("dn.ls.notBuilt") : "";

  return (
    <section className="card" aria-labelledby="bk-lists">
      <div className="bk-h">
        <h3 id="bk-lists">{t("dn.bk.lists")}</h3>
        <span className="end">{total}</span>
      </div>
      {!data ? (
        <ul>
          {adblockSources.map((s) => (
            <li key={s.id} className="bk-lr">
              <ListName id={s.id} />
            </li>
          ))}
        </ul>
      ) : (
        <>
          <div className="bl-r bl-h" aria-hidden="true">
            <span>{t("dn.ls.colList")}</span>
            <span>{t("dn.ls.colNames")}</span>
            <span>{t("dn.ls.colState")}</span>
          </div>
          <ul>
            {rows.map(({ l, waiting, name, state, why }) => (
              <li key={l.id} className="bk-lr bl-r" data-list={l.id} tabIndex={-1}>
                <div>
                  <ListName id={l.id} url={l.url} />
                  {why && <p className="bl-y">{why}</p>}
                </div>
                <div className="bl-c">
                  <span className="mono" aria-hidden="true">
                    {l.names > 0 ? fmt.num(l.names, 0) : "—"}
                  </span>
                  {l.names > 0 && <span className="sr-only">{t.n("dn.ls.count", l.names, { n: fmt.num(l.names, 0) })}</span>}
                </div>
                <div className={cx("bl-s", state.tone)}>
                  {state.tone === "busy" && <Spinner />}
                  {state.tone === "warn" && <Glyph kind="part" />}
                  {state.text}
                </div>
                {owner && l.state === AdblockListState.FAILED && (
                  <Button
                    ref={keepFocus}
                    className="sb-btn"
                    aria-label={t("common.labeled", { label: t("common.retry"), value: name })}
                    disabled={waiting || retry.isPending}
                    focusableWhenDisabled
                    onClick={() => {
                      setAsked(data.lists);
                      retry.mutate();
                    }}
                  >
                    {t("common.retry")}
                  </Button>
                )}
              </li>
            ))}
          </ul>
          {/* the column itself is not live: its "5 min ago" would be read out every minute */}
          <p className="sr-only" aria-live="polite">
            {rows.map((r) => t("common.labeled", { label: r.name, value: r.state.said })).join(t("rsv.sep"))}
          </p>
        </>
      )}
      {q.isError && data === undefined && <QueryError compact className="bl-e" error={q.error} onRetry={() => void q.refetch()} />}
      <p className="bk-ft">
        <Svg d={bkPath.info} />
        <span>{t(!data ? "dn.bk.broken" : unused ? "dn.ls.unused" : "dn.ls.note")}</span>
      </p>
    </section>
  );
}

/** The name of a list, what is in it and where it comes from. One this page does not know has its id and its address. */
function ListName({ id, url }: { id: string; url?: string }) {
  const t = useTx();
  const known = adblockSources.find((s) => s.id === id);
  return (
    <>
      <b>{listName(id)}</b>
      <span>
        {known && <>{t(known.text)} · </>}
        <a className="an-lk" href={known?.url ?? url} target="_blank" rel="noreferrer" aria-label={t("dn.bk.sourceOf", { list: listName(id) })}>
          {t("dn.bk.source")}
        </a>
      </span>
    </>
  );
}

import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import type { ReactNode } from "react";
import { buttonClass } from "@/components/ui/button";
import { checkSourcesQuery, type RunnableCheck, type Head } from "@/lib/nodecheck";
import { cx } from "@/lib/cx";
import type { Ctx } from "./model";
import { Note, StateRow } from "./parts";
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

/**
 * The body of a card: the row of its state, and under it the result (a result that is old stays, dimmed; none of it when there is none).
 * `lead` sits above the row (a question before the run); `onRun` replaces the start of the check (the speed asks first); `target` is the speed's.
 */
export function Body({
  env,
  head,
  hasData,
  check,
  lead,
  onRun,
  target,
  children,
}: {
  env: Env;
  head: Head;
  hasData: boolean;
  check?: RunnableCheck;
  lead?: ReactNode;
  onRun?: () => void;
  target?: { state: string; name: string };
  children?: ReactNode;
}) {
  const view = stateOf(env.c, head, { owner: env.owner, runnable: !!check, retryS: check ? env.retryS[check] : 0, target: target?.state, targetName: target?.name });
  return (
    <div className="ck-body">
      {lead}
      {view?.code === "sources_off" && check ? <OffNote env={env} check={check} /> : view && <StateRow view={view} nodeId={env.nodeId} onRun={check ? (onRun ?? (() => env.run(check))) : undefined} busy={!!check && env.running === check} />}
      {(!view || !replacesBody(view.code, hasData)) && hasData && <div className={cx("ck-res", view?.dim && "ck-dimmed")}>{children}</div>}
    </div>
  );
}

/**
 * A check the owner switched off in Integrations (the board's PnChkOff*): what was switched off, when the switches say (Cloudflare for the IP
 * region, every control for the sites), and the way to the switches. The list is asked only here, where a check is off.
 */
function OffNote({ env, check }: { env: Env; check: RunnableCheck }) {
  const { t } = env.c;
  const list = useQuery(checkSourcesQuery).data?.sources ?? [];
  const of = list.filter((s) => s.check === check);
  const why =
    check === "ip_region" && of.some((s) => s.canary && !s.enabled)
      ? "cf"
      : check === "site_reach" && of.some((s) => s.group === "controls") && !of.some((s) => s.group === "controls" && s.enabled)
        ? "ctl"
        : "";
  return (
    <Note
      icon="M12 4v8M7.05 6.95a7 7 0 1 0 9.9 0"
      title={why ? t(`ck.off.${why}.t`) : t("ck.st.off.t")}
      actions={
        <Link to="/integrations" search={{ tab: "src" } as never} className={buttonClass("secondary", "md")}>
          {t("ck.off.open")}
        </Link>
      }
    >
      {why ? t(`ck.off.${why}.s`) : t("ck.st.off.s")}
    </Note>
  );
}
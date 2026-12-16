import type { ReactNode } from "react";
import { useT } from "@/i18n";
import type { RunnableCheck, Head } from "@/lib/nodecheck";
import { cx } from "@/lib/cx";
import type { Ctx } from "./model";
import { CheckCard, StateRow } from "./parts";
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

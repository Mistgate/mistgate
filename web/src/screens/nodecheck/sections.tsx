import type { ReactNode } from "react";
import type { RunnableCheck, Head } from "@/lib/nodecheck";
import { cx } from "@/lib/cx";
import type { Ctx } from "./model";
import { StateRow } from "./parts";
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
      {view && <StateRow view={view} nodeId={env.nodeId} onRun={check ? (onRun ?? (() => env.run(check))) : undefined} busy={!!check && env.running === check} />}
      {(!view || !replacesBody(view.code, hasData)) && hasData && <div className={cx("ck-res", view?.dim && "ck-dimmed")}>{children}</div>}
    </div>
  );
}

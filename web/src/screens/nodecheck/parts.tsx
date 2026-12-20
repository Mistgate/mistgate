import type { UseQueryResult } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import type { CSSProperties, ReactNode } from "react";
import { useAddNode } from "@/components/add-node";
import { Button, buttonClass } from "@/components/ui/button";
import { Pending, QueryError } from "@/components/ui/query-error";
import { useT } from "@/i18n";
import { cx } from "@/lib/cx";
import type { Dot } from "./model";
import type { StateView } from "./state";

// The small parts of the board's checks (pn-ck.css): a state dot, a glyph disc, a note, the card with its head and foot, the row of a state.

export const paths = {
  refresh: "M20 12a8 8 0 1 1-2.3-5.6M20 4v4h-4",
  warn: "M12 4l9 16H3zM12 10v4M12 17h.01",
  info: "M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM12 11v5M12 8h.01",
  chev: "M9 6l6 6-6 6",
  sparkle: "M12 3l1.8 5.2L19 10l-5.2 1.8L12 17l-1.8-5.2L5 10l5.2-1.8z",
} as const;

/** An icon of the 24 grid, drawn in the current colour. */
export function Ico({ d, className }: { d: string; className?: string }) {
  return (
    <svg className={cx("ck-ico", className)} viewBox="0 0 24 24" aria-hidden="true">
      <path d={d} />
    </svg>
  );
}

/** A state dot: mint works, amber looks, red broke, sky is on its way (blinking while running), a ring is not checked. */
export const StateDot = ({ kind, className }: { kind: Dot; className?: string }) => <i aria-hidden="true" className={cx("ck-d0", kind, className)} />;

/** The round glyph of a remark or a flag: a tick, a bar, a cross or a dash on its disc. */
export function Disc({ kind, mark = "bad" }: { kind: "" | "ok" | "bad" | "crit" | "sky"; mark?: "ok" | "bad" | "no" | "nd" }) {
  const d = { ok: "M2.5 6.2l2.3 2.3 4.7-5", bad: "M6 3v3.5M6 8.6h.01", no: "M3 3l6 6M9 3l-6 6", nd: "M3 6h6" }[mark];
  return (
    <span className={cx("ck-gl", kind)} aria-hidden="true">
      <svg viewBox="0 0 12 12">
        <path d={d} />
      </svg>
    </span>
  );
}

/** A note inside a card (the board's `.ck-nb`): an icon, a line in medium, what it means, and the buttons at the far end. */
export function Note({ tone = "", icon = paths.info, title, children, actions, role }: { tone?: "" | "warn" | "sky" | "crit"; icon?: string; title: ReactNode; children?: ReactNode; actions?: ReactNode; role?: "alert" | "status" }) {
  return (
    <div className={cx("ck-nb", tone)} role={role}>
      <span className="ck-nbi">
        <Ico d={icon} />
      </span>
      <div className="ck-nbt">
        <b>{title}</b>
        {children && <span>{children}</span>}
      </div>
      {actions && <div className="ck-nba">{actions}</div>}
    </div>
  );
}

/** A card of one check: the title, a line of what it is made of, the button, the body, and a foot with the rule it runs by. */
export function CheckCard({ label, title, meta, actions, foot, footEnd, children }: { label: string; title: ReactNode; meta?: ReactNode; actions?: ReactNode; foot?: ReactNode; footEnd?: ReactNode; children: ReactNode }) {
  return (
    <section className="ck-card" aria-label={label}>
      <div className="ck-ch">
        <h3>{title}</h3>
        {meta && <span className="ck-meta">{meta}</span>}
        {actions}
      </div>
      {children}
      {(foot || footEnd) && (
        <div className="ck-foot">
          <span className="ck-sp">{foot}</span>
          {footEnd && <span>{footEnd}</span>}
        </div>
      )}
    </section>
  );
}

/** The "Check" button of a card: the owner's, over RunNodeCheck. A running one turns round; one pressed too early says when it can be again. */
export function RunButton({ onRun, busy, disabled, title }: { onRun: () => void; busy?: boolean; disabled?: boolean; title?: string }) {
  const t = useT();
  return (
    <Button size="md" variant="secondary" onClick={onRun} disabled={busy || disabled} title={title}>
      <Ico d={paths.refresh} className={cx(busy && "animate-[mg-ui-spin_0.8s_linear_infinite]")} />
      {t("ck.btn.check")}
    </Button>
  );
}

/** The row of a state in place of the body, or above it (the board's "one check in its states"): a dot, the words, and the one thing to do. */
export function StateRow({ view, nodeId, onRun, busy }: { view: StateView; nodeId: string; onRun?: () => void; busy?: boolean }) {
  const t = useT();
  const addNode = useAddNode();
  return (
    <div className="ck-sr" data-state={view.code} role={view.code === "error" ? "alert" : "status"}>
      <StateDot kind={view.dot} />
      <div className={cx("ck-ss", view.dim && "dim")}>
        <b>{view.title}</b>
        {view.sub && <span>{view.sub}</span>}
        {view.progress !== undefined && (
          <span className="ck-pg" role="progressbar" aria-valuemin={0} aria-valuemax={100} aria-valuenow={view.progress}>
            <i style={{ "--w": `${view.progress}%` } as CSSProperties} />
          </span>
        )}
      </div>
      <div className="ck-sra">
        {view.action === "run" && (
          <Button size="md" variant="secondary" onClick={onRun} disabled={busy || view.actionOff}>
            {t("ck.btn.check")}
          </Button>
        )}
        {view.action === "doctor" && (
          <Link to="/nodes/$id" params={{ id: nodeId }} search={{ tab: "doctor" }} className={buttonClass("secondary", "md")}>
            {t("ck.btn.doctor")}
          </Link>
        )}
        {view.action === "addNode" && (
          <Button size="md" variant="secondary" onClick={() => addNode()}>
            {t("node.add.button")}
          </Button>
        )}
        {view.action === "agent" && (
          <Link to="/updates" className={buttonClass("secondary", "md")}>
            {t("ck.btn.agent")}
          </Link>
        )}
      </div>
    </div>
  );
}

/** A sentence of the template `text` whose {link} (filled with "\0") is the word "Integrations", a link to the switches. */
export function OffIn({ text, className, role }: { text: string; className?: string; role?: "cell" }) {
  const t = useT();
  const [a, b] = text.split("\u0000");
  return (
    <span className={className} role={role}>
      {a}
      <Link to="/integrations" search={{ tab: "src" } as never}>{t("ck.off.link")}</Link>
      {b}
    </span>
  );
}

/** What one read of a check gives the page: its result (null: the panel does not answer this check yet; undefined: not here yet), and the state of the call. */
export type Read<T> = { data: T | null | undefined; pending: boolean; error: unknown; retry: () => void };
export const readOf = <T,>(q: UseQueryResult<T | null>): Read<T> => ({ data: q.data, pending: q.isPending, error: q.error, retry: () => void q.refetch() });

/** The body of a card while its read is on its way or has failed; once there is a result (or the panel has none), the children draw it. */
export function Reading<T>({ read, children }: { read: Read<T>; children: (data: T | null) => ReactNode }) {
  if (read.data === undefined && read.error)
    return (
      <div className="ck-body">
        <QueryError compact error={read.error} onRetry={read.retry} />
      </div>
    );
  if (read.data === undefined)
    return (
      <div className="ck-body">
        <Pending compact />
      </div>
    );
  return <>{children(read.data)}</>;
}
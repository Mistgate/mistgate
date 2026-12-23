import { Link } from "@tanstack/react-router";
import { useState, type ReactNode } from "react";
import { Button, buttonClass } from "@/components/ui/button";
import { parseAwgConf, type ConfImport } from "@/lib/awg";
import { cx } from "@/lib/cx";
import { useTx } from "@/screens/users/t";
import { kindOf, Mark } from "./pf-bits";
import "./profiles.css";

const Lnk = Link as unknown as (props: Record<string, unknown>) => ReactNode;

/** The pasted config is of the other protocol: nothing of it goes into this form, and the way on is a new profile of that protocol. */
export function ConfSwap({ to }: { to: "wg" | "awg" }) {
  const t = useTx();
  return (
    <div className="wg-n" role="status">
      <Mark k={kindOf(to)} />
      <p>
        <b>{t(`awg.swap.${to}`)}</b>
        <span>{t("awg.swap.why")}</span>
      </p>
      {/* made from a node's page, the profile stays that node's */}
      <Lnk className={buttonClass("secondary", "md")} to="/profiles/new" search={(s: { node?: string }) => ({ ...(s.node && { node: s.node }), protocol: to })}>
        {t(`awg.swap.${to}.do`)}
      </Lnk>
    </div>
  );
}

/**
 * "Paste .conf": a client config is read in the browser (lib/awg.ts parseAwgConf) and handed to `onApply`, which lays it over the form: an
 * AmneziaWG one, or with `wg` a plain WireGuard one. The text is dropped as soon as it is read, so its keys are not kept; the report lists
 * key names only, never values.
 */
export function ConfImportBox({ busy, wg, onApply }: { busy?: boolean; wg?: boolean; onApply: (imp: ConfImport) => Promise<boolean> | boolean }) {
  const t = useTx();
  const [open, setOpen] = useState(false);
  const [text, setText] = useState("");
  const [report, setReport] = useState<ConfImport | null>(null);
  const { version } = parseAwgConf(text);
  const swap = version !== null && (version === "wg") !== !!wg;

  async function apply() {
    const imp = parseAwgConf(text);
    if (await onApply(imp)) {
      setReport(imp);
      setText("");
    }
  }

  const list = (names: string[]) => names.join(", ");
  return (
    <div className={cx("flex flex-col gap-2", !wg && "border-t border-line pt-3")}>
      <div className="flex items-center gap-3">
        {!wg && <span className="flex-1 text-[13px] font-bold">{t("awg.import.title")}</span>}
        <Button size={wg ? "md" : "sm"} aria-expanded={open} onClick={() => (setOpen(!open), setText(""))}>
          {t(wg ? "awg.conf.btn" : "awg.import.btn")}
        </Button>
      </div>
      {open && (
        <>
          <span className="text-[11px] leading-snug text-muted">{t(wg ? "wiz.wg.confHint" : "awg.import.hint")}</span>
          <textarea
            aria-label={t(wg ? "wiz.wg.conf" : "awg.import.title")}
            dir="ltr"
            value={text}
            onChange={(e) => setText(e.target.value)}
            placeholder={wg ? "[Interface]\nAddress = 10.66.8.2/32\n…" : t("awg.import.ph")}
            rows={6}
            spellCheck={false}
            autoComplete="off"
            className="w-full rounded-xl border border-line bg-canvas p-3 font-mono text-[11px] leading-[1.6] text-fg outline-none transition-colors duration-200 focus:border-accent"
          />
          {swap ? (
            <ConfSwap to={wg ? "awg" : "wg"} />
          ) : (
            <div className="flex gap-2">
              {wg && (
                <Button size="sm" onClick={() => (setOpen(false), setText(""))}>
                  {t("common.cancel")}
                </Button>
              )}
              <Button variant="primary" size="sm" disabled={busy || text.trim() === ""} onClick={() => void apply()}>
                {t(wg ? "awg.conf.do" : "awg.import.do")}
              </Button>
            </div>
          )}
        </>
      )}
      {report && (
        <div role="status" className="flex flex-col gap-1 text-xs leading-snug">
          <b>{t.opt(wg && report.kind === "none" ? "awg.import.kind.noneWg" : `awg.import.kind.${report.kind}`)}</b>
          {report.filled.length > 0 && <span>{t("awg.import.filled", { list: list(report.filled) })}</span>}
          {report.notes.map((n) => (
            <span key={n}>{t.opt(`awg.import.note.${n}`)}</span>
          ))}
          {report.ignored.length > 0 && <span className="text-muted">{t("awg.import.ignored", { list: list(report.ignored) })}</span>}
          {report.unknown.length > 0 && <span className="text-warn-text">{t("awg.import.unknown", { list: list(report.unknown) })}</span>}
        </div>
      )}
    </div>
  );
}

import { useId, useSyncExternalStore } from "react";
import { Button } from "@/components/ui/button";
import { useT } from "@/i18n";
import { cx } from "@/lib/cx";
import { hidden, onHidden, setHidden } from "@/lib/private";

// What "Hide personal info" (lib/private.ts) shows of itself: the row of the menus, the strip under the top bar, and the note in
// the place of a picture that cannot be hidden in part (a QR code, the preview of a person's page).

export function HideGlyph({ size = 16, className }: { size?: number; className?: string }) {
  return (
    <svg aria-hidden width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" className={cx("flex-none", className)}>
      <path d="M4 4l16 16M10 5.300A9.500 9.500 0 0 1 12 5c5 0 8.500 4 9.500 7a12 12 0 0 1-2.600 4M6.500 6.700C4.300 8.100 3 10.200 2.500 12c1 3 4.500 7 9.500 7a9.500 9.500 0 0 0 4.500-1.100M10 10a3 3 0 0 0 4 4" />
    </svg>
  );
}

/** The inside of the row "Hide personal info": the icon, the words, the switch and the line under them. The menu gives the row its role and state. */
export function HideRow() {
  const t = useT();
  return (
    <>
      <HideGlyph className="mt-0.5 text-sec" />
      <span className="text-sm leading-5 font-medium">{t("hide.title")}</span>
      <span aria-hidden className={cx("relative block h-5 w-9 rounded-[10px]", hidden ? "bg-accent-mark" : "bg-[color-mix(in_srgb,var(--text)_16%,transparent)]")}>
        <i className={cx("absolute top-0.5 size-4 rounded-full", hidden ? "inset-e-0.5 bg-on-accent" : "inset-s-0.5 bg-fg")} />
      </span>
      <small className="col-start-2 col-end-4 text-xs leading-4 font-normal text-muted">{t("hide.hint")}</small>
    </>
  );
}
export const hideRowClass = "grid w-full cursor-pointer grid-cols-[16px_minmax(0,1fr)_36px] items-start gap-x-2.5 gap-y-0.5 text-start text-fg outline-none transition-colors duration-150 ease-out select-none";

/** The mode, for what is drawn on the pages before the sign-in: there it ends with no loading. */
export const useHidden = () => useSyncExternalStore(onHidden, () => hidden);

/** The strip that says the mode is on, with the way out of it. */
export function HideBar({ className, onShow = () => setHidden(false) }: { className?: string; onShow?: () => void }) {
  const t = useT();
  if (!useHidden()) return null;
  return (
    <div role="status" data-hide-bar className={cx("flex h-11 items-center justify-center gap-2 border-b border-line bg-surface-2 px-4 text-[13px] leading-5", className)}>
      <HideGlyph className="text-sec" />
      <b className="font-medium">{t("hide.on")}</b>
      <span aria-hidden className="text-muted">
        ·
      </span>
      <button type="button" onClick={onShow} className="h-11 cursor-pointer px-1 font-medium text-accent-text outline-none hover:underline focus-visible:outline-2 focus-visible:outline-offset-[-4px] focus-visible:outline-accent-mark">
        {t("hide.show")}
      </button>
    </div>
  );
}

/** In the place of a picture that is hidden whole: the icon, the line and "Show". `short` keeps the line for screen readers only, where there is no room for it. */
export function HiddenNote({ short, onShow }: { short?: boolean; onShow: () => void }) {
  const t = useT();
  const id = useId();
  return (
    <div className="relative flex flex-col items-center text-center text-sec">
      <HideGlyph size={20} />
      <span id={id} className={short ? "sr-only" : "mt-1.5 text-[13px] leading-[18px] font-medium"}>
        {t("hide.on")}
      </span>
      {/* 32px to the eye, 44px to a finger */}
      <Button aria-describedby={id} onClick={onShow} className="relative mt-2 after:absolute after:-inset-1.75">
        {t("hide.show")}
      </Button>
    </div>
  );
}

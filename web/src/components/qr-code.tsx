import { Code, ConnectError } from "@connectrpc/connect";
import { useEffect, useMemo, useState, type HTMLAttributes, type ReactNode } from "react";
import { Logo } from "@/components/brand";
import { HiddenNote, useHidden } from "@/components/hide";
import type { QrCode as QrMessage } from "@/gen/mistgate/admin/v1/common_pb";
import { instance } from "@/lib/api";
import { useBrand } from "@/lib/brand";
import { useT } from "@/i18n";
import { monoBadgeSrc } from "@/lib/qr-mark";
import { qrDrawing, roundedPath, type QrBits } from "@/lib/qr-path";
import { cx } from "@/lib/cx";

// The board's QR card (.u-qr of the person's page): a white square, the code in rounded modules with the three eyes as rounded
// squares, and the mark of the instance in a clear square in the middle. `size` is the side of the card in px: the padding is
// 12 of 136 (18 of 216) and the corners 20 (24 from 216 up), as the board has them. The server encodes (EncodeQr, internal/qr);
// the card only draws the modules it is told, with DOM calls, never as markup.
const padOf = (size: number) => Math.round(size * 0.085);
const radiusOf = (size: number) => (size >= 216 ? 24 : 20);

function Box({ size, className, children, ...rest }: { size: number; className?: string; children?: ReactNode } & HTMLAttributes<HTMLDivElement>) {
  return (
    <div className={cx("qr-card relative grid flex-none place-items-center", className)} style={{ width: size, height: size, padding: padOf(size), borderRadius: radiusOf(size) }} {...rest}>
      {children}
    </div>
  );
}

// A drawing in the likeness of a code, the same for every text and of no meaning: three eyes and a frame of scattered modules around
// a clear window, which holds the note as the window of a real code holds the logo. The window is as wide as three short lines, or, on
// a card too small for the line, as wide as the button.
const FAKE = 33;
function fakeCode(short: boolean) {
  const [w, h] = short ? [14, 9] : [10, 11]; // half of the window, in modules from the middle one
  const nearEye = (x: number, y: number) => (y < 8 && (x < 8 || x > FAKE - 9)) || (x < 8 && y > FAKE - 9);
  // any scatter would do: this one has neither large blots nor long stripes
  const on = (x: number, y: number) => {
    let v = ((x + 307) * 374761393 + y * 668265263) | 0;
    v = Math.imul(v ^ (v >>> 13), 1274126177);
    return ((v ^ (v >>> 16)) & 1) === 1;
  };
  return roundedPath(FAKE, (x, y) => !nearEye(x, y) && (Math.abs(x - 16) > w || Math.abs(y - 16) > h) && on(x, y), { eyes: true, fillet: true });
}

function QrHidden({ size, onShow }: { size: number; onShow: () => void }) {
  const short = size < 216;
  const d = useMemo(() => fakeCode(short), [short]);
  return (
    <Box size={size} className="bg-surface-2 *:col-start-1 *:row-start-1">
      <svg aria-hidden viewBox={`0 0 ${FAKE} ${FAKE}`} className="block size-full fill-fg opacity-15">
        <path fillRule="evenodd" d={d} />
      </svg>
      <div className={short ? undefined : "w-[56%]"}>
        <HiddenNote short={short} onShow={onShow} />
      </div>
    </Box>
  );
}

const takeFocus = (el: HTMLElement | null) => el?.focus({ preventScroll: true });

/**
 * What stands before any code while personal data is hidden: a camera reads a code off a screenshot. "Show" opens this one code in
 * place, the mode stays on; until then the code is not even asked for. Another code (`of`) is hidden again, and so is this one when
 * its window is opened anew. The button is gone with the click, so the focus goes to the card.
 */
function Behind({ of, size, label, children }: { of: unknown; size: number; label: string; children: ReactNode }) {
  const hidden = useHidden();
  const [shown, setShown] = useState<{ of: unknown } | null>(null);
  if (shown && shown.of !== of) setShown(null);
  if (!hidden) return children;
  if (!shown) return <QrHidden size={size} onShow={() => setShown({ of })} />;
  return (
    <div ref={takeFocus} tabIndex={-1} role="group" aria-label={label} className="flex-none" style={{ width: size, borderRadius: radiusOf(size) }}>
      {children}
    </div>
  );
}

/**
 * A code the server sent, drawn. A code that is not one (a wrong side or byte count) shows the error line instead of a
 * half-drawn picture; a window the code could not spare for the logo (0) leaves the middle to the modules.
 */
export function QrCard({ code, label, size = 136 }: CardProps) {
  return (
    <Behind of={code} size={size} label={label}>
      <Card code={code} label={label} size={size} />
    </Behind>
  );
}
type CardProps = { code: QrBits | undefined | null; label: string; size?: number };

function Card({ code, label, size = 136 }: CardProps) {
  const t = useT();
  const { logo } = useBrand();
  const drawing = useMemo(() => (code ? qrDrawing(code) : null), [code]);
  if (!drawing) {
    return (
      <Box size={size} className="bg-surface-2 text-center text-xs leading-snug text-muted">
        {t("qr.error")}
      </Box>
    );
  }
  const side = size - 2 * padOf(size);
  const mark = Math.round(((side * drawing.window) / drawing.n) * 100) / 100;
  return (
    <Box size={size} className="bg-white text-[#0c0c0e]">
      <svg role="img" aria-label={label} viewBox={`0 0 ${drawing.n} ${drawing.n}`} className="block size-full fill-current">
        <path fillRule="evenodd" d={drawing.d} />
      </svg>
      {mark > 0 && (
        <span className="absolute top-1/2 left-1/2 grid -translate-x-1/2 -translate-y-1/2 place-items-center" style={{ width: mark, height: mark }}>
          {logo === null ? <img src={monoBadgeSrc()} alt="" draggable={false} width={mark} height={mark} className="block size-full" /> : <Logo size={mark} />}
        </span>
      )}
    </Box>
  );
}

/** The card's place while the code is on its way: a skeleton of the card's size, so the layout does not jump. */
export function QrPending({ size = 136 }: { size?: number }) {
  const t = useT();
  return <Box size={size} role="img" aria-busy="true" aria-label={t("common.loading")} className="animate-[mg-skp_1.4s_ease-in-out_infinite] bg-step" />;
}

type Answer = { state: "loading" } | { state: "ready"; code: QrMessage } | { state: "none" } | { state: "error" };

/**
 * The QR code of a text (a subscription link, a device's config, a proxy link): the server encodes it (InstanceService.EncodeQr)
 * and the card draws what comes back. While it is on its way a skeleton of the card's size stands in, so the layout does not
 * jump. A text too long for any QR code calls `onFail` and shows the error line, so the caller can offer the file instead; a
 * failed request shows the line and "Try again". What came back for another text is never drawn: a replaced link must not show the old code.
 */
export function QrCode({ value, label, size = 136, onFail }: CodeProps) {
  return (
    <Behind of={value} size={size} label={label}>
      <Encoded value={value} label={label} size={size} onFail={onFail} />
    </Behind>
  );
}
type CodeProps = { value: string; label: string; size?: number; onFail?: () => void };

function Encoded({ value, label, size = 136, onFail }: CodeProps) {
  const t = useT();
  const [got, setGot] = useState<{ of: string; res: Answer }>({ of: value, res: { state: "loading" } });
  const res: Answer = got.of === value ? got.res : { state: "loading" };
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    const ctl = new AbortController();
    const setRes = (r: Answer) => setGot({ of: value, res: r });
    setRes({ state: "loading" });
    instance
      .encodeQr({ text: value }, { signal: ctl.signal })
      .then((r) => {
        if (ctl.signal.aborted) return;
        setRes(r.qr ? { state: "ready", code: r.qr } : { state: "none" });
        if (!r.qr) onFail?.();
      })
      .catch((e: unknown) => {
        if (ctl.signal.aborted) return;
        // the server refuses a text over its limit: too long for a code, as one it could not fit
        const tooLong = e instanceof ConnectError && e.code === Code.InvalidArgument;
        setRes({ state: tooLong ? "none" : "error" });
        if (tooLong) onFail?.();
      });
    return () => ctl.abort();
    // onFail is a notification, not an input
    // oxlint-disable-next-line react-hooks/exhaustive-deps
  }, [value, attempt]);

  if (res.state === "ready") return <Card code={res.code} label={label} size={size} />;
  if (res.state === "loading") return <QrPending size={size} />;
  return (
    <Box size={size} className="bg-surface-2 text-center text-xs leading-snug text-muted">
      <div className="flex flex-col items-center gap-2">
        <span>{t("qr.error")}</span>
        {res.state === "error" && (
          <button type="button" className="font-bold text-accent-text hover:underline" onClick={() => setAttempt((n) => n + 1)}>
            {t("common.retry")}
          </button>
        )}
      </div>
    </Box>
  );
}

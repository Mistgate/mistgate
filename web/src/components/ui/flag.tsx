import { createElement, type ReactNode } from "react";
import { cx } from "@/lib/cx";
import { FLAG_H, FLAG_W, flagArt } from "@/lib/flag-art";

// Country flags as inline SVG, from the shapes in lib/flag-art.ts (the person's page draws the same ones). Windows browsers
// draw a regional-indicator pair ("🇩🇪") as two letters, so the admin UI never relies on the emoji: the subscriptions still
// carry real emoji (Happ draws them), the admin draws these. A code that is not there falls back to its two letters.

/** "stroke-width" as React spells it ("strokeWidth"); the shapes keep the SVG names the DOM uses. */
const reactName = (k: string) => k.replace(/-([a-z])/g, (_, ch: string) => ch.toUpperCase());

/** A small rounded flag of an ISO 3166 country code; an unknown code shows its letters in a grey tile. `size` is the height. */
export function Flag({ code, size = 16, className }: { code: string; size?: number; className?: string }) {
  const c = code.toUpperCase();
  const width = Math.round((size * 3) / 2);
  const art = flagArt(c);
  if (!art) {
    return (
      <span aria-hidden className={cx("inline-flex flex-none items-center justify-center rounded-[4px] bg-surface-2 font-mono font-bold text-muted", className)} style={{ width, height: size, fontSize: Math.max(7, Math.round(size * 0.5)) }}>
        {c.slice(0, 2)}
      </span>
    );
  }
  return (
    <svg aria-hidden width={width} height={size} viewBox={`0 0 ${FLAG_W} ${FLAG_H}`} preserveAspectRatio="none" className={cx("block flex-none rounded-[4px] shadow-[0_0_0_1px_rgb(128_128_128/0.3)]", className)}>
      {art.map(([tag, attrs], i): ReactNode => createElement(tag, { key: i, ...Object.fromEntries(Object.entries(attrs).map(([k, v]) => [reactName(k), v])) }))}
    </svg>
  );
}

const pair = /([\u{1F1E6}-\u{1F1FF}]{2})/u;
const letters = (flag: string) => String.fromCharCode(...[...flag].map((ch) => ch.codePointAt(0)! - 0x1f1e6 + 65));

/** Text in which every flag emoji is swapped for the drawn flag, inline ("🇩🇪 de1" becomes [flag] de1). */
export function FlagText({ text, size = 14 }: { text: string; size?: number }) {
  return (
    <>
      {text.split(pair).map((part, i) => (i % 2 === 1 ? <Flag key={i} code={letters(part)} size={size} className="me-1 inline-block align-[-2px]" /> : part))}
    </>
  );
}

import { Link } from "@tanstack/react-router";
import type { ReactNode } from "react";
import { useT } from "@/i18n";
import { cx } from "@/lib/cx";
import { useFmt } from "@/lib/format";
import type { ResolverTone } from "@/lib/resolver";
import "./resolver.css";

// What the Resolver tab and the resolver's card on a node's Exit tab share.

/** The board's icons (pn-rs): a node as two boxes of a rack, a shield, sliders, a triangle, an update, an "i". */
export const serverPath = "M4 5h16v6H4zM4 13h16v6H4zM8 8h.01M8 16h.01";
export const shieldPath = "M12 3l7 3v5c0 4.5-3 8-7 10-4-2-7-5.5-7-10V6z";
export const slidersPath = "M4 7h10M18 7h2M4 17h2M10 17h10M16 5v4M8 15v4";
export const warnPath = "M12 4l9 16H3zM12 10v4M12 17v.5";
export const syncPath = "M20 12a8 8 0 1 1-2.3-5.6M20 4v4h-4";
export const infoPath = "M12 3.5a8.5 8.5 0 1 0 0 17 8.5 8.5 0 0 0 0-17zM12 11v5M12 8v.01";

/** The state glyph of the board: a full dot answers, a half dot is on the fallback path, a cross does not answer, a ring is off or unknown. */
export function StateMark({ tone }: { tone: ResolverTone }) {
  return <i aria-hidden className={cx("rsv-gl", tone)} />;
}

const HOLE = "\u0001";
/** A sentence with a piece of the page in place of one of its values: `say` gets the stand-in for the value and returns the sentence. */
export function Filled({ say, children }: { say: (hole: string) => string; children: ReactNode }) {
  const [before, after] = say(HOLE).split(HOLE);
  return (
    <>
      {before}
      {children}
      {after}
    </>
  );
}

/** "sg1, est1 and fi1" with the names in mono, the way the language joins a list; past three names, how many more. */
export function Names({ names, or }: { names: readonly string[]; or?: boolean }) {
  const t = useT();
  const fmt = useFmt();
  const shown = names.slice(0, 3);
  const more = names.length - shown.length;
  // "a, b, c and 2 more": the "and" is in that sentence, so the names before it are only separated
  const parts =
    more > 0
      ? shown.flatMap((value, i) => [...(i > 0 ? [{ type: "literal", value: t("cn.sep") }] : []), { type: "element", value }])
      : new Intl.ListFormat(fmt.locale, { type: or ? "disjunction" : "conjunction" }).formatToParts(shown);
  const list = parts.map((p, i) =>
    p.type === "element" ? (
      <bdi key={i} className="rsv-m">
        {p.value}
      </bdi>
    ) : (
      p.value
    ),
  );
  return more > 0 ? <Filled say={(hole) => t("rsv.more", { names: hole, n: more })}>{list}</Filled> : list;
}

/** Where the DNS presets are. */
export function PresetsLink() {
  const t = useT();
  return (
    <Link to="/dns" search={{}} className="rsv-lk">
      {t("rsv.presets")}
    </Link>
  );
}

/** Where the block lists and the owner's own rules are. */
export function BlockingLink() {
  const t = useT();
  return (
    <Link to="/dns" search={{ tab: "blocking" }} className="rsv-lk">
      {t("rsv.ex.listsLink")}
    </Link>
  );
}

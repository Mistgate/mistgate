import { FLAG_H, FLAG_W, flagArt, type FlagShape } from "../lib/flag-art";
import { h } from "./dom";
import type { Dict } from "./i18n";
import { serverName } from "./logic";
import type { Lang, ServerEntry } from "./types";

const svgNs = "http://www.w3.org/2000/svg";

/** The drawn flag inside a .fl2 tile: the admin's shapes (lib/flag-art.ts), stretched to the tile, built with createElementNS. */
function flagSvg(art: readonly FlagShape[]): SVGSVGElement {
  const svg = document.createElementNS(svgNs, "svg");
  svg.setAttribute("viewBox", `0 0 ${FLAG_W} ${FLAG_H}`);
  svg.setAttribute("preserveAspectRatio", "none");
  svg.setAttribute("aria-hidden", "true");
  for (const [tag, attrs] of art) {
    const el = document.createElementNS(svgNs, tag);
    for (const [k, v] of Object.entries(attrs)) el.setAttribute(k, String(v));
    svg.append(el);
  }
  return svg;
}

/**
 * The flag of a server (or of a proxy link): the board's .fl2 tile with the flag drawn in it (the same countries as the admin;
 * .fl-de names which), the two letters of the code for any other country (.cc), a plain tile for a server with no country (.nc).
 * The code never becomes a class by itself: .id, .sk and other two-letter classes of the page would style the tile. `decor`:
 * the name stands beside it, so it says nothing.
 */
export function flag(c: { t: Dict; s: { lang: Lang } }, s: Pick<ServerEntry, "country_code" | "place" | "label">, decor = false): HTMLElement {
  const cc = s.country_code.trim().toLowerCase();
  const ok = /^[a-z]{2}$/.test(cc);
  const named = ok && !decor;
  const art = ok ? flagArt(cc) : null;
  const kind = !ok ? "nc" : art ? `fl-${cc}` : "cc";
  return h("span", { class: `fl2 ${kind}`, role: named ? "img" : false, "aria-label": named ? c.t.flagOf(serverName(s, c.s.lang).country) : false, "aria-hidden": named ? false : "true" }, art ? flagSvg(art) : kind === "cc" && cc.toUpperCase());
}

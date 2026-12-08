// The admin panel's icons, read from its source so the docs never drift from it: stroke icons on a 24 grid
// (web/src/components/ui/icons.tsx `paths`) and the section icons with their pastel (`navPaths`).
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

const SRC = fileURLToPath(new URL("../../web/src/components/ui/icons.tsx", import.meta.url));

export function parseIcons(tsx) {
  const block = (name) => {
    const at = tsx.indexOf(`const ${name} = {`);
    if (at < 0) throw new Error(`icons.tsx: no "const ${name} = {"`);
    return tsx.slice(at, tsx.indexOf("} as const", at));
  };
  const paths = Object.fromEntries([...block("paths").matchAll(/^\s+(\w+): "([^"]+)",/gm)].map((m) => [m[1], m[2]]));
  const nav = Object.fromEntries([...block("navPaths").matchAll(/(\w+): \[\s*"([^"]+)",\s*"(\w+)",?\s*\]/g)].map((m) => [m[1], { d: m[2], tone: m[3] }]));
  if (Object.keys(paths).length < 40 || !nav.overview || !nav.settings) throw new Error("icons.tsx: could not read the icon paths");
  return { paths, nav };
}

const panel = parseIcons(readFileSync(SRC, "utf8"));

/** Section icons and tones of the panel's sidebar: overview, nodes, users, profiles, subscriptions, health, reachability, updates, integrations, settings. */
export const NAV = panel.nav;

// the few the panel does not draw (theme toggle, drawer button, the star count on the GitHub button)
const EXTRA = {
  star: "M12 3.6l2.6 5.3 5.8.8-4.2 4.1 1 5.8L12 16.9l-5.2 2.7 1-5.8-4.2-4.1 5.8-.8z",
  menu: "M4 7h16M4 12h16M4 17h16",
  sun: "M12 16a4 4 0 1 0 0-8 4 4 0 0 0 0 8zM12 2.5v2M12 19.5v2M2.5 12h2M19.5 12h2M5.3 5.3l1.4 1.4M17.3 17.3l1.4 1.4M5.3 18.7l1.4-1.4M17.3 6.7l1.4-1.4",
  moon: "M20 14.5A8.5 8.5 0 0 1 9.5 4a8.5 8.5 0 1 0 10.5 10.5z",
  // the docs shell: the home row, the five groups of the sidebar, the llms.txt link, the Install button
  docHome: "M4 11l8-7 8 7v9h-5v-6H9v6H4z",
  "g-start": "M5 21V4M5 5h12l-2 4 2 4H5",
  "g-guide": "M6 3h9l4 4v14H6zM14 3v5h5",
  "g-ops": "M3 12h4l2.5-6 4 12 2.5-6h5",
  "g-roadmap": "M9 4 3 6.5v13.5L9 17.5l6 2.5 6-2.5V4l-6 2.5zM9 4v13.5M15 6.5V20",
  "g-ref": "M8 8l-4 4 4 4M16 8l4 4-4 4M13.5 5l-3 14",
  spark: "M12 4l1.8 4.7 4.7 1.8-4.7 1.8L12 17l-1.8-4.7-4.7-1.8 4.7-1.8zM18.5 16l.7 1.8 1.8.7-1.8.7-.7 1.8-.7-1.8-1.8-.7 1.8-.7z",
  upRight: "M8 16L16 8M9 8h7v7",
  install: "M12 4v11M7 11l5 5 5-5M5 20h14",
};
const P = { ...panel.paths, ...EXTRA, ...Object.fromEntries(Object.entries(NAV).map(([k, v]) => [`nav-${k}`, v.d])) };

// the glyphs that point along the line turn round in a right-to-left page (style.css .ico--flip), as in the admin
const FLIP = new Set(["back", "chevronRight"]);

/** An inline stroke icon (decorative: aria-hidden). Names are the panel's (`externalLink`, `chevronRight` ...), `nav-<section>` or EXTRA. */
export function icon(name, size = 16, cls = "") {
  if (!P[name]) throw new Error(`unknown icon "${name}"`);
  if (FLIP.has(name)) cls = cls ? `${cls} ico--flip` : "ico--flip";
  return `<svg class="ico${cls ? " " + cls : ""}" viewBox="0 0 24 24" width="${size}" height="${size}" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="${P[name]}"/></svg>`;
}

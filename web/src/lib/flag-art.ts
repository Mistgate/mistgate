// Country flags as plain SVG shapes, shared by the admin (components/ui/flag.tsx draws them with React) and the person's
// page (sub/servers.ts draws them with createElementNS), so both know the same countries. Windows browsers draw a
// regional-indicator pair ("🇩🇪") as two letters, so neither relies on the emoji: the subscriptions still carry real emoji
// (Happ draws them). 30x20 boxes, simplified where a flag is detailed. A code that is not here gets no art: the caller shows
// its two letters. No framework here: the person's page is one small self-contained file without React.

/** The box every flag is drawn in. */
export const FLAG_W = 30;
export const FLAG_H = 20;
const W = FLAG_W;
const H = FLAG_H;

/** One SVG element: its tag and its attributes, under their SVG (DOM) names. */
export type FlagShape = readonly [tag: "rect" | "circle" | "polygon" | "path", attrs: Readonly<Record<string, string | number>>];

type Stripes = { h?: readonly string[]; v?: readonly string[]; w?: readonly number[] };

const stripes: Record<string, Stripes> = {
  DE: { h: ["#000", "#d00", "#ffce00"] },
  NL: { h: ["#ae1c28", "#fff", "#21468b"] },
  RU: { h: ["#fff", "#0039a6", "#d52b1e"] },
  AT: { h: ["#ed2939", "#fff", "#ed2939"] },
  LU: { h: ["#ed2939", "#fff", "#00a1de"] },
  EE: { h: ["#0072ce", "#000", "#fff"] },
  LT: { h: ["#fdb913", "#006a44", "#c1272d"] },
  LV: { h: ["#9e3039", "#fff", "#9e3039"], w: [2, 1, 2] },
  HU: { h: ["#cd2a3e", "#fff", "#436f4d"] },
  BG: { h: ["#fff", "#00966e", "#d62612"] },
  UA: { h: ["#0057b7", "#ffd700"] },
  PL: { h: ["#fff", "#dc143c"] },
  ES: { h: ["#aa151b", "#f1bf00", "#aa151b"], w: [1, 2, 1] },
  AM: { h: ["#d90012", "#0033a0", "#f2a800"] },
  FR: { v: ["#0055a4", "#fff", "#ef4135"] },
  IT: { v: ["#009246", "#fff", "#ce2b37"] },
  IE: { v: ["#169b62", "#fff", "#ff883e"] },
  RO: { v: ["#002b7f", "#fcd116", "#ce1126"] },
  BE: { v: ["#000", "#fdda24", "#ef3340"] },
  IR: { h: ["#239f40", "#fff", "#da0000"] },
  UZ: { h: ["#0099b5", "#ce1126", "#fff", "#ce1126", "#1eb53a"], w: [8, 0.5, 7, 0.5, 8] },
  MD: { v: ["#0046ae", "#ffd200", "#cc092f"] },
  RS: { h: ["#c6363c", "#0c4076", "#fff"] },
  SK: { h: ["#fff", "#0b4ea2", "#ee1c25"] },
  SI: { h: ["#fff", "#0057b8", "#ed1c24"] },
  HR: { h: ["#f00", "#fff", "#171796"] },
  ID: { h: ["#ce1126", "#fff"] },
  TH: { h: ["#a51931", "#f4f5f8", "#2d2a4a", "#f4f5f8", "#a51931"], w: [1, 1, 2, 1, 1] },
  CA: { v: ["#d80621", "#fff", "#d80621"], w: [1, 2, 1] },
  MX: { v: ["#006847", "#fff", "#ce1126"] },
};

const rect = (x: number, y: number, width: number, height: number, fill: string): FlagShape => ["rect", { x, y, width, height, fill }];
const circle = (cx: number, cy: number, r: number, fill: string): FlagShape => ["circle", { cx, cy, r, fill }];

/** Equal or weighted bands, top to bottom (h) or left to right (v); each band overlaps the next a little, so no seam shows. */
function bands(s: Stripes): FlagShape[] {
  const dir = s.h ?? s.v!;
  const weights = s.w ?? dir.map(() => 1);
  const total = weights.reduce((a, b) => a + b, 0);
  let at = 0;
  return dir.map((color, i) => {
    const size = ((s.h ? H : W) * weights[i]!) / total;
    const shape = s.h ? rect(0, at, W, size + 0.05, color) : rect(at, 0, size + 0.05, H, color);
    at += size;
    return shape;
  });
}

/** A Nordic cross: field colour, cross colour, optional inner cross colour. */
const cross = (field: string, outer: string, inner?: string): FlagShape[] => [
  rect(0, 0, W, H, field),
  rect(8, 0, 5, H, outer),
  rect(0, 7.5, W, 5, outer),
  ...(inner ? [rect(9.5, 0, 2, H, inner), rect(0, 9, W, 2, inner)] : []),
];

/** The points of a five-pointed star around (x, y), the outer radius r, tip up. */
const star = (x: number, y: number, r: number) =>
  Array.from({ length: 10 }, (_, i) => {
    const a = -Math.PI / 2 + (i * Math.PI) / 5;
    const d = i % 2 ? r * 0.382 : r;
    return `${(x + d * Math.cos(a)).toFixed(2)},${(y + d * Math.sin(a)).toFixed(2)}`;
  }).join(" ");

const special: Record<string, () => FlagShape[]> = {
  // the big star only: the four small ones are under a pixel at chip size
  CN: () => [rect(0, 0, W, H, "#ee1c25"), ["polygon", { points: star(7, 7, 4.6), fill: "#ffde00" }]],
  FI: () => cross("#fff", "#003580"),
  SE: () => cross("#006aa7", "#fecc02"),
  DK: () => cross("#c8102e", "#fff"),
  NO: () => cross("#ba0c2f", "#fff", "#00205b"),
  CH: () => [rect(0, 0, W, H, "#d52b1e"), rect(13, 4, 4, 12, "#fff"), rect(9, 8, 12, 4, "#fff")],
  JP: () => [rect(0, 0, W, H, "#fff"), circle(15, 10, 6, "#bc002d")],
  // the crescent and the five stars, the stars as dots: at chip size their points are under a pixel
  SG: () => [
    rect(0, 0, W, H / 2, "#ef3340"),
    rect(0, H / 2, W, H / 2, "#fff"),
    circle(6.8, 5, 4, "#fff"),
    circle(8.5, 5, 3.4, "#ef3340"),
    ...[0, 1, 2, 3, 4].map((i) => {
      const a = -Math.PI / 2 + (i * 2 * Math.PI) / 5;
      return circle(12.2 + 2.2 * Math.cos(a), 5 + 2.2 * Math.sin(a), 0.8, "#fff");
    }),
  ],
  BY: () => [rect(0, 0, W, H, "#cf101a"), rect(0, (H * 2) / 3, W, H / 3, "#007c30"), rect(0, 0, 3.6, H, "#fff"), rect(1.2, 0, 1.2, H, "#cf101a")],
  KZ: () => [rect(0, 0, W, H, "#00afca"), circle(15, 10, 4, "#fec50c")],
  TR: () => [rect(0, 0, W, H, "#e30a17"), circle(11.5, 10, 5, "#fff"), circle(13, 10, 4, "#e30a17"), circle(18, 10, 1.6, "#fff")],
  CZ: () => [rect(0, 0, W, H / 2, "#fff"), rect(0, H / 2, W, H / 2, "#d7141a"), ["path", { d: `M0 0L15 10L0 ${H}z`, fill: "#11457e" }]],
  US: () => [
    rect(0, 0, W, H, "#fff"),
    ...[0, 2, 4, 6, 8, 10, 12].map((i) => rect(0, (i * H) / 13, W, H / 13, "#b22234")),
    rect(0, 0, 13, (7 * H) / 13, "#3c3b6e"),
  ],
  GB: () => [
    rect(0, 0, W, H, "#012169"),
    ["path", { d: `M0 0L${W} ${H}M${W} 0L0 ${H}`, stroke: "#fff", "stroke-width": 4 }],
    ["path", { d: `M0 0L${W} ${H}M${W} 0L0 ${H}`, stroke: "#c8102e", "stroke-width": 1.6 }],
    ["path", { d: `M${W / 2} 0V${H}M0 ${H / 2}H${W}`, stroke: "#fff", "stroke-width": 6 }],
    ["path", { d: `M${W / 2} 0V${H}M0 ${H / 2}H${W}`, stroke: "#c8102e", "stroke-width": 3.4 }],
  ],
};

/** The shapes of the flag of an ISO 3166 country code (either case), or null for a code that is not drawn. */
export function flagArt(code: string): readonly FlagShape[] | null {
  const c = code.toUpperCase();
  if (Object.hasOwn(special, c)) return special[c]!();
  if (Object.hasOwn(stripes, c)) return bands(stripes[c]!);
  return null;
}

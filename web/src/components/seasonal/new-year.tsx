import { useEffect, useRef, useState, type CSSProperties } from "react";
import { prefersReducedMotion, useEffectsEnabled } from "@/lib/effects";
import { useNewYear } from "@/lib/seasonal";
import { useTheme } from "@/lib/theme";
import "./new-year.css";

// The New Year look of the panel, as on mistgate.app: a thin garland along the top edge of the window (warm white bulbs, every
// third one in the accent; they glow all the time, flicker a little, and every 7 s a wave of the accent runs along them) and a
// slow snow behind the cards. Drawn only in the season and while it is on (lib/seasonal.ts). With the reveal animation off or
// reduced motion set the garland stays and is still, and there is no snow.

const BULBS = 5; // per span of the wire

function useReducedMotion(): boolean {
  const [reduced, setReduced] = useState(prefersReducedMotion);
  useEffect(() => {
    if (typeof matchMedia !== "function") return;
    const q = matchMedia("(prefers-reduced-motion: reduce)");
    const on = () => setReduced(q.matches);
    q.addEventListener?.("change", on);
    return () => q.removeEventListener?.("change", on);
  }, []);
  return reduced;
}

/** How many spans the wire hangs in: one per ~240px, two at least, eight at most. */
const spansNow = () => Math.max(2, Math.min(8, Math.round((typeof window === "undefined" ? 1440 : window.innerWidth) / 240)));

function useSpans(): number {
  const [n, setN] = useState(spansNow);
  useEffect(() => {
    const rs = () => setN(spansNow());
    window.addEventListener("resize", rs);
    return () => window.removeEventListener("resize", rs);
  }, []);
  return n;
}

export function garland(spans: number) {
  let wire = "M0 1";
  const bulbs: { x: number; y: number; wave: number; tw: number }[] = [];
  for (let k = 0; k < spans; k++) {
    const x0 = (k * 1000) / spans;
    const x1 = ((k + 1) * 1000) / spans;
    wire += ` Q${((x0 + x1) / 2).toFixed(1)} 14 ${x1.toFixed(1)} 1`;
    for (let j = 0; j < BULBS; j++) {
      const t = (j + 0.5) / BULBS;
      const x = (x0 + (x1 - x0) * t) / 10; // percent of the width
      bulbs.push({ x, y: 1 + 26 * t * (1 - t), wave: (x / 100) * 1.8, tw: -((k * 7 + j * 3) % 11) * 0.27 });
    }
  }
  return { wire, bulbs };
}

export function NewYear() {
  const { on } = useNewYear();
  const fx = useEffectsEnabled();
  const reduced = useReducedMotion();
  const spans = useSpans();
  if (!on) return null;
  const still = !fx || reduced;
  const { wire, bulbs } = garland(spans);
  return (
    <>
      <div className="ny-g" data-still={still || undefined} aria-hidden>
        <svg viewBox="0 0 1000 20" preserveAspectRatio="none">
          <path d={wire} />
        </svg>
        {bulbs.map((b, i) => (
          <i key={i} style={{ left: `${b.x.toFixed(2)}%`, top: `${b.y.toFixed(1)}px`, "--wd": `${b.wave.toFixed(2)}s`, "--tw": `${b.tw.toFixed(2)}s` } as CSSProperties} />
        ))}
      </div>
      {!still && <Snow />}
    </>
  );
}

/** Slow flakes on a canvas behind the page: the cards cover it, so it shows only in the gaps and the margins. */
function Snow() {
  const ref = useRef<HTMLCanvasElement>(null);
  const light = useTheme() === "light";
  useEffect(() => {
    const cv = ref.current;
    const ctx = cv?.getContext("2d");
    if (!cv || !ctx) return;
    const rgb = light ? "22,22,26" : "243,243,245"; // --text of the theme, as the design draws the flakes
    let W = 0;
    let H = 0;
    type Flake = [x: number, y: number, r: number, fall: number, phase: number, sway: number];
    let flakes: Flake[] = [];
    let raf = 0;
    const t0 = performance.now();
    const size = () => {
      const dpr = Math.min(2, window.devicePixelRatio || 1);
      W = window.innerWidth;
      H = window.innerHeight;
      cv.width = Math.round(W * dpr);
      cv.height = Math.round(H * dpr);
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      const n = Math.min(40, Math.round((W * H) / 50000)); // the design has 26 on 1440x900
      flakes = [];
      for (let i = 0; i < n; i++) {
        const R = (k: number) => {
          const v = Math.sin(i * 127.1 + k * 311.7) * 43758.5453;
          return v - Math.floor(v);
        };
        const r = 0.65 + R(1) * 0.85; // 1.3 to 3 px across
        // x, y, radius, fall speed (px/s: the whole height in 15 to 36 s), sway phase, sway width (7 to 20 px)
        flakes.push([R(2) * W, R(3) * (H + 16), r, (H + 16) / (15 + R(4) * 21.5), R(5) * 6.283, 7 + R(6) * 13]);
      }
    };
    const draw = (now: number) => {
      raf = 0;
      const t = (now - t0) / 1000;
      ctx.clearRect(0, 0, W, H);
      for (const [fx0, fy0, r, fall, phase, sway] of flakes) {
        const y = ((fy0 + fall * t) % (H + 16)) - 8;
        const x = fx0 + (Math.sin((t * 6.283) / 10 + phase) * sway) / 2; // 5 s each way, ease in and out
        const a = 0.29 + ((r - 0.65) / 0.85) * 0.11; // 0.29 to 0.40, the bigger the clearer
        ctx.fillStyle = `rgba(${rgb},${a.toFixed(3)})`;
        ctx.beginPath();
        ctx.arc(x, y, r, 0, 6.283);
        ctx.fill();
      }
      if (!document.hidden) raf = requestAnimationFrame(draw);
    };
    const kick = () => {
      if (!raf && !document.hidden) raf = requestAnimationFrame(draw);
    };
    const rs = () => {
      size();
      kick();
    };
    size();
    kick();
    window.addEventListener("resize", rs);
    document.addEventListener("visibilitychange", kick);
    return () => {
      cancelAnimationFrame(raf);
      window.removeEventListener("resize", rs);
      document.removeEventListener("visibilitychange", kick);
    };
  }, [light]);
  return <canvas ref={ref} className="ny-snow" aria-hidden />;
}

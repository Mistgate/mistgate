// The clips beside the features in the README and the film at its top, one command each: films the take (record.mjs on the takes of
// loop-takes.mjs), puts it into the window with its camera and pointer (loop.html), makes the animated WebP (webp.mjs) and a sheet of
// 12 frames (beside the footage). The hero is made per language, with the MP4 and the poster the site plays.
//
//   node loops.mjs <take>... [--lang en] [--out <dir>] [--cut]      (--cut: the footage is there, only the picture and the files again)
//
// Needs the admin's Vite on ADMIN_ORIGIN (README.md) and ffmpeg. The footage stays in TAKES_OUT (default assets/takes) with its
// track.json, the composed frames only until the files are made (--keep leaves them). --log prints what each frame cost.
import { execFileSync } from "node:child_process";
import { mkdirSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { constants, setPriority, tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { launch } from "./cdp.mjs";
import { loops } from "./loop-takes.mjs";
import { film, FPS } from "./record.mjs";
import { animate, read } from "./webp.mjs";

setPriority(constants.priority.PRIORITY_BELOW_NORMAL); // Chrome and ffmpeg inherit it: the machine stays usable

const here = dirname(fileURLToPath(import.meta.url));
const images = join(here, "..", "docs", "images");
/** The picture of a clip: its size and where the window stands (loop.html); a take may bring its own. */
const CLIP = { W: 1200, H: 750, x: 36, y: 30, w: 1128, h: 685, r: 18 };
const args = process.argv.slice(2);
const flag = (n) => args.includes(`--${n}`);
const opt = (n) => (flag(n) ? args[args.indexOf(`--${n}`) + 1] : undefined);
const lang = opt("lang") ?? "en";
const names = args.filter((a, i) => !a.startsWith("--") && !["--out", "--lang"].includes(args[i - 1]));
for (const n of names) if (!loops[n]) throw new Error(`unknown clip "${n}"; known: ${Object.keys(loops).join(", ")}`);
const badge = readFileSync(join(here, "..", "web", "src", "assets", "mistgate-badge.svg"), "utf8");

/** Composes frames of a take: hands each PNG to `keep(png, f)`; all of them, or only `only`, at a pixel density. */
async function compose(track, footage, keep, { only, density = 1 } = {}) {
  const { W, H } = track.frame;
  const b = await launch(join(tmpdir(), "mg-loop"));
  try {
    const ev = async (expression) => {
      const r = await b.send("Runtime.evaluate", { expression, awaitPromise: true });
      if (r.exceptionDetails) throw new Error(JSON.stringify(r.exceptionDetails).slice(0, 500));
    };
    await b.send("Page.enable");
    await b.send("Emulation.setDeviceMetricsOverride", { width: W, height: H, deviceScaleFactor: density, mobile: false });
    const loaded = b.once("Page.loadEventFired");
    await b.send("Page.navigate", { url: pathToFileURL(join(here, "loop.html")).href });
    await loaded;
    await ev(`__loop.load(${[pathToFileURL(footage).href, track, badge, lang].map((x) => JSON.stringify(x)).join(", ")})`);
    for (const f of only ?? track.frames.keys()) {
      await ev(`__loop.draw(${f})`);
      const { data } = await b.send("Page.captureScreenshot", { format: "png", optimizeForSpeed: true });
      keep(Buffer.from(data, "base64"), f);
    }
  } finally {
    b.close();
  }
}

/** Rounds the corners of the picture: see-through outside, so it stands on a light page and on a dark one. */
function rounder(W, H, R = 28) {
  const edge = [];
  for (let y = 0; y < R; y++)
    for (let x = 0; x < R; x++) {
      const a = Math.min(1, Math.max(0, R + 0.5 - Math.hypot(R - x - 0.5, R - y - 0.5)));
      if (a < 1) for (const [cx, cy] of [[x, y], [W - 1 - x, y], [x, H - 1 - y], [W - 1 - x, H - 1 - y]]) edge.push([(cy * W + cx) * 4, Math.round(a * 255)]);
    }
  return (px) => {
    for (const [i, a] of edge) a ? (px[i + 3] = a) : px.fill(0, i, i + 4);
    return px;
  };
}

for (const name of names) {
  const takes = process.env.TAKES_OUT || join(here, "assets", "takes");
  const footage = flag("cut") ? join(takes, `loop-${name}-${lang}`) : await film(`loop-${name}`, loops[name], { lang });
  const hero = !!loops[name].poster;
  const track = { ...JSON.parse(readFileSync(join(footage, "track.json"), "utf8")), loop: Math.round(FPS * (hero ? 0.6 : 0.3)), frame: loops[name].frame ?? CLIP };
  const density = (loops[name].width ?? track.frame.W) / track.frame.W;
  const [W, H] = [track.frame.W * density, track.frame.H * density];
  const dir = join(takes, `loop-${name}-${lang}-frames`);
  rmSync(dir, { recursive: true, force: true });
  mkdirSync(dir, { recursive: true });
  await compose(track, footage, (png, f) => writeFileSync(join(dir, `c${String(f).padStart(5, "0")}.png`), png), { density });
  const outDir = resolve(opt("out") ?? join(images, hero ? "video" : "readme"));
  mkdirSync(outDir, { recursive: true });
  const file = hero ? `${name}-${lang}` : name;
  const pattern = join(dir, "c%05d.png");
  const n = track.frames.length;

  // the last frame must be the first one again (but for a pixel or two of the pointer), or the loop jumps
  const round = rounder(W, H, Math.round(28 * density));
  const seam = [];
  async function* frames() {
    for await (const px of read(pattern, W, H)) (seam[seam.length ? 1 : 0] = px), yield round(px);
  }
  const out = join(outDir, `${file}.webp`);
  const s = await animate(frames(), W, H, out, { fps: FPS, ...(hero && { motion: 24, rest: 86 }) }); // seen large, and with room to spare
  let off = 0;
  for (let i = 0; i < W * H * 4; i += 4) off += Math.abs(seam[0][i + 1] - seam[1][i + 1]) > 24;
  if (off > W * H * 0.002) throw new Error(`${name}: the end does not meet the start (${off} pixels differ); see seen() in loop-takes.mjs`);
  const kb = (b) => `${Math.round(b / 1000)} kB`;
  console.log(`${out}: ${kb(s.size)}, ${n} frames, ${(n / FPS).toFixed(1)} s, ${FPS} fps; lossless ${s.lossless} (${kb(s.bytes.lossless)}), rest ${s.rest} (${kb(s.bytes.rest)}), motion ${s.motion} (${kb(s.bytes.motion)}), held ${s.held}`);
  if (flag("log")) for (const l of s.log) console.log(l.join(" "));

  if (hero) {
    // what the docs pages of the site play (site/src/markdown.mjs): full-bleed, the page rounds it
    const mp4 = join(outDir, `${file}.mp4`);
    execFileSync("ffmpeg", ["-v", "error", "-y", "-framerate", String(FPS), "-i", pattern, "-vf", "scale=1280:720:flags=lanczos", "-c:v", "libx264", "-preset", "slow", "-crf", "20", "-pix_fmt", "yuv420p", "-movflags", "+faststart", "-an", mp4]);
    const poster = join(outDir, `${name}-poster-${lang}.webp`);
    await compose(track, footage, (png) => execFileSync("ffmpeg", ["-v", "error", "-y", "-f", "png_pipe", "-i", "-", "-c:v", "libwebp", "-q:v", "88", poster], { input: png }), { only: [track.marks[loops[name].poster]], density: 1920 / track.frame.W });
    for (const f of [mp4, poster]) console.log(`${f}: ${kb(statSync(f).size)}`);
  }
  const every = Array.from({ length: 12 }, (_, i) => `eq(n\\,${Math.round((i * (n - 1)) / 11.6)})`).join("+");
  execFileSync("ffmpeg", ["-v", "error", "-y", "-i", pattern, "-vf", `select='${every}',scale=600:-2:flags=lanczos,tile=3x4:padding=6`, "-frames:v", "1", "-fps_mode", "vfr", join(takes, `loop-${name}-${lang}-sheet.png`)]);
  if (!flag("keep")) rmSync(dir, { recursive: true, force: true });
}

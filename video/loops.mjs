// The clips beside the features in the README, one command each: films the take (record.mjs on the takes of loop-takes.mjs),
// puts it into the window with its camera and pointer (loop.html), makes the animated WebP (webp.mjs) and a sheet of 12 frames (beside the footage).
//
//   node loops.mjs <take>... [--out docs/images/readme] [--cut]      (--cut: the footage is there, only the picture and the WebP again)
//
// Needs the admin's Vite on ADMIN_ORIGIN (README.md) and ffmpeg. The footage stays in TAKES_OUT (default assets/takes) with its
// track.json, the composed frames only until the WebP is made (--keep leaves them).
import { execFileSync } from "node:child_process";
import { mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { constants, setPriority, tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { launch } from "./cdp.mjs";
import { loops } from "./loop-takes.mjs";
import { film, FPS } from "./record.mjs";
import { animate, read } from "./webp.mjs";

setPriority(constants.priority.PRIORITY_BELOW_NORMAL); // Chrome and ffmpeg inherit it: the machine stays usable

const here = dirname(fileURLToPath(import.meta.url));
const W = 1200;
const H = 750;
const args = process.argv.slice(2);
const flag = (n) => args.includes(`--${n}`);
const outAt = args.indexOf("--out");
const outDir = resolve(outAt >= 0 ? args[outAt + 1] : join(here, "..", "docs", "images", "readme"));
const names = args.filter((a, i) => !a.startsWith("--") && (outAt < 0 || i !== outAt + 1));
for (const n of names) if (!loops[n]) throw new Error(`unknown clip "${n}"; known: ${Object.keys(loops).join(", ")}`);

/** The composed frames of a take as PNGs in `dir`. */
async function compose(name, footage, dir) {
  const track = { ...JSON.parse(readFileSync(join(footage, "track.json"), "utf8")), loop: Math.round(FPS * 0.3) };
  mkdirSync(dir, { recursive: true });
  const b = await launch(join(tmpdir(), "mg-loop"));
  try {
    const ev = async (expression) => {
      const r = await b.send("Runtime.evaluate", { expression, awaitPromise: true });
      if (r.exceptionDetails) throw new Error(JSON.stringify(r.exceptionDetails).slice(0, 500));
    };
    await b.send("Page.enable");
    await b.send("Emulation.setDeviceMetricsOverride", { width: W, height: H, deviceScaleFactor: 1, mobile: false });
    await b.send("Emulation.setDefaultBackgroundColorOverride", { color: { r: 0, g: 0, b: 0, a: 0 } });
    const loaded = b.once("Page.loadEventFired");
    await b.send("Page.navigate", { url: pathToFileURL(join(here, "loop.html")).href });
    await loaded;
    await ev(`__loop.load(${JSON.stringify(pathToFileURL(footage).href)}, ${JSON.stringify(track)}, ${JSON.stringify(loops[name].address)}); document.fonts.load("500 19px Onest").then(() => document.fonts.ready)`);
    for (let f = 0; f < track.frames.length; f++) {
      await ev(`__loop.draw(${f})`);
      const { data } = await b.send("Page.captureScreenshot", { format: "png", optimizeForSpeed: true });
      writeFileSync(join(dir, `c${String(f).padStart(5, "0")}.png`), Buffer.from(data, "base64"));
    }
  } finally {
    b.close();
  }
  return track.frames.length;
}

for (const name of names) {
  const takes = process.env.TAKES_OUT || join(here, "assets", "takes");
  const footage = flag("cut") ? join(takes, `loop-${name}-en`) : await film(`loop-${name}`, loops[name]);
  const dir = join(takes, `loop-${name}-frames`);
  rmSync(dir, { recursive: true, force: true });
  const n = await compose(name, footage, dir);
  mkdirSync(outDir, { recursive: true });
  const out = join(outDir, `${name}.webp`);
  const pattern = join(dir, "c%05d.png");
  const frames = await read(pattern, W, H);
  // the last frame must be the first one again (but for a pixel or two of the pointer), or the loop jumps
  let off = 0;
  for (let i = 0; i < frames[0].length; i += 4) off += Math.abs(frames[0][i + 1] - frames.at(-1)[i + 1]) > 24;
  if (off > W * H * 0.002) throw new Error(`${name}: the end does not meet the start (${off} pixels differ); see seen() in loop-takes.mjs`);
  const s = await animate(frames, W, H, out, { fps: FPS });
  const kb = (b) => `${Math.round(b / 1000)} kB`;
  console.log(`${out}: ${kb(s.size)}, ${n} frames, ${(n / FPS).toFixed(1)} s, ${FPS} fps; lossless ${s.lossless} (${kb(s.bytes.lossless)}), rest ${s.rest} (${kb(s.bytes.rest)}), motion ${s.motion} (${kb(s.bytes.motion)}), held ${s.held}`);
  if (flag("log")) for (const l of s.log) console.log(l.join(" "));
  const every = Array.from({ length: 12 }, (_, i) => `eq(n\\,${Math.round((i * (n - 1)) / 11.6)})`).join("+");
  execFileSync("ffmpeg", ["-v", "error", "-y", "-i", pattern, "-vf", `select='${every}',scale=600:-2:flags=lanczos,tile=3x4:padding=6`, "-frames:v", "1", "-fps_mode", "vfr", join(takes, `loop-${name}-sheet.png`)]);
  if (!flag("keep")) rmSync(dir, { recursive: true, force: true });
}

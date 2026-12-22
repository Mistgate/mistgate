// An animated WebP made for footage of a UI, which ffmpeg's own animation encoder is not (one quality for every frame: either
// the camera moves cost megabytes or the text at rest is smeared; and WebP has no motion prediction, a moving frame is paid
// for in full). Here every frame carries only the part of the picture that changed, coded for what it is:
//   - it moves (the camera, a page sliding in): lossy at `motion` and a touch soft (a quarter less), nobody reads it for 1/30 s;
//   - it has arrived: what was coded roughly is coded once more at `rest`, sharp text;
//   - a small change (typing, the pointer, a figure): lossless with the untouched pixels see-through, or lossy when that
//     is much smaller (a fade, a gradient).
// ffmpeg codes the single pictures (libwebp); the container is written here. No dependencies.
import { spawn } from "node:child_process";
import { writeFileSync } from "node:fs";

const run = (args, input) =>
  new Promise((res, rej) => {
    const p = spawn("ffmpeg", ["-v", "error", ...args], { stdio: ["pipe", "pipe", "inherit"] });
    const out = [];
    p.stdout.on("data", (d) => out.push(d));
    p.stdin.on("error", () => {});
    p.on("close", (c) => (c ? rej(new Error(`ffmpeg ${args.join(" ")}: ${c}`)) : res(Buffer.concat(out))));
    p.stdin.end(input);
  });
const raw = (w, h) => ["-f", "rawvideo", "-pix_fmt", "rgba", "-s", `${w}x${h}`, "-i", "-"];
const still = (px, w, h, q, soft = false) =>
  run([...raw(w, h), ...(soft ? ["-vf", "gblur=sigma=0.6"] : []), "-c:v", "libwebp", ...(q ? ["-lossless", "0", "-q:v", String(q), "-preset", "picture"] : ["-lossless", "1", "-q:v", "90"]), "-compression_level", "6", "-pix_fmt", "bgra", "-f", "webp", "-"], px);

const le = (n, bytes) => Buffer.from(Array.from({ length: bytes }, (_, i) => (n >>> (8 * i)) & 255));
const chunk = (id, data) => Buffer.concat([Buffer.from(id), le(data.length, 4), data, Buffer.alloc(data.length & 1)]);
/** The picture chunks (ALPH, VP8, VP8L) of a still WebP. */
function pictureOf(webp) {
  const parts = [];
  for (let at = 12; at + 8 <= webp.length; ) {
    const size = webp.readUInt32LE(at + 4);
    const end = at + 8 + size + (size & 1);
    if (["ALPH", "VP8 ", "VP8L"].includes(webp.toString("latin1", at, at + 4))) parts.push(webp.subarray(at, end));
    at = end;
  }
  return Buffer.concat(parts);
}

const far = (a, b, i, tol) => Math.abs(a[i] - b[i]) > tol || Math.abs(a[i + 1] - b[i + 1]) > tol || Math.abs(a[i + 2] - b[i + 2]) > tol || Math.abs(a[i + 3] - b[i + 3]) > tol;
/** The box of the pixels (of a W px wide picture) that `is` picks, and how many they are; an even corner, as the format wants. */
function box(W, H, is) {
  let x0 = W, y0 = H, x1 = -1, y1 = -1, count = 0;
  for (let y = 0; y < H; y++)
    for (let x = 0, p = y * W; x < W; x++, p++)
      if (is(p)) {
        count++;
        if (x < x0) x0 = x;
        if (x > x1) x1 = x;
        if (y < y0) y0 = y;
        y1 = y;
      }
  if (!count) return { count };
  x0 &= ~1;
  y0 &= ~1;
  return { x: x0, y: y0, w: x1 - x0 + 1, h: y1 - y0 + 1, count };
}
function cut(px, W, r, keep) {
  const out = Buffer.alloc(r.w * r.h * 4);
  for (let y = 0; y < r.h; y++)
    for (let x = 0; x < r.w; x++) {
      const p = (r.y + y) * W + r.x + x;
      if (!keep || keep(p)) px.copy(out, (y * r.w + x) * 4, p * 4, p * 4 + 4);
    }
  return out;
}

/** frames: RGBA buffers of W × H (any iterable, also an async one), one every 1/fps s. Returns what it did. */
export async function animate(frames, W, H, out, { fps = 30, motion = 12, rest = 76 } = {}) {
  const stats = { lossless: 0, motion: 0, rest: 0, held: 0, bytes: { lossless: 0, motion: 0, rest: 0 }, log: [] };
  const area = W * H;
  const src = Buffer.alloc(area * 4); // the picture each pixel on the canvas was coded from
  const rough = new Uint8Array(area); // coded at `motion`: to be mended once it rests
  const at = (i) => Math.round((i * 1000) / fps);
  const jobs = []; // the coded pictures in order: what is coded depends on the footage alone, so ffmpeg runs side by side
  let busy = [];
  const slot = async () => {
    if (busy.length >= 6) await Promise.race(busy);
  };
  let total = 0;
  // `before` and `after`: how much of the picture changes from the frame before and to the frame after
  const code = async (i, px, before, after) => {
    const moving = i > 0 && before > 0.02 && after > 0.02;
    const changed = (p) => far(px, src, p * 4, 2);
    const due = moving || i === 0 ? changed : (p) => rough[p] || changed(p);
    const r = i === 0 ? { x: 0, y: 0, w: W, h: H, count: area } : box(W, H, due);
    if (!r.count) return void stats.held++;
    const kind = i === 0 ? "lossless" : moving ? "motion" : r.count / area > 0.06 ? "rest" : "lossless";
    const whole = kind !== "lossless" || i === 0;
    const patch = cut(px, W, r, whole ? null : due);
    const full = whole ? null : cut(px, W, r);
    await slot();
    const job = (async () => {
      let file = await still(patch, r.w, r.h, { lossless: 0, motion, rest }[kind], kind === "motion");
      let used = kind;
      if (full && file.length > 2500) {
        const lossy = await still(full, r.w, r.h, rest);
        if (lossy.length < file.length * 0.85) (used = "rest"), (file = lossy);
      }
      return { i, r, kind: used, data: pictureOf(file) };
    })();
    jobs.push(job);
    const mine = job.then(() => (busy = busy.filter((b) => b !== mine)));
    busy.push(mine);
    for (let y = r.y; y < r.y + r.h; y++)
      for (let x = r.x, p = y * W + x; x < r.x + r.w; x++, p++)
        if (whole || due(p)) px.copy(src, p * 4, p * 4, p * 4 + 4), (rough[p] = kind === "motion" ? 1 : 0);
  };
  let px = null;
  let before = 1;
  for await (const next of frames) {
    if (px) {
      const after = box(W, H, (p) => far(px, next, p * 4, 3)).count / area;
      await code(total++, px, before, after);
      before = after;
    }
    px = next;
  }
  await code(total++, px, before, 0);
  const coded = await Promise.all(jobs);
  const body = coded.map(({ i, r, kind, data }, n) => {
    stats[kind]++;
    stats.bytes[kind] += data.length;
    stats.log.push([i, kind, data.length, `${r.w}x${r.h}`]);
    const until = coded[n + 1]?.i ?? total;
    return chunk("ANMF", Buffer.concat([le(r.x / 2, 3), le(r.y / 2, 3), le(r.w - 1, 3), le(r.h - 1, 3), le(at(until) - at(i), 3), Buffer.from([0]), data]));
  });
  const vp8x = chunk("VP8X", Buffer.concat([Buffer.from([0x12, 0, 0, 0]), le(W - 1, 3), le(H - 1, 3)])); // alpha, animation
  const riff = Buffer.concat([Buffer.from("WEBP"), vp8x, chunk("ANIM", Buffer.alloc(6)), ...body]);
  const all = Buffer.concat([Buffer.from("RIFF"), le(riff.length, 4), riff]);
  writeFileSync(out, all);
  return { ...stats, frames: total, size: all.length };
}

/** Reads PNGs (an ffmpeg pattern) as RGBA buffers, one after another. */
export async function* read(pattern, W, H) {
  const p = spawn("ffmpeg", ["-v", "error", "-i", pattern, "-f", "rawvideo", "-pix_fmt", "rgba", "-"], { stdio: ["ignore", "pipe", "inherit"] });
  const size = W * H * 4;
  let frame = Buffer.alloc(size);
  let at = 0;
  for await (const data of p.stdout)
    for (let from = 0; from < data.length; ) {
      const n = Math.min(size - at, data.length - from);
      data.copy(frame, at, from, from + n);
      at += n;
      from += n;
      if (at === size) {
        yield frame;
        frame = Buffer.alloc(size);
        at = 0;
      }
    }
}

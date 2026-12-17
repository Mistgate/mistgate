import { classify, parseSitemap, record } from "../../stats/lib.js";

let pages = new Set(), expires = 0;
async function sitemap(env, url) {
  if (Date.now() >= expires) {
    try {
      const response = await env.ASSETS.fetch(new URL("/sitemap.xml", url));
      pages = response.ok ? parseSitemap(await response.text()) : new Set();
    } catch { pages = new Set(); }
    expires = Date.now() + 3600000;
  }
  return pages;
}

// Counting never changes the answer: whatever fails, the beacon gets its 204.
export async function onRequestPost({ request, env }) {
  try {
    const body = await request.text();
    await record(env.DB, classify(request, body, await sitemap(env, request.url), Date.now()));
  } catch {}
  return new Response(null, { status: 204 });
}

import { chromium } from "playwright";
const base = "http://localhost:5173/dev-kit?only=nodepage-frame&tab=profiles&state=calm&crash=1";
const b = await chromium.launch();
for (let i = 0; i < 60; i++) { try { await fetch("http://localhost:5173/"); break; } catch { await new Promise((r) => setTimeout(r, 1000)); } }
for (const [lang, theme, w, x] of [["ru", "dark", 1440, "&real=stopped"], ["ru", "light", 1440, "&real=stopped"], ["ru", "dark", 400, "&real=stopped"], ["ru", "dark", 1440, "&real=held"], ["en", "dark", 1440, "&real=stopped"]]) {
  const p = await b.newPage({ viewport: { width: w, height: 1100 } });
  p.on("console", (m) => m.type() === "error" && console.log(lang, "pageerror", m.text().slice(0, 900)));
  p.on("pageerror", (e) => console.log(lang, "pageerror", e.message));
  await p.goto(`${base}&lang=${lang}&theme=${theme}${x}`);
  await p.waitForSelector("text=e2e-plain", { state: "attached", timeout: 15000 }).catch((e) => console.log(lang, "no TrustTunnel text"));
  await p.waitForTimeout(4000);
  console.log(lang, w, x, "overflow", await p.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth));
  await p.screenshot({ path: `383r-${lang}-${theme}-${w}-${x.slice(6)}.png`, clip: { x: 0, y: 0, width: w, height: 1100 } });
  await p.close();
}
await b.close();

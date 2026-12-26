import { chromium } from "playwright";
const base = "http://localhost:5173/dev-kit?only=nodepage-frame&tab=profiles&state=calm&crash=1";
const b = await chromium.launch();
for (let i = 0; i < 60; i++) { try { await fetch("http://localhost:5173/"); break; } catch { await new Promise((r) => setTimeout(r, 1000)); } }
for (const [lang, theme, w] of [["ru", "dark", 1440], ["ru", "light", 1440], ["ru", "dark", 400], ["en", "dark", 1440], ["zh", "dark", 1440], ["fa", "dark", 1440], ["tr", "dark", 1440]]) {
  const p = await b.newPage({ viewport: { width: w, height: 1100 } });
  p.on("pageerror", (e) => console.log(lang, "pageerror", e.message));
  await p.goto(`${base}&lang=${lang}&theme=${theme}`);
  await p.waitForSelector("text=TrustTunnel", { timeout: 60000 });
  await p.waitForTimeout(1500);
  await p.screenshot({ path: `alert-${lang}-${theme}-${w}.png`, fullPage: true });
  await p.close();
}
await b.close();

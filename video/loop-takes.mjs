// The takes of the README's loops (loops.mjs), filmed on the mocks of mocks.mjs like the takes of the videos. A loop is one
// story of 6-9 s: every filmed frame is a frame of the clip, so the pace is set here (wait, skip, speed), and so is the
// camera (cam). End on the payoff: the last 0.3 s dissolve into the first frame, and the pointer ends where it began on the
// screen (seen()), so the loop has no jump.
//
// The window of a clip shows 1128 × 645 px, a README cell about 0.38 of that: 13 px text is readable (10 px) at a camera
// width of about 570 CSS px, and still recognisable up to 700.
import { t } from "./i18n.mjs";
import { NOW, world } from "./mocks.mjs";

const q = JSON.stringify;
const T = (k, v) => t("en", k, v);
const byText = (sel, text, within = "document") => `[...${within}.querySelectorAll(${q(sel)})].find((e) => e.textContent.trim() === ${q(text)})`;
const startsWith = (sel, text, within = "document") => `[...${within}.querySelectorAll(${q(sel)})].find((e) => e.textContent.trim().startsWith(${q(text)}))`;
async function until(s, expr, sec = 20) {
  for (let i = 0; i < sec * 30; i++) {
    if (await s.evaluate(`!!(${expr})`)) return;
    await s.skip(1 / 30);
  }
  throw new Error(`waited in vain for ${expr}`);
}
const aspect = 1128 / 645;
/** A page `w` CSS px wide: the admin keeps 15 px at the right for the scrollbar, the camera never shows them. */
const page = (w, h) => ({ viewport: { width: w + 15, height: h, dpr: 2, mobile: false }, pageWidth: w, aspect });

/** The point of the page that camera view v shows where a view of the whole page (w wide) shows p. */
const seen = (p, v, w) => ({ x: v.x + (p.x * v.w) / w, y: v.y + (p.y * v.w) / w });

// a day of half-hour rounds of a cell of the checks; `bad`: how many of the last ones failed
const cell = (id, ms, exit, bad = 0) => ({
  deployed: true, inboundId: id, failStreak: bad, latencyHourMs: bad ? 0 : ms + 18, responseHourMs: bad ? 0 : ms, connectHourMs: 0,
  history: Array.from({ length: 48 }, (_, i) => ({ startUnix: NOW - (NOW % 1800) - (47 - i) * 1800, ok: i >= 48 - bad ? 0 : 6, failed: i >= 48 - bad ? 1 : 0, latencyMs: Math.round(ms * (1 + 0.22 * Math.sin(i / 3 + ms) + 0.1 * Math.sin(i * 1.9))) })),
  last: bad
    ? { status: "CHECK_STATUS_FAILED", atUnix: NOW + 3, latencyMs: 0, responseMs: 0, connectMs: 0, exitIp: "", exitCountry: "", errorCode: "timeout", errorDetail: "" }
    : { status: "CHECK_STATUS_OK", atUnix: NOW - 100, latencyMs: ms + 18, responseMs: ms, connectMs: 0, exitIp: exit[0], exitCountry: exit[1], errorCode: "", errorDetail: "" },
});

export const loops = {
  // Health, Checks: a round asked by hand walks the nodes; fi1 is online, but a client does not get through; the row opens with the reason
  health: {
    address: "panel.example.com",
    ...page(735, 860),
    cursorFrom: { x: 560, y: 340 },
    async run(s) {
      const w = world("en");
      let failed = false;
      const fleet = [["de1", "DE", "203.0.113.7", 41, 38], ["fi1", "FI", "192.0.2.15", 52, 57], ["nl1", "NL", "203.0.113.41", 47, 44], ["msk1", "RU", "198.51.100.20", 63, 71]];
      s.mock({
        ...w.table,
        "HealthService/GetChecks": () => ({
          nowUnix: NOW, intervalS: 300, countryChecks: [],
          columns: [{ profileId: "prf_vr", profileName: "VLESS · Reality", protocol: "vless" }, { profileId: "prf_hy", profileName: "Hysteria2", protocol: "hysteria2" }],
          rows: fleet.map(([n, cc, ip, a, b]) => ({ nodeId: `nod_${n}`, nodeName: n, countryCode: cc, nodeStatus: "NODE_STATUS_ONLINE", cells: [cell(`inb_v_${n}`, a, [ip, cc]), cell(`inb_h_${n}`, b, [ip, cc], n === "fi1" && failed ? 1 : 0)] })),
        }),
        "HealthService/RunChecksNow": { scheduled: 8 },
      });
      await s.open("/health?tab=checks", byText("main button", T("hl.checks.now")));
      const now = byText("main button", T("hl.checks.now"));
      const card = `${now}.closest("section")`;
      const start = { x: 0, y: 0, w: 735 };
      await s.cam(start, 0);
      await s.wait(0.5);
      await s.cam(card, 0.9, 10);
      await s.click(now, 0.8);
      await s.wait(0.5);
      await s.move({ x: 640, y: 545 }, 1.1); // out of the way, beside the rows
      await s.wait(1.2);
      // the page looks at the results 4 s after the press: cut to the moment they are there
      failed = true;
      const row = `[...document.querySelectorAll(".hl-cw")].find((e) => e.textContent.trim().startsWith("fi1"))`;
      await until(s, `(${row})?.querySelector(".hl-cd")`);
      await s.wait(0.6);
      const r = await s.rect(row);
      const view = { x: r.x - 5, y: r.y - 14, w: r.w + 10 };
      await s.cam(view, 0.8);
      await s.wait(0.3);
      await s.move(seen({ x: 560, y: 340 }, view, 735), 0.9);
      await s.wait(1.9);
    },
  },

  // Overview: a new server by its name, over SSH: its key compared, checked, installed and connected
  addnode: {
    address: "panel.example.com",
    ...page(900, 520),
    cursorFrom: { x: 800, y: 300 },
    async run(s) {
      const home = { x: 800, y: 300 };
      const w = world("en");
      // the job moves two or three stages at a time: the page asks for it every 2.5 s, and the film cuts between its answers
      const phases = ["connecting", "transfer", "waiting_node", ""];
      let polls = -1;
      s.mock({
        ...w.table,
        "ProvisioningService/GetNodeProvision": () => {
          const phase = phases[Math.min(++polls, phases.length - 1)];
          if (!phase) w.state.sg1 = "online";
          return { job: { id: "job_sg1", nodeId: "nod_sg1", name: "sg1", sshHost: "sg1.example.com", sshPort: 22, state: phase ? "running" : "completed", phase, errorCode: "", createdUnix: NOW, updatedUnix: NOW } };
        },
      });
      const win = `document.querySelector("[role=dialog]:has(.an-m)")`;
      const btn = (text) => byText("button", text, win);
      const add = byText("main button", T("ov.btn.node"));
      const start = { x: 0, y: 0, w: 900 };
      // the panel of a step, without the rail: its title and what is under it, its lower part with the button
      const top = { x: 288, y: 107, w: 584 };
      const low = { x: 288, y: 520, w: 584 };
      await s.open("/", add);
      await s.cam(start, 0);
      await s.wait(0.25);
      await s.click(add, 0.6);
      await until(s, `${win}.querySelector("input")`);
      await s.cam(top, 0.62);
      await s.wait(0.2);
      await s.type("sg1.example.com", 24);
      await s.key("Tab"); // the name and the address for clients fill in from it
      await s.cam(low, 0.45);
      await s.click(btn(T("node.ssh.checkServer")), 0.6);
      await until(s, `${win}.querySelector("input[type=checkbox]")`);
      await s.wait(0.25);
      await s.click(byText("label, [role=checkbox]", T("node.ssh.confirmKey"), win), 0.4, 0.1);
      await s.click(btn(T("node.ssh.continue")), 0.4);
      s.speed(3.5); // the nine answers
      for (let i = 0; i < 90 && !(await s.evaluate(`!!${win}.querySelector(".an-sum")`)); i++) await s.wait(1 / 30);
      s.speed(1);
      await s.wait(0.2);
      await s.click(startsWith("label, [role=checkbox]", T("win.node.agreeTitle"), win), 0.4, 0.1);
      await s.click(btn(T("node.ssh.startInstall")), 0.4);
      await s.cam(top, 0.45);
      await s.wait(0.35);
      const done = `!!(${btn(T("node.ssh.openNode"))})`;
      while (!(await s.evaluate(done))) {
        const seen = polls;
        for (let k = 0; k < 90 && polls === seen; k++) await s.skip(1 / 30);
        if (!(await s.evaluate(done))) await s.wait(0.28);
      }
      s.speed(4); // the wave of the last step covers the window for a second
      await s.wait(0.3);
      await s.move(seen(home, top, 900), 0.6);
      await s.wait(0.65);
    },
  },
};

// The takes of the README's loops (loops.mjs), filmed on the mocks of mocks.mjs like the takes of the videos. A loop is one
// story of 6-9 s: every filmed frame is a frame of the clip, so the pace is set here (wait, skip, speed), and so is the
// camera (cam). End on the payoff: the last 0.3 s dissolve into the first frame, and the pointer ends where it began on the
// screen (seen()), so the loop has no jump.
//
// The window of a clip shows 1128 × 645 px, a README cell about 0.38 of that: 13 px text is readable (10 px) at a camera
// width of about 570 CSS px, and still recognisable up to 700.
import { sub, t } from "./i18n.mjs";
import { NOW, person, world } from "./mocks.mjs";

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
const SUB = process.env.SUB_ORIGIN || "http://127.0.0.1:5294";
const aspect = 1128 / 645;
/** A page `w` CSS px wide: the admin keeps 15 px at the right for the scrollbar, the camera never shows them. */
const page = (w, h) => ({ viewport: { width: w + 15, height: h, dpr: 2, mobile: false }, pageWidth: w, aspect });

/** The point of the page that view `to` of the camera shows where view `from` shows p. */
const seen = (p, from, to) => ({ x: to.x + ((p.x - from.x) * to.w) / from.w, y: to.y + ((p.y - from.y) * to.w) / from.w });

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
    ...page(735, 860),
    still: true, // the figures would shuffle on every change, and here nearly every frame is one
    cursorFrom: { x: 615, y: 367 },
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
      const start = { x: 84, y: 56, w: 640 }; // the page without the menu and the bar
      await s.cam(start, 0);
      await s.wait(0.5);
      await s.cam(card, 0.9, 10);
      await s.click(now, 0.8);
      await s.wait(0.4);
      await s.move({ x: 480, y: 292 }, 0.8); // off the button and clear of the rows and of what opens under them
      await s.wait(1.6);
      // the page looks at the results 4 s after the press: cut to the moment they are there
      failed = true;
      const row = `[...document.querySelectorAll(".hl-cw")].find((e) => e.textContent.trim().startsWith("fi1"))`;
      await until(s, `(${row})?.querySelector(".hl-cd")`);
      await s.wait(0.6);
      const r = await s.rect(row);
      const view = { x: r.x - 5, y: r.y - 14, w: r.w + 10 };
      await s.cam(view, 0.8);
      await s.wait(0.3);
      await s.move(seen({ x: 615, y: 367 }, start, view), 0.9);
      await s.wait(1.9);
    },
  },

  // Overview: a new server by its name, over SSH: its key compared, checked, installed and connected
  addnode: {
    ...page(812, 511),
    cursorFrom: { x: 740, y: 300 },
    async run(s) {
      const home = { x: 740, y: 300 };
      const { table, state } = world("en");
      // the job moves two or three stages at a time: the page asks for it every 2.5 s, and the film cuts between its answers
      const phases = ["connecting", "transfer", "waiting_node", ""];
      let polls = -1;
      s.mock({
        ...table,
        "ProvisioningService/GetNodeProvision": () => {
          const phase = phases[Math.min(++polls, phases.length - 1)];
          if (!phase) state.sg1 = "online";
          return { job: { id: "job_sg1", nodeId: "nod_sg1", name: "sg1", sshHost: "sg1.example.com", sshPort: 22, state: phase ? "running" : "completed", phase, errorCode: "", createdUnix: NOW, updatedUnix: NOW } };
        },
      });
      const win = `document.querySelector("[role=dialog]:has(.an-m)")`;
      const btn = (text) => byText("button", text, win);
      const add = byText("main button", T("ov.btn.node"));
      const start = { x: 80, y: 60, w: 720 };
      // the panel of a step inside its edges: its title and what is under it, its lower part with the button; then the whole window
      const top = { x: 274, y: 104, w: 511 };
      const low = { ...top, y: 496 - top.w / aspect };
      const all = { x: 26, y: 62, w: 760 };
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
      await s.cam(all, 0.7);
      await s.wait(0.3);
      await s.move(seen(home, start, all), 0.6);
      await s.wait(0.8);
    },
  },

  // Users: a new person, carol; the one link that is hers, its QR code; the page that opens from it, Add a device
  link: {
    ...page(735, 500),
    cursorFrom: { x: 597, y: 250 },
    async run(s) {
      const w = world("en");
      w.state.carol = false;
      s.mock(w.table);
      const start = { x: 84, y: 60, w: 640 };
      const inDlg = (text) => startsWith("[role=dialog] button, [role=dialog] a", text);
      await s.open("/users", `document.querySelector("main h1")`);
      await s.cam(start, 0);
      await s.wait(0.4);
      await s.click(`[...document.querySelectorAll("main button")].find((b) => b.textContent.trim() === ${q(T("ov.btn.person"))} && b.getBoundingClientRect().top < 160)`, 0.7);
      await until(s, `document.querySelector("[role=dialog] input")`);
      await s.cam({ x: 17, y: 19, w: 700 }, 0.5);
      await s.wait(0.3);
      await s.type("carol", 10);
      await s.wait(0.35);
      await s.key("Enter");
      await until(s, inDlg(T("ul.act.link")));
      await s.cam({ x: 93, y: 162, w: 550 }, 0.6);
      await s.wait(0.5);
      await s.click(inDlg(T("ul.act.link")), 0.6);
      await until(s, inDlg(T("users.openPage")));
      await s.cam({ x: 25, y: 85, w: 684 }, 0.6);
      await s.wait(0.75);
      // the link opens a tab of its own, which is not filmed: the film goes there itself
      await s.evaluate(`document.addEventListener("click", (e) => e.target.closest("a[target=_blank]") && e.preventDefault(), true)`);
      await s.click(inDlg(T("users.openPage")), 0.6);
      await s.wait(0.2);
      // her page, in a window as narrow as a phone's page is wide
      const L = (k) => sub("en", k);
      s.page((d) => {
        const p = person("en", d, { name: "carol" });
        return { ...p, user: { ...p.user, used_bytes: 0, expires_unix: NOW + 30 * 86400, device_limit: 5 } };
      });
      await s.size(575, 520);
      await s.open("/sub.html?case=first&lang=en&as=ios", `document.querySelector("h1, main")`, SUB);
      s.address("sub.example.com");
      await s.cam({ x: 0, y: 52, w: 575 }, 0);
      s.place({ x: 470, y: 190 });
      await s.wait(0.8);
      await s.click(`[...document.querySelectorAll("button")].find((b) => b.getBoundingClientRect().width > 200 && b.textContent.trim() === ${q(L("awgAdd"))})`, 0.7);
      await until(s, `document.body.innerText.includes("With an app")`);
      const card = { x: 0, y: 130, w: 575 };
      await s.cam(card, 0.5);
      await s.wait(0.3);
      await s.move(seen({ x: 597, y: 250 }, start, card), 0.6);
      await s.wait(1.3);
    },
  },

  // A node's Profiles: TCP 443 of de1 holds two services; a Telegram proxy is put beside them under a name of its own
  shared443: {
    ...page(735, 880), // so tall that the toast of the end stays under the frame
    still: true,
    cursorFrom: { x: 660, y: 442 },
    async run(s) {
      const { table } = world("en");
      const services = [
        ["inb_vr", "prf_vr", "VLESS · Reality", "vless", "de1.example.com", 9120],
        ["inb_tt", "prf_tt", "TrustTunnel", "trusttunnel", "static.de1.example.com", 1980],
      ];
      const inbound = ([id, profileId, profileName, protocol, tlsServerName]) => ({ id, profileId, profileName, protocol, nodeId: "nod_de1", nodeName: "de1", port: 443, tlsServerName, state: "INBOUND_STATE_ACTIVE", lastError: "", certNotAfterUnix: "0", egress: "direct", portOverride: 0, tlsServerNameOverride: "", enabled: true });
      const profiles = [
        { id: "prf_vr", name: "VLESS · Reality", protocol: "vless", summary: "TCP 443 · REALITY", nodeCount: 4 },
        { id: "prf_tt", name: "TrustTunnel", protocol: "trusttunnel", summary: "TCP 443 · TLS", nodeCount: 1 },
        { id: "prf_tg", name: "Telegram", protocol: "mtproto", summary: "TCP 443 · Fake TLS", nodeCount: 0 },
      ].map((p) => ({ userCount: 3, version: 2, warnings: [], formats: [], ...p }));
      const beside = { code: "tcp_port_shared", params: { node: "de1", port: "443", profiles: "VLESS · Reality, TrustTunnel, Telegram", default: "VLESS · Reality" } };
      s.mock({
        ...table,
        "ProfileService/ListProfiles": { profiles },
        "NodeService/GetNode": (b) => {
          const n = table["NodeService/GetNode"](b);
          return {
            ...n, node: { ...n.node, address: "de1.example.com" }, inbounds: services.map(inbound), sharedPortsUnix: NOW - 40,
            sharedPorts: [{ port: 443, defaultInboundId: "inb_vr", accepted: 11240, routes: services.map((x) => ({ inboundId: x[0], delivered: x[5] })), defaultNoSni: 96, defaultUnknownName: 31, defaultNotTls: 13, defaultBadHello: 0, defaultHelloTooLarge: 0, defaultRouteDown: 0, diverted: 0, timeouts: 4, evicted: 0, refused: 0, noRoute: 0, unknownNames: [], bindError: "" }],
          };
        },
        "ProfileService/CreateInbound": (b) => {
          const name = b.tlsServerNameOverride;
          if (!name) return { $error: "already_exists", message: "sni_taken: port=443&node=de1&profile=VLESS · Reality&name=de1.example.com&free=8443&share=1&suggest=tg.de1.example.com" };
          const row = ["inb_tg", "prf_tg", "Telegram", "mtproto", name, 0];
          if (!b.validateOnly) services.push(row);
          return { inbound: inbound(row), warnings: [beside], freePort: 0 };
        },
      });
      const start = { x: 84, y: 318, w: 640 }; // the shared port's card under the tab's title
      const put = startsWith("[role=dialog] button", "Put beside on 443");
      await s.open("/nodes/nod_de1?tab=profiles", byText("main button", T("node.profiles.add")));
      await s.cam(start, 0);
      await s.wait(0.5);
      await s.click(byText("main button", T("node.profiles.add")), 0.7);
      await until(s, startsWith("[role=dialog] button", T("node.profiles.setUp")));
      await s.cam({ x: 62, y: 22, w: 600 }, 0.6);
      await s.wait(0.5);
      await s.click(startsWith("[role=dialog] button", T("node.profiles.setUp")), 0.5);
      await until(s, put);
      await s.wait(0.2);
      const p = await s.rect(put);
      await s.cam({ x: 104, y: p.y + p.h + 22 - 528 / aspect, w: 528 }, 0.6);
      await s.move({ x: p.x + 330, y: p.y + 16 }, 0.6);
      await s.wait(0.7);
      await s.click(put, 0.6);
      const add = `[...document.querySelectorAll("[role=dialog] button[type=submit]")].at(-1)`;
      await s.wait(0.8); // who shares the port now
      const b = await s.rect(add);
      await s.cam({ x: 104, y: b.y + b.h + 14 - 528 / aspect, w: 528 }, 0.6);
      await s.wait(0.9); // the DNS record of the name
      await s.click(add, 0.6);
      await until(s, `!document.querySelector("[role=dialog] button[type=submit]")`);
      await s.cam(start, 0.7);
      await s.wait(0.3);
      await s.move({ x: 660, y: 442 }, 0.6);
      await s.wait(1.6);
    },
  },

  // Updates, Node agents: fi1 goes first and does not pass its checks; it is back on its version, the rollout waits, the others were not touched
  updates: {
    ...page(735, 900),
    still: true,
    cursorFrom: { x: 345, y: 352 },
    async run(s) {
      const { table } = world("en");
      s.mock(table);
      await s.open("/", `document.querySelector("main h1")`);
      const kit = async (state) => JSON.parse(JSON.stringify(await s.data("screens/dev-kit-updates.tsx", `m.build(m.parse(${q(state)})).data`)).replaceAll("v0.1.71", "v0.2.4").replaceAll("v0.1.70", "v0.2.3"));
      const [fresh, sent, gate, back] = [await kit("ag.new"), await kit("ag.roll0"), await kit("ag.roll1"), await kit("ag.fail")];
      // nobody has the release yet: the three others look like fi1 does before its turn
      const old = { ...fresh.nodes[1], scheduledUnix: 0 };
      const online = { de1: 3, nl1: 1, msk1: 1 };
      const wait = Object.keys(online).map((n) => ({ ...old, nodeId: `nod_${n}`, name: n, address: `${n}.example.com`, onlineUsers: online[n] }));
      const step = gate.rollout.steps[0];
      const later = wait.map((n) => ({ ...step, nodeId: n.nodeId, nodeName: n.name, stage: 1, state: 1, startedUnix: 0, finishedUnix: 0 }));
      const fleet = (d) => ({ ...d, nodes: [wait[0], { ...d.nodes[1], scheduledUnix: 0 }, wait[1], wait[2]], rollout: d === fresh ? null : { ...d.rollout, steps: [...d.rollout.steps, ...later] } });
      const checking = fleet(gate);
      checking.nodes[1].version = "v0.2.4"; // it runs the release while it is checked
      let now = fleet(fresh);
      s.mock({ "UpdateService/GetUpdates": () => now, "UpdateService/StartRollout": () => ((now = fleet(sent)), { rollout: now.rollout }) });
      /** The next answer of the panel, cut to: the page asks for it every few seconds. */
      const next = async (data, words) => ((now = data), await until(s, `document.querySelector("main").innerText.includes(${q(words)})`));
      const start = { x: 84, y: 240, w: 640 };
      const end = { x: 84, y: 376, w: 640 };
      await s.open("/updates?tab=agents", startsWith("main button", "Update"));
      await s.cam(start, 0);
      await s.wait(0.6);
      await s.click(startsWith("main button", "Update"), 0.7);
      await s.cam({ x: 28, y: 292, w: 680 }, 0.5);
      await s.wait(0.9);
      await s.click(`[...document.querySelectorAll("[role=dialog] button")].at(-1)`, 0.6);
      await s.cam({ x: 84, y: 288, w: 640 }, 0.5);
      await s.move({ x: 560, y: 520 }, 0.7);
      await s.wait(0.6);
      await next(checking, "Checking fi1");
      await s.wait(1.3);
      await next(fleet(back), "The update is paused");
      await s.wait(0.35);
      await s.cam(end, 0.6);
      await s.move(seen({ x: 345, y: 352 }, start, end), 0.8);
      await s.wait(1.8);
    },
  },


  // The assistant: a question, what it looked at, the answer with a change it prepared; the change happens on Apply
  assistant: {
    ...page(735, 560),
    cursorFrom: { x: 600, y: 407 },
    async run(s) {
      const { table } = world("en");
      const plan = {
        planId: "pln_1", tool: "user_update", summary: "Change the user bob", danger: [], needsApproval: false, inboxOnly: false, expiresUnix: NOW + 600, state: "PLAN_STATE_PROPOSED", result: "", error: "", outcomeCode: "",
        facts: [{ key: "user", value: "bob", untrusted: true }, { key: "device_limit", value: "3 -> 4", code: "change", params: { from: "3", to: "4" } }],
      };
      const choice = { provider: "ASSISTANT_PROVIDER_ANTHROPIC", model: "claude-opus-5-5", inputUsdPerMtok: 4, outputUsdPerMtok: 20 };
      const people = table["UserService/ListUsers"]();
      people.users.find((u) => u.name === "bob").devicesUsed = 3; // the list beside the window says what the answer says
      s.mock({
        ...table,
        "UserService/ListUsers": people,
        "AssistantService/GetAssistantAccess": { available: true, ...choice, effort: "ASSISTANT_EFFORT_NORMAL", choices: [choice] },
        "AssistantService/ApplyPlan": () => ({ plan: { ...plan, state: "PLAN_STATE_APPLIED", outcomeCode: "user_updated" } }),
      });
      const answer = "bob has reached his device limit: **3 of 3**. That is why the panel refuses his new phone.\n\nI can raise the limit to 4.";
      const tool = { id: "t1", tool: "user_diagnose", argsJson: '{"user":"bob"}' };
      const events = [[60, { started: { conversationId: "cnv_1" } }], [250, { toolStarted: tool }], [1150, { toolFinished: { ...tool, done: true, ok: true, count: 1 } }]];
      let at = 1300;
      for (const w of answer.match(/\S+\s*/g)) events.push([(at += 45), { textDelta: w }]);
      events.push([(at += 250), { plan }], [(at += 60), { done: { end: "end" } }]);
      // the window stands open at the corner of the page: its box to type in, then the conversation above it
      const start = { x: 235, y: 250, w: 500 };
      const talk = { x: 235, y: 77, w: 500 };
      await s.open("/users", `document.querySelector("main h1")`);
      await s.clickUnseen(`document.querySelector(".cat-fab")`);
      await s.skip(2);
      await s.stream("AssistantService/Chat", events);
      await s.cam(start, 0);
      await s.wait(0.5);
      await s.type("Why can't bob connect his new phone?", 22);
      await s.wait(0.25);
      await s.key("Enter");
      await s.cam(talk, 0.6);
      const apply = byText("button", T("ai.plan.apply"));
      for (let i = 0; i < 200 && !(await s.evaluate(`!!(${apply})`)); i++) await s.wait(1 / 30);
      await s.wait(0.9);
      await s.click(apply, 0.7);
      await s.wait(0.35);
      await s.move(seen({ x: 600, y: 407 }, start, talk), 0.7);
      await s.wait(1.6);
    },
  },
};

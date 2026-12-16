import { describe, expect, it } from "vitest";
import { en } from "@/i18n/en";
import { fill, pickForm, type T } from "@/i18n";
import { makeFmt } from "@/lib/format";
import type { Head, Latency, Matrix, Speed, SpeedRun } from "@/lib/nodecheck";
import { answerOf, cellOf, firstSection, lossTile, mainPort, portTile, scaleOf, speedTile, strip, tilesOf, udpLosses, verdictOf, type Ctx } from "./model";

const t = Object.assign((k: keyof typeof en, v?: Record<string, string | number>) => fill(en[k], v), {
  n: (k: keyof typeof en, n: number, v?: Record<string, string | number>) => fill(pickForm(en[k], n, "en"), { n, ...v }),
}) as unknown as T;
const fmt = makeFmt("en", t);
const NOW = 1_800_000_000;
const ctx = (o: Partial<Ctx> = {}): Ctx => ({ t, fmt, nowS: NOW, family: 4, country: "RU", declared: "DE", name: "de1", agentVersion: "0.1.71", linked: true, ...o });

const head = (state: string, o: Partial<Head> = {}): Head => ({ check: "tspu_reach", family: 4, state, error: "", startedUnix: 0, finishedUnix: state === "never_run" ? 0 : NOW - 7200, durationMs: 0, trigger: "", agentCap: "", retryAfterS: 0, progressDone: 0, progressTotal: 0, ...o });
const sum = (port: number, open: number, answered: number, verdict: string, extra = {}) => ({ port, proto: "tcp", role: "reality", open, answered, total: 30, pct: Math.round((open / answered) * 100), dpiCut: answered - open, refused: 0, timeout: 0, verdict, confidence: "eyeball", note: "", ...extra });
const matrix = (summary: Matrix["summary"], h: Head = head("done")): Matrix => ({ nodeId: "nod_de1", nodeName: "de1", head: h, updatedUnix: NOW, summary, sites: [], sources: [] });
const group = (id: string, o = {}) => ({ id, points: 10, noPoints: false, rttMinMs: 20, rttAvgMs: 40, rttMaxMs: 90, lossPct: 0, lossyPoints: 0, items: [], ...o });
const run = (o: Partial<SpeedRun> = {}): SpeedRun => ({ atUnix: NOW - 5 * 86400, state: "done", error: "", trigger: "schedule", targetName: "msk1", downMbitS: 412.4, upMbitS: 380.1, pingMs: 38, jitterMs: 2.4, volumeMb: 904, durationMs: 142_000, ...o });
const speed = (state: string, o: Partial<Speed> = {}, h: Partial<Head> = {}): Speed => ({ nodeId: "nod_de1", nodeName: "de1", head: head(state, { check: "node_speed", family: 0, ...h }), target: "ok", targetName: "msk1", history: [], ...o });
const latency = (groups: Latency["groups"], h: Head = head("done")): Latency => ({ nodeId: "nod_de1", nodeName: "de1", head: h, windowHours: 24, groups });

describe("the verdict of a port", () => {
  it("names the four verdicts the panel gives, an unknown one reads as too little data", () => {
    expect(verdictOf("ok").word).toBe("ck.port.pill.ok");
    expect(verdictOf("partial").kind).toBe("warn");
    expect(verdictOf("bad").dot).toBe("crit");
    expect(verdictOf("nonsense").word).toBe("ck.port.pill.unknown");
  });

  it("takes 443/tcp as the main port, else the lowest TCP one", () => {
    expect(mainPort([sum(8443, 1, 2, "bad"), sum(443, 2, 2, "ok")])?.port).toBe(443);
    expect(mainPort([sum(9443, 1, 2, "bad"), sum(8443, 2, 2, "ok")])?.port).toBe(8443);
    expect(mainPort([])).toBeUndefined();
  });
});

describe("the strip of sites", () => {
  it("draws every state the panel names and leaves out the ones that were not asked", () => {
    expect(["open", "open_no_handshake", "dpi_cut", "refused", "timeout", "unreach", "probe_unusable", "error"].map(cellOf)).toEqual(["", "unc", "dpi", "ref", "to", "to", "pu", "pu"]);
    expect(cellOf("unsupported")).toBeNull();
    expect(cellOf("not_tested")).toBeNull();
    const v = (state: string) => ({ city: "", region: "", asn: 0, org: "", kind: "home", source: "globalping", controlOk: true, atUnix: 0, ports: [{ port: 443, proto: "tcp", state, rttMs: 0, detail: "" }] });
    expect(strip([v("open"), v("not_tested"), v("dpi_cut")], { port: 443, proto: "tcp" }).map((x) => x.cell)).toEqual(["", "dpi"]);
  });
});

describe("the tiles", () => {
  it("says 'not run' for a check the panel does not answer yet (null) and for one that never ran", () => {
    const tiles = tilesOf(ctx(), { ip: null, sites: null, matrix: matrix([], head("never_run")), latency: latency([], head("never_run")) });
    expect(tiles.map((x) => x.word)).toEqual(Array(5).fill("Not run"));
    expect(tiles.every((x) => x.dot === "off")).toBe(true);
  });

  it("reads the port by its verdict", () => {
    const tile = (s: ReturnType<typeof sum>) => portTile(ctx(), matrix([s]));
    expect(tile(sum(443, 26, 28, "ok"))).toMatchObject({ word: "Yes", dot: "ok", sub: "26 of 28 networks" });
    expect(tile(sum(443, 19, 28, "partial"))).toMatchObject({ word: "Partly", dot: "warn" });
    expect(tile(sum(443, 5, 28, "bad"))).toMatchObject({ word: "No", dot: "crit" });
  });

  it("turns an old result amber and says how old", () => {
    const tile = portTile(ctx(), matrix([sum(443, 26, 28, "ok")], head("stale", { finishedUnix: NOW - 3 * 86400 })));
    expect(tile.dot).toBe("warn");
    expect(tile.sub).toContain("out of date");
  });

  it("is 'no IPv6' for the IPv6 read of a node that has none, whatever the panel's head says", () => {
    expect(portTile(ctx({ family: 6, noIpv6: true }), matrix([], head("never_run"))).word).toBe("No IPv6");
    expect(portTile(ctx({ family: 4, noIpv6: true }), matrix([], head("never_run"))).word).toBe("Not run");
  });

  it("leaves the speed not run when the panel has no read of it (null) or the node never measured", () => {
    expect(speedTile(ctx(), null)).toMatchObject({ id: "speed", word: "Not run", dot: "off" });
    expect(speedTile(ctx(), speed("never_run"))).toMatchObject({ word: "Not run", dot: "off" });
  });

  it("reads the speed by the newest good run: the rate, and where to by name", () => {
    expect(speedTile(ctx(), speed("done", { last: run() }))).toMatchObject({ word: "412 Mbit/s", sub: "to msk1", dot: "ok" });
    expect(speedTile(ctx({ family: 6 }), speed("done", { last: run() })).word).toBe("412 Mbit/s");
    expect(speedTile(ctx(), speed("done", { last: run({ downMbitS: 8.46 }) })).word).toBe("8.5 Mbit/s");
  });

  it("turns an old speed amber, a failed run red, and says why there is no point", () => {
    expect(speedTile(ctx(), speed("stale", { last: run() }, { finishedUnix: NOW - 11 * 86400 }))).toMatchObject({ dot: "warn" });
    expect(speedTile(ctx(), speed("error", { last: run() }, { error: "timeout" }))).toMatchObject({ word: "Error", dot: "crit" });
    expect(speedTile(ctx(), speed("no_target", { target: "no_target", targetName: "" }))).toMatchObject({ word: "No point", sub: "no node in Russia", dot: "off" });
    expect(speedTile(ctx(), speed("never_run", { target: "target_offline" }))).toMatchObject({ word: "Point offline", dot: "warn" });
    expect(speedTile(ctx(), speed("done", { last: run(), target: "target_offline" }))).toMatchObject({ word: "412 Mbit/s", sub: "the measuring point is not available now", subTone: "warn" });
    expect(speedTile(ctx(), speed("running")).dot).toBe("run");
    expect(speedTile(ctx(), speed("queued")).dot).toBe("sky");
  });

  it("puts a good speed in the line of the answer, and leaves a stale or failed one out of it", () => {
    const tiles = (s: Speed) => tilesOf(ctx(), { speed: s });
    expect(answerOf(ctx(), { speed: speed("done", { last: run() }) }, tiles(speed("done", { last: run() }))).ok).toContain("Speed 412 Mbit/s to msk1");
    expect(answerOf(ctx(), { speed: speed("stale", { last: run() }) }, tiles(speed("stale", { last: run() }))).ok).not.toContain("Speed");
  });

  it("reads the losses: none, some, a lot", () => {
    expect(lossTile(ctx(), latency([group("ru")])).word).toBe("None");
    expect(lossTile(ctx(), latency([group("ru", { lossPct: 3, lossyPoints: 2 })])).word).toBe("Some");
    expect(lossTile(ctx(), latency([group("ru", { lossPct: 14, lossyPoints: 4 })])).dot).toBe("crit");
    expect(lossTile(ctx(), latency([group("ru", { points: 0, noPoints: true })])).word).toBe("No data");
  });

  it("asks 'does it reach the fleet' of a node in the country", () => {
    const m = { ...matrix([]), outbound: { head: head("done"), referenceBlocked: "ok", referenceOpen: "ok", targets: [{ nodeName: "nl1", port: 8443, proto: "tcp", verdict: "blocked", dpiHop: 6, rttMs: 0, note: "" }] } };
    const tile = portTile(ctx(), m);
    expect(tile.label).toBe("Does it reach the fleet's nodes");
    expect(tile).toMatchObject({ dot: "crit" });
  });
});

describe("the answer in words", () => {
  const ok: Parameters<typeof tilesOf>[1] = { matrix: matrix([sum(443, 27, 28, "ok")]), latency: latency([group("ru")]) };

  it("counts the remarks: none, one, two, more", () => {
    const c = ctx();
    expect(answerOf(c, ok, tilesOf(c, ok)).title).toBe("Works, no remarks");
    const part = { ...ok, matrix: matrix([sum(443, 19, 28, "partial")]) };
    expect(answerOf(c, part, tilesOf(c, part))).toMatchObject({ title: "Works, one remark", items: [{ section: "port", tone: "bad" }] });
    const two = { ...part, latency: latency([group("ru", { lossPct: 2, lossyPoints: 3, worst: { name: "Operator C", country: "RU", kind: "ownprobe-mobile", metric: "icmp_rtt", rttMs: 100, lossPct: 8, samples: 60 } })]) };
    expect(answerOf(c, two, tilesOf(c, two))).toMatchObject({ title: "Works, two remarks" });
  });

  it("puts the country in the remarks when the databases name another one than the node is declared in", () => {
    const c = ctx({ declared: "DE" });
    const ip = { nodeId: "n", nodeName: "de1", declaredCountry: "DE", v4V6Split: 0, changes: [], results: [{ head: head("done", { check: "ip_region" }), egressIsNodeAddress: true, geoDb: { consensus: "NL", votes: 4, answered: 5, total: 6, dissent: {}, matchDeclared: "mismatch", sources: [] }, flags: [] }] } as never;
    const reads = { ...ok, ip };
    const a = answerOf(c, reads, tilesOf(c, reads));
    expect(a.items[0]).toMatchObject({ id: "country", section: "country" });
    expect(a.items[0]!.title).toContain("Netherlands");
    expect(a.items[0]!.sub).toBe("4 of 5 databases agree");
  });

  it("says the checks have not run, and that the node is offline", () => {
    const never = { ip: null, sites: null, matrix: matrix([], head("never_run")), latency: latency([], head("never_run")) };
    expect(answerOf(ctx(), never, tilesOf(ctx(), never)).title).toBe("The checks have not run yet");
    expect(answerOf(ctx({ linked: false }), never, tilesOf(ctx({ linked: false }), never)).title).toBe("The node is offline");
  });

  it("opens on the first tile with something wrong", () => {
    const c = ctx();
    const reads = { matrix: matrix([sum(443, 5, 28, "bad")]), latency: latency([group("ru")]) };
    expect(firstSection(tilesOf(c, reads))).toBe("port");
    expect(firstSection(tilesOf(c, ok))).toBe("port");
  });
});

describe("the latency rows", () => {
  it("widens the scale past 160 ms in steps of 40", () => {
    expect(scaleOf([group("ru")]).max).toBe(160);
    expect(scaleOf([group("ru", { rttMaxMs: 250 })])).toEqual({ max: 280, ticks: [0, 70, 140, 210, 280] });
  });

  it("finds the datagram loss that fleet nodes measure", () => {
    const l = latency([group("ru", { items: [{ name: "msk1", country: "RU", kind: "fleet-node", metric: "udp_loss", rttMs: 0, lossPct: 0.4, samples: 150 }] })]);
    expect(udpLosses(l)).toEqual([{ name: "msk1", loss: 0.4 }]);
    expect(udpLosses(null)).toEqual([]);
  });
});

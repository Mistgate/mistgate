import { Code, ConnectError } from "@connectrpc/connect";
import { readdirSync, readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { fill, type T } from "@/i18n";
import { en, type MessageKey } from "@/i18n/en";
import { ru } from "@/i18n/ru";
import { callErrorText, panelHeld, refusals } from "./updates";

// The texts come from the server's own source, never from a copy here: a refusal added or reworded there fails this file until it has words.
const panel = `${process.cwd()}/../internal/panel`; // vitest runs in web/
const source = (dir: string) =>
  readdirSync(`${panel}/${dir}`)
    .filter((f) => f.endsWith(".go") && !f.endsWith("_test.go"))
    .map((f) => readFileSync(`${panel}/${dir}/${f}`, "utf8"))
    .join("\n");
const go = source("update");
/** Every Go string the pattern's first group catches. */
const strings = (re: RegExp, text = go) => [...text.matchAll(re)].map((m) => JSON.parse(m[1]!) as string);
const quoted = `("(?:[^"\\\\]|\\\\.)*")`;

const t = Object.assign((k: MessageKey, vars?: Record<string, string | number>) => fill(en[k], vars), {
  n: (k: MessageKey) => en[k],
}) as unknown as T;
const say = (msg: string, code: Code) => callErrorText(new ConnectError(msg, code), t);

/** Refusals nobody reads on a screen. Before adding one here, check that no window can bring it up. */
const offScreen = new Set([
  // the scheduler's own start: it tries again at the next pass and shows nobody the answer
  "scheduled bundle is no longer available",
  "scheduled update changed or was cancelled",
  // a node's agent reads this one while it downloads its package
  "bundle changed, retry",
  // the admin sends these from its own lists and settings, never from what a person typed
  "node_id is required",
  "timezone offset is invalid",
  "timezone offset must be between UTC-12:00 and UTC+14:00 in 15-minute steps",
  "date and time are invalid",
  "batch_size must be 0 to 10",
  "batch_size must be 1 to 5",
  "node_ids must contain unique non-empty ids",
  "this combination of mode and reboot is not available",
  "channel must be stable, testing or dev",
  "only github is currently supported as an optional download source",
  "download timeout must be between 5 minutes and 2 hours",
]);

/** Refusals a window can bring up that are still in English: each waits for its words. Nothing new belongs here. */
const noWordsYet = new Set([
  // the window of an OS update of all nodes sends every node that fits, and there can be more than 20
  "node_ids must contain 1 to 20 nodes",
]);

describe("the refusals of internal/panel/update", () => {
  // precondition("text") and precondition("text" + code): the second is asked with a code nobody knows
  const calls = go.match(/(?<!func )\bprecondition\(/g)!.length;
  const plain = strings(new RegExp(`\\bprecondition\\(${quoted}\\)`, "g"));
  const withCode = strings(new RegExp(`\\bprecondition\\(${quoted} \\+ `, "g"));
  const args = go.match(/connect\.NewError\(\s*connect\.CodeInvalidArgument,/g)!.length;
  const invalid = strings(new RegExp(`connect\\.CodeInvalidArgument,\\s*(?:errors\\.New|fmt\\.Errorf)\\(${quoted}`, "g"));
  const direct = strings(new RegExp(`connect\\.CodeFailedPrecondition,\\s*(?:errors\\.New|fmt\\.Errorf)\\(${quoted}`, "g")); // without precondition()
  // the one refusal that passes an error on: the date and time of a schedule as they were sent
  const parse = /func parseScheduleLocalTime\([\s\S]*?\n}/.exec(go)![0];
  const dates = strings(new RegExp(`errors\\.New\\(${quoted}\\)`, "g"), parse);

  it("are all found in the source", () => {
    expect(plain.length).toBeGreaterThan(30);
    expect(plain.length + withCode.length, "a precondition() this file cannot read").toBe(calls);
    expect(dates.length).toBe(2);
    expect(invalid.length + 1, "an invalid argument this file cannot read").toBe(args);
  });

  it("have words, or are named as never reaching a screen", () => {
    const bare = (msgs: string[], code: Code) => msgs.filter((m) => !offScreen.has(m) && !noWordsYet.has(m) && say(m, code) === m);
    expect(bare([...plain, ...direct, ...withCode.map((m) => `${m}some_code`)], Code.FailedPrecondition)).toEqual([]);
    expect(bare([...invalid, ...dates], Code.InvalidArgument)).toEqual([]);
  });

  it("have words for every reason an OS update is blocked", () => {
    const reasons = strings(new RegExp(`\\bblock[A-Z]\\w*\\s*= ${quoted}`, "g"));
    expect(reasons.length).toBeGreaterThan(10);
    // as it is shown: the dictionary and the list of codes in errors.ts both have to know it
    for (const r of reasons) {
      expect(en, r).toHaveProperty([`os.block.${r}`]);
      expect(say(`os_blocked: reason=${r}`, Code.FailedPrecondition)).toBe(fill(en["err.os_blocked"], { reason: en[`os.block.${r}` as MessageKey] }));
    }
  });

  it("say that another panel release is the latest now, in the server's own text", () => {
    const [changed] = strings(new RegExp(`\\bErrPanelChanged\\s*= errors\\.New\\(${quoted}\\)`, "g"));
    expect(say(changed!, Code.FailedPrecondition)).toBe(en["up.e.panelChanged"]);
  });

  it("leave no words behind for a text the server no longer sends", () => {
    const all = go + source("fleet");
    const gone = (msgs: Iterable<string>) => [...msgs].filter((m) => !all.includes(JSON.stringify(m)));
    expect(gone(Object.keys(refusals))).toEqual([]);
    expect(gone(offScreen)).toEqual([]);
    expect(gone(noWordsYet)).toEqual([]);
  });

  it("that stop a panel update are the ones a restore calls busy", () => {
    const begin = /func \(s \*Service\) beginPanelUpdate\([\s\S]*?\n}/.exec(go)![0];
    expect([...panelHeld].sort()).toEqual(strings(new RegExp(`\\bprecondition\\(${quoted}\\)`, "g"), begin).sort());
  });
});

describe("the words of a refusal", () => {
  it.each([
    ["the schedule timezone changed; review the date and time", Code.FailedPrecondition, "up.e.zoneChanged", "Часовой пояс расписаний изменился. Проверь дату и время."],
    ["scheduled time must be at least one minute in the future", Code.InvalidArgument, "up.e.tooSoon", "Это время уже прошло или вот-вот наступит. Выбери время позже."],
    ["scheduled time cannot be more than one year in the future", Code.InvalidArgument, "up.e.tooFar", "Запланировать можно не дальше чем на год вперёд."],
    ["the signed bundle expires at 2027-01-20 12:00 UTC+03:00, before the scheduled time", Code.InvalidArgument, "up.e.signatureEnds", "К этому времени подпись пакета истечёт. Выбери дату раньше."],
  ] as const)("a schedule: %s", (msg, code, key, russian) => {
    expect(say(msg, code)).toBe(en[key]);
    expect(ru[key]).toBe(russian);
  });

  it.each([
    ["a GitHub node bundle is being installed", "os.block.panel_busy"],
    ["the GitHub node bundle is being installed", "os.block.panel_busy"],
    ["a panel update is already being installed", "os.block.panel_busy"],
    ["a panel update is being installed", "os.block.panel_busy"],
    ["finish or cancel the active node rollout before updating the panel", "up.e.active"],
    ["rollout is not running", "up.e.notActive"],
    ["the active rollout is paused; resume or cancel it before adding a node", "up.schedule.rolloutPaused"],
    ["the active rollout uses a different release; finish it before updating this node", "up.schedule.otherRelease"],
    ["this node is already included in the active rollout", "up.schedule.alreadyQueued"],
    ["the failed step was already retried; resume with skip_failed or cancel", "osf.stop.retried"],
  ] as const)("a rollout: %s", (msg, key) => {
    expect(say(msg, Code.FailedPrecondition)).toBe(en[key]);
  });
});

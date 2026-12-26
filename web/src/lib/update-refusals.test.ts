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
    const bare = (msgs: string[], code: Code) => msgs.filter((m) => !offScreen.has(m) && say(m, code) === m);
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

  it("have words for every error of installing a panel release", () => {
    const errs = readFileSync(`${panel}/update/panel_update.go`, "utf8");
    const texts = new Map([...errs.matchAll(new RegExp(`^\\t(Err\\w+)\\s*= errors\\.New\\(${quoted}\\)`, "gm"))].map((m) => [m[1]!, JSON.parse(m[2]!) as string]));
    const install = /func \(r rpc\) InstallPanelUpdate\([\s\S]*?\n}/.exec(go)![0];
    const passed = [...install.matchAll(/errors\.Is\(err, (Err\w+)\)/g)].map((m) => m[1]!);
    expect(passed.length).toBeGreaterThan(8);
    expect([...texts.keys()].sort(), "an error the call does not pass on as a refusal").toEqual([...passed].sort());
    expect(passed.filter((name) => say(texts.get(name)!, Code.FailedPrecondition) === texts.get(name))).toEqual([]);
  });

  it("leave no words behind for a text the server no longer sends", () => {
    const all = go + source("fleet");
    const gone = (msgs: Iterable<string>) => [...msgs].filter((m) => !all.includes(JSON.stringify(m)));
    expect(gone(Object.keys(refusals))).toEqual([]);
    expect(gone(offScreen)).toEqual([]);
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
    ["node_ids must contain 1 to 20 nodes", Code.InvalidArgument, "up.e.tooManyNodes", "За один раз можно обновить не больше 20 нод."],
    ["no panel release is published on the selected channel", Code.FailedPrecondition, "up.e.noPanelRelease", "На выбранном канале релизов пока нет."],
    ["the panel is already up to date", Code.FailedPrecondition, "up.e.panelCurrent", "Обновлять нечего: стоит актуальная версия."],
    [
      "the selected release has no panel manifest signed with this panel's release key",
      Code.FailedPrecondition,
      "up.e.panelUnsigned",
      "Релиз не подписан ключом этой панели: установить его нельзя.",
    ],
    [
      `the selected release has no panel manifest signed with this panel's release key: it names version "v0.3.0"`,
      Code.FailedPrecondition,
      "up.e.panelUnsigned",
      "Релиз не подписан ключом этой панели: установить его нельзя.",
    ],
    [
      "the signed panel manifest of the selected release has expired",
      Code.FailedPrecondition,
      "up.e.panelExpired",
      "Подпись релиза истекла: установить его можно будет после новой подписи.",
    ],
    ["the selected signed panel release is not the one that was confirmed", Code.FailedPrecondition, "up.e.panelChanged", "Последним стал другой релиз панели. Проверь GitHub ещё раз и посмотри его."],
    ["panel self-update requires a supported systemd update path", Code.FailedPrecondition, "up.panel.unsupported", "Для автообновления панели нужна поддерживаемая установка systemd."],
    ["the selected release has no binary for this architecture", Code.FailedPrecondition, "up.panel.noAsset", "В релизе нет бинарника для архитектуры этого сервера."],
    ["this panel build has no release key to verify panel releases", Code.FailedPrecondition, "up.panel.noKeyUpdate", "В этой сборке нет ключа релиза, поэтому она не может проверять релизы панели"],
  ] as const)("a panel release or a set of nodes: %s", (msg, code, key, russian) => {
    expect(say(msg, code)).toBe(en[key]);
    expect(ru[key]).toBe(russian);
  });

  it.each([
    ["up.e.tooManyNodes", "You can update up to 20 nodes at a time."],
    ["up.e.noPanelRelease", "There are no releases on the selected channel yet."],
    ["up.e.panelCurrent", "There is nothing to update: the panel is up to date."],
    ["up.e.panelUnsigned", "The release is not signed with this panel’s release key: it cannot be installed."],
    ["up.e.panelExpired", "The release’s signature has expired: it cannot be installed until it is signed again."],
  ] as const)("the owner approved in English: %s", (key, english) => {
    expect(en[key]).toBe(english);
  });

  it("keeps the paths the server names when its helper cannot update this panel", () => {
    const msg = "panel self-update requires a supported systemd update path: mistgate-panel-update.service updates only /usr/local/bin/mistgate";
    expect(say(msg, Code.FailedPrecondition)).toBe(msg);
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

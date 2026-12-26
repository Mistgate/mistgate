import { Code, ConnectError } from "@connectrpc/connect";
import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { BundleStatus, NodeUpdateState, RolloutStatus, StepState } from "@/gen/mistgate/admin/v1/update_pb";
import { fill, pickForm, type T } from "@/i18n";
import { en } from "@/i18n/en";
import { ru } from "@/i18n/ru";
import {
  callErrorText,
  canRollbackNode,
  canUpdateNode,
  canaryOf,
  defaultBatch,
  fastPollMs,
  heroOf,
  isFailurePause,
  isCancelWait,
  lastUpdateView,
  manualCommands,
  nodeStateKind,
  pausedStep,
  pauseText,
  progressOf,
  reasonText,
  rescanText,
  skippedProfilesNote,
  slowPollMs,
  stagesOf,
  stepErrorText,
  updateDateTimeAtOffset,
  updateDateTimeInputAtOffset,
  updateTimezoneName,
  updatesPollMs,
  vantageNote,
  type NodeUpdate,
  type Rollout,
  type Step,
  type Updates,
} from "./updates";

const t = Object.assign((key: keyof typeof en, vars?: Record<string, string | number>) => fill(en[key], vars), {
  n: (key: keyof typeof en, n: number, vars?: Record<string, string | number>) => fill(pickForm(en[key], n, "en"), { n, ...vars }),
}) as T;

const node = (over: Partial<NodeUpdate> = {}): NodeUpdate => ({
  nodeId: "nod_1",
  name: "de1",
  version: "0.1.0-aaa",
  built: 100,
  supportsUpdate: true,
  crashGuard: true,
  state: NodeUpdateState.UP_TO_DATE,
  scheduledUnix: 0,
  scheduledVersion: "",
  scheduledBuilt: 0,
  scheduledTimezoneOffsetMinutes: 0,
  scheduledMissed: false,
  inbounds: 1,
  onlineUsers: 0,
  address: "de1.example.com",
  arch: "amd64",
  addressHidden: false,
  ...over,
});
const step = (over: Partial<Step> = {}): Step => ({
  nodeId: "nod_1",
  nodeName: "de1",
  stage: 0,
  state: StepState.PENDING,
  fromVersion: "",
  fromBuilt: 0,
  startedUnix: 0,
  finishedUnix: 0,
  errorKey: "",
  params: {},
  downloadPhase: "",
  downloadedBytes: 0,
  totalBytes: 0,
  bytesPerSecond: 0,
  downloadSource: "",
  ...over,
});
const rollout = (over: Partial<Rollout> = {}): Rollout => ({
  id: "rol_1",
  status: RolloutStatus.RUNNING,
  toVersion: "0.2.0-bbb",
  toBuilt: 200,
  batchSize: 1,
  createdUnix: 10,
  finishedUnix: 0,
  pauseKey: "",
  pauseParams: {},
  steps: [],
  ...over,
});
const bundle = (status: BundleStatus, over: Partial<NonNullable<Updates["bundle"]>> = {}): NonNullable<Updates["bundle"]> => ({
  status,
  version: "0.2.0-bbb",
  built: 200,
  expiresUnix: 0,
  files: [],
  errorKey: "",
  params: {},
  scannedUnix: 0,
  downloadBase: "",
  ...over,
});
const updates = (over: Partial<Updates> = {}): Updates => ({
  nowUnix: 1000,
  scheduleTimezoneOffsetMinutes: 180,
  updateChannel: "stable",
  runningVersionChannel: "",
  offeredReleaseChannel: "",
  runningNewerThanChannelOffers: false,
  panel: { version: "0.2.0-bbb", built: 200, hasReleaseKey: true, releaseKeyFingerprint: "abcd" },
  bundle: bundle(BundleStatus.TRUSTED),
  nodes: [node({ state: NodeUpdateState.OUTDATED })],
  distDir: "/var/lib/mistgate/dist",
  agentNotes: [],
  panelNotes: [],
  updateDownloadTimeoutSeconds: 1800,
  updateDownloadSources: ["github"],
  ...over,
});

describe("updatesPollMs", () => {
  it("polls fast while a rollout runs or a node updates, slowly otherwise", () => {
    expect(updatesPollMs(undefined)).toBe(slowPollMs);
    expect(updatesPollMs(updates())).toBe(slowPollMs);
    expect(updatesPollMs(updates({ rollout: rollout({ status: RolloutStatus.RUNNING }) }))).toBe(fastPollMs);
    expect(updatesPollMs(updates({ nodes: [node({ state: NodeUpdateState.UPDATING })] }))).toBe(fastPollMs);
    // a paused rollout with nothing in flight is not worth 5 s
    expect(updatesPollMs(updates({ rollout: rollout({ status: RolloutStatus.PAUSED }) }))).toBe(slowPollMs);
    expect(updatesPollMs(updates({ rollout: rollout({ status: RolloutStatus.DONE }) }))).toBe(slowPollMs);
  });
});

describe("node states", () => {
  it("maps each state to a pill tone", () => {
    expect(nodeStateKind(NodeUpdateState.UP_TO_DATE)).toBe("ok");
    expect(nodeStateKind(NodeUpdateState.OUTDATED)).toBe("warn");
    expect(nodeStateKind(NodeUpdateState.UPDATING)).toBe("busy");
    expect(nodeStateKind(NodeUpdateState.ROLLED_BACK)).toBe("warn");
    expect(nodeStateKind(NodeUpdateState.FAILED)).toBe("bad");
    // the one step the panel cannot take itself is amber, not the grey of "offline"
    expect(nodeStateKind(NodeUpdateState.UNSUPPORTED)).toBe("warn");
    expect(nodeStateKind(NodeUpdateState.OFFLINE)).toBe("off");
  });

  it("offers updates only for supported old agents and keeps rollback separate", () => {
    const old = { built: 100, supportsUpdate: true };
    expect(canUpdateNode({ ...old, state: NodeUpdateState.OUTDATED }, 200)).toBe(true);
    expect(canUpdateNode({ ...old, state: NodeUpdateState.OFFLINE }, 200)).toBe(true);
    expect(canUpdateNode({ ...old, state: NodeUpdateState.ROLLED_BACK }, 200)).toBe(true);
    expect(canUpdateNode({ ...old, state: NodeUpdateState.FAILED }, 200)).toBe(true);
    expect(canUpdateNode({ ...old, state: NodeUpdateState.UNSUPPORTED }, 200)).toBe(false);
    expect(canUpdateNode({ ...old, state: NodeUpdateState.UP_TO_DATE }, 200)).toBe(false);
    expect(canUpdateNode({ ...old, supportsUpdate: false, state: NodeUpdateState.OUTDATED }, 200)).toBe(false);
    expect(canUpdateNode({ ...old, state: NodeUpdateState.OUTDATED }, 100)).toBe(false);

    const ok = { supportsUpdate: true, lastUpdate: { outcome: "ok" } } as NodeUpdate;
    expect(canRollbackNode({ ...ok, state: NodeUpdateState.UP_TO_DATE })).toBe(true);
    expect(canRollbackNode({ ...ok, state: NodeUpdateState.OFFLINE })).toBe(false);
    expect(canRollbackNode({ ...ok, state: NodeUpdateState.UPDATING })).toBe(false);
    expect(canRollbackNode({ ...ok, state: NodeUpdateState.UP_TO_DATE, lastUpdate: { outcome: "rolled_back" } as NodeUpdate["lastUpdate"] })).toBe(false);
    expect(canRollbackNode({ ...ok, state: NodeUpdateState.UP_TO_DATE, supportsUpdate: false })).toBe(false);
  });

  it("picks the canary the way the panel does: fewest online, then fewest profiles, then name", () => {
    const a = node({ nodeId: "a", name: "nl1", onlineUsers: 3, inbounds: 1 });
    const b = node({ nodeId: "b", name: "de1", onlineUsers: 1, inbounds: 4 });
    const c = node({ nodeId: "c", name: "fi1", onlineUsers: 1, inbounds: 2 });
    const d = node({ nodeId: "d", name: "ee0", onlineUsers: 1, inbounds: 2 });
    expect(canaryOf([a, b, c, d])?.nodeId).toBe("d");
    expect(canaryOf([])).toBeUndefined();
  });

  it("uses the panel's default batch size", () => {
    expect(defaultBatch(1)).toBe(1);
    expect(defaultBatch(4)).toBe(1);
    expect(defaultBatch(5)).toBe(2);
  });
});

describe("heroOf", () => {
  it("leads with a running or paused rollout", () => {
    expect(heroOf(updates({ rollout: rollout({ status: RolloutStatus.RUNNING }) })).id).toBe("running");
    expect(heroOf(updates({ rollout: rollout({ status: RolloutStatus.PAUSED }) })).id).toBe("paused");
    // a finished one is history, not the hero
    expect(heroOf(updates({ rollout: rollout({ status: RolloutStatus.DONE }) })).id).toBe("available");
  });

  it("follows the bundle when nodes wait for an update", () => {
    expect(heroOf(updates()).id).toBe("available");
    expect(heroOf(updates({ bundle: bundle(BundleStatus.MISSING) }))).toEqual({ id: "noBundle", older: 1 });
    expect(heroOf(updates({ bundle: bundle(BundleStatus.UNTRUSTED) })).id).toBe("untrusted");
    expect(heroOf(updates({ bundle: bundle(BundleStatus.NO_KEY) })).id).toBe("noKey");
  });

  it("says everything is current only when no node runs an older agent, whatever the bundle", () => {
    const current = node({ state: NodeUpdateState.UP_TO_DATE });
    const manual = node({ nodeId: "n2", name: "de2", state: NodeUpdateState.UNSUPPORTED });
    expect(heroOf(updates({ nodes: [current], bundle: bundle(BundleStatus.MISSING) }))).toEqual({ id: "current" });
    // a node that waits for a manual update is the one thing to do: the hero says so instead of "all up to date"
    expect(heroOf(updates({ nodes: [current, manual] }))).toEqual({ id: "manual", nodes: [manual] });
    expect(heroOf(updates({ nodes: [current, manual], bundle: bundle(BundleStatus.MISSING) })).id).toBe("manual");
    expect(heroOf(updates({ nodes: [] })).id).toBe("none");
  });

  it("does not call the fleet current while a node that rolled back or failed still runs the old build", () => {
    const rolled = node({ nodeId: "n3", state: NodeUpdateState.ROLLED_BACK });
    const failed = node({ nodeId: "n4", state: NodeUpdateState.FAILED });
    expect(heroOf(updates({ nodes: [node(), rolled] }))).toEqual({ id: "attention", retry: 1 });
    expect(heroOf(updates({ nodes: [rolled, failed] }))).toEqual({ id: "attention", retry: 2 });
    // something still waiting for an update comes first
    expect(heroOf(updates()).id).toBe("available");
  });

  it("formats timestamps with the saved fixed UTC offset, not the browser timezone", () => {
    expect(updateTimezoneName(180)).toBe("UTC+03:00");
    expect(updateTimezoneName(-210)).toBe("UTC−03:30");
    expect(updateDateTimeAtOffset(Date.UTC(2026, 9, 4, 12, 30) / 1000, 180)).toBe("2026-10-04 15:30");
    expect(updateDateTimeInputAtOffset(Date.UTC(2026, 9, 4, 12, 30) / 1000, 180)).toBe("2026-10-04T15:30");
  });
});

describe("stages and progress", () => {
  const steps = [
    step({ nodeId: "a", nodeName: "nl1", stage: 0, state: StepState.PASSED }),
    step({ nodeId: "b", nodeName: "de1", stage: 1, state: StepState.GATING }),
    step({ nodeId: "c", nodeName: "fi1", stage: 1, state: StepState.PENDING }),
    step({ nodeId: "d", nodeName: "de2", stage: 2, state: StepState.SKIPPED, errorKey: "updates.step.err.offline" }),
  ];

  it("groups steps into the canary, batches and a stage of skipped nodes", () => {
    const st = stagesOf(steps);
    expect(st.map((s) => [s.stage, s.kind, s.steps.length])).toEqual([
      [0, "canary", 1],
      [1, "batch", 2],
      [2, "skipped", 1],
    ]);
  });

  it("does not call a cancelled batch skipped: it is still the batch the owner cancelled", () => {
    const cancelled = [step({ stage: 1, state: StepState.SKIPPED, errorKey: "updates.step.err.cancelled" })];
    expect(stagesOf(cancelled)[0]?.kind).toBe("batch");
  });

  it("counts updated nodes against those the rollout goes through, leaving skipped ones out", () => {
    expect(progressOf(rollout({ steps }))).toEqual({ done: 1, total: 3 });
    expect(progressOf(rollout({ steps: [] }))).toEqual({ done: 0, total: 0 });
  });
});

describe("the words of server keys", () => {
  it("fills a step error with its params, turning a reason code into a sentence", () => {
    expect(stepErrorText(t, "updates.step.err.rolled_back_by_agent", { reason: "built_mismatch" })).toBe(
      "The node rolled itself back. The program is not the release the manifest describes.",
    );
    expect(stepErrorText(t, "updates.step.err.rollback_failed", { reason: "no_previous", gate: "probe_failed" })).toContain("The node has no previous version to return to.");
    expect(stepErrorText(t, "updates.step.err.failed", { detail: "disk full" })).toBe("The update failed on the node: disk full");
  });

  it("shows the code of a step error it does not know instead of a raw key", () => {
    expect(stepErrorText(t, "updates.step.err.some_new_code")).toBe("The step ended with an error (some_new_code).");
    expect(stepErrorText(t, "")).toBe("");
  });

  it("names the failing node in a pause reason, says the reason once, and keeps a free-text reason as it is", () => {
    const text = pauseText(t, "updates.pause.gate_failed", { node: "de1", reason: "probe_failed" });
    expect(text).toMatch(/^de1 did not pass the check after updating: the client-eye check failed\. Where possible/);
    expect(text.match(/check/g)).toHaveLength(2); // not "...the check after updating: The client-eye check failed after the update."
    // a code without a short form keeps its full sentence
    expect(pauseText(t, "updates.pause.step_failed", { node: "de1", reason: "bad_signature" })).toContain(en["updates.step.err.bad_signature"]);
    expect(reasonText(t, "failed: exec")).toBe(en["updates.last.reason.exec"]);
    expect(reasonText(t, "something odd")).toBe("something odd");
  });

  it("names the profile and the reason when the gate says which profile failed, in the step and in the pause", () => {
    const one = { failed_profiles: JSON.stringify([{ id: "inb_1", name: "Main", code: "timeout" }]) };
    expect(stepErrorText(t, "updates.step.err.probe_failed", one)).toBe(`The client-eye check failed after the update for the profile “Main”: ${en["health.check.err.timeout"]}.`);
    // the code the check gives a flow that stops after the first kilobytes has its words too, not the raw code
    const frozen = { failed_profiles: JSON.stringify([{ id: "inb_3", name: "Main", code: "freeze" }]) };
    expect(stepErrorText(t, "updates.step.err.probe_failed", frozen)).toBe(`The client-eye check failed after the update for the profile “Main”: ${en["health.check.err.freeze"]}.`);
    const two = {
      failed_profiles: JSON.stringify([{ id: "inb_1", name: "Main", code: "refused" }, { id: "inb_2", name: "Backup", code: "no_round" }]),
      failed_more: "3",
    };
    expect(stepErrorText(t, "updates.step.err.probe_failed", two)).toBe(
      `The client-eye check failed after the update for the profiles “Main”: ${en["health.check.err.refused"]}; “Backup”: not checked yet; and 3 more.`,
    );
    expect(pauseText(t, "updates.pause.gate_failed", { node: "de1", reason: "probe_failed", ...one })).toContain(
      `de1 did not pass the check after updating: the client-eye check failed for the profile “Main”: ${en["health.check.err.timeout"]}. Where possible`,
    );
    // a code the dictionary does not know is shown as it is, and a value that is not the gate's JSON changes nothing
    expect(stepErrorText(t, "updates.step.err.probe_failed", { failed_profiles: JSON.stringify([{ id: "x", name: "Main", code: "new_code" }]) })).toContain("“Main”: new_code");
    expect(stepErrorText(t, "updates.step.err.probe_failed", { failed_profiles: "{not json" })).toBe(en["updates.step.err.probe_failed"]);
    expect(stepErrorText(t, "updates.step.err.probe_failed", {})).toBe(en["updates.step.err.probe_failed"]);
    expect(stepErrorText(t, "updates.step.err.inbound_failed", one)).toBe(en["updates.step.err.inbound_failed"]);
  });

  it("reads the gate's profile params under the keys and in the shape the panel writes them", () => {
    // internal/panel/update/testdata/gate_params.json is what the Go side (gate_profiles_test.go) holds its constants to
    const golden = JSON.parse(readFileSync(`${process.cwd()}/../internal/panel/update/testdata/gate_params.json`, "utf8")) as {
      failed_profiles: string;
      failed_more: string;
      skipped_profiles: string;
      skipped_more: string;
      profile_fields: string[];
    };
    expect(golden.profile_fields).toEqual(["id", "name", "code"]);
    const [id, name, code] = golden.profile_fields as [string, string, string];
    const params = {
      [golden.failed_profiles]: JSON.stringify([{ [id]: "inb_1", [name]: "Main", [code]: "timeout" }]),
      [golden.failed_more]: "2",
      [golden.skipped_profiles]: JSON.stringify(["Old"]),
      [golden.skipped_more]: "1",
    };
    const sentence = stepErrorText(t, "updates.step.err.probe_failed", params);
    expect(sentence).toContain("“Main”");
    expect(sentence).toContain("and 2 more");
    expect(skippedProfilesNote(t, params)).toContain("“Old”, and 1 more");
  });

  it("quotes the profiles a gate names in the language's own quotes", () => {
    const tRu = Object.assign((key: keyof typeof ru, vars?: Record<string, string | number>) => fill(ru[key], vars), {
      n: (key: keyof typeof ru, n: number, vars?: Record<string, string | number>) => fill(pickForm(ru[key], n, "ru"), { n, ...vars }),
    }) as unknown as T;
    const one = { failed_profiles: JSON.stringify([{ id: "inb_1", name: "Main", code: "timeout" }]), skipped_profiles: JSON.stringify(["Old"]) };
    expect(stepErrorText(tRu, "updates.step.err.probe_failed", one)).toContain(`«Main»: ${ru["health.check.err.timeout"]}`);
    expect(skippedProfilesNote(tRu, one)).toContain("«Old»");
  });

  it("tells the owner what \"read the folder again\" did about the bundle of a newer release", () => {
    const answer = (params: Record<string, string>) => ({ bundle: { params } });
    expect(rescanText(t, answer({ sync: "fresh" }))).toBe(en["up.bundle.sync.fresh"]);
    expect(rescanText(t, answer({ sync: "installed" }))).toBe(en["up.bundle.sync.installed"]);
    expect(rescanText(t, answer({ sync: "downloading" }))).toBe(en["up.bundle.sync.downloading"]);
    expect(rescanText(t, answer({ sync: "failed" }))).toBe(en["up.bundle.sync.failed"]);
    expect(rescanText(t, answer({ sync: "waiting", sync_wait: "rollout" }))).toBe(en["up.bundle.sync.wait.rollout"]);
    expect(rescanText(t, answer({ sync: "waiting", sync_wait: "os_rollout" }))).toBe(en["up.bundle.sync.wait.os_rollout"]);
    expect(rescanText(t, answer({ sync: "waiting", sync_wait: "panel_update" }))).toBe(en["up.bundle.sync.wait.panel_update"]);
    expect(rescanText(t, answer({ sync: "waiting", sync_wait: "something_new" }))).toBe(en["up.bundle.sync.wait.other"]);
    // a panel with no source, or an answer without params: only the folder was read
    expect(rescanText(t, answer({}))).toBe(en["up.bundle.rescanned"]);
    expect(rescanText(t, {})).toBe(en["up.bundle.rescanned"]);
    expect(rescanText(t, answer({ sync: "something_new" }))).toBe(en["up.bundle.rescanned"]);
  });

  it("says which profiles were not held against the update because they did not work before it", () => {
    expect(skippedProfilesNote(t, { skipped_profiles: JSON.stringify(["Main", "Backup"]) })).toBe("Not held against the update, these did not work before it: “Main”, “Backup”.");
    expect(skippedProfilesNote(t, { skipped_profiles: JSON.stringify(["Main"]), skipped_more: "2" })).toContain("“Main”, and 2 more");
    expect(skippedProfilesNote(t, {})).toBe("");
    expect(skippedProfilesNote(t, { skipped_profiles: "oops" })).toBe("");
  });

  it("tells apart the three ways a node can miss its configuration after an update, and still reads the old code", () => {
    const codes = ["not_committed", "state_not_applied", "inbounds_unreadable"];
    const views = codes.map((c) => [
      stepErrorText(t, `updates.step.err.${c}`),
      pauseText(t, "updates.pause.gate_failed", { node: "de1", reason: c }),
      reasonText(t, `gate_${c}`),
    ]);
    expect(views[0]).toEqual([
      "The new build did not confirm the update.",
      expect.stringContaining("de1 did not pass the check after updating: the new build did not confirm the update. Where possible"),
      "The panel put the previous version back: the new build did not confirm the update.",
    ]);
    expect(views[2]![0]).toBe("The panel could not read the node’s profiles.");
    for (const i of [0, 1, 2]) expect(new Set(views.map((v) => v[i])).size).toBe(3);
    // a rollout stored before the split still says what it said then
    expect(stepErrorText(t, "updates.step.err.state_not_applied")).toBe("The node came back but did not apply its configuration.");
    expect(pauseText(t, "updates.pause.gate_failed", { node: "de1", reason: "warp_down" })).toContain("WARP did not come up after the update.");
  });

  it("says what the second look from another node found about the panel's own path", () => {
    const lossy = { vantage: "nl2", panel_path: "lossy" };
    expect(vantageNote(t, "de1", lossy, true)).toBe(
      "Passed: de1 is fine. Its profiles answer from nl2 and the node reports itself healthy. The panel's own path to de1 is losing packets, so the panel's checks may stay red until that path recovers.",
    );
    expect(vantageNote(t, "de1", { vantage: "nl2", vantage_verdict: "bad" }, false)).toBe("Failed: de1's profiles did not answer the panel, and not from nl2 either.");
    expect(vantageNote(t, "de1", { vantage_verdict: "none", no_vantage: "1" }, false)).toBe("Failed: the panel could not reach de1's profiles, and no other node could check them.");
    // a step that was not given the second look, or did not pass although the note says the path is lossy, says nothing
    expect(vantageNote(t, "de1", {}, true)).toBe("");
    expect(vantageNote(t, "de1", lossy, false)).toBe("");
  });

  it("does not call a rollback the gate made 'yours'", () => {
    expect(reasonText(t, "gate_probe_failed")).toBe("The panel put the previous version back: the client-eye check failed after the update.");
    expect(reasonText(t, "gate_some_new_check")).toBe("The panel put the previous version back: the check after the update failed (some_new_check).");
    expect(reasonText(t, "command")).toBe(en["updates.last.reason.command"]);
    expect(reasonText(t, "manual")).toBe("Rolled back by you.");
  });

  it("finds the node a failure pause names, for the link to it", () => {
    const r = rollout({ status: RolloutStatus.PAUSED, pauseKey: "updates.pause.gate_failed", pauseParams: { node: "de2" }, steps: [step(), step({ nodeId: "nod_2", nodeName: "de2" })] });
    expect(isFailurePause(r.pauseKey)).toBe(true);
    expect(pausedStep(r)?.nodeId).toBe("nod_2");
    expect(isFailurePause("updates.pause.owner")).toBe(false);
    expect(isFailurePause("updates.pause.bundle_changed")).toBe(false);
  });

  it("recognizes the shared cancel-wait marker and the stored OS marker", () => {
    expect(isCancelWait("updates.pause.cancel_wait")).toBe(true);
    expect(isCancelWait("os.pause.cancel_wait")).toBe(true);
    expect(isCancelWait("owner", { cancel_requested: "true" })).toBe(true);
    expect(isCancelWait("owner")).toBe(false);
  });
});

describe("manualCommands", () => {
  const files = [
    { os: "linux", arch: "amd64", name: "mistgate-node-linux-amd64", size: 1, sha256: "a" },
    { os: "linux", arch: "arm64", name: "mistgate-node-linux-arm64", size: 1, sha256: "b" },
  ];
  it("copies the binary of the node's architecture from the panel's dist folder, then installs it", () => {
    const c = manualCommands(updates({ bundle: bundle(BundleStatus.TRUSTED, { files }) }), node({ address: "de2.example.com", arch: "arm64" }));
    expect(c.copy).toBe("scp /var/lib/mistgate/dist/mistgate-node-linux-arm64 root@de2.example.com:/root/mistgate-node");
    expect(c.install).toBe("ssh root@de2.example.com 'chmod +x /root/mistgate-node && /root/mistgate-node install'");
    expect(c.guessedArch).toBe(false);
  });
  it("puts an IPv6 address in brackets for scp, and guesses amd64 when the node did not say", () => {
    const c = manualCommands(updates({ bundle: bundle(BundleStatus.TRUSTED, { files }) }), node({ address: "2001:db8::7", arch: "" }));
    expect(c.copy).toBe("scp /var/lib/mistgate/dist/mistgate-node-linux-amd64 root@[2001:db8::7]:/root/mistgate-node");
    expect(c.install).toContain("ssh root@2001:db8::7 ");
    expect(c.guessedArch).toBe(true);
  });
  it("has no copy line when the panel holds no binary for the node", () => {
    const c = manualCommands(updates({ bundle: bundle(BundleStatus.MISSING) }), node({ arch: "riscv64" }));
    expect(c.copy).toBeNull();
    expect(c.file).toBe("mistgate-node-linux-riscv64");
  });
  it("downloads and checks the release file on the node when the panel offers a download and has no dist folder", () => {
    const base = "https://github.com/Mistgate/mistgate/releases/download/v0.2.0/";
    const c = manualCommands(updates({ distDir: "", bundle: bundle(BundleStatus.TRUSTED, { files, downloadBase: base }) }), node({ arch: "arm64" }));
    expect(c.onNode).toBe(true);
    expect(c.copy).toBe(`curl -fL -o /root/mistgate-node.new ${base}mistgate-node-linux-arm64 && echo "b  /root/mistgate-node.new" | sha256sum -c -`);
    expect(c.install).toBe("chmod +x /root/mistgate-node.new && mv /root/mistgate-node.new /root/mistgate-node && /root/mistgate-node install");
    // the edition without a release to offer: still on the node, nothing to download yet
    const none = manualCommands(updates({ distDir: "", bundle: bundle(BundleStatus.UNTRUSTED) }), node(), true);
    expect(none.onNode).toBe(true);
    expect(none.copy).toBeNull();
    // a VPS panel keeps its scp line even when it knows a download base
    expect(manualCommands(updates({ bundle: bundle(BundleStatus.TRUSTED, { files, downloadBase: base }) }), node()).onNode).toBe(false);
  });

  it("describes the last update of a node", () => {
    expect(lastUpdateView(t, undefined)).toMatchObject({ head: "No update yet", kind: "off" });
    expect(lastUpdateView(t, { outcome: "ok", fromVersion: "1", toVersion: "2", fromBuilt: 0, toBuilt: 0, reason: "", atUnix: 5 })).toMatchObject({ head: "1 → 2", kind: "ok" });
    expect(lastUpdateView(t, { outcome: "rolled_back", fromVersion: "1", toVersion: "2", fromBuilt: 0, toBuilt: 0, reason: "crash_loop", atUnix: 5 })).toEqual({
      head: "Rolled back from 2",
      detail: "The new version crashed three times in a row.",
      kind: "warn",
    });
    expect(lastUpdateView(t, { outcome: "failed", fromVersion: "", toVersion: "2", fromBuilt: 0, toBuilt: 0, reason: "", atUnix: 0 })).toMatchObject({ head: "Update to 2 failed", kind: "bad" });
  });

  it("maps the panel's short precondition messages, and the agent's refusal, to sentences", () => {
    const failed = (msg: string) => callErrorText(new ConnectError(msg, Code.FailedPrecondition), t);
    expect(failed("a rollout is already active")).toBe(en["up.e.active"]);
    expect(failed("no trusted bundle")).toBe(en["up.e.noBundle"]);
    expect(failed("an OS update of a node is running; wait for it to finish")).toBe(en["up.e.refused.busy"]);
    expect(failed("an OS update of a node is running; wait for it to finish before updating the panel")).toBe(en["up.e.refused.busy"]);
    expect(failed("agent refused: no_previous")).toBe(en["up.e.refused.no_previous"]);
    expect(failed("agent refused: something_new")).toBe("The node refused: something_new");
    expect(failed("an unmapped message")).toBe("an unmapped message");
    expect(callErrorText(new ConnectError("x", Code.Unavailable), t)).toBe(en["err.network"]);
  });

  // The left side is what rollout.go and os_rollout.go of internal/panel/update answer, word for word.
  it.each([
    ["the active rollout changed; refresh the page and try again", "The rollout has just changed. Check its state and try again."],
    ["rollout cancellation is waiting for a node to finish", "The rollout is being cancelled: waiting for a node to finish."],
    ["rollout cancellation is waiting for a job on a node to finish", "The rollout is being cancelled: waiting for a node to finish."],
    ["the update step changed; retry the rollback", "The update step has just changed. Check the node's state and try the rollback again."],
  ])("says in its own words: %s", (message, words) => {
    expect(callErrorText(new ConnectError(message, Code.FailedPrecondition), t)).toBe(words);
  });
});

describe("dictionary", () => {
  // the codes the panel and the agents produce
  const stepCodes = ["bad_signature", "unsigned_build", "bad_manifest", "expired", "downgrade", "no_file_for_platform", "download_failed", "size_mismatch", "hash_mismatch", "not_writable", "busy", "no_answer", "not_reconnected", "not_committed", "state_not_applied", "inbounds_unreadable", "warp_down", "inbound_failed", "probe_failed", "rolled_back_by_agent", "manual", "offline", "unsupported", "up_to_date", "cancelled", "agent_failed", "rollback_failed", "failed"];
  const bundleCodes = ["no_manifest", "no_signature", "bad_manifest", "unsupported_schema", "bad_signature", "expired", "file_missing", "file_mismatch"];
  const pause = ["owner", "step_failed", "gate_failed", "bundle_changed", "panel_restart_ambiguous", "cancel_wait", "restored"];
  // the agent's own codes, and the panel's names for who sent a rollback (update/reason.go)
  const reason = ["not_committed", "built_mismatch", "crash_loop", "apply_failed", "manual", "interrupted", "gate", "gate_probe_failed", "gate_inbound_failed", "gate_not_committed", "gate_state_not_applied", "gate_inbounds_unreadable", "gate_warp_down", "command"];
  // the gate's codes, which a pause names in a short form
  const pauseWhy = ["probe_failed", "inbound_failed", "not_committed", "state_not_applied", "inbounds_unreadable", "warp_down", "not_reconnected", "no_answer", "rolled_back_by_agent", "agent_failed"];

  it("has the words of a profile failure in every language", () => {
    const keys = ["updates.step.profiles", "updates.step.profiles.more", "updates.step.skipped", "updates.pause.why.profiles",
      ...["no_round", "failed"].map((c) => `updates.step.profile.why.${c}`),
      ...["fresh", "installed", "downloading", "failed", "wait.rollout", "wait.os_rollout", "wait.panel_update", "wait.other"].map((c) => `up.bundle.sync.${c}`)];
    for (const k of keys) {
      expect(en, k).toHaveProperty([k]);
      expect(ru, k).toHaveProperty([k]);
    }
    expect(ru["updates.step.profiles"].split("|")).toHaveLength(3);
  });

  it("has a sentence in both languages for every code the server can send", () => {
    const keys = [
      ...stepCodes.map((c) => `updates.step.err.${c}`),
      ...bundleCodes.map((c) => `updates.bundle.err.${c}`),
      ...pause.map((c) => `updates.pause.${c}`),
      ...reason.map((c) => `updates.last.reason.${c}`),
      ...pauseWhy.map((c) => `updates.pause.why.${c}`),
    ];
    for (const k of keys) {
      expect(en, k).toHaveProperty([k]);
      expect(ru, k).toHaveProperty([k]);
    }
  });

  it("explains the update_failed alert for each pause it raises", () => {
    for (const c of ["step_failed", "gate_failed", "panel_restart_ambiguous", "unknown"]) expect(ru).toHaveProperty([`health.alert.update_failed.why.${c}`]);
    expect(ru["health.alert.update_failed.title"]).toBeTruthy();
  });
  it("builds a bundle from the release tag, the only checkout release sign accepts", () => {
    expect(en["up.bundle.steps"]).toContain("git checkout <tag>\n");
    expect(ru["up.bundle.steps"]).toContain("git checkout <тег>\n");
    for (const steps of [en["up.bundle.steps"], ru["up.bundle.steps"]]) expect(steps).not.toContain("--built"); // the commit time is the default
  });
});

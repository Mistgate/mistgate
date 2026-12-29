import { AlertKind, AlertSeverity } from "@/gen/mistgate/admin/v1/health_pb";
import type { Alert } from "@/lib/health";
import type { WhyState } from "./users/user-why";
import type { Cause, Gap, Item } from "./users/user-why-words";

// Development only: made-up answers of the panel to "why can alice not connect", one for every state of the card (dev-kit-why.tsx draws the
// card alone, dev-kit-user.tsx the whole page with it).

const NOW = Math.floor(Date.now() / 1000);
const at = (name: string, over: object = {}) => ({ nodeId: `nod_${name}`, nodeName: name, sinceUnix: 0, country: "", ...over });
const item = (code: string, nodes: Item["nodes"] = [], over: Partial<Item> = {}): Item => ({ code, nodes, nodesTotal: nodes.length > 0 ? 3 : 0, deviceIds: [], count: 0, value: 0, ...over });
const gap = (what: string, reason: string, node = ""): Gap => ({ what, reason, nodeId: node && `nod_${node}`, nodeName: node });
const answer = (over: Partial<Cause>): Cause => ({ cause: undefined, certain: false, because: [], also: [], notChecked: [], noCause: "", nowUnix: NOW, ...over });
const likely = (code: string, nodes?: Item["nodes"], over?: Partial<Item>) => answer({ cause: item(code, nodes, over) });
const sure = (code: string, nodes?: Item["nodes"], over?: Partial<Item>) => answer({ cause: item(code, nodes, over), certain: true });

const alert = (over: Partial<Alert>): Alert =>
  ({ id: "alt_1", severity: AlertSeverity.WARNING, kind: AlertKind.USER_CONNECTION, nodeId: "", nodeName: "", subject: "dev_ph", titleKey: "health.alert.user_connection.title", whyKey: "health.alert.user_connection.why.stale_key", params: { user_name: "alice", user_id: "usr_alice" }, firstSeenUnix: NOW - 7200, openedUnix: NOW - 3600, lastSeenUnix: NOW, resolvedAtUnix: 0, resolution: "", mutedUntilUnix: 0, actions: ["open_user", "mute"], ...over }) as Alert;
const torrent = alert({ id: "alt_2", kind: AlertKind.TORRENT, subject: "usr_alice", titleKey: "health.alert.torrent.title", whyKey: "health.alert.torrent.why", params: { user_name: "alice", user_id: "usr_alice", nodes: "de1", count: "3", evidence: "dht_query", ports: "6881" } });

const since = { sinceUnix: NOW - 5 * 3600 };
const long = "frankfurt-example-cloud-node-1";
/** `base`: the person of dev-kit-user.tsx the scene is about (alice by default). */
export type WhyScene = { title: string; state: WhyState; alerts?: Alert[]; base?: string };

export const whyScenes: Record<string, WhyScene> = {
  quiet: { title: "Nothing to say: the quiet line", state: "quiet" },
  busy: { title: "The check asked by hand is on its way", state: "busy" },
  "busy-alert": { title: "The check is on its way, and there is an open alert", state: "busy", alerts: [alert({})] },
  failed: { title: "The check failed", state: "failed" },
  "failed-alert": { title: "The check failed, and there is an open alert", state: "failed", alerts: [alert({})] },
  down: { title: "node_down, the person's only node", state: likely("node_down", [at("de1", since)], { nodesTotal: 1 }) },
  "down-one": { title: "node_down, one node of three, what follows, what else, what was not checked", state: { ...likely("node_down", [at("de1", since)]), because: ["counters_stale"], also: [item("node_blocked_in_country", [at("fi1", { country: "RU" })]), item("high_rtt", [at("nl1")], { value: 412, deviceIds: ["dev_ph"] })], notChecked: [gap("counters", "node_offline", "de1"), gap("checks", "stale", "nl1")] } },
  "down-unknown": { title: "node_down, since when is not known", state: likely("node_down", [at("de1")]) },
  "down-some": { title: "node_down, two nodes of three", state: likely("node_down", [at("de1", since), at("fi1", since)]) },
  "down-all": { title: "node_down, every node, more than two", state: likely("node_down", [at("de1", since), at("fi1", since), at("nl1", since), at("nl2", since)], { nodesTotal: 4 }) },
  "down-long": { title: "node_down, a node with a name of 30 characters", state: likely("node_down", [at(long, since)]) },
  unreachable: { title: "node_unreachable, certain", state: sure("node_unreachable", [at("de1")], { nodesTotal: 1 }) },
  "unreachable-some": { title: "node_unreachable, two of three", state: likely("node_unreachable", [at("de1"), at("fi1")]) },
  "unreachable-all": { title: "node_unreachable, every node, certain", state: sure("node_unreachable", [at("de1"), at("fi1"), at("nl1")]) },
  "no-profiles": { title: "no_profiles, one group", state: sure("no_profiles") },
  "no-profiles-groups": { title: "no_profiles, several groups", state: sure("no_profiles"), base: "extra" },
  "no-nodes": { title: "no_node_access", state: sure("no_node_access") },
  "not-deployed": { title: "nothing_deployed", state: sure("nothing_deployed") },
  unanswered: { title: "handshake_unanswered", state: likely("handshake_unanswered", [at("de1")]) },
  country: { title: "node_blocked_in_country", state: likely("node_blocked_in_country", [at("de1", { country: "RU" })]) },
  "country-partly": { title: "node_partly_in_country", state: likely("node_partly_in_country", [at("de1", { country: "RU" })]) },
  lost: { title: "handshake_answers_lost", state: likely("handshake_answers_lost", [at("de1")]) },
  stalls: { title: "stalls", state: likely("stalls", [at("de1")]) },
  freeze16: { title: "tcp_freeze_16k", state: likely("tcp_freeze_16k", [at("de1")]) },
  freezes: { title: "freezes", state: likely("freezes", [at("de1")], { count: 12 }) },
  loss: { title: "high_loss", state: likely("high_loss", [at("de1")], { value: 87 }) },
  rtt: { title: "high_rtt", state: likely("high_rtt", [at("de1")], { value: 640 }) },
  limit: { title: "device_limit_reached, asked by hand (the banner says it too)", state: likely("device_limit_reached", [], { deviceIds: ["dev_pc"] }), base: "full" },
  silent: { title: "no_attempts", state: answer({ noCause: "no_attempts" }) },
  never: { title: "never_connected, asked by hand", state: answer({ noCause: "never_connected" }), base: "new" },
  "no-sign": { title: "no_sign, no app of ours: ask what does not open", state: answer({ noCause: "no_sign" }) },
  "no-sign-app": { title: "no_sign, the Mistgate app: logs (the owner)", state: answer({ noCause: "no_sign" }), base: "logs" },
  "no-sign-alert": { title: "no_sign beside an open alert: it does not say that connections go through", state: answer({ noCause: "no_sign" }), alerts: [alert({})] },
  "no-sign-gaps": { title: "no_sign with something not checked", state: answer({ noCause: "no_sign", notChecked: [gap("checks", "client_unsupported", "nl1")] }) },
  "no-sign-also": { title: "no_sign with something noticed, the Mistgate app", state: answer({ noCause: "no_sign", also: [item("rejects_auth", [at("nl1")], { count: 2 })] }), base: "logs" },
  "status-one": { title: "The status of one node is not known", state: answer({ noCause: "incomplete", notChecked: [gap("node_status", "unavailable", "fi1")] }) },
  incomplete: { title: "incomplete, and every kind of gap", state: answer({ noCause: "incomplete", notChecked: [gap("counters", "agent_old", "de1"), gap("checks", "confirming", "de1"), gap("checks", "not_yet", "fi1"), gap("checks", "node_offline", "nl1"), gap("checks", "client_unsupported", "nl1"), gap("country", "stale", "fi1"), gap("node_status", "unavailable"), gap("alerts", "unavailable"), gap("counters", "unavailable"), gap("checks", "unavailable")] }) },
  unclear: { title: "unclear", state: answer({ noCause: "unclear" }) },
  unknown: { title: "A cause, a line and a gap this page does not know", state: { ...likely("some_new_code", [at("de1")]), because: ["some_new_code"], also: [item("some_new_code", [at("de1")])], notChecked: [gap("some_new_source", "some_new_reason", "de1")] } },
  alerts: {
    title: "Open alerts first, then what else was seen; the rest behind the button",
    state: { ...answer({ noCause: "no_sign" }), also: [item("rejects_auth", [at("nl1")], { count: 2 }), item("node_problem", [at("fi1")]), item("device_blocked"), item("device_idle", [], { deviceIds: ["dev_px"] })] },
    alerts: [alert({}), torrent],
  },
};

/** Causes a person can be online with. */
const stillOnline = ["tcp_freeze_16k", "freezes", "high_loss", "high_rtt", "device_limit_reached"];
/** How long ago the person was last online in a scene that says they cannot connect; 0: nothing speaks against "online now". */
export function offlineFor(s: WhyScene | undefined): number {
  if (!s || typeof s.state === "string") return 0;
  if (s.state.noCause === "no_attempts") return 2 * 86400;
  return s.state.cause && !stillOnline.includes(s.state.cause.code) ? 6 * 3600 : 0;
}
/** The nodes a scene calls silent. */
export const silentNodes = (s: WhyScene | undefined): string[] => (s && typeof s.state !== "string" && s.state.cause?.code === "node_down" ? s.state.cause.nodes.map((n) => n.nodeName) : []);

/** What the panel answers in a scene; null: the check fails. */
export const whyAnswer = (s: WhyScene): Cause | null => (s.state === "failed" ? null : typeof s.state === "string" ? answer({ noCause: "no_sign" }) : s.state);

/** What the panel answers about the person of a scene that is not about this card (dev-kit-user.tsx). */
export function stopAnswer(state: string): Cause {
  const code = { off: "disabled", exp: "expired", over: "over_quota" }[state];
  if (code) return { ...sure(code), because: ["keys_paused"] };
  return state === "full" ? likely("device_limit_reached") : answer({ noCause: state === "new" ? "never_connected" : "no_sign" });
}

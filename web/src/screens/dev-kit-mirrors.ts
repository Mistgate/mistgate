import { NodeStatus } from "@/gen/mistgate/admin/v1/common_pb";
import type { Mirror, MirrorCheck } from "@/lib/submirror";
import type { MirrorsDemo } from "@/screens/settings-pages/mirrors";
import { NOW } from "./dev-kit-profiles-data";

// Development only: the subscription mirrors of the Domains scenes (dev-kit-settings-page.tsx, the states "mr-…"). Made-up nodes on the documentation addresses.

const NODES = [
  { id: "nod_de1", name: "de1", countryCode: "DE", location: "Frankfurt", address: "203.0.113.7" },
  { id: "nod_nl1", name: "nl1", countryCode: "NL", location: "Amsterdam", address: "203.0.113.41" },
  { id: "nod_fi1", name: "fi1", countryCode: "FI", location: "Helsinki", address: "203.0.113.15" },
  { id: "nod_msk1", name: "msk1", countryCode: "RU", location: "Moscow", address: "203.0.113.20" },
];
const row = (n: (typeof NODES)[number]) => ({ ...n, provider: "Example Cloud", notes: "", status: NodeStatus.ONLINE, agentVersion: "v0.2.4", protocols: [], online: [], trafficTodayBytes: 0, hasMetrics: false, cpuPct: 0, uptimeS: 0, lastSeenUnix: NOW });

type Status = NonNullable<Mirror["status"]>;
const works: Status = { reportedUnix: NOW - 5, error: "", certPublic: true, certError: "", lastSyncUnix: NOW - 60, synced: true, snapshots: 24, bytes: 1_200_000, served: 318, refusedDevices: 4, lastPassUnix: NOW - 120, passFailed: 0 };
const blank: Status = { ...works, certPublic: false, synced: false, snapshots: 0, bytes: 0, served: 0, refusedDevices: 0, lastPassUnix: 0 };
/** A mirror on a node of the scene, `n` in its name; `status` null is a node that has not reported yet. */
const mirror = (node: string, n: number, status: Partial<Status> | null = {}, more: Partial<Mirror> = {}): Mirror => ({
  nodeId: `nod_${node}`, nodeName: node, name: `m${n}.example.net`, url: `https://m${n}.example.net/s/`, createdUnix: NOW - 86400, nodeOnline: true, agentSupported: true,
  status: status ? { ...(status.certPublic === false ? blank : works), ...status } : undefined, ...more,
});
/** The same four names over again: more rows than a scene has nodes. */
const again = (list: Mirror[]) => list.map((m, i) => ({ ...m, nodeId: `${m.nodeId}_${i}` }));

const three = [mirror("msk1", 1), mirror("de1", 2, { certPublic: false }), mirror("fi1", 3, { error: "reality_foreign_target" })];
const LISTS: Record<string, Mirror[]> = {
  "mr-empty": [],
  "mr-one": [mirror("msk1", 1)],
  "mr-rename": [mirror("msk1", 1)],
  "mr-off": [mirror("msk1", 1)],
  "mr-off-offline": [mirror("msk1", 1, {}, { nodeOnline: false })],
  "mr-full": again(["msk1", "de1", "fi1", "nl1", "msk1", "de1", "fi1", "nl1"].map((n, i) => mirror(n, i + 1))),
  "mr-states": again([
    mirror("nl1", 1, {}, { nodeOnline: false }),
    mirror("nl1", 2, null, { nodeOnline: false }),
    mirror("de1", 3, null, { agentSupported: false }),
    mirror("msk1", 4, null),
    mirror("de1", 5, { certPublic: false, certError: "connection" }),
    mirror("fi1", 6, { certPublic: false, certError: "rateLimited" }),
    mirror("fi1", 7, { synced: false }),
    mirror("msk1", 8, { error: "role_not_saved" }),
  ]),
  "mr-stops": again(["reality_foreign_target", "hysteria2_site_443", "port_443_unshareable", "name_taken", "relay_tcp_443", "relay_bridge_tcp_443", "front_down", "unknown"].map((error, i) => mirror(["msk1", "de1", "fi1", "nl1"][i % 4]!, i + 1, { error }))),
  "mr-nonodes": again(NODES.map((n, i) => mirror(n.name, i + 1))).map((m, i) => ({ ...m, nodeId: NODES[i]!.id })),
};
/** Three mirrors under the usual Domains, none behind a window that adds the first one. */
export const mirrorList = (state: string) => ({ mirrors: LISTS[state] ?? (state === "nosub" || (state.startsWith("mr-") && state !== "mr-open") || state.startsWith("rg-") ? [] : three), max: 8 });

/** Mirrors that run, for the page of a person and of a node: `n` of them. */
export const runningMirrors = (n: number) => ({ mirrors: [mirror("de1", 1), mirror("msk1", 2)].slice(0, n), max: 8 });

/** ListNodes: the four, and the ones of a long list. */
export const mirrorNodeRows = (state: string) => [...(state.startsWith("rg-") ? NODES.slice(0, 1) : NODES), ...mirrorList(state).mirrors.filter((m) => !NODES.some((n) => n.id === m.nodeId)).map((m) => ({ ...NODES.find((n) => n.name === m.nodeName)!, id: m.nodeId }))].map(row);

export const mirrorCheck: MirrorCheck = { unfit: "", dnsChecked: true, dnsMatches: true, dnsFound: ["203.0.113.20"], dnsExpected: ["203.0.113.20"], takesOverPort: true, strangersSeeMirror: true };
const moved: MirrorCheck = { ...mirrorCheck, dnsMatches: false, dnsFound: ["203.0.113.99"] };

/** The state as clicks would leave it: an open row, or a window with what was typed and answered. The words of an answer are the page's own. */
export function mirrorsDemo(state: string, say: { reality: string; name: string; failed: string }): MirrorsDemo | undefined {
  const add = (form: MirrorsDemo["form"] = {}): MirrorsDemo => ({ window: { kind: "new" }, form: { name: "m1.example.net", ...form } });
  switch (state) {
    case "mr-open":
      return { open: "nod_msk1" };
    case "mr-new":
      return add({ name: "" });
    case "mr-nonodes":
      return add({ name: "" });
    case "mr-form":
      return add();
    case "mr-checking":
      return add({ busy: "check" });
    case "mr-dns":
      return add({ check: moved });
    case "mr-dns-none":
      return add({ check: { ...moved, dnsFound: [] } });
    case "mr-dns-noaddr":
      return add({ check: { ...moved, dnsFound: [], dnsExpected: [] } });
    case "mr-force":
      return add({ check: moved, force: true });
    case "mr-ok":
      return add({ check: mirrorCheck });
    case "mr-saving":
      return add({ check: mirrorCheck, busy: "save" });
    case "mr-unsaved":
      return add({ check: mirrorCheck, failure: say.failed });
    case "mr-cf":
      return add({ check: { ...mirrorCheck, dnsChecked: false, dnsMatches: false, dnsFound: [], dnsExpected: [] } });
    case "mr-unfit":
      return add({ nodeError: say.reality });
    case "mr-badname":
      return add({ name: "m1 example", nameError: say.name });
    case "mr-rename":
      return { window: { kind: "rename", nodeId: "nod_msk1" }, form: { name: "m2.example.net", check: { ...mirrorCheck, takesOverPort: false } } };
    case "mr-off":
    case "mr-off-offline":
      return { window: { kind: "off", nodeId: "nod_msk1" } };
  }
  return undefined;
}

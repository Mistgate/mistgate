import { DnsCategory, DnsTransport } from "@/gen/mistgate/admin/v1/dns_pb";
import { NodeResolverState as S } from "@/gen/mistgate/admin/v1/node_pb";
import { nodes } from "@/lib/api";
import { NODE_PRESET, resolverFleetQuery, type ResolverFleet, type ResolverRow } from "@/lib/resolver";
import { fleets, resolver } from "./dev-kit-resolver-data";
import { looks, scene } from "./dev-kit-subs-dns";
import { boardPresets, cat, ids } from "./dev-kit-subs-dns-data";
import type { SceneDef, World } from "./dev-kit-subs-page";
import type { Preset } from "./subscriptions/model";
import { dnsPresetsQuery } from "./subscriptions/queries";

// Development only. The preset that hands out the node's own resolver on DNS → Presets (screens/dns/node-preset.tsx): its card and its row
// with the nodes in every shape the panel tells them, the preset already everyone's, a panel that only counts the nodes, one without the preset,
// a helper, and the question before it goes to everyone. Registered in dev-kit-subs-page.tsx (?only=subs-page&state=np…; the gallery is
// ?only=pn-dns). The nodes are de1, nl1, fi1 and msk1; nothing leaves the page.

const nodePreset: Preset = {
  ...boardPresets[2]!,
  id: NODE_PRESET,
  name: "Резолвер Mistgate",
  description: "Нода сама находит адреса сайтов. Quad9 и Cloudflare остаются в запасе\nThe node finds the addresses of sites itself. Quad9 and Cloudflare stay as a backup",
  servers: [cat("quad9/standard"), cat("cloudflare/standard")],
  userCount: 0,
  category: DnsCategory.REGULAR,
  preferredTransport: DnsTransport.PLAIN,
  nodeResolver: true,
};
const list = [nodePreset, ...boardPresets];
const chosen = [{ ...nodePreset, isDefault: true }, ...boardPresets.map((p) => ({ ...p, isDefault: false }))];

/** The four nodes with some of them in another state. */
const but = (changed: Record<string, Partial<ResolverRow>>) => (): ResolverFleet => {
  const f = fleets.part!();
  return { ...f, nodes: f.nodes.map((n) => ({ ...n, ...changed[n.name] })) };
};
/** The panel lists its nodes (the client answers the same, the screen asks again now and then). */
const listed = (make: () => ResolverFleet) => (w: World) => {
  const fleet = make();
  w.patch(nodes, { getResolverFleet: async () => fleet });
  w.seed(resolverFleetQuery.queryKey, fleet);
};
/** The panel only counts them: no list of nodes. */
const counted = (w: World) => w.qc.setQueryData(dnsPresetsQuery.queryKey, (d) => d && { ...d, resolverReadiness: { nodesTotal: 4, nodesReady: 2, nodesBlockReady: 0, nodesOn: 2 } });

const silent = but({ fi1: { enabled: true, resolver: resolver(S.DOWN, { addressGiven: true, ready: true }) } });
const trouble = but({ fi1: { enabled: true, resolver: resolver(S.DOWN, { addressGiven: true, ready: true }) }, nl1: { resolver: resolver(S.DEGRADED, { ready: true }) } });
/** More nodes than the card names. */
const many = (): ResolverFleet => {
  const f = fleets.part!();
  return { ...f, nodes: [1, 2, 3].flatMap((i) => f.nodes.map((n) => ({ ...n, nodeId: `${n.nodeId}-${i}`, name: n.name.replace("1", String(i)) }))) };
};

const part = scene("np", "Node preset: two of four nodes are ready", { list, tune: listed(fleets.part!) });
const ask = scene("np-ask", "Node preset, the question: an old agent, the resolver off at one", { list, tune: listed(fleets.part!), demo: { askAll: true } });

export const nodePresetScenes: SceneDef[] = [
  part,
  scene("np-all", "Node preset: every node is ready", { list, tune: listed(fleets.ok!) }),
  scene("np-off", "Node preset: the resolver is on nowhere", { list, tune: listed(fleets.off!) }),
  scene("np-down", "Node preset: one node does not answer", { list, tune: listed(silent) }),
  scene("np-many", "Node preset: more nodes than the card names", { list, tune: listed(many) }),
  scene("np-chosen", "Node preset: it is the default for everyone already", { list: chosen, tune: listed(fleets.part!) }),
  scene("np-counts", "Node preset: the panel does not list its nodes, only counts them", { list, tune: counted }),
  scene("np-none", "Node preset: a panel without it", { tune: listed(fleets.part!) }),
  scene("np-helper", "Node preset: a helper (assigns it, does not turn the resolver on)", { list, tune: listed(fleets.part!) }),
  scene("np-edit", "Node preset: its editor (the servers are the fallback)", { list, tune: listed(fleets.part!), demo: { open: NODE_PRESET }, h: 1700 }),
  ask,
  scene("np-ask-ok", "Node preset, the question: every node is ready", { list, tune: listed(fleets.ok!), demo: { askAll: true } }),
  scene("np-ask-off", "Node preset, the question: the resolver is on nowhere", { list, tune: listed(fleets.off!), demo: { askAll: true } }),
  scene("np-ask-bad", "Node preset, the question: a node does not answer, one has trouble in AmneziaWG", { list, tune: listed(trouble), demo: { askAll: true } }),
  scene("np-ask-counts", "Node preset, the question: the nodes are only counted", { list: list.map((p) => ({ ...p, isDefault: p.id === ids.q9 })), tune: counted, demo: { askAll: true } }),
  ...looks(part),
  ...looks(ask),
];

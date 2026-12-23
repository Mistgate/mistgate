import { Code, ConnectError } from "@connectrpc/connect";
import { DeviceKind } from "@/gen/mistgate/admin/v1/user_pb";
import { devices as devicesApi, instance } from "@/lib/api";
import { demoQr } from "@/lib/qr-demo";

// Development only: the plain WireGuard keys of alice for the scenes of her page (dev-kit-user.tsx), every state of the board's PnWgKeys. The
// state picks what she has and what the panel answers, the `ui` what is open:
//   wg (a router, a phone, a TV with an old file) | wg-empty | wg-many (two profiles) | wg-only (no AmneziaWG in the group) | wg-gone (keys, and the
//   profile left the group) | wg-full (every place taken) | wg-off (the keys are off) | wg-new-<answer> (a key is refused) | wg-open-<answer> (the window
//   of a key fails). <answer>: load (never comes), net, or a code of the panel.
// Made-up data: documentation addresses, a private key that is no key.

const NOW = Math.floor(Date.now() / 1000);
const H = 3600;
const profile = (id: string, name: string) => ({ id, name, protocol: "awg", awgVersion: "wg", formats: [] });
const ofState = (state: string) => state === "wg" || state.startsWith("wg-");

/** The WireGuard profiles of the state's group, beside `rest`. */
export function withWgProfiles<P extends { protocol: string }>(state: string, rest: P[]): P[] {
  if (!ofState(state) || state === "wg-gone") return rest;
  const wg = [profile("p_wg", "WireGuard · 51820"), ...(state === "wg-many" ? [profile("p_wg2", "WireGuard · WARP")] : [])] as unknown as P[];
  return [...(state === "wg-only" ? rest.filter((p) => p.protocol !== "awg") : rest), ...wg];
}

/** The nodes of the state: fi1 runs WireGuard in place of AmneziaWG, de1 both (in wg-only no node has AmneziaWG). */
export const withWgNodes = <N extends { nodeName: string; protocols: string[] }>(state: string, nodes: N[]): N[] =>
  !ofState(state) || state === "wg-gone"
    ? nodes
    : nodes.map((n) => ({ ...n, protocols: n.protocols.flatMap((p) => (p !== "awg" ? [p] : n.nodeName === "de1" && state !== "wg-only" ? ["awg", "wg"] : ["wg"])) }));

const key = (over: object) => ({
  kind: DeviceKind.KEY, protocols: ["awg"], awgProfileId: "p_wg", awgProfileName: "WireGuard · 51820", awgVersion: "wg", awgRoute: "", stale: false, dnsStale: false, routeStale: false, address: "10.67.0.2", firstSeenUnix: NOW - 20 * 24 * H, ...over,
});
/** Her keys, in the order of the list: 0 a router, 1 a phone, 2 a TV whose file is old in every way, 3 a computer around the Russian services. */
export const wgKeysOf = (state: string) =>
  !ofState(state) || state === "wg-empty"
    ? []
    : [
        key({ id: "dev_w0", platform: "router", model: "NAS дома", lastHandshakeUnix: NOW - 12 * 60 }),
        key({ id: "dev_w1", platform: "phone", model: "Телефон Алисы", online: true, onlineNodeIds: ["nod_de1"], lastHandshakeUnix: NOW - 40 }),
        key({ id: "dev_w2", platform: "other", model: "Телевизор", lastHandshakeUnix: NOW - 26 * H, stale: true, dnsStale: true, routeStale: true }),
        key({ id: "dev_w3", platform: "computer", model: "Ноутбук", awgRoute: "ru-direct", lastHandshakeUnix: 0 }),
      ];

const conf = (over: object) => ({
  inboundId: "inb_wg", nodeId: "nod_de1", nodeName: "de1", countryCode: "DE", profileName: "WireGuard · 51820", awgVersion: "wg", vpnKey: "", stale: false, minClients: [], warnings: [], viaCountry: "", viaNodeId: "", ipv6: false,
  conf: "[Interface]\nPrivateKey = made-up\nAddress = 10.67.0.2/32\n\n[Peer]\nEndpoint = 203.0.113.7:51820\n", confFilename: "mist-de1.conf", ...over,
});
const configs = [
  conf({}),
  conf({ ipv6: true, confFilename: "mist-de1-6.conf" }),
  conf({ viaNodeId: "nod_nl1", viaCountry: "NL", confFilename: "mist-de1-nl1.conf", warnings: ["dns_no_split"] }),
  conf({ nodeId: "nod_fi1", nodeName: "fi1", countryCode: "FI", confFilename: "mist-fi1.conf" }),
];

/** The calls of the keys answered here, as the state says: the scene is its own page, so patching the shared client is safe. */
export function fakeWgCalls(state: string) {
  if (!ofState(state)) return;
  const [, what, answer] = /^wg-(new|open)-(\w+)$/.exec(state) ?? [];
  const refuse = async () => {
    if (answer === "load") await new Promise(() => {});
    throw answer === "net" ? new ConnectError("unavailable", Code.Unavailable) : new ConnectError(answer!, Code.FailedPrecondition);
  };
  const made = async (req: { profileId?: string; platform?: string; label?: string; route?: string }) => ({
    device: key({ id: "dev_new", model: req.label || "NAS дома", platform: req.platform, awgRoute: req.route }),
    configs,
  });
  Object.assign(devicesApi, {
    createAwgDevice: what === "new" ? refuse : made,
    getDeviceConfigs: what === "open" ? refuse : async () => ({ configs }),
    rotateDeviceKeys: async () => ({ configs }),
  });
  Object.assign(instance, { encodeQr: async () => ({ qr: demoQr }) });
}

/**
 * What a `ui=wg-…` opens, once the page has drawn: wg-add (a new key; wg-create presses Create too), wg-key-<n> and wg-menu-<n> (the window and the menu of
 * the nth key), wg-via (the first key, its path through nl1), wg-rotate and wg-delete (the questions of the menu).
 */
export function wgAct(ui: string, press: (el: HTMLElement | null | undefined) => void) {
  const all = (sel: string) => [...document.querySelectorAll<HTMLElement>(sel)];
  const later = (f: () => void) => window.setTimeout(f, 500);
  const row = (n: number) => all("[data-testid=keys-wg] .up-dv")[n];
  const [, kind, n] = /^wg-(key|menu)-(\d)$/.exec(ui) ?? [];
  if (kind === "key") press(row(Number(n))?.querySelector<HTMLElement>(":scope > button"));
  else if (kind === "menu") press(row(Number(n))?.querySelector<HTMLElement>(".up-dotsb"));
  else if (ui === "wg-add" || ui === "wg-create") {
    press(all("[data-testid=add-wg-key]")[0]);
    if (ui === "wg-create") later(() => press(all("[role=dialog] button").at(-1)));
  } else if (ui === "wg-via") {
    press(row(0)?.querySelector<HTMLElement>(":scope > button"));
    later(() => press(all("[role=dialog] [role=radio]")[2]));
  } else if (ui === "wg-rotate" || ui === "wg-delete") {
    press(row(0)?.querySelector<HTMLElement>(".up-dotsb"));
    later(() => press(all("[role=menuitem]")[ui === "wg-rotate" ? 0 : 1]));
  }
}

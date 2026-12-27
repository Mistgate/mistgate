import type { T } from "@/i18n";
import type { MessageKey } from "@/i18n/en";
import { networkOf } from "./ways-graph";
import { reveal } from "./private";

// Why a profile did not start on a node, in words: the agent (or the panel, for a profile that cannot be built) leaves an
// English last_error such as "listen udp :8443: bind: address already in use". This sorts it into a class with a sentence;
// the raw text stays on screen under it. A heuristic: a text it does not know is "other", never a wrong guess.

// "share": the panel held the profile back because the node's agent cannot share a TCP port (share_agent_old); "shadowed": the agent did
// not start it because another profile of the port holds its name (sni_shadowed)
// "target": the node refused the REALITY target set on it, which leads to the node itself or a private network (reality_target: local)
// "old": the panel held the profile back because the node's agent lacks the capability its protocol needs (agent_too_old: Mist's mist/1)
// "crash_stopped": the agent crashed twice applying the profile and starts it again only after a change or a restart; "crash_held": it
// crashed once and waits a few minutes before the next try
export type InboundErrorKind = "port" | "cert" | "warp" | "permission" | "awg" | "share" | "shadowed" | "target" | "old" | "crash_stopped" | "crash_held" | "other";

// order matters: "cannot build inbound: a host name is required for a Let's Encrypt certificate" is about the certificate
const kinds: [InboundErrorKind, RegExp][] = [
  ["old", /^agent_too_old\b/i],
  ["share", /^share_agent_old\b/i],
  ["shadowed", /^sni_shadowed\b/i],
  ["target", /^reality_target: local\b/i],
  ["crash_stopped", /^crash_stopped\b/i],
  ["crash_held", /^crash_held\b/i],
  ["port", /address already in use/i],
  ["cert", /acme|certificate|let'?s encrypt|needs a dns name|host name is required|x509/i],
  ["permission", /permission denied|operation not permitted/i],
  ["awg", /amneziawg|awgnl|\bawg:/i],
  ["warp", /\bwarp\b|egress/i],
];

/** The kinds a name fixes: the certificate cannot be made for the name, or another service of the port holds it. */
export const nameFixes = (kind: InboundErrorKind | null): boolean => kind === "cert" || kind === "shadowed";

export function inboundErrorKind(error: string): InboundErrorKind {
  const real = reveal(error);
  return kinds.find(([, re]) => re.test(real))?.[0] ?? "other";
}

/** The port the text names ("listen udp [::]:8443: bind: ...", "udp/8443"); undefined when there is none. */
export function inboundErrorPort(error: string): number | undefined {
  const m = /(?:udp|tcp)\/(\d{1,5})|:(\d{1,5})(?=:|\s|$)/i.exec(reveal(error));
  const n = Number(m?.[1] ?? m?.[2]);
  return n > 0 && n <= 65535 ? n : undefined;
}

const sentence: Record<InboundErrorKind, MessageKey> = {
  port: "node.inbound.err.portAny",
  cert: "node.inbound.err.cert",
  warp: "node.inbound.err.warp",
  permission: "node.inbound.err.permission",
  awg: "node.inbound.err.awg",
  share: "node.inbound.err.shareOld",
  shadowed: "node.inbound.err.shadowed",
  target: "node.inbound.err.targetLocal",
  old: "err.agent_too_old",
  crash_stopped: "node.inbound.err.crashStopped",
  crash_held: "node.inbound.err.crashHeld",
  other: "node.inbound.err.other",
};

/**
 * The sentence for a profile's last_error. `port` is the profile's port on the node (else the one the text names),
 * `process` what holds it when the node's doctor knows ("caddy"), `protocol` the profile's, whose network ("tcp" or "udp")
 * the port is named with, `awgVersion` "wg" that it is plain WireGuard; without a protocol the text's own "listen tcp" decides, and "udp" is the last guess.
 */
export function inboundErrorText(t: T, error: string, ctx: { port?: number; process?: string; protocol?: string; awgVersion?: string } = {}): string {
  const kind = inboundErrorKind(error);
  const port = ctx.port || inboundErrorPort(error);
  if (kind === "port" && port) {
    const net = (ctx.protocol && networkOf(ctx.protocol)) || (/listen (tcp|udp)/i.exec(reveal(error))?.[1]?.toLowerCase() ?? "udp");
    const vars = { port: `${net}/${port}`, process: ctx.process ?? "" };
    return t(ctx.process ? "node.inbound.err.portProcess" : "node.inbound.err.port", vars);
  }
  return t(kind === "awg" && ctx.awgVersion === "wg" ? "node.inbound.err.wg" : sentence[kind]);
}

/**
 * Why TrustTunnel's HTTP/3 is down, for the middle of a sentence: a taken port in words, any other text as it came. The port is
 * UDP's: the protocol's own network is TCP.
 */
export function http3ErrorText(t: T, error: string, port?: number): string {
  if (inboundErrorKind(error) !== "port") return error.replace(/[.\s]+$/, "");
  const text = inboundErrorText(t, error, { port });
  return text.charAt(0).toLowerCase() + text.slice(1);
}

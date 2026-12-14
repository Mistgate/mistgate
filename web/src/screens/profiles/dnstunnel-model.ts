import type { Problem } from "./schema-form";

// The DNS tunnel's rules that need no screen: which protocol it is, its mark, the check of its domain as it is typed (the server's own
// rules and codes), and what a check of a server's two DNS records comes to. Pure, so the wizard's model and the tests read it alone.

export const DNS_TUNNEL = "dnstunnel";
export const isDnsTunnel = (protocol: string | undefined) => protocol === DNS_TUNNEL;

/** The protocol's mark: queries out, answers back. */
export const dnsGlyph = "M4 9h12M13 6l3 3-3 3M20 15H8M11 12l-3 3 3 3";

/** The app's path settings come from the server as one line of JSON: the preview shows them a field to a line. Anything else stays as it is. */
export function prettyPath(text: string): string {
  try {
    const v: unknown = JSON.parse(text);
    return v && typeof v === "object" ? JSON.stringify(v, null, 2) : text;
  } catch {
    return text;
  }
}

// ---- the domain

const maxBaseDomain = 134; // dnstunnel.go: the zone (<label 6>.<base domain>) must fit what the node engine takes

const isIPv4 = (s: string) => /^\d+(\.\d+){3}$/.test(s) && s.split(".").every((p) => (p === "0" || !p.startsWith("0")) && Number(p) <= 255);

/** protocols.IsHostname (internal/panel/protocols/hostname.go): letters, digits and hyphens in labels of 1 to 63, not an IP address. */
function isHostname(host: string): boolean {
  if (host === "" || host.length > 253 || isIPv4(host)) return false;
  return host.split(".").every((label) => label.length >= 1 && label.length <= 63 && /^[a-zA-Z0-9-]+$/.test(label) && !label.startsWith("-") && !label.endsWith("-"));
}

/** The host this page is open at: one of the panel's own (the server knows the rest: the subscription and agent addresses). */
export const pageHosts = (): string[] => (typeof location === "undefined" || !location.hostname ? [] : [location.hostname]);

/**
 * What is wrong with a base domain, by the server's own rules and codes, so the field answers while it is typed: empty, too long,
 * not a domain name (dnstunnel.go validateSettings), or the panel's own domain or one that holds it (access/dnstunnel_domain.go).
 * `ownHosts` are the panel's hosts this page knows; the server's preview still has the last word.
 */
export function dnsDomainProblems(value: unknown, ownHosts: readonly string[]): Problem[] {
  const d = typeof value === "string" ? value : "";
  const bad = (code: string, message: string): Problem[] => [{ pointer: "/base_domain", code, message }];
  if (d.trim() === "") return bad("required", "a domain is required");
  if (d.length > maxBaseDomain) return bad("length", `domain must be at most ${maxBaseDomain} characters`);
  if (!isHostname(d) || !d.includes(".")) return bad("invalid", "must be a domain name such as t.example.com (not an IP address, no port)");
  const base = d.trim().replace(/\.$/, "").toLowerCase();
  for (const raw of ownHosts) {
    const host = raw.trim().replace(/\.$/, "").toLowerCase();
    if (host !== "" && (host === base || host.endsWith(`.${base}`))) return bad("panel_domain", "the panel's own domain must not hold the zones of the nodes: use a domain of its own");
  }
  return [];
}

/** The problems of a form with the domain's own in front: the page's answer to the domain replaces the server's about the same field. */
export function withDnsDomain(protocol: string | undefined, settings: Record<string, unknown>, server: readonly Problem[], ownHosts: readonly string[] = pageHosts()): Problem[] {
  if (!isDnsTunnel(protocol)) return server as Problem[];
  const local = dnsDomainProblems(settings.base_domain, ownHosts);
  return local.length > 0 ? [...local, ...server.filter((p) => p.pointer !== "/base_domain")] : (server as Problem[]);
}

// ---- the records of one server

export type DnsRecord = { type: string; name: string; value: string; state: string; seen: string[]; takenBy: string };
/** GetDnsTunnelRecordsResponse, as much as the card reads. */
export type DnsRecords = { zone: string; nodeName: string; records: DnsRecord[]; verdict: string; reached: string; checkedUnix: number | bigint; publicReported: boolean };

export type RecordsVerdict = "idle" | "ok" | "one" | "none" | "wait" | "taken" | "failed" | "aaaa" | "notReached" | "noIp";

/**
 * What the card's foot says, from the server's verdict (records.go) and the states of the two records: nothing looked up yet; both
 * found; one found; none found though something is there; nothing there at all (not spread yet); the zone leads to another server
 * of the panel; the lookups failed; the records are right but the name also has an AAAA record, or a query did not reach the node;
 * the node has no IPv4 address to put into the A record.
 */
export function recordsVerdict(r: Pick<DnsRecords, "verdict" | "records">): RecordsVerdict {
  const noIp = r.records.some((x) => x.type === "A" && x.value === "");
  if (!r.verdict || r.verdict === "unchecked") return noIp ? "noIp" : "idle";
  if (r.verdict === "taken") return "taken";
  if (r.verdict === "lookup_failed") return "failed";
  if (noIp) return "noIp";
  if (r.verdict === "ok") return "ok";
  if (r.verdict === "has_aaaa") return "aaaa";
  if (r.verdict === "not_reached") return "notReached";
  const found = r.records.filter((x) => x.state === "found").length;
  if (found === 0 && r.records.every((x) => x.state === "missing")) return "wait";
  return found > 0 ? "one" : "none";
}

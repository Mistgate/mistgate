import { Code, ConnectError } from "@connectrpc/connect";
import { queryOptions } from "@tanstack/react-query";
import type { ResolverRules } from "@/gen/mistgate/admin/v1/dns_pb";
import { dns } from "@/lib/api";
import { errorCode, errorVars } from "@/lib/errors";
import { plain, type Plain } from "@/lib/plain";
import { reveal } from "@/lib/private";

/** The two fields of the owner's rules, named as the panel names them in a refusal ("list="). */
export const sides = ["block", "allow"] as const;
export type Side = (typeof sides)[number];

/** The rules as the panel holds them: names in punycode, `unicodeNames` the readable form of those that have one. */
export type Rules = Record<Side, string[]> & { version: string; supported: boolean; unicodeNames: Record<string, string> };

export const rulesFrom = (r: { rules?: Plain<ResolverRules> | undefined; version: string; unicodeNames: Record<string, string> }, supported: boolean): Rules => ({
  block: r.rules?.block ?? [],
  allow: r.rules?.allow ?? [],
  version: r.version,
  supported,
  unicodeNames: r.unicodeNames,
});

// under "dns", so a save of the presets or the settings reads the rules again too
export const resolverRulesQuery = queryOptions({
  queryKey: ["dns", "rules"],
  queryFn: async ({ signal }) => {
    const r = plain(await dns.getResolverRules({}, { signal }));
    return rulesFrom(r, r.supported);
  },
  staleTime: 15_000,
});

/** The names of one field, a line each, as a person reads them. */
export const textOf = (r: Rules, side: Side): string => r[side].map((name) => r.unicodeNames[name] ?? name).join("\n");

/** What is typed in a field: its lines without the empty ones. */
export const linesOf = (text: string): string[] => reveal(text).split("\n").map((l) => l.trim()).filter(Boolean);

/** What a field sends: its lines, a name the panel gave in a readable form as the panel stores it. */
export function namesOf(text: string, from: Rules): string[] {
  const stored = new Map(Object.entries(from.unicodeNames).map(([name, read]) => [reveal(read), name]));
  return linesOf(text).map((l) => stored.get(l) ?? l);
}

/** Does the field say something else than the rules it started from? The order and a name written twice are not a change. */
export function fieldChanged(text: string, from: Rules, side: Side): boolean {
  const now = new Set(linesOf(text));
  const was = new Set(linesOf(textOf(from, side)));
  return now.size !== was.size || [...now].some((l) => !was.has(l));
}

/** The person's edits of one field put on newer rules: what they took out is out, what they wrote is added at the end. */
export function rebase(text: string, from: Rules, onto: Rules, side: Side): string {
  const mine = linesOf(text);
  const was = linesOf(textOf(from, side));
  const theirs = linesOf(textOf(onto, side));
  return [...theirs.filter((l) => mine.includes(l) || !was.includes(l)), ...mine.filter((l) => !was.includes(l) && !theirs.includes(l))].join("\n");
}

/** Which field a refused save is about, and the line it names; null when it is not about one. */
export function refusedField(e: unknown): { side: Side; line: string } | null {
  const c = ConnectError.from(e);
  const code = errorCode(c.rawMessage);
  if (c.code !== Code.InvalidArgument || (code !== "resolver_rule_invalid" && code !== "resolver_rules_too_many")) return null;
  const { list, domain = "" } = errorVars(c.rawMessage);
  const side = sides.find((s) => s === reveal(list ?? ""));
  return side ? { side, line: reveal(domain) } : null;
}

/** The rules moved on since they were read: nothing was saved. */
export const isStaleRules = (e: unknown): boolean => ConnectError.from(e).code === Code.Aborted;

/** Where the refused line stands in the text, to select it; null when it is not there (a long one comes back cut, with "…"). */
export function rangeOf(text: string, line: string): [number, number] | null {
  if (!line) return null;
  const head = line.endsWith("…") ? line.slice(0, -1) : line;
  let at = 0;
  for (const l of reveal(text).split("\n")) {
    const trimmed = l.trim();
    if (trimmed === line || (head !== line && trimmed.startsWith(head))) return [at, at + l.length];
    at += l.length + 1;
  }
  return null;
}

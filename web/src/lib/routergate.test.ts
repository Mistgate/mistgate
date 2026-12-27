import { Code, ConnectError } from "@connectrpc/connect";
import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { dictionaries, fill, langs, type Lang, type T } from "@/i18n";
import { endText } from "@/screens/users/router-login";
import type { Tx } from "@/screens/users/t";
import { errorCodes, errorText, gateDns, gateUnfit, routerLoginBlocks, routerLoginWhy } from "./errors";
import { gateState, type Gate } from "./routergate";

// Every code of the remote sign-in has words in the five languages. The codes come from the panel's own sources, never from a copy here: one
// added there fails this file until it has words.
const read = (path: string) => readFileSync(`${process.cwd()}/../${path}`, "utf8"); // vitest runs in web/
const service = read("internal/panel/routergate/routergaterpc/service.go");
const store = read("internal/panel/store/router_gate.go");
const plugin = read("internal/plugin/subhost.go");
const proto = read("proto/mistgate/routergate/v1/routergate.proto");
/** What the pattern's first group catches. */
const all = (text: string, re: RegExp) => [...text.matchAll(re)].map((m) => m[1]!);
/** The words of a comment's list, between two marks: "a, b,\n // c." */
const listed = (from: string, to: string) => {
  const text = proto.slice(proto.indexOf(from) + from.length);
  return all(text.slice(0, text.indexOf(to)), /([a-z][a-z0-9_]+)/g);
};

const blocks = all(service, /block\("([a-z_]+)"\)/g);
const states = ["preparing", "asking", ...all(/func LiveLoginState[\s\S]*?case ([^:]+):/.exec(read("internal/routerlink/routerlink.go"))![1]!, /"([a-z_]+)"/g)];
const unfit = listed('"" = it can: ', ".");
const stopped = /var statusErrors = \[\]string\{([\s\S]*?)\}/.exec(service)![1]!;
const statusErrors = [
  ...all(stopped, /"([a-z0-9_]+)"/g),
  ...all(stopped, /plugin\.(\w+)/g).map((name) => new RegExp(`${name}\\s*= "([a-z0-9_]+)"`).exec(plugin)![1]!),
];
const byPanel = all(store, /\n\tLogin\w+\s*= "([a-z_]+)"/g);
/** What the router itself says of an ending: section 8 of its contract, which is not in this repository. */
const byRouter = ["refused", "consent_timeout", "ended_home", "ended_remote", "idle", "ticket_expired", "wrong_password", "level_changed", "switch_off", "gate_refused", "link_lost", "slow_link", "low_memory", "bad_clock", "cert_failed", "cert_caa", "cert_limit", "cert_not_saved"];
/** What it answers to the command itself (section 6): a sign-in of a refused command closes with it. */
const byCommand = ["not_allowed", "unsupported", "other_subscription", "not_saved", "busy", "bad_args", "panel_unreachable", "too_many_requests", "failed"];

function tOf(lang: Lang) {
  const dict = dictionaries[lang] as Record<string, string>;
  const t = (key: string, vars?: Record<string, string | number>) => {
    if (!(key in dict)) throw new Error(`no words: ${lang} ${key}`);
    return fill(dict[key]!, vars);
  };
  return Object.assign(t, { opt: (key: string, vars?: Record<string, string | number>) => (key in dict ? fill(dict[key]!, vars) : undefined) });
}
const good = (lang: Lang, key: string, words: string) => {
  expect(words, key).not.toMatch(/[{}]|undefined/);
  if (lang !== "en") expect(words, key).not.toBe(tOf("en").opt(key));
};

describe("the words of the remote sign-in", () => {
  it("reads the lists of the sources", () => {
    expect([blocks.length, states.length, unfit.length, statusErrors.length, byPanel.length]).toEqual([15, 7, 10, 9, 6]);
    expect(routerLoginBlocks.toSorted()).toEqual([...new Set(blocks)].toSorted());
    expect(listed("In this order: ", ".")).toEqual([...routerLoginBlocks]);
  });

  it.each(langs)("%s: every reason, state and ending has its own", (lang) => {
    const t = tOf(lang);
    const say = (key: string, vars?: Record<string, string>) => good(lang, key, t(key, vars));
    for (const c of blocks) ["t", "b"].forEach((part) => say(`rtr.login.no.${c}.${part}`));
    expect(new Set(blocks.map((c) => routerLoginWhy(t as unknown as T, c).title)).size).toBe(blocks.length);
    for (const s of states) {
      say(`rtr.login.at.${s}.t`);
      if (s !== "ready") say(`rtr.login.at.${s}.b`, { time: "18:00" });
      if (s !== "active") say(`rtr.login.step.${s}`);
    }
    const ends = [...byPanel, ...byRouter, ...byCommand, "gate_removed"];
    for (const c of ends) say(t.opt(`rtr.login.end.${c}`) ? `rtr.login.end.${c}` : `rtr.fail.${c}`);
    expect(new Set(ends.map((c) => endText(t as unknown as Tx, c))).size).toBe(ends.length);
    for (const act of ["login.open", "login.close"]) say(`rtr.act.${act}`);
  });

  it.each(langs)("%s: every reason a node does not do has its own", (lang) => {
    const t = tOf(lang) as unknown as T;
    const generic = t("err.router_gate_node_unfit");
    for (const code of new Set([...unfit, ...statusErrors])) expect(gateUnfit(t, code), code).not.toBe(generic);
    expect([gateUnfit(t, "unknown"), gateUnfit(t, "brand_new")]).toEqual([generic, generic]);
  });

  it("never names the inner parts", () => {
    const keys = Object.keys(dictionaries.en).filter((k) => /^(rtr\.login|set\.domains\.gate|err\.router_(gate|login))/.test(k));
    for (const lang of langs) for (const k of keys) expect((dictionaries[lang] as Record<string, string>)[k]).not.toMatch(/ворот|билет|токен|\bpins?\b|\bgate\b|ticket|token/i);
  });

  it("puts every refusal of the service into words", () => {
    const ru = tOf("ru") as unknown as T;
    const say = (message: string, code = Code.FailedPrecondition) => errorText(new ConnectError(message, code), ru);
    const codes = new Set(all(service, /coded\([^,]+, "(router_gate_[a-z_]+)"/g));
    expect(codes.size).toBe(4);
    for (const code of codes) expect(errorCodes).toContain(code);
    for (const code of blocks) expect(say(`router_login_${code}`)).toBe(Object.values(routerLoginWhy(ru, code)).join(". "));
    expect(say("router_login_brand_new")).toBe("Сейчас вход открыть нельзя. Панель назвала причину, которую эта страница не знает: brand_new");
    expect(say("router_gate_domain_taken: name=panel.example.com", Code.AlreadyExists)).toContain("panel.example.com");
    expect(say("router_gate_node_unfit: reason=site_name_required")).toBe(gateUnfit(ru, "site_name_required"));
    expect(say("router_gate_dns_mismatch: found=203.0.113.99&expected=203.0.113.7")).toBe("Домен ведёт на 203.0.113.99, а нужно на 203.0.113.7");
  });

  it("tells the four ways the DNS can be wrong", () => {
    const key = (found: string[], expected: string[]) => gateDns(found, expected).key;
    expect(key(["203.0.113.99"], ["203.0.113.7"])).toBe("err.router_gate_dns_mismatch");
    expect(key(["203.0.113.7"], ["203.0.113.7"])).toBe("set.domains.gate.dnsPartly"); // one name has the record, the others do not
    expect(key([], ["203.0.113.7"])).toBe("set.domains.mirror.dnsNone");
    expect(key(["203.0.113.7"], [])).toBe("set.domains.mirror.dnsNoAddress");
  });

  it("names the first thing in the way of the node", () => {
    const t = tOf("en") as unknown as T;
    const g = { nodeId: "nod_de1", nodeOnline: true, agentSupported: true, status: { reportedUnix: 1, error: "", routers: 0, browsers: 0 } } as Gate;
    expect(gateState(t, g).tone).toBe("ok");
    expect(gateState(t, { ...g, status: undefined })).toMatchObject({ tone: "busy", title: "The node hasn’t reported yet" });
    expect(gateState(t, { ...g, status: { ...g.status!, error: "front_down" } })).toMatchObject({ tone: "bad", sub: gateUnfit(t, "front_down") });
    expect(gateState(t, { ...g, agentSupported: false }).tone).toBe("part");
    expect(gateState(t, { ...g, agentSupported: false, nodeOnline: false }).tone).toBe("none");
  });
});

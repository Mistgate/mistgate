import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { AdblockListState, AdblockVerdict, CheckAdblockDomainResponseSchema, GetAdblockListsResponseSchema, GetResolverRulesResponseSchema } from "@/gen/mistgate/admin/v1/dns_pb";
import { fill, setLang } from "@/i18n";
import { en } from "@/i18n/en";
import { adblockListsQuery } from "@/lib/adblock";
import { meQuery } from "@/lib/session";
import { BlockingTab } from "./blocking";

// How the ad block lists stand and the domain check, on the real tab. The clock stands at noon of 22 December and goes only when a test says
// so: the times of the next try, the wait after "Try again" and the polls are what is looked at.

const api = vi.hoisted(() => ({ rules: vi.fn(), save: vi.fn(), lists: vi.fn(), retry: vi.fn(), check: vi.fn() }));
vi.mock("@/lib/api", async (orig) => ({
  ...(await orig<object>()),
  nodes: { listNodes: () => new Promise(() => {}) },
  dns: { getResolverRules: api.rules, setResolverRules: api.save, getAdblockLists: api.lists, retryAdblockLists: api.retry, checkAdblockDomain: api.check, listDnsPresets: () => new Promise(() => {}) },
}));

const noon = new Date(2026, 11, 22, 12, 0);
const at = (hours: number) => BigInt(Math.floor(noon.getTime() / 1000) + hours * 3600);
const S = AdblockListState;
type Row = { names?: number; updatedUnix?: bigint; state?: AdblockListState; errorCode?: string; nextTryUnix?: bigint };
const ready: Row = { names: 202107, updatedUnix: at(-2), state: S.READY };
const failed = (errorCode: string, more: Row = {}): Row => ({ names: 207943, updatedUnix: at(-72), state: S.FAILED, errorCode, nextTryUnix: at(4), ...more });
const answer = (a: Row, b: Row, builtNames = 352480) =>
  create(GetAdblockListsResponseSchema, { lists: [{ id: "hagezi_normal", url: "https://lists.example.com/a.txt", ...a }, { id: "adguard_dns", url: "https://lists.example.com/b.txt", ...b }], builtNames, builtUnix: builtNames ? at(-2) : 0n });

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});
let root: Root | null = null;
let host: HTMLDivElement;
let qc: QueryClient;
beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(noon);
  api.rules.mockReset().mockResolvedValue(create(GetResolverRulesResponseSchema, { rules: { block: ["ads.example.org"], allow: [] }, version: "v1", supported: true }));
  api.save.mockReset();
  api.lists.mockReset().mockResolvedValue(answer(ready, ready));
  api.retry.mockReset().mockResolvedValue({});
  api.check.mockReset();
});
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = null;
  setLang("en");
  vi.useRealTimers();
});

const pass = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));
const settle = async () => {
  for (let i = 0; i < 6; i++) await pass(1);
};
async function mount(role = Role.OWNER) {
  host = document.createElement("div");
  document.body.append(host);
  qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  qc.setQueryData(meQuery.queryKey, { admin: { id: "a", role } } as never);
  root = createRoot(host);
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <BlockingTab onPresets={() => {}} />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  await settle();
}
const text = () => document.body.textContent ?? "";
const states = () => [...host.querySelectorAll(".bl-s")].map((x) => x.textContent);
const names = () => [...host.querySelectorAll(".bl-c .mono")].map((x) => x.textContent);
const why = () => host.querySelector(".bl-y")?.textContent;
const button = (label: string) => [...host.querySelectorAll("button")].find((b) => b.textContent === label);
const off = (b: HTMLButtonElement | undefined) => !b || b.disabled || b.getAttribute("aria-disabled") === "true";
const again = en["common.retry"];
const click = async (label: string) => {
  await act(async () => button(label)!.click());
  await settle();
};
const field = () => host.querySelector<HTMLInputElement>(`input[aria-label="${en["dn.ck.domain"]}"]`)!;
async function write(el: HTMLInputElement | HTMLTextAreaElement, value: string) {
  await act(async () => {
    Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el), "value")!.set!.call(el, value);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  });
}
/** Types a name and presses Enter, which submits the form. */
async function ask(name: string) {
  await write(field(), name);
  await act(async () => field().form!.requestSubmit());
  await settle();
}

describe("the state of the lists", () => {
  it("downloaded: how many names, when, and how many together", async () => {
    await mount();
    expect(states()).toEqual(["updated 2 h ago", "updated 2 h ago"]);
    expect(names()).toEqual(["202,107", "202,107"]);
    expect(text()).toContain("352,480 unique names");
    expect(text()).toContain(en["dn.ls.note"]);
    expect(button(again)).toBeUndefined();
    expect(host.querySelector("[aria-live=polite]")!.textContent).toBe("HaGeZi Multi NORMAL: downloaded. AdGuard DNS filter: downloaded");
  });
  it("0 names of a downloaded list are “not read yet”, not an empty list", async () => {
    api.lists.mockResolvedValue(answer({ ...ready, names: 0 }, ready, 0));
    await mount();
    expect(states()[0]).toBe(en["dn.ls.unread"]);
    expect(names()[0]).toBe("—");
    expect(text()).not.toContain(en["dn.ls.notBuilt"]);
  });
  it("the first download: no numbers, and the domain check waits for a list", async () => {
    api.lists.mockResolvedValue(answer({ state: S.DOWNLOADING }, { state: S.DOWNLOADING }, 0));
    await mount();
    expect(states()).toEqual([en["dn.ls.loading"], en["dn.ls.loading"]]);
    expect(names()).toEqual(["—", "—"]);
    expect(text()).toContain(en["dn.ls.notBuilt"]);
    expect(field().disabled && off(button(en["dn.ck.go"]))).toBe(true);
    expect(text()).toContain(en["dn.ck.wait"]);
    // the poll brings the end of it
    api.lists.mockResolvedValue(answer(ready, { state: S.DOWNLOADING }));
    await pass(11_000);
    await settle();
    expect(states()).toEqual(["updated 2 h ago", en["dn.ls.loading"]]);
    expect(field().disabled).toBe(false);
  });
  it("not needed: says what they wait for", async () => {
    api.lists.mockResolvedValue(answer({ state: S.NOT_NEEDED }, { state: S.NOT_NEEDED }, 0));
    await mount();
    expect(states()).toEqual([en["dn.ls.off"], en["dn.ls.off"]]);
    expect(text()).toContain(en["dn.ls.unused"]);
    expect(button(again)).toBeUndefined();
  });

  it.each(["unreachable", "http_status", "too_large", "unreadable", "too_few_names", "canary", "shrunk"] as const)("failed over %s: why, that the last copy works, and the next try", async (code) => {
    api.lists.mockResolvedValue(answer(ready, failed(code)));
    await mount();
    expect(states()[1]).toBe(en["dn.ls.failed"]);
    expect(names()[1]).toBe("207,943");
    expect(why()).toBe(`${en[`dn.ls.why.${code}`]}. The copy of Dec 19 works, next try at 16:00`);
  });
  it("a list that could not be built keeps the last one working", async () => {
    api.lists.mockResolvedValue(answer(ready, failed("build_failed", { nextTryUnix: 0n })));
    await mount();
    expect(states()[1]).toBe(en["dn.ls.unbuilt"]);
    expect(why()).toBe(`${en["dn.ls.why.build_failed"]}. The copy of Dec 19 works`);
  });
  it("nothing was built since the start: the copy is not said to work", async () => {
    api.lists.mockResolvedValue(answer(ready, failed("build_failed"), 0));
    await mount();
    expect(why()).toBe(`${en["dn.ls.why.build_failed"]}, next try at 16:00`);
  });
  it.each([
    ["with an older copy", {}],
    ["without one", { names: 0, updatedUnix: 0n }],
  ])("not saved, %s: the nodes have the new list, and nothing says that the blocking does not work", async (_, more) => {
    api.lists.mockResolvedValue(answer(ready, failed("store_failed", more)));
    await mount();
    expect(states()[1]).toBe(en["dn.ls.unsaved"]);
    expect(why()).toBe(`${en["dn.ls.why.store_failed"]}, next try at 16:00`);
  });
  it("an unknown reason has common words, no copy is said, and a try on another day has its date", async () => {
    api.lists.mockResolvedValue(answer(ready, failed("brand_new", { names: 0, updatedUnix: 0n, nextTryUnix: at(15) })));
    await mount();
    expect(why()).toBe(`${en["dn.ls.why.other"]}. ${en["dn.ls.noCopy"]}, next try on Dec 23 at 03:00`);
  });
  it("a next try in the past is “soon”", async () => {
    api.lists.mockResolvedValue(answer(ready, failed("canary", { nextTryUnix: at(0) - 300n })));
    await mount();
    expect(why()).toContain(en["dn.ls.nextSoon"]);
    expect(why()).not.toMatch(/\d\d:\d\d/);
  });
  it.each([
    [1, "1 имя без повторов"],
    [3, "3 имени без повторов"],
    [5, "5 имён без повторов"],
  ])("counts %i in Russian", async (n, words) => {
    setLang("ru");
    api.lists.mockResolvedValue(answer(ready, ready, n));
    await mount();
    expect(text()).toContain(words);
  });
});

describe("Try again", () => {
  const old = answer(ready, failed("unreachable", { nextTryUnix: at(1) }));
  it.each([Role.HELPER, Role.READONLY])("is not for role %s, who sees the reason", async (role) => {
    api.lists.mockResolvedValue(old);
    await mount(role);
    expect(why()).toContain(en["dn.ls.why.unreachable"]);
    expect(button(again)).toBeUndefined();
  });
  it("does not show the old failure as a new one, then follows the download", async () => {
    api.lists.mockResolvedValue(old);
    await mount();
    expect(button(again)!.getAttribute("aria-label")).toBe("Try again: AdGuard DNS filter");
    const reads = api.lists.mock.calls.length;
    await click(again);
    expect(api.retry).toHaveBeenCalledTimes(1);
    expect(api.lists.mock.calls.length).toBeGreaterThan(reads); // at once, not with the next poll
    expect(states()[1]).toBe(en["dn.ls.asked"]);
    expect(why()).toBeUndefined();
    expect(off(button(again))).toBe(true);
    await pass(4_000); // still the old answer
    expect(states()[1]).toBe(en["dn.ls.asked"]);
    api.lists.mockResolvedValue(answer(ready, { ...failed(""), state: S.DOWNLOADING, nextTryUnix: 0n }));
    await pass(2_500);
    await settle();
    expect(states()[1]).toBe(en["dn.ls.loading"]);
    api.lists.mockResolvedValue(answer(ready, ready));
    await pass(11_000);
    await settle();
    expect(states()[1]).toBe("updated 2 h ago");
  });
  it("keeps the keyboard where it was: on the button while it waits, on the row once the download has taken the button away", async () => {
    api.lists.mockResolvedValue(old);
    await mount();
    act(() => button(again)!.focus());
    await click(again);
    expect(document.activeElement).toBe(button(again));
    api.lists.mockResolvedValue(answer(ready, { ...failed(""), state: S.DOWNLOADING, nextTryUnix: 0n }));
    await pass(2_500);
    await settle();
    expect(button(again)).toBeUndefined();
    expect(document.activeElement).toBe(host.querySelector("[data-list=adguard_dns]"));
  });
  it("takes no focus from the field the person has gone on to", async () => {
    api.lists.mockResolvedValue(old);
    await mount();
    await click(again);
    act(() => host.querySelector("textarea")!.focus());
    api.lists.mockResolvedValue(answer(ready, { ...failed(""), state: S.DOWNLOADING, nextTryUnix: 0n }));
    await pass(2_500);
    await settle();
    expect(button(again)).toBeUndefined();
    expect(document.activeElement).toBe(host.querySelector("textarea"));
  });
  it("shows a new failure at once: its next try is another one", async () => {
    api.lists.mockResolvedValue(old);
    await mount();
    await click(again);
    api.lists.mockResolvedValue(answer(ready, failed("unreachable", { nextTryUnix: at(1) + 60n })));
    await pass(2_500);
    await settle();
    expect(states()[1]).toBe(en["dn.ls.failed"]);
    expect(why()).toContain("next try at 13:01");
    expect(off(button(again))).toBe(false);
  });
  it("another reason with the same next try is a new failure too", async () => {
    api.lists.mockResolvedValue(old);
    await mount();
    await click(again);
    api.lists.mockResolvedValue(answer(ready, failed("canary", { nextTryUnix: at(1) })));
    await pass(2_500);
    await settle();
    expect(why()).toContain(en["dn.ls.why.canary"]);
  });
  it("waits a minute at most", async () => {
    api.lists.mockResolvedValue(old);
    await mount();
    await click(again);
    await pass(55_000);
    expect(states()[1]).toBe(en["dn.ls.asked"]);
    await pass(6_000);
    await settle();
    expect(states()[1]).toBe(en["dn.ls.failed"]);
    expect(off(button(again))).toBe(false);
    const reads = api.lists.mock.calls.length;
    await pass(9_000); // and the panel is asked no oftener than before
    expect(api.lists.mock.calls.length - reads).toBeLessThanOrEqual(1);
  });
  it("too soon: says so, and the failure stays", async () => {
    api.lists.mockResolvedValue(old);
    api.retry.mockRejectedValue(new ConnectError("adblock_retry_too_soon", Code.ResourceExhausted));
    await mount();
    await click(again);
    expect(text()).toContain(en["err.adblock_retry_too_soon"]);
    expect(states()[1]).toBe(en["dn.ls.failed"]);
    expect(why()).toContain(en["dn.ls.why.unreachable"]);
  });
});

describe("the domain check", () => {
  const V = AdblockVerdict;
  const says = (r: { domain?: string; verdict: AdblockVerdict; listId?: string; rule?: string }) => api.check.mockResolvedValue(create(CheckAdblockDomainResponseSchema, { domain: "ads.example.com", ...r }));
  const result = () => host.querySelector(".bl-res");
  it.each([
    ["by a list", { verdict: V.BLOCKED_BY_LIST, listId: "hagezi_normal", rule: "||ads.example.com^" }, "Blocked", "by the list HaGeZi Multi NORMAL", "||ads.example.com^"],
    ["by the owner's rule", { verdict: V.BLOCKED_BY_OWN_RULE, rule: "example.com" }, "Blocked", en["dn.ck.byRule"], "example.com"],
    ["not at all", { verdict: V.NOT_BLOCKED }, "Not blocked", en["dn.ck.none"], undefined],
    ["not, by an exception of a list", { verdict: V.ALLOWED_BY_LIST, listId: "adguard_dns", rule: "@@||ads.example.com^" }, "Not blocked", "an exception in the list AdGuard DNS filter", "@@||ads.example.com^"],
    ["not, by “Never block”", { verdict: V.ALLOWED_BY_OWN_RULE, rule: "example.com" }, "Not blocked", en["dn.ck.ruleLets"], "example.com"],
    ["not, as a name of the panel", { verdict: V.PROTECTED }, "Not blocked", en["dn.ck.safe"], undefined],
  ])("blocked %s", async (_, r, title, reason, rule) => {
    says(r);
    await mount();
    await ask("  ads.example.com ");
    expect(api.check).toHaveBeenCalledWith({ domain: "ads.example.com" });
    expect(result()!.querySelector("b")!.textContent).toBe(title);
    expect(result()!.querySelector("span")!.textContent).toBe(reason);
    expect(result()!.querySelector("code")?.textContent).toBe(rule);
    expect(result()!.querySelector("bdi")).toBeNull();
    expect(result()!.closest("[role=status]")).not.toBeNull();
    // a node looks where a name leads, unless it is blocked anyway or an exception covers it
    expect(text().includes(en["dn.ck.cname"])).toBe(r.verdict === V.NOT_BLOCKED || r.verdict === V.PROTECTED);
  });
  it.each([
    ["blocked by a list", { verdict: V.BLOCKED_BY_LIST, listId: "hagezi_normal" }, "allow", ["", "ads.example.com"]],
    ["blocked by the owner's rule", { verdict: V.BLOCKED_BY_OWN_RULE }, "allow", ["", "ads.example.com"]],
    ["not blocked", { verdict: V.NOT_BLOCKED }, "block", ["ads.example.org\nads.example.com", ""]],
    ["let through by a list", { verdict: V.ALLOWED_BY_LIST, listId: "adguard_dns" }, "block", ["ads.example.org\nads.example.com", ""]],
  ] as const)("%s: the owner puts the name into the other field, once, and saves it there", async (_, r, side, fields) => {
    says(r);
    await mount();
    await ask("ads.example.com");
    const link = () => host.querySelector<HTMLButtonElement>(".bl-nb");
    expect(link()!.textContent).toBe(en[`dn.bk.${side}`]);
    for (let i = 0; i < 2; i++) {
      await act(async () => link()!.click());
      expect([...host.querySelectorAll("textarea")].map((x) => x.value)).toEqual(side === "allow" ? ["ads.example.org", fields[1]] : fields);
    }
    const box = host.querySelectorAll("textarea")[side === "block" ? 0 : 1]!;
    expect(document.activeElement).toBe(box);
    expect(box.value.slice(box.selectionStart, box.selectionEnd)).toBe("ads.example.com");
    expect(api.save).not.toHaveBeenCalled();
    expect(off(button(en["subs.save"]))).toBe(false);
  });
  it.each([
    ["Never block already covers it", V.ALLOWED_BY_OWN_RULE, Role.OWNER],
    ["it is a name of the panel", V.PROTECTED, Role.OWNER],
    ["the rules are not theirs to change", V.NOT_BLOCKED, Role.HELPER],
  ])("offers no rule: %s", async (_, verdict, role) => {
    says({ verdict });
    await mount(role);
    await ask("ads.example.com");
    expect(result()).not.toBeNull();
    expect(host.querySelector(".bl-nb")).toBeNull();
  });
  it("an address of a page: names what was checked, “www.” with it, in its own script", async () => {
    says({ domain: "www.xn--80aanufhx.example", verdict: V.NOT_BLOCKED });
    await mount();
    await ask("https://www.реклама.example/path");
    expect(result()!.querySelector("bdi")!.textContent).toBe("www.реклама.example");
    // and that name goes into the rules, not the address that was typed
    await act(async () => host.querySelector<HTMLButtonElement>(".bl-nb")!.click());
    expect(host.querySelector("textarea")!.value).toBe("ads.example.org\nwww.реклама.example");
  });
  it.each([
    ["the owner's rule in its own script, as the rules show it", V.BLOCKED_BY_OWN_RULE, "", "реклама.example"],
    ["a line of a list as it stands there", V.BLOCKED_BY_LIST, "hagezi_normal", "xn--80aanufhx.example"],
  ])("shows %s", async (_, verdict, listId, shown) => {
    says({ domain: "xn--80aanufhx.example", verdict, listId, rule: "xn--80aanufhx.example" });
    await mount();
    await ask("реклама.example");
    expect(result()!.querySelector("code")!.textContent).toBe(shown);
  });
  it("a verdict of a newer panel gets the general error, not silence", async () => {
    says({ verdict: 99 as AdblockVerdict });
    await mount();
    await ask("ads.example.com");
    expect(host.querySelector(".bl-ck [role=status]")!.textContent).toBe(en["err.generic"]);
  });
  it("puts no name into the rules while they are being saved", async () => {
    says({ verdict: V.NOT_BLOCKED });
    api.save.mockReturnValue(new Promise(() => {}));
    await mount();
    await ask("ads.example.com");
    await write(host.querySelectorAll("textarea")[1]!, "shop.example.com");
    await click(en["subs.save"]);
    expect(api.save).toHaveBeenCalledTimes(1);
    await act(async () => host.querySelector<HTMLButtonElement>(".bl-nb")!.click());
    expect(host.querySelector("textarea")!.value).toBe("ads.example.org");
  });
  it("the answer goes when the name is changed, and an empty field asks nothing", async () => {
    says({ verdict: V.NOT_BLOCKED });
    await mount();
    await ask("ads.example.com");
    expect(result()).not.toBeNull();
    await write(field(), "ads.example.co");
    expect(result()).toBeNull();
    api.check.mockClear();
    await ask("  ");
    expect(api.check).not.toHaveBeenCalled();
  });
  it("the answer goes when the owner's rules change, the name stays", async () => {
    says({ verdict: V.NOT_BLOCKED });
    await mount();
    await ask("ads.example.com");
    api.rules.mockResolvedValue(create(GetResolverRulesResponseSchema, { rules: { block: ["example.com"], allow: [] }, version: "v2", supported: true }));
    await act(async () => void (await qc.refetchQueries({ queryKey: ["dns", "rules"] })));
    await settle();
    expect(result()).toBeNull();
    expect(field().value).toBe("ads.example.com");
  });
  it("an answer that comes after the rules have changed is not shown: it was about the old ones", async () => {
    let arrive = () => {};
    api.check.mockReturnValue(new Promise((done) => (arrive = () => done(create(CheckAdblockDomainResponseSchema, { domain: "ads.example.com", verdict: V.NOT_BLOCKED })))));
    await mount();
    await ask("ads.example.com");
    expect(field().readOnly).toBe(true); // the answer will be about this name
    api.rules.mockResolvedValue(create(GetResolverRulesResponseSchema, { rules: { block: ["example.com"], allow: [] }, version: "v2", supported: true }));
    await act(async () => void (await qc.refetchQueries({ queryKey: ["dns", "rules"] })));
    await settle(); // the screen has the new rules before the answer comes
    await act(async () => arrive());
    await settle();
    expect(result()).toBeNull();
    expect(off(button(en["dn.ck.go"]))).toBe(false);
  });
  it("nor is a refusal that comes after the rules have changed", async () => {
    let refuse = () => {};
    api.check.mockReturnValue(new Promise((_, no) => (refuse = () => no(new ConnectError("adblock_check_busy", Code.Aborted)))));
    await mount();
    await ask("ads.example.com");
    api.rules.mockResolvedValue(create(GetResolverRulesResponseSchema, { rules: { block: ["example.com"], allow: [] }, version: "v2", supported: true }));
    await act(async () => void (await qc.refetchQueries({ queryKey: ["dns", "rules"] })));
    await settle();
    await act(async () => refuse());
    await settle();
    expect(text()).not.toContain(en["err.adblock_check_busy"]);
    expect(off(button(en["dn.ck.go"]))).toBe(false);
  });
  it("not a name: said at the field", async () => {
    api.check.mockRejectedValue(new ConnectError("adblock_domain_invalid", Code.InvalidArgument));
    await mount();
    await ask("ads");
    expect(field().getAttribute("aria-invalid")).toBe("true");
    expect(document.getElementById(field().getAttribute("aria-describedby")!)!.textContent).toBe(en["err.adblock_domain_invalid"]);
    expect(button(again)).toBeUndefined();
  });
  it("another check is running: offers to try again, and that one answers", async () => {
    api.check.mockRejectedValueOnce(new ConnectError("adblock_check_busy", Code.Aborted));
    await mount();
    await ask("ads.example.com");
    expect(text()).toContain(en["err.adblock_check_busy"]);
    says({ verdict: V.NOT_BLOCKED });
    await click(again);
    expect(api.check).toHaveBeenCalledTimes(2);
    expect(text()).not.toContain(en["err.adblock_check_busy"]);
    expect(result()).not.toBeNull();
  });
  it.each([
    [new ConnectError("adblock_list_not_ready", Code.FailedPrecondition), en["err.adblock_list_not_ready"]],
    [new ConnectError("x", Code.Unavailable), en["err.network"]],
  ])("another failure is said in words: %s", async (e, words) => {
    api.check.mockRejectedValue(e);
    await mount();
    await ask("ads.example.com");
    expect(text()).toContain(words);
    expect(result()).toBeNull();
  });
  it.each([Role.HELPER, Role.READONLY])("role %s may ask too", async (role) => {
    says({ verdict: V.NOT_BLOCKED });
    await mount(role);
    await ask("ads.example.com");
    expect(result()).not.toBeNull();
  });
});

describe("a panel that does not answer these calls", () => {
  const rules = () => host.querySelector("textarea")!;
  it("an older one: the two lists as they were, no state and no domain check, nothing asked again", async () => {
    api.lists.mockRejectedValue(new ConnectError("x", Code.Unimplemented));
    await mount();
    expect(text()).toContain(en["dn.bk.always"]);
    expect(text()).toContain(en["dn.bk.broken"]);
    expect([...host.querySelectorAll(".bk-lr a")].map((a) => a.getAttribute("aria-label"))).toEqual(["HaGeZi Multi NORMAL", "AdGuard DNS filter"].map((list) => fill(en["dn.bk.sourceOf"], { list })));
    expect(states()).toEqual([]);
    expect(field()).toBeNull();
    expect(button(again)).toBeUndefined();
    expect(api.lists).toHaveBeenCalledTimes(1);
    await pass(60_000);
    expect(api.lists).toHaveBeenCalledTimes(1);
  });
  it("a failed read leaves the rules and the check, and can be tried again without losing what is typed", async () => {
    api.lists.mockRejectedValue(new ConnectError("x", Code.Unavailable));
    await mount();
    expect(text()).toContain(en["err.network"]);
    expect(text()).toContain(en["dn.bk.always"]);
    const reads = api.lists.mock.calls.length;
    await pass(30_000); // it waits for the person: the message would come and go
    expect(api.lists.mock.calls.length).toBe(reads);
    await write(rules(), "mine.example");
    await write(field(), "ads.example.com");
    let arrive: (a: unknown) => void = () => {};
    api.lists.mockImplementation(() => new Promise((done) => (arrive = done)));
    await click(again);
    expect(field().value).toBe("ads.example.com");
    await act(async () => arrive(answer(ready, ready)));
    await settle();
    expect(states()).toHaveLength(2);
    expect(rules().value).toBe("mine.example");
    expect(field().value).toBe("ads.example.com");
  });
  it("no domain check until it is known that the panel has one", async () => {
    api.lists.mockReturnValue(new Promise(() => {}));
    await mount();
    expect(rules().value).toBe("ads.example.org");
    expect(field()).toBeNull();
  });
  it("a later read that fails keeps the state on the screen", async () => {
    await mount();
    api.lists.mockRejectedValue(new ConnectError("x", Code.Unavailable));
    await act(async () => void (await qc.refetchQueries({ queryKey: adblockListsQuery.queryKey })));
    await settle();
    expect(states()).toHaveLength(2);
    expect(text()).not.toContain(en["err.network"]);
  });
});

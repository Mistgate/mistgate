import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { StepUpProvider } from "@/components/step-up";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { setLang, type Lang } from "@/i18n";
import { en } from "@/i18n/en";
import { userNotify } from "@/lib/api";
import { noticeSettingsQuery } from "@/lib/usernotify";
import { demoOf, frames, seeded, settingsData } from "../dev-kit-people-notify";
import { PeopleNotifyPage } from "./people-notify";

// Settings -> People notifications on the scenes' data: the six bot states, the kinds table, the roles, right to left.

// the scene's calls are put on this object by `seeded`
vi.mock("@/lib/api", () => ({ basepath: "/", auth: { me: () => Promise.resolve({}) }, userNotify: {}, nodes: {}, telegram: {} }));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, className, params: _p, search: _s, to: _t, ...rest }: { children?: ReactNode; className?: string; params?: unknown; search?: unknown; to?: string }) => (
    <a className={className} {...rest}>
      {children}
    </a>
  ),
  useSearch: () => ({}),
  useNavigate: () => vi.fn(),
}));

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});

let root: Root | null = null;
let host: HTMLDivElement | null = null;
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  localStorage.clear();
  setLang("en");
  document.body.innerHTML = "";
});

const settle = async () => {
  for (let i = 0; i < 8; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
};

async function draw(state: string, role = Role.OWNER) {
  host = document.createElement("div");
  host.className = "sx";
  document.body.append(host);
  root = createRoot(host);
  const qc = seeded(state, role);
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <StepUpProvider>
            <PeopleNotifyPage demo={demoOf(state)} />
          </StepUpProvider>
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  await settle();
  return qc;
}
async function clear() {
  await act(async () => root?.unmount());
  host?.remove();
  root = host = null;
}

const body = () => document.body.textContent ?? "";
const $ = (sel: string) => document.querySelector<HTMLElement>(sel);
const all = (sel: string) => [...document.querySelectorAll<HTMLElement>(sel)];
const row = (kind: string) => $(`.nt-kr[data-kind=${kind}]`)!;
const click = async (el: Element | null | undefined) => {
  expect(el).toBeTruthy();
  await act(async () => (el as HTMLElement).click());
  await settle();
};

describe("the bot card", () => {
  it("draws the six states of the board, the week's counts only where the bot runs", async () => {
    const heads: [string, string, boolean][] = [
      ["b0", en["pn.step1.t"], false],
      ["b1", en["pn.st.ok"], true],
      ["b2", en["pn.st.unauthorized"], true],
      ["b3", en["pn.st.unreachable"], true],
      ["b4", en["pn.st.conflict"], false],
      ["b5", en["pn.err.user_bot_same_as_owner"], false],
    ];
    for (const [state, text, counts] of heads) {
      await draw(state);
      expect(body(), state).toContain(text);
      expect(!!$(".nt-cnt"), state).toBe(counts);
      expect(body()).not.toMatch(/\bpn\.[a-z]/);
      await clear();
    }
  });

  it("b0 asks for the token, b2 asks for a new one; b1 offers the test and the change", async () => {
    await draw("b0");
    expect($("input[type=password]")).not.toBeNull();
    await clear();
    await draw("b2");
    expect($("input[type=password]")).not.toBeNull();
    await clear();
    await draw("b1");
    expect($("input[type=password]")).toBeNull();
    expect(all("button").map((b) => b.textContent)).toEqual(expect.arrayContaining([en["pn.test"], en["pn.replace"]]));
    expect($(".nt-bn [dir=ltr]")?.textContent).toBe("@example_people_bot");
  });
});

describe("the kinds table", () => {
  it("lists the 13 kinds in their four groups", async () => {
    await draw("b1");
    expect(all(".nt-kr")).toHaveLength(13);
    expect(all(".nt-kgn").map((n) => n.textContent)).toEqual(["5", "5", "2", "1"]);
  });

  it("a row sends its own patch: the mode, the sound, a channel", async () => {
    await draw("b1.closed");
    const spy = vi.fn(async (req: { kind: string }) => ({ kind: req.kind }));
    (userNotify as unknown as Record<string, unknown>).setUserNoticeKind = spy;
    await click([...row("expiry_soon").querySelectorAll("[role=radio]")].find((r) => r.textContent === en["pn.mode.ask"]));
    expect(spy).toHaveBeenLastCalledWith({ kind: "expiry_soon", mode: "ask" });
    await click(row("expired").querySelector(".nt-snd"));
    expect(spy).toHaveBeenLastCalledWith({ kind: "expired", loud: false });
    await click(row("restored").querySelector(`[aria-label="${en["pn.ch.tg"]}"]`));
    expect(spy).toHaveBeenLastCalledWith({ kind: "restored", channels: 2 });
  });

  it("marks the changed kinds and counts them on “Restore defaults”", async () => {
    await draw("b1.changed");
    expect(all(".nt-chg.on")).toHaveLength(3);
    expect(all("button").some((b) => b.textContent === en["pn.kinds.reset"].replace("{n}", "3"))).toBe(true);
    await clear();
    await draw("b1");
    expect(all(".nt-chg.on")).toHaveLength(0);
  });

  it("opens the fields of each kind of condition", async () => {
    const open = async (kind: string) => {
      await draw(`b1.open-${kind}`);
      const x = $(".nt-kx")!;
      expect(x, kind).not.toBeNull();
      return x;
    };
    expect((await open("expiry_soon")).textContent).toContain(en["pn.days.add"]);
    await clear();
    expect((await open("quota_warn")).querySelector<HTMLInputElement>("input")?.value).toBe("80");
    await clear();
    expect((await open("device_limit")).querySelector<HTMLInputElement>("input")?.value).toBe("1");
    await clear();
    expect((await open("device_removed")).querySelector("[role=switch]")).not.toBeNull();
    await clear();
    const fixed = await open("link_rotated");
    expect(fixed.querySelector(".nt-kxl input, .nt-kxl [role=switch]")).toBeNull();
    await clear();
    expect((await open("incident_all_down")).textContent).toContain(en["pn.inc.note"]);
  });
});

describe("roles and languages", () => {
  it("a helper sees everything and changes nothing", async () => {
    await draw("b1", Role.HELPER);
    expect(body()).toContain(en["pn.st.ok"]);
    expect(all("button").some((b) => b.textContent === en["pn.test"] || b.textContent === en["pn.replace"])).toBe(false);
    expect(row("expiry_soon").querySelector<HTMLButtonElement>(".nt-snd")?.disabled).toBe(true);
    await clear();
    await draw("b0", Role.READONLY);
    expect(body()).toContain(en["pn.ownerOnly"]);
    expect($("input[type=password]")).toBeNull();
  });

  it("every scene draws in every language with no raw key; fa runs right to left", async () => {
    const states = [...new Set(frames.map((f) => f.state))].filter((s) => s !== "load" && s !== "err");
    for (const lang of ["ru", "zh", "fa", "tr"] as Lang[]) {
      for (const state of states) {
        setLang(lang);
        await draw(state);
        expect(body(), `${lang} ${state}`).not.toMatch(/\bpn\.[a-z]/);
        expect(body()).not.toContain("undefined");
        await clear();
      }
    }
    setLang("fa");
    expect(document.documentElement.dir).toBe("rtl");
  }, 120_000);

  it("the preview's text takes its own direction, not the one the bot's Latin name would give the bubble", async () => {
    await draw("b1.open-expiry_soon");
    const bubble = $("[data-testid=pn-preview]")!;
    expect(bubble.hasAttribute("dir")).toBe(false);
    const text = bubble.querySelector("[dir=auto]");
    expect(text?.textContent).not.toBe("");
    expect(text?.closest("[data-testid=pn-preview]")).toBe(bubble);
  });
});

// the calls of the panel a test answers itself
const calls = () => userNotify as unknown as Record<string, unknown>;
/** Types into a field the way a person does, then leaves it (a number field saves on blur). */
async function typeIn(el: HTMLInputElement, text: string, leave = true) {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(el, text);
    el.dispatchEvent(new Event("input", { bubbles: true }));
    if (leave) el.dispatchEvent(new FocusEvent("focusout", { bubbles: true }));
  });
}

describe("what the changes leave behind", () => {
  it("the bot token leaves the field and the mutation cache, saved or refused", async () => {
    const token = "123456789:AAH-abcdefghijklmnopqrstuvwxyz012345";
    for (const refused of [false, true]) {
      const qc = await draw("b0");
      calls().setUserBot = vi.fn(async () => {
        if (refused) throw new ConnectError("telegram_unauthorized", Code.FailedPrecondition);
        return { bot: {}, droppedChats: 0 };
      });
      const input = $("input[type=password]") as HTMLInputElement;
      await typeIn(input, token, false);
      await act(async () => input.form!.requestSubmit());
      await settle();
      expect(calls().setUserBot, `refused ${refused}`).toHaveBeenCalledWith({ token });
      expect(JSON.stringify(qc.getMutationCache().getAll().map((m) => m.state.variables))).not.toContain(token);
      expect(($("input[type=password]") as HTMLInputElement | null)?.value ?? "").toBe("");
      await clear();
    }
  });

  it("two quick changes of the failures both save, each against the stored value the one before left", async () => {
    const base = settingsData(new Set(["b1"]));
    let { storedJson: stored, ...server } = base.incidents;
    const apply = vi.fn(async ({ incidents }: { incidents: { value: typeof server; storedJson: string } }) => {
      await new Promise((r) => setTimeout(r, 5));
      if (incidents.storedJson !== stored) throw new ConnectError("plan_stale", Code.FailedPrecondition);
      server = { ...incidents.value };
      stored = JSON.stringify(server);
      return {};
    });
    await draw("b1.closed");
    calls().applyUserNoticeChanges = apply;
    calls().getUserNoticeSettings = async () => ({ ...base, incidents: { ...server, storedJson: stored } });
    const [open, recover] = all(".nt-num") as HTMLInputElement[];
    await typeIn(open!, "15");
    await typeIn(recover!, "7");
    for (let i = 0; i < 6; i++) await settle();
    expect(apply).toHaveBeenCalledTimes(2);
    expect(await Promise.allSettled(apply.mock.results.map((r) => r.value))).toEqual([expect.objectContaining({ status: "fulfilled" }), expect.objectContaining({ status: "fulfilled" })]);
    expect(server).toMatchObject({ openAfterMin: 15, recoverMin: 7 });
  });

  it("the pause between broadcasts saves whole against its stored value, within 0..1440, and only for the owner", async () => {
    const gapField = () => all(".pp-row").find((r) => r.querySelector(".pp-lb b")?.textContent === en["pn.gap.l"])!.querySelector<HTMLInputElement>(".nt-num")!;
    await draw("b1.closed");
    const apply = vi.fn(async () => ({}));
    calls().applyUserNoticeChanges = apply;
    expect(gapField().value).toBe("10");
    await typeIn(gapField(), "1441");
    await settle();
    expect(apply).not.toHaveBeenCalled();
    await typeIn(gapField(), "0");
    for (let i = 0; i < 4; i++) await settle();
    expect(apply).toHaveBeenCalledWith({ broadcast: { value: { gapMin: 0 }, storedJson: "" } });
    await clear();

    await draw("b1.closed", Role.HELPER);
    expect(gapField().disabled).toBe(true);
  });

  it("a refused change goes back to what was on screen even when the read after it fails too", async () => {
    const qc = await draw("b1.closed");
    calls().setUserNoticeKind = vi.fn(async () => {
      throw new ConnectError("plan_stale", Code.FailedPrecondition);
    });
    calls().getUserNoticeSettings = vi.fn(async () => {
      throw new ConnectError("unavailable", Code.Unavailable);
    });
    await click([...row("expiry_soon").querySelectorAll("[role=radio]")].find((r) => r.textContent === en["pn.mode.ask"]));
    for (let i = 0; i < 4; i++) await settle();
    expect(calls().setUserNoticeKind).toHaveBeenCalled();
    expect(row("expiry_soon").querySelector("[role=radio][aria-checked=true]")?.textContent).toBe(en["pn.mode.auto"]);
    expect(qc.getQueryData(noticeSettingsQuery.queryKey)?.kinds.find((k) => k.kind === "expiry_soon")?.value?.mode).toBe("auto");
  });
});

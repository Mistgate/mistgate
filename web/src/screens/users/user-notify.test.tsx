import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { langs, setLang } from "@/i18n";
import { userNotify } from "@/lib/api";
import { personChatsQuery, personOffQuery, type PersonChats } from "@/lib/usernotify";
import { cacheOf, sceneDetail } from "../dev-kit-user";
import { notifyDemoOf } from "../dev-kit-user-notify";
import { UserDetail } from "./user-detail";
import { outcomeOf } from "./user-notify";
import { dictionaries, fill, pickForm } from "@/i18n";
import type { Tx } from "./t";

// The person's tab "Notifications" on the scenes' made-up data (the board's u0-u4): what each state says, the history's words for each
// channel, who may press what, and every language without a bare key.

vi.mock("@/lib/api", () => ({ basepath: "/", auth: { me: () => Promise.resolve({}) }, users: {}, userNotify: {}, instance: { encodeQr: () => new Promise(() => {}) } }));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, className }: { children?: ReactNode; className?: string }) => <a className={className}>{children}</a>,
  useBlocker: () => ({ status: "idle" }),
  useSearch: () => ({}),
  useParams: () => ({}),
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
  document.body.innerHTML = "";
  setLang("en");
});

async function draw(nt: string, role = Role.OWNER, prep?: (qc: QueryClient) => void) {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = cacheOf({ state: "ok", tab: "notify", role, ui: "", nt });
  prep?.(qc);
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <UserDetail data={sceneDetail("ok", nt)} scene={{ tab: "notify", notify: notifyDemoOf(nt) }} />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  await settle();
  return qc;
}
const settle = async () => {
  for (let i = 0; i < 4; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
};
const click = async (el: Element | null | undefined) => {
  await act(async () => (el as HTMLElement).click());
  await settle();
};
const text = () => document.body.textContent ?? "";
const buttons = () => [...host!.querySelectorAll("button")].map((b) => b.textContent?.trim());
const chips = () => [...host!.querySelectorAll(".nt-och")].map((c) => c.textContent);

describe("the person's tab Notifications", () => {
  it("u0: no bot for people, the way to the settings for the owner, the app alone", async () => {
    await draw("u0");
    expect(text()).toContain("The bot for people is not connected");
    expect(text()).toContain("Connect the bot in settings");
    expect(text()).toContain("1 of 3 get them");
    const devs = [...host!.querySelectorAll(".nt-dv")].map((d) => [d.className.split(" ").at(-1), d.textContent]);
    expect(devs.slice(0, 3)).toEqual([
      ["ok", "Desktop-Alicegets them"],
      ["warn", "iPhone 15notifications off on the phone"],
      ["mut", "Pixel 8old version: announcements only"],
    ]);
    expect(devs.slice(3).every(([look, t]) => look === "none" && t!.endsWith("without the Mistgate app"))).toBe(true);
    expect(text()).toContain("Nothing sent yet");
  });

  it("u1: not linked: the link to make, and what Telegram will know", async () => {
    await draw("u1");
    expect(text()).toContain("alice has not connected Telegram yet");
    expect(buttons()).toContain("Create a link for alice");
    expect(text()).toContain("Telegram will know that alice uses this service");
    expect(host!.querySelector(".nt-seg")).toBeNull(); // nothing sent yet: no filter
  });

  it("u2: the link handed out: shortened, the time left counting down, once", async () => {
    await draw("u2");
    expect(host!.querySelector(".nt-url code")?.textContent).toBe("t.me/example_people_bot?start=7Qk2…mZ9");
    const left = () => host!.querySelector(".nt-tm b")?.textContent ?? "";
    expect(left()).toMatch(/^14:(3[0-2]|29)$/);
    const was = left();
    await act(async () => void (await new Promise((r) => setTimeout(r, 1100))));
    expect(left()).not.toBe(was);
    expect(text()).toContain("waiting for the link");
    expect(buttons()).toContain("Cancel the link");
  });

  it("u2 after a reload: the link is gone, until when it works, make it again", async () => {
    await draw("u2.reload");
    expect(host!.querySelector(".nt-url")).toBeNull();
    expect(text()).toContain("A link was created and is valid until");
    expect(buttons()).toEqual(expect.arrayContaining(["Create again", "Cancel the link"]));
  });

  it("u3: the chats and the history in plain words for each channel", async () => {
    await draw("u3");
    expect(text()).toContain("2 of 3 connected");
    expect(text()).toContain("announcements off");
    expect(text()).toContain("You can connect 1 more Telegram");
    expect(chips()).toEqual([
      "Telegram, 2 chats",
      "App",
      expect.stringMatching(/^Telegram: message updated at \d\d:\d\d$/),
      "App",
      "Telegram: not delivered after 8 attempts",
      "The app shows the traffic itself",
      "Draft: you pressed “Don’t send”, nothing went out",
      "App: 2 devices of 3 took it",
      "Telegram was not connected then",
    ]);
    expect(host!.querySelectorAll(".nt-ev.bad")).toHaveLength(1);
    expect(text()).toContain("Failure: de1, nl1");
    expect(text()).toContain("Broadcast “Maintenance on Saturday”");
    expect(host!.querySelector(".nt-seg")?.textContent).toBe("AllNot delivered · 1");
    expect(text()).toContain("· as everywhere");
  });

  it("the history's Not delivered: only the failed one; with none failed, everything was delivered", async () => {
    await draw("u3.nd");
    expect(host!.querySelectorAll(".nt-ev")).toHaveLength(1);
    expect(chips()[0]).toBe("Telegram: not delivered after 8 attempts");
    act(() => root?.unmount());
    host?.remove();
    await draw("u3.nd.fine");
    expect(host!.querySelectorAll(".nt-ev")).toHaveLength(0);
    expect(text()).toContain("Everything was delivered");
  });

  it("u4: every place taken: said so, the link button off", async () => {
    await draw("u4");
    expect(text()).toContain("3 of 3 connected. To add another, disconnect a chat or raise the limit for alice");
    const link = [...host!.querySelectorAll<HTMLButtonElement>(".nt-cf button")].find((b) => b.textContent === "Link to connect");
    expect(link?.disabled).toBe(true);
  });

  it("alice's own limit says the limit of everybody beside it", async () => {
    await draw("u3.own");
    expect(host!.querySelector(".nt-ov span .mono")?.textContent).toBe("5");
    expect(text()).toContain("· everywhere else 3");
  });

  it("a helper links and looks after the chats, not alice's own settings; an observer reads", async () => {
    await draw("u3", Role.HELPER);
    expect(buttons()).toEqual(expect.arrayContaining(["Test", "Disconnect", "Link to connect"]));
    expect(buttons()).not.toContain("Change");
    expect(buttons()).not.toContain("Add");
    expect(host!.querySelector(".nt-ov .up-tag button")).toBeNull();
    act(() => root?.unmount());
    host?.remove();
    await draw("u3", Role.READONLY);
    expect(buttons()).not.toContain("Test");
    expect(buttons()).not.toContain("Link to connect");
    act(() => root?.unmount());
    host?.remove();
    await draw("u1", Role.READONLY);
    expect(buttons()).not.toContain("Create a link for alice");
    expect(text()).toContain("after the password");
    expect(text()).not.toContain("forward it to alice");
  });

  it("the windows: the limit with the way back to everybody's, the kinds to switch off", async () => {
    await draw("u3.own.limit");
    expect(text()).toContain("How many chats alice can connect. Everywhere else: 3");
    expect(text()).toContain("As everywhere (3)");
    act(() => root?.unmount());
    host?.remove();
    await draw("u3.add");
    expect(text()).toContain("Turn off for alice");
    expect(document.body.querySelectorAll(".nt-kl > div")).toHaveLength(12); // the torrents are off already
  });

  it.each(langs)("%s: every string is there", async (lang) => {
    setLang(lang);
    for (const nt of ["u0", "u1", "u2", "u2.reload", "u3", "u3.nd.fine", "u4", "u3.own.limit", "u3.add"]) {
      await draw(nt);
      expect(text()).not.toMatch(/\b(un|pn|up)\.[a-z]+\.\w+/);
      expect(text()).not.toContain("undefined");
      act(() => root?.unmount());
      host?.remove();
      document.body.innerHTML = "";
    }
    if (lang === "fa") expect(document.documentElement.dir).toBe("rtl");
  });

  it("a row the app alone carried (#122) is the app's, never not delivered", () => {
    const en = dictionaries.en as Record<string, string>;
    const t = Object.assign((k: string, v?: Record<string, string | number>) => fill(en[k] ?? k, v, false), { n: (k: string, c: number, v?: Record<string, string | number>) => fill(pickForm(en[k] ?? k, c, "en"), { n: c, ...v }, false) }) as unknown as Tx;
    const fmt = { clock: () => "12:00" } as never;
    const row = (result: string, appTaken: number) => ({ notice: { id: "n", userId: "u", kind: "incident_all_down", createdUnix: 1, doneUnix: 2, result, approval: "", channels: 2, loud: false, telegramSent: 0, appTaken, attempts: 0 }, text: "", nodes: [], restoredUnix: 0, wantedChannels: 2 });
    expect(outcomeOf(row("dropped", 2), t, fmt, 3)).toEqual({ tone: "", chips: [{ tone: "ok", text: "App: 2 devices of 3 took it" }] });
    expect(outcomeOf(row("dropped", 0), t, fmt, 3)).toEqual({ tone: "", chips: [{ tone: "mut", text: "App: no device has taken it yet" }] });
  });

  it("the code of a link is kept only for the server's own pending link, and nowhere else", async () => {
    const CHATS = personChatsQuery("usr_alice").queryKey;
    const pending = async (qc: QueryClient, unix: number) => {
      act(() => void qc.setQueryData<PersonChats>(CHATS, (c) => c && { ...c, pendingExpiresUnix: unix }));
      await settle();
    };
    // made here: the code shows, and the mutation no longer holds it
    let qc = await draw("u1");
    await click([...host!.querySelectorAll("button")].find((b) => b.textContent === "Create a link for alice"));
    expect(host!.querySelector(".nt-url code")?.textContent).toContain("t.me/example_people_bot?start=");
    expect(qc.getMutationCache().getAll().some((m) => JSON.stringify(m.state.data ?? null).includes("start="))).toBe(false);
    // another admin made a new link: this tab's old code is gone for good, even when the old expiry comes back
    const mine = qc.getQueryData<PersonChats>(CHATS)!.pendingExpiresUnix;
    await pending(qc, mine + 7);
    expect(host!.querySelector(".nt-url")).toBeNull();
    expect(text()).toContain("A link was created and is valid until");
    await pending(qc, mine);
    expect(host!.querySelector(".nt-url")).toBeNull();
    act(() => root?.unmount());
    host?.remove();
    // the person opened it (or it was withdrawn): the server says nothing is pending, the code is dropped
    qc = await draw("u2");
    expect(host!.querySelector(".nt-url")).not.toBeNull();
    await pending(qc, 0);
    expect(host!.querySelector(".nt-url")).toBeNull();
    expect(text()).toContain("Create a link for alice");
  });

  it("what is off for alice changes only once it is read, and a save keeps what was off", async () => {
    const OFF = personOffQuery("usr_alice").queryKey;
    await draw("u3", Role.OWNER, (qc) => {
      qc.removeQueries({ queryKey: OFF });
      (userNotify as unknown as Record<string, unknown>).getUserNoticeOverrides = () => new Promise(() => {}); // a slow read
    });
    expect(text()).toContain("Loading");
    expect(buttons()).not.toContain("Add");
    expect(host!.querySelector(".nt-ov .up-tag button")).toBeNull();
    act(() => root?.unmount());
    host?.remove();
    document.body.innerHTML = "";

    await draw("u3.add");
    const save = vi.fn(async ({ kinds }: { kinds: string[] }) => ({ off: kinds, storedJson: "" }));
    (userNotify as unknown as Record<string, unknown>).setUserNoticeOff = save;
    await click([...document.body.querySelectorAll(".nt-kl > div")].find((r) => r.textContent?.includes("Term ends soon")));
    await click([...document.body.querySelectorAll("button")].find((b) => b.textContent === "Turn off"));
    expect(save).toHaveBeenCalledWith(expect.objectContaining({ userId: "usr_alice", kinds: ["expiry_soon", "torrent"] }));
  });
});
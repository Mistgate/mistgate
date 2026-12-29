import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { act, useState, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { App } from "@/gen/mistgate/admin/v1/common_pb";
import { GetSubscriptionLinkResponseSchema, PagePasswordAction, PagePasswordState } from "@/gen/mistgate/admin/v1/user_pb";
import { ToastProvider } from "@/components/ui/toast";
import { hideForTest, hideMessage, reveal, veilText } from "@/lib/private";
import { demoQr } from "@/lib/qr-demo";
import { LinkModal, type LinkTarget } from "./link-modal";
import { PagePasswordBlock, usePagePassword } from "./page-password";

const getSubscriptionLink = vi.fn();
const getSubscriptionSettings = vi.fn();
const updateUser = vi.fn();
const encodeQr = vi.fn();
vi.mock("@/lib/api", async (orig) => ({
  ...(await orig<object>()),
  users: { getSubscriptionLink: (...a: unknown[]) => getSubscriptionLink(...a), updateUser: (...a: unknown[]) => updateUser(...a) },
  subscriptions: { getSubscriptionSettings: (...a: unknown[]) => getSubscriptionSettings(...a) },
  instance: { encodeQr: async (req: { text: string }) => encodeQr(req.text) },
}));
// no router in the test: a link is an anchor that carries its target
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, params, search, className }: { children?: ReactNode; to: string; params?: object; search?: object; className?: string }) => (
    <a href={to} data-params={JSON.stringify(params ?? {})} data-search={JSON.stringify(search ?? {})} className={className}>
      {children}
    </a>
  ),
}));

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});

let root: Root | null = null;
let host: HTMLDivElement | null = null;
const onClose = vi.fn();
const written: string[] = [];
const shared: unknown[] = [];
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  getSubscriptionLink.mockReset();
  updateUser.mockReset();
  encodeQr.mockReset();
  onClose.mockReset();
  written.length = 0;
  shared.length = 0;
  delete (navigator as { share?: unknown }).share;
});

// the block of the person's card or of their row in the list, under the window: it changes the same password
function Card() {
  return <div data-card=""><PagePasswordBlock pw={usePagePassword("usr_1")} open={false} password="old1-old2" /></div>;
}

async function mount(props: { initialUrl?: string; initialPassword?: string; amnezia?: boolean; target?: Partial<LinkTarget>; card?: boolean } = {}) {
  const { amnezia = false, target: over, card, ...rest } = props;
  Object.assign(navigator, { clipboard: { writeText: (s: string) => (written.push(s), Promise.resolve()) } });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const target: LinkTarget = { id: "usr_1", name: "carol", happ: true, amnezia, ...over };
  const render = async (more?: Partial<LinkTarget> | null) => {
    await act(async () => root!.render(<QueryClientProvider client={qc}><ToastProvider>{card && <Card />}<LinkModal target={more === null ? null : { ...target, ...more }} onClose={onClose} {...rest} /></ToastProvider></QueryClientProvider>));
    for (let i = 0; i < 3; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
  };
  await render();
  return render;
}
const text = () => document.body.textContent ?? "";
const button = (label: string) => [...document.querySelectorAll("button")].find((b) => b.textContent?.trim() === label);
const byLabel = (label: string) => document.querySelector(`[aria-label='${label}']`);
const click = (b: Element | undefined | null) => act(async () => void b?.dispatchEvent(new MouseEvent("click", { bubbles: true })));
const settle = async () => {
  for (let i = 0; i < 3; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
};

const url = "https://sub.example.com/p/TOKEN";
const question = () => document.querySelector("[role=alertdialog]");
const inQuestion = (label: string) => [...(question()?.querySelectorAll("button") ?? [])].find((b) => b.textContent === label);
const items = () => [...document.querySelectorAll<HTMLElement>("[role=menuitem]")];
/** The menu of the password, opened, and its item clicked: only the question comes of it. */
const pwMenu = async (label: string, host: ParentNode = document.querySelector("[role=dialog]")!) => {
  await click(host.querySelector("[aria-label='Password actions']"));
  await click(items().find((i) => i.textContent === label));
  await settle();
};
const key = (k: string) => act(async () => void (document.activeElement ?? document.body).dispatchEvent(new KeyboardEvent("keydown", { key: k, bubbles: true, cancelable: true })));
const stage = () => document.querySelector("[data-stage]")?.getAttribute("data-stage");

describe("the link modal and the page password", () => {
  it("shows the page password next to the link; the primary button copies a ready-to-send message with both", async () => {
    getSubscriptionLink.mockResolvedValue({ url, pagePassword: "k3m9-x7pq" });
    await mount();
    expect(text()).toContain("Page password");
    expect(text()).toContain("k3m9-x7pq");

    await click(button("Copy to send"));
    expect(written).toEqual([`Your link: ${url}\nPage password: k3m9-x7pq`]);
    expect(button("Copied")).toBeDefined();
  });

  it("copies the password alone and the link alone from the icon buttons, and confirms with Copied", async () => {
    getSubscriptionLink.mockResolvedValue({ url, pagePassword: "k3m9-x7pq" });
    await mount();
    expect(byLabel("Copy the page password")?.getAttribute("title")).toBe("Copy the page password");
    await click(byLabel("Copy the page password"));
    expect(byLabel("Copied")).not.toBeNull();
    await click(byLabel("Copy the link"));
    expect(written).toEqual(["k3m9-x7pq", url]);
  });

  it("never truncates the password; the link is cut in the middle and keeps its tail", async () => {
    const long = "https://sub.example.com/p/Y4pt5Qm8ZrLw3VcXnB7d2Ke9HsAf";
    await mount({ initialUrl: long, initialPassword: "rrgu-k3m9" });
    const pw = [...document.querySelectorAll("code")].find((s) => s.textContent === "rrgu-k3m9")!;
    expect(pw).toBeDefined();
    for (let el: Element | null = pw; el && el.getAttribute("role") !== "dialog"; el = el.parentElement) {
      expect(el.className).not.toMatch(/truncate|text-ellipsis|overflow-hidden|snd-lk/); // .snd-lk is the class that cuts
    }
    const tail = [...document.querySelectorAll("span")].find((s) => s.textContent === long.slice(-10))!;
    expect(tail).toBeDefined();
    expect(tail.className).not.toContain("truncate");
    expect(tail.parentElement!.className).toContain("snd-lk");
    expect(tail).toBe(tail.parentElement!.lastElementChild); // the start is what shrinks
    expect(text()).toContain(long);
  });

  it("right after creating a user it uses what the create call returned and asks for nothing", async () => {
    await mount({ initialUrl: url, initialPassword: "aaaa-2345" });
    expect(getSubscriptionLink).not.toHaveBeenCalled();
    expect(text()).toContain("aaaa-2345");
  });

  it("without a password because the instance asks for none, the row says the passwords are off for everyone and leads to the setting, and the primary button copies just the link", async () => {
    getSubscriptionLink.mockResolvedValue({ url, pagePassword: "" });
    await mount();
    expect(text()).toContain("Page password");
    expect(text()).toContain("Page passwords are switched off for everyone");
    expect(document.querySelector<HTMLAnchorElement>("a[href='/subscriptions']")?.dataset.search).toBe(JSON.stringify({ tab: "page" }));
    expect(button("Bring the password back")).toBeUndefined();
    expect(byLabel("Password actions")).toBeNull();
    expect(byLabel("Copy the page password")).toBeNull();
    expect(text()).toContain("Send the link in a private message");
    expect(text()).not.toContain("carry the link and the password");
    await click(button("Copy to send"));
    expect(written).toEqual([url]);
  });

  it("with a password says what the message carries", async () => {
    await mount({ initialUrl: url, initialPassword: "aaaa-2345" });
    expect(text()).toContain("The message will carry the link and the password. Send it in a private message");
  });

  it("explains how it works in a disclosure of three steps, the Amnezia one only for a user who has Amnezia", async () => {
    await mount({ initialUrl: url, initialPassword: "aaaa-2345" });
    expect(document.querySelector("details summary")?.textContent).toContain("How it works");
    expect(document.querySelectorAll("details ol li")).toHaveLength(2);
    expect(text()).toContain("The person opens the link on the device");
    expect(text()).not.toContain("For AmneziaVPN, makes a key");
    act(() => root?.unmount());
    host?.remove();
    await mount({ initialUrl: url, initialPassword: "aaaa-2345", amnezia: true });
    expect(document.querySelectorAll("details ol li")).toHaveLength(3);
    expect(text()).toContain("For AmneziaVPN, makes a key for the device on the same page");
  });

  it("opens with the person's avatar, name and what the page is, and the page and the new link in the footer", async () => {
    await mount({ initialUrl: url, initialPassword: "aaaa-2345" });
    const dialog = document.querySelector("[role=dialog]")!;
    expect(dialog.querySelector("h2")?.textContent).toBe("carol");
    expect(dialog.textContent).toContain("Subscription: opens in an app on the link");
    expect(dialog.querySelector<HTMLAnchorElement>("a[href='" + url + "']")?.textContent).toBe("Open the page");
    expect(button("New link")).toBeDefined();
  });

  it("offers Share only where the browser has it, with the same message", async () => {
    await mount({ initialUrl: url, initialPassword: "aaaa-2345" });
    expect(byLabel("Share")).toBeNull();
    act(() => root?.unmount());
    host?.remove();

    Object.assign(navigator, { share: (d: unknown) => (shared.push(d), Promise.resolve()) });
    await mount({ initialUrl: url, initialPassword: "aaaa-2345" });
    await click(byLabel("Share"));
    expect(shared).toEqual([{ text: `Your link: ${url}
Page password: aaaa-2345` }]);
    expect(written).toEqual([]);
  });

  it("a share that fails after the link has changed copies the link of now, or nothing while there is none", async () => {
    let fail: (e: Error) => void = () => {};
    Object.assign(navigator, { share: () => new Promise((_, no) => (fail = no)) });
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      await mount({ initialUrl: url, initialPassword: "aaaa-2345" });
      await click(byLabel("Share"));
      getSubscriptionLink.mockResolvedValue({ url: `${url}2`, pagePassword: "bbbb-2345" });
      await act(async () => void (await vi.advanceTimersByTimeAsync(10_000)));
      await act(async () => fail(new Error("no target")));
      expect(written).toEqual([`Your link: ${url}2\nPage password: bbbb-2345`]);
      await click(byLabel("Share"));
      getSubscriptionLink.mockReturnValue(new Promise(() => {}));
      await click(button("New link"));
      await click(button("Replace"));
      await act(async () => fail(new Error("no target")));
      expect(written.length).toBe(1);
    } finally {
      vi.useRealTimers();
    }
  });

  it("a share that fails after the window was closed copies nothing", async () => {
    let fail: (e: Error) => void = () => {};
    Object.assign(navigator, { share: () => new Promise((_, no) => (fail = no)) });
    const render = await mount({ initialUrl: url, initialPassword: "aaaa-2345" });
    await click(byLabel("Share"));
    await render(null);
    await act(async () => fail(new Error("no target")));
    expect(written).toEqual([]);
    expect(document.querySelector("[data-toast-viewport]")?.textContent).toContain("Could not copy");
  });

  it("a new link asks first, in the window, and only the confirmation issues it, shows the new password and says the old link is gone", async () => {
    getSubscriptionLink.mockImplementation(async (req: { rotate?: boolean }) => (req.rotate ? { url: `${url}2`, pagePassword: "new1-new2" } : { url, pagePassword: "old1-old2" }));
    await mount();
    expect(text()).toContain("old1-old2");

    await click(button("New link"));
    const ask = question()!;
    expect(ask.textContent).toContain("Replace the link?");
    expect(ask.closest("[data-stage]")?.querySelector("[role=img]")).toBeNull(); // in the place of the QR
    // a password page: the new link brings a new password
    expect(ask.textContent).toContain("the page password changes with it");
    expect(document.querySelectorAll("[role=dialog]")).toHaveLength(1);
    expect(button("New link")?.getAttribute("aria-disabled")).toBe("true");
    expect(getSubscriptionLink).not.toHaveBeenCalledWith({ userId: "usr_1", rotate: true });

    await click(button("Cancel"));
    await settle();
    expect(question()).toBeNull();
    expect(getSubscriptionLink).not.toHaveBeenCalledWith({ userId: "usr_1", rotate: true });
    expect(text()).toContain("old1-old2");

    await click(button("New link"));
    await click(button("Replace"));
    await settle();
    expect(getSubscriptionLink).toHaveBeenLastCalledWith({ userId: "usr_1", rotate: true });
    expect(text()).toContain("new1-new2");
    expect(text()).not.toContain("old1-old2");
    expect(question()).toBeNull();
    expect(text()).toContain("Link replaced. The old one no longer works");
  });

  it("says of the last change only: a new password after a new link, and a new link after a new password", async () => {
    const both = (n: number) => ({ url: `${url}${n}`, pagePassword: `new${n}-word` });
    getSubscriptionLink.mockResolvedValue(both(1));
    updateUser.mockResolvedValue({});
    await mount();
    const replace = async () => {
      await click(button("New link"));
      await click(button("Replace"));
      await settle();
    };
    const fresh = "A new password. The old one no longer works";
    await replace();
    expect(text()).toContain("Link replaced");
    await pwMenu("Change password");
    await click(inQuestion("Change"));
    await settle();
    expect(text()).toContain(fresh);
    expect(text()).not.toContain("Link replaced");
    await replace();
    expect(text()).toContain("Link replaced");
    expect(text()).not.toContain(fresh);
  });

  it("a page without a password asks about the link alone", async () => {
    getSubscriptionLink.mockResolvedValue({ url, pagePassword: "" });
    await mount();
    await click(button("New link"));
    expect(question()?.textContent).toContain("A new link replaces the old one at once. Everyone who had the old one needs the new one");
  });
});

describe("the page password in the window", () => {
  const link = (pagePassword: string) => ({ url, pagePassword });

  it("changes it only after the question, shows the new one with the hint, and puts it into the message", async () => {
    getSubscriptionLink.mockResolvedValue(link("old1-old2"));
    updateUser.mockResolvedValue({ user: { id: "usr_1", pageOpen: false } });
    await mount();
    await pwMenu("Change password");
    expect(question()?.textContent).toContain("Change the page password?");
    expect(question()?.textContent).toContain("The link and the apps stay as they are");
    expect(updateUser).not.toHaveBeenCalled();
    await click(button("Cancel"));
    expect(question()).toBeNull();
    expect(updateUser).not.toHaveBeenCalled();

    getSubscriptionLink.mockResolvedValue(link("new1-new2"));
    await pwMenu("Change password");
    await click(inQuestion("Change"));
    await settle();
    expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", pagePasswordAction: PagePasswordAction.CHANGE });
    expect(text()).toContain("new1-new2");
    expect(text()).not.toContain("old1-old2");
    expect(text()).toContain("A new password. The old one no longer works");
    await click(button("Copy to send"));
    expect(written).toEqual([`Your link: ${url}\nPage password: new1-new2`]);
  });

  it("removes it only after the question; then the page opens on the link alone and the message is the bare link", async () => {
    getSubscriptionLink.mockResolvedValue(link("old1-old2"));
    updateUser.mockResolvedValue({ user: { id: "usr_1", pageOpen: true } });
    await mount();
    await pwMenu("Remove password");
    expect(question()?.textContent).toContain("Remove the page password?");
    expect(question()?.textContent).toContain("Anyone with the link will open this person’s page without a question.");
    expect(updateUser).not.toHaveBeenCalled();
    getSubscriptionLink.mockResolvedValue(link(""));
    await click(inQuestion("Remove"));
    await settle();
    expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", pagePasswordAction: PagePasswordAction.REMOVE });
    expect(text()).toContain("not set, anyone with the link can open the page");
    expect(text()).not.toContain("old1-old2");
    expect(button("Bring the password back")).toBeDefined();
    expect(byLabel("Password actions")).toBeNull();
    expect(text()).toContain("Send the link in a private message");
    await click(button("Copy to send"));
    expect(written).toEqual([url]);
  });

  it("a person whose password was removed: says so, brings it back with no question, and the password it gives is new", async () => {
    getSubscriptionLink.mockResolvedValue(link(""));
    updateUser.mockResolvedValue({ user: { id: "usr_1", pageOpen: false } });
    await mount({ target: { pageOpen: true } });
    expect(text()).toContain("not set, anyone with the link can open the page");
    expect(text()).not.toContain("switched off for everyone");
    expect(byLabel("Copy the page password")).toBeNull();
    getSubscriptionLink.mockResolvedValue(link("back-0001"));
    await click(button("Bring the password back"));
    await settle();
    expect(question()).toBeNull();
    expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", pagePasswordAction: PagePasswordAction.RESTORE });
    expect(text()).toContain("back-0001");
    expect(text()).toContain("The password is back, and it is a new one. The old one no longer works");
    expect(byLabel("Copy the page password")).not.toBeNull();
  });

  it("a refusal of the panel leaves the block as it was", async () => {
    getSubscriptionLink.mockResolvedValue(link("old1-old2"));
    updateUser.mockRejectedValue(new Error("boom"));
    await mount();
    await pwMenu("Change password");
    await click(inQuestion("Change"));
    await settle();
    expect(text()).toContain("old1-old2");
    expect(text()).not.toContain("The old one no longer works");
    expect(byLabel("Password actions")).not.toBeNull();
  });

  const pw = () => document.querySelector("[data-pw]")?.getAttribute("data-pw");
  const focus = async () => {
    await act(async () => void document.dispatchEvent(new Event("visibilitychange", { bubbles: true })));
    await settle();
  };

  it("removed, and the link could not be read after it: read later, it still says removed", async () => {
    getSubscriptionLink.mockResolvedValue(link("old1-old2"));
    updateUser.mockResolvedValue({ user: { id: "usr_1", pageOpen: true } });
    await mount();
    getSubscriptionLink.mockRejectedValue(new Error("boom"));
    await pwMenu("Remove password");
    await click(inQuestion("Remove"));
    await settle();
    expect(document.querySelector("[data-pw]")).toBeNull(); // the error is there instead
    getSubscriptionLink.mockResolvedValue(link(""));
    await click(button("Try again"));
    await settle();
    expect(pw()).toBe("removed");
    // bringing it back is refused: removed as before
    updateUser.mockRejectedValueOnce(new Error("boom"));
    await click(button("Bring the password back"));
    await settle();
    expect(pw()).toBe("removed");
    // brought back, but the setting was switched off for everybody meanwhile: there is no password to give
    await click(button("Bring the password back"));
    await settle();
    expect(pw()).toBe("off");
  });

  it("a password that is gone with no change here is the setting switched off for everybody", async () => {
    getSubscriptionLink.mockResolvedValue(link("old1-old2"));
    updateUser.mockResolvedValue({ user: { id: "usr_1", pageOpen: false } });
    await mount();
    await pwMenu("Change password");
    await click(inQuestion("Change"));
    await settle();
    expect(pw()).toBe("set");
    getSubscriptionLink.mockResolvedValue(link(""));
    await focus();
    expect(pw()).toBe("off");
  });

  it("knows a removal also when the link was read before its answer came", async () => {
    getSubscriptionLink.mockResolvedValue(link("old1-old2"));
    await mount();
    let answer: (v: unknown) => void = () => {};
    updateUser.mockReturnValueOnce(new Promise((r) => (answer = r)));
    await pwMenu("Remove password");
    await click(inQuestion("Remove"));
    getSubscriptionLink.mockResolvedValue(link(""));
    await focus();
    await act(async () => answer({ user: { id: "usr_1", pageOpen: true } }));
    await settle();
    expect(pw()).toBe("removed");
    await focus();
    expect(pw()).toBe("removed");
  });

  it("a replacement confirmed while the password changes waits for it", async () => {
    getSubscriptionLink.mockResolvedValue(link("old1-old2"));
    await mount({ card: true });
    let answer: (v: unknown) => void = () => {};
    updateUser.mockReturnValueOnce(new Promise((r) => (answer = r)));
    await click(button("New link")); // asked, not answered
    const card = document.querySelector("[data-card]")!;
    await pwMenu("Change password", card);
    await click([...card.querySelectorAll("[role=alertdialog] button")].find((b) => b.textContent === "Change"));
    await settle();
    expect(updateUser).toHaveBeenCalledTimes(1);
    const before = getSubscriptionLink.mock.calls.length;
    await click(button("Replace"));
    await settle();
    expect(getSubscriptionLink.mock.calls.length).toBe(before);
    getSubscriptionLink.mockImplementation(async (req: { rotate?: boolean }) => (req.rotate ? { url: `${url}2`, pagePassword: "last-0009" } : link("mid-0008")));
    await act(async () => answer({ user: { id: "usr_1", pageOpen: false } }));
    await settle();
    await settle();
    expect(getSubscriptionLink).toHaveBeenCalledWith(expect.objectContaining({ rotate: true }));
    expect(text()).toContain("last-0009");
    expect(text()).not.toContain("mid-0008");
  });

  it("follows the person: a password another admin removed is off the window, and one they brought back is in it", async () => {
    getSubscriptionLink.mockResolvedValue({ url, pagePassword: "lake-2718-moss" });
    const rerender = await mount({ target: { pageOpen: false } });
    getSubscriptionLink.mockResolvedValue({ url, pagePassword: "" });
    await rerender({ pageOpen: true });
    expect(text()).not.toContain("lake-2718-moss");
    getSubscriptionLink.mockResolvedValue({ url, pagePassword: "back-7788-oak" });
    await rerender({ pageOpen: false });
    expect(text()).toContain("back-7788-oak");
  });

  // the row of the person comes on its own and may be older than the link: the answer with the link says why there is no password
  const removed = "not set, anyone with the link can open the page";
  const off = "Page passwords are switched off for everyone";
  it("says why there is no password as the panel says it, whatever the row of the person says", async () => {
    for (const pageOpen of [false, true]) {
      for (const [state, says, not] of [[PagePasswordState.REMOVED, removed, off], [PagePasswordState.OFF, off, removed]] as const) {
        getSubscriptionLink.mockResolvedValue({ url, pagePassword: "", pagePasswordState: state });
        await mount({ target: { pageOpen } });
        expect(text(), `${pageOpen} ${state}`).toContain(says);
        expect(text(), `${pageOpen} ${state}`).not.toContain(not);
        expect(!!button("Bring the password back")).toBe(state === PagePasswordState.REMOVED);
        act(() => root?.unmount());
        host?.remove();
      }
    }
  });

  it("a panel that does not say why: the row of the person does, as before", async () => {
    for (const [pageOpen, says] of [[false, off], [true, removed]] as const) {
      getSubscriptionLink.mockResolvedValue({ url, pagePassword: "", pagePasswordState: PagePasswordState.UNSPECIFIED });
      await mount({ target: { pageOpen } });
      expect(text()).toContain(says);
      act(() => root?.unmount());
      host?.remove();
    }
  });

  // after each change the next reading does not come: what the window shows is the answer to the change itself
  const answer = (n: number, pagePassword: string, pagePasswordState: PagePasswordState) => ({ url: `${url}${n}`, pagePassword, pagePasswordState });
  const onlyOnce = (a: ReturnType<typeof answer>) => getSubscriptionLink.mockResolvedValueOnce(a).mockReturnValue(new Promise(() => {}));

  it("a new link brings the reason with it: another admin had removed the password, or it is off for everyone by then", async () => {
    for (const [state, says, not] of [[PagePasswordState.REMOVED, removed, off], [PagePasswordState.OFF, off, removed]] as const) {
      getSubscriptionLink.mockReset().mockResolvedValue(answer(1, "lake-2718-moss", PagePasswordState.SET));
      await mount({ target: { pageOpen: state === PagePasswordState.OFF } }); // the row says the opposite
      onlyOnce(answer(2, "", state));
      await click(button("New link"));
      await click(inQuestion("Replace"));
      await settle();
      expect(text()).toContain(says);
      expect(text()).not.toContain(not);
      act(() => root?.unmount());
      host?.remove();
    }
  });

  it("a password removed here: the reason is the panel's, off for everyone by then", async () => {
    updateUser.mockResolvedValue({});
    getSubscriptionLink.mockResolvedValue(answer(1, "lake-2718-moss", PagePasswordState.SET));
    await mount({ target: { pageOpen: false } });
    onlyOnce(answer(1, "", PagePasswordState.OFF));
    await pwMenu("Remove password");
    await click(inQuestion("Remove"));
    await settle();
    expect(text()).toContain(off);
    expect(text()).not.toContain(removed);
  });

  it("a password brought back takes the place of the reason", async () => {
    updateUser.mockResolvedValue({});
    getSubscriptionLink.mockResolvedValue(answer(1, "", PagePasswordState.REMOVED));
    await mount({ target: { pageOpen: true } });
    expect(text()).toContain(removed);
    onlyOnce(answer(1, "back-7788-oak", PagePasswordState.SET));
    await click(button("Bring the password back"));
    await settle();
    expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", pagePasswordAction: PagePasswordAction.RESTORE });
    expect(text()).toContain("back-7788-oak");
    expect(text()).not.toContain(removed);
    expect(button("Bring the password back")).toBeUndefined();
  });

  it("a new person without a password: nobody is asked for one", async () => {
    await mount({ initialUrl: url, initialPassword: "", target: { pageOpen: true } });
    expect(text()).toContain(off);
    expect(getSubscriptionLink).not.toHaveBeenCalled();
  });

  it("a password another admin changed, and a link they replaced, take the place of the old ones", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      for (const props of [{}, { initialUrl: url, initialPassword: "lake-2718-moss" }]) {
        getSubscriptionLink.mockResolvedValue({ url, pagePassword: "lake-2718-moss" });
        await mount(props);
        expect(text()).toContain("lake-2718-moss");
        getSubscriptionLink.mockResolvedValue({ url: `${url}2`, pagePassword: "tide-8132-pine" });
        await act(async () => void (await vi.advanceTimersByTimeAsync(10_000)));
        expect(text()).not.toContain("lake-2718-moss");
        written.length = 0;
        await click(button("Copy to send"));
        expect(written[0]).toContain(`${url}2`);
        expect(written[0]).toContain("tide-8132-pine");
        act(() => root?.unmount());
        host?.remove();
      }
    } finally {
      vi.useRealTimers();
    }
  });

  it.each(["here", "by another admin"])("a link replaced %s has a QR of its own, and the old picture is gone until it comes", async (where) => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const qr = () => document.querySelector("[data-stage=qr] .qr svg path");
      let draw: (v: unknown) => void = () => {};
      encodeQr.mockImplementation((text: string) => (text === url ? { qr: demoQr } : new Promise((r) => (draw = r))));
      getSubscriptionLink.mockResolvedValue({ url, pagePassword: "old1-old2" });
      await mount();
      expect(encodeQr.mock.calls).toEqual([[url]]);
      expect(qr()).not.toBeNull();
      getSubscriptionLink.mockResolvedValue({ url: `${url}2`, pagePassword: "new1-new2" });
      if (where === "here") {
        await click(button("New link"));
        await click(button("Replace"));
        await settle();
      } else await act(async () => void (await vi.advanceTimersByTimeAsync(10_000)));
      expect(text()).toContain(`${url}2`);
      expect(encodeQr.mock.calls).toEqual([[url], [`${url}2`]]);
      expect(qr()).toBeNull();
      await act(async () => draw({ qr: demoQr }));
      expect(qr()).not.toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it("closed, it is off the page: the link is not kept and not read again", async () => {
    getSubscriptionLink.mockResolvedValue(link("old1-old2"));
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const show = (target: LinkTarget | null) => act(async () => root!.render(<QueryClientProvider client={qc}><LinkModal target={target} onClose={() => {}} /></QueryClientProvider>));
    await show({ id: "usr_1", name: "carol", happ: true, amnezia: false });
    await settle();
    expect(qc.getQueryCache().findAll({ queryKey: ["users", "link"] })).toHaveLength(1);
    await show(null);
    await settle();
    expect(qc.getQueryCache().findAll({ queryKey: ["users", "link"] })).toEqual([]);
    await show({ id: "usr_1", name: "carol", happ: true, amnezia: false });
    await settle();
    expect(text()).toContain("old1-old2");
  });

  it("a new link keeps a removed password removed", async () => {
    getSubscriptionLink.mockImplementation(async (req: { rotate?: boolean }) => (req.rotate ? { url: `${url}2`, pagePassword: "" } : { url, pagePassword: "" }));
    await mount({ target: { pageOpen: true } });
    await click(button("New link"));
    expect(question()?.textContent).toContain("A new link replaces the old one at once. Everyone who had the old one needs the new one");
    await click(button("Replace"));
    await settle();
    expect(text()).toContain("not set, anyone with the link can open the page");
    expect(button("Bring the password back")).toBeDefined();
  });
});

describe("a link that gives nothing yet", () => {
  const nothing = { access: { happ: false, amnezia: false }, active: true, group: { id: "grp_f", name: "Friends", givesNothing: true } };

  it("says so above the button, with the way to the group", async () => {
    await mount({ initialUrl: url, initialPassword: "", target: nothing });
    expect(button("Copy to send")?.className).not.toContain("bg-accent"); // sending is not the thing to do yet
    const alert = document.querySelector("[role=alert]")!;
    expect(alert.textContent).toContain("carol gets nothing yet: no profile of the group “Friends” runs on a node");
    const open = alert.querySelector<HTMLAnchorElement>("a")!;
    expect(open.textContent).toBe("Open group “Friends”");
    expect(open.dataset.params).toBe(JSON.stringify({ id: "grp_f" }));
  });

  it("names the apps and nodes when the group itself gives something", async () => {
    await mount({ initialUrl: url, target: { ...nothing, group: { ...nothing.group, givesNothing: false } } });
    expect(text()).toContain("the group “Friends” gives nothing to the apps and nodes switched on");
  });

  it("stays quiet for a person who gets something, or who is not active (their page says why)", async () => {
    await mount({ initialUrl: url, target: { ...nothing, access: { happ: true, amnezia: false } } });
    expect(document.querySelector("[role=alert]")).toBeNull();
    expect(button("Copy to send")?.className).toContain("bg-accent");
    act(() => root?.unmount());
    host?.remove();
    await mount({ initialUrl: url, target: { ...nothing, active: false } });
    expect(document.querySelector("[role=alert]")).toBeNull();
  });
});

describe("a person of AmneziaVPN keys only", () => {
  const keys = { happ: false, amnezia: true };

  it("says the friend makes the key on the page when self-service is on, and what the QR opens", async () => {
    getSubscriptionSettings.mockResolvedValue({ settings: { userPage: { allowDeviceSelfService: true } }, effectiveTitle: "" });
    await mount({ initialUrl: url, target: keys });
    expect(text()).toContain("A page where your friend gets an AmneziaVPN key");
    expect(text()).toContain("Scan it with the phone camera: the page with the key opens");
    expect(text()).toContain("The person creates the key on their own");
    expect(document.querySelector("a[href='/users/$id']")).toBeNull();
  });

  it("with self-service off says to make the key and leads to “Add device” in the card", async () => {
    getSubscriptionSettings.mockResolvedValue({ settings: { userPage: { allowDeviceSelfService: false } }, effectiveTitle: "" });
    await mount({ initialUrl: url, target: keys });
    expect(text()).toContain("Self-service is off: make the key yourself");
    const add = document.querySelector<HTMLAnchorElement>("a[href='/users/$id']")!;
    expect(add.textContent).toBe("Add device");
    expect(add.dataset.params).toBe(JSON.stringify({ id: "usr_1" }));
    expect(add.dataset.search).toBe(JSON.stringify({ add: "device" }));
  });

  it("describes a person of both ways as one page with both", async () => {
    const apps = [{ kind: App.HAPP, name: "Happ" }, { kind: App.HAPP, name: "FlClash" }, { kind: App.AMNEZIA, name: "AmneziaVPN" }];
    getSubscriptionSettings.mockResolvedValue({ settings: { apps }, effectiveTitle: "" });
    await mount({ initialUrl: url, target: { happ: true, amnezia: true } });
    expect(text()).toContain("One page: the subscription (Happ, FlClash) and AmneziaVPN keys");
  });
});

describe("the questions and the focus", () => {
  it("Esc closes the menu, then the question, then the window; the focus goes into the question and back to what opened it", async () => {
    getSubscriptionLink.mockResolvedValue({ url, pagePassword: "old1-old2" });
    await mount();
    const dots = byLabel("Password actions") as HTMLElement;
    await act(async () => dots.focus());
    await click(dots);
    await settle();
    expect(items().map((i) => i.textContent)).toEqual(["Change password", "Remove password"]);
    await key("Escape");
    await settle();
    expect(items()).toHaveLength(0);
    expect(onClose).not.toHaveBeenCalled();

    for (const open of [() => pwMenu("Remove password"), () => click(button("New link"))]) {
      await open();
      expect(stage()).toBe("ask");
      expect(document.activeElement).toBe(inQuestion("Cancel"));
      expect(document.querySelector(".snd-p")?.hasAttribute("inert")).toBe(true); // nothing to copy or to press under a question
      await key("Escape");
      await settle();
      expect(question()).toBeNull();
      expect(stage()).toBe("qr");
      expect(onClose).not.toHaveBeenCalled();
    }
    expect(document.activeElement).toBe(button("New link"));
    await pwMenu("Change password");
    await click(inQuestion("Cancel"));
    expect(document.activeElement).toBe(byLabel("Password actions"));
    expect(updateUser).not.toHaveBeenCalled();
    await key("Escape");
    expect(onClose).toHaveBeenCalled();
  });

  it("copies nothing and shares nothing while it asks or replaces", async () => {
    Object.assign(navigator, { share: (d: unknown) => (shared.push(d), Promise.resolve()) });
    getSubscriptionLink.mockImplementation((req: { rotate?: boolean }) => (req.rotate ? new Promise(() => {}) : Promise.resolve({ url, pagePassword: "old1-old2" })));
    await mount();
    await click(button("New link"));
    await click(button("Copy to send"));
    await click(byLabel("Share"));
    await click(inQuestion("Replace"));
    await settle();
    expect(stage()).toBe("busy");
    expect(text()).toContain("Replacing the link");
    expect(text()).not.toContain(url);
    expect(text()).not.toContain("old1-old2");
    await click(button("Copy to send"));
    await click(byLabel("Share"));
    expect(byLabel("Copy the link")).toBeNull();
    expect(byLabel("Copy the page password")).toBeNull();
    expect(written).toEqual([]);
    expect(shared).toEqual([]);
    // the button that led there keeps the focus and does nothing meanwhile
    expect(document.activeElement).toBe(button("New link"));
    await click(button("New link"));
    expect(question()).toBeNull();
  });
});

describe("a replacement that failed", () => {
  const lost = () => new ConnectError("gone", Code.Unavailable);
  const refused = () => new ConnectError("no such right", Code.PermissionDenied);
  const missing = () => new ConnectError("sub_address_missing", Code.FailedPrecondition);
  const maybe = "The link may have changed. Do not send the old one for now";
  const asBefore = "The link itself works as before";
  /** The replacement fails with `rotate`, and the reading after it with `read`. */
  const fail = async (rotate: Error, read?: Error) => {
    getSubscriptionLink.mockResolvedValue({ url, pagePassword: "old1-old2" });
    await mount();
    getSubscriptionLink.mockImplementation((req: { rotate?: boolean }) => (req.rotate ? Promise.reject(rotate) : read ? Promise.reject(read) : Promise.resolve({ url: `${url}2`, pagePassword: "new1-new2" })));
    await click(button("New link"));
    await click(button("Replace"));
    await settle();
  };

  it("with no answer says it checks whether the link has changed, and shows what the panel has", async () => {
    await fail(lost());
    expect(text()).toContain("The panel did not answer. Checking whether the link has changed");
    expect(text()).toContain(`${url}2`);
    expect(text()).not.toContain(maybe);
    expect(text()).not.toContain("Link replaced");
  });

  it("takes a connection that broke for no answer too", async () => {
    const broken = () => ConnectError.from(new TypeError("Failed to fetch")); // what Connect makes of a fetch that failed
    await fail(broken(), broken());
    expect(text()).toContain("The panel did not answer. Checking whether the link has changed");
    expect(text()).toContain(maybe);
  });

  it("with an answer of the panel says that answer", async () => {
    await fail(refused());
    expect(text()).toContain("You do not have permission to do this");
    expect(text()).not.toContain("The panel did not answer");
  });

  it.each([["no answer", lost, lost], ["a refusal", refused, lost], ["a refusal, and the reading refused too", refused, refused], ["no answer, and the address gone", lost, missing]] as const)("%s: a link that cannot be read either may have changed, until it is read", async (_, rotate, read) => {
    await fail(rotate(), read());
    expect(stage()).toBe("bad");
    expect(text()).toContain(maybe);
    expect(text()).not.toContain(asBefore);
    expect(text()).not.toContain(url);
    expect(text()).not.toContain("old1-old2");
    if (read === missing) return;
    // read again and lost again: still so; read at last: the link, and no more of that
    await click(button("Try again"));
    await settle();
    expect(text()).toContain(maybe);
    getSubscriptionLink.mockResolvedValue({ url: `${url}2`, pagePassword: "new1-new2" });
    await click(button("Try again"));
    await settle();
    expect(stage()).toBe("qr");
    expect(text()).toContain("new1-new2");
    expect(text()).not.toContain(maybe);
    expect(document.querySelector("[role=dialog]")?.contains(document.activeElement)).toBe(true);
  });

  it("still says so in a window closed and opened again, also when it was closed before the answer", async () => {
    getSubscriptionLink.mockResolvedValue({ url, pagePassword: "old1-old2" });
    const render = await mount();
    let lose: (e: Error) => void = () => {};
    getSubscriptionLink.mockImplementation((req: { rotate?: boolean }) => (req.rotate ? new Promise((_, no) => (lose = no)) : Promise.reject(lost())));
    await click(button("New link"));
    await click(button("Replace"));
    await render(null);
    await act(async () => lose(lost()));
    await settle();
    expect(document.querySelector("[data-toast-viewport]")?.textContent).toContain(maybe); // nothing is being checked: no screen shows the link
    await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
    for (let i = 0; i < 2; i++) {
      await render();
      const dialog = document.querySelector("[role=dialog]")!;
      expect(dialog.textContent).toContain(maybe);
      expect(dialog.textContent).not.toContain(asBefore);
      await render(null);
      await settle();
    }
    getSubscriptionLink.mockResolvedValue({ url: `${url}2`, pagePassword: "new1-new2" });
    await render();
    expect(document.querySelector("[role=dialog]")!.textContent).toContain(`${url}2`);
    // read once, it is known: the next loss of the connection is only that
    await render(null);
    await settle();
    getSubscriptionLink.mockRejectedValue(lost());
    await render();
    expect(document.querySelector("[role=dialog]")!.textContent).toContain(asBefore);
  });

  it("says that the link works as before only with no replacement and no answer; an answer of the panel is said as it is", async () => {
    getSubscriptionLink.mockRejectedValue(lost());
    await mount();
    expect(text()).toContain("The link didn’t load");
    expect(text()).toContain(`The panel didn’t respond. ${asBefore}`);
    getSubscriptionLink.mockRejectedValue(refused());
    await click(button("Try again"));
    await settle();
    expect(text()).toContain("The link didn’t load");
    expect(text()).toContain("You do not have permission to do this");
    expect(text()).not.toContain(asBefore);
  });

  it("keeps the reason on the screen while the link is read again by itself", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      getSubscriptionLink.mockRejectedValueOnce(lost()).mockReturnValue(new Promise(() => {}));
      await mount();
      await act(async () => void (await vi.advanceTimersByTimeAsync(10_000)));
      expect(getSubscriptionLink).toHaveBeenCalledTimes(2);
      expect(stage()).toBe("bad");
    } finally {
      vi.useRealTimers();
    }
  });

  it("with no address for the subscriptions leads to its settings", async () => {
    getSubscriptionLink.mockRejectedValue(missing());
    await mount();
    expect(text()).toContain("The subscription address isn’t ready");
    const go = document.querySelector<HTMLAnchorElement>("a[href='/settings/$section']")!;
    expect(go.textContent).toBe("Open settings");
    expect(go.dataset.params).toBe(JSON.stringify({ section: "domains" }));
  });
});

describe("where a failure is said", () => {
  const refused = () => new ConnectError("no such right", Code.PermissionDenied);
  const words = "You do not have permission to do this";
  const inWindow = () => document.querySelector("[role=dialog] .snd-t[role=alert]");
  const toasts = () => document.querySelector("[data-toast-viewport]")?.textContent ?? "";
  /** The panel refuses to replace the link; the old one is still read. */
  const refuse = () => getSubscriptionLink.mockImplementation((req: { rotate?: boolean }) => (req.rotate ? Promise.reject(refused()) : Promise.resolve({ url, pagePassword: "old1-old2" })));
  const replace = async () => {
    await click(button("New link"));
    await click(inQuestion("Replace"));
    await settle();
  };

  it("in the window, not behind it: a replacement and a change of the password begun there", async () => {
    refuse();
    updateUser.mockRejectedValue(refused());
    await mount();
    await replace();
    expect(inWindow()?.textContent).toContain(words);
    expect(toasts()).not.toContain(words);
    // apart from the card with the main button, which works meanwhile
    expect(document.querySelector(".snd-p")!.contains(inWindow())).toBe(false);
    expect(stage()).toBe("qr");
    await click(inWindow()!.querySelector("[aria-label=Close]"));
    expect(inWindow()).toBeNull();
    expect(onClose).not.toHaveBeenCalled();
    expect(document.querySelector("[role=dialog]")!.contains(document.activeElement)).toBe(true);

    await pwMenu("Change password");
    await click(inQuestion("Change"));
    await settle();
    expect(inWindow()?.textContent).toContain(words);
    expect(toasts()).not.toContain(words);
    // the next attempt takes it off at once
    updateUser.mockReturnValue(new Promise(() => {}));
    await pwMenu("Change password");
    await click(inQuestion("Change"));
    expect(inWindow()).toBeNull();
  });

  it("goes when a link is replaced after all", async () => {
    refuse();
    await mount();
    await replace();
    expect(inWindow()).not.toBeNull();
    getSubscriptionLink.mockImplementation((req: { rotate?: boolean }) => Promise.resolve({ url: req.rotate ? `${url}2` : url, pagePassword: "new1-new2" }));
    await replace();
    expect(inWindow()).toBeNull();
    expect(text()).toContain("Link replaced");
  });

  it("stays when the window turns to the error, and goes by itself in 8 s", async () => {
    getSubscriptionLink.mockResolvedValue({ url, pagePassword: "old1-old2" });
    await mount();
    getSubscriptionLink.mockImplementation((req: { rotate?: boolean }) => Promise.reject(req.rotate ? refused() : new ConnectError("gone", Code.Unavailable)));
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      await replace();
      expect(stage()).toBe("bad");
      expect(button("Try again")).toBeDefined();
      await act(async () => void (await vi.advanceTimersByTimeAsync(7_000)));
      expect(inWindow()?.textContent).toContain(words);
      await act(async () => void (await vi.advanceTimersByTimeAsync(1_500)));
      expect(inWindow()).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it("by a toast when the window was closed before the answer", async () => {
    getSubscriptionLink.mockResolvedValue({ url, pagePassword: "old1-old2" });
    const render = await mount();
    let refuseNow: (e: Error) => void = () => {};
    getSubscriptionLink.mockImplementation((req: { rotate?: boolean }) => (req.rotate ? new Promise((_, no) => (refuseNow = no)) : Promise.resolve({ url, pagePassword: "old1-old2" })));
    await replace();
    await render(null);
    await act(async () => refuseNow(refused()));
    await settle();
    expect(toasts()).toContain(words);
    expect(inWindow()).toBeNull();
  });

  it("by a toast for a change begun on the person's card", async () => {
    getSubscriptionLink.mockResolvedValue({ url, pagePassword: "old1-old2" });
    updateUser.mockRejectedValue(refused());
    await mount({ card: true });
    const card = document.querySelector("[data-card]")!;
    await pwMenu("Change password", card);
    await click([...card.querySelectorAll("[role=alertdialog] button")].find((b) => b.textContent === "Change"));
    await settle();
    expect(toasts()).toContain(words);
    expect(inWindow()).toBeNull();
  });
});

describe("while personal info is hidden", () => {
  const password = "k3m9-x7pq";
  /** An answer of the panel as the screens get it: hidden by the transport. */
  const answer = (pagePassword: string) => {
    const m = create(GetSubscriptionLinkResponseSchema, { url, pagePassword });
    hideMessage(GetSubscriptionLinkResponseSchema, m as never);
    return m;
  };
  beforeEach(() => {
    hideForTest(true);
    getSubscriptionLink.mockImplementation(async () => answer(password));
    encodeQr.mockResolvedValue({ qr: demoQr });
  });
  afterEach(() => hideForTest(false));
  const eye = () => document.querySelector<HTMLElement>("[data-act=show]")!;
  const hint = () => document.querySelector("[role=tooltip]")?.textContent;
  const code = () => document.querySelector("svg[role=img]");
  const open = () => mount({ target: { name: veilText("carol") } });

  it("the eye shows the real password and hides it again; the focus stays on it, and the hint is there only while it is hidden", async () => {
    await open();
    expect(text()).not.toContain(password);
    expect(byLabel("Password hidden")).not.toBeNull();
    expect(eye().getAttribute("aria-label")).toBe("Show");
    expect(hint()).toBe("Personal info hidden");
    eye().focus();
    await click(eye());
    expect(document.querySelector(".snd-pw code")?.textContent).toBe(password);
    expect(eye().getAttribute("aria-label")).toBe("Hide");
    expect(hint()).toBeUndefined();
    expect(eye().hasAttribute("aria-describedby")).toBe(false);
    expect(document.activeElement).toBe(eye());
    await click(eye());
    expect(text()).not.toContain(password);
    expect(hint()).toBe("Personal info hidden");
    expect(document.activeElement).toBe(eye());
  });

  it("each opens itself alone: the name, the link and the other one stay hidden", async () => {
    await open();
    await click(eye());
    expect(text()).toContain(password);
    expect(code()).toBeNull();
    for (const s of [url, "TOKEN", "carol"]) expect(document.body.innerHTML).not.toContain(s);
    await click(eye());
    await click(button("Show"));
    await settle();
    expect(code()).not.toBeNull();
    for (const s of [url, "TOKEN", "carol", password]) expect(document.body.innerHTML).not.toContain(s);
  });

  it("the window opened again hides both again", async () => {
    const render = await open();
    await click(eye());
    await click(button("Show"));
    await settle();
    expect(code()).not.toBeNull();
    expect(text()).toContain(password);
    await render(null);
    await render();
    expect(byLabel("Password hidden")).not.toBeNull();
    expect(code()).toBeNull();
    expect(text()).not.toContain(password);
  });

  it("a password that was changed here is hidden, also when the old one was open", async () => {
    await open();
    await click(eye());
    getSubscriptionLink.mockImplementation(async () => answer("new1-new2"));
    updateUser.mockResolvedValue({});
    await pwMenu("Change password");
    await click(inQuestion("Change"));
    await settle();
    expect(updateUser).toHaveBeenCalledTimes(1);
    expect(byLabel("Password hidden")).not.toBeNull();
    expect(text()).not.toContain("new1-new2");
    await click(eye());
    expect(text()).toContain("new1-new2");
  });

  it("Copy gives the clipboard the same thing whether the password is open or not", async () => {
    await open();
    await click(byLabel("Copy the page password"));
    await click(eye());
    await click(byLabel("Copied"));
    expect(written).toHaveLength(2);
    expect(written[1]).toBe(written[0]);
    expect(written[0]).not.toContain(password); // the clipboard of the page turns it back (lib/private.ts)
    expect(reveal(written[0]!)).toBe(password);
  });

  it("a password that is open is hidden in the view that has no eye, and stays hidden on the way back", async () => {
    let turn: (lite: boolean) => void = () => {};
    const Views = () => {
      const [lite, setLite] = useState(false);
      turn = setLite;
      return <PagePasswordBlock lite={lite} pw={usePagePassword("usr_1")} open={false} password="old1-old2" />;
    };
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
    await act(async () => root!.render(<QueryClientProvider client={new QueryClient()}><ToastProvider><Views /></ToastProvider></QueryClientProvider>));
    await click(eye());
    expect(host.textContent).toContain("old1-old2");
    await act(async () => turn(true));
    expect(document.querySelector("[data-act=show]")).toBeNull();
    expect(host.textContent).not.toContain("old1-old2");
    await act(async () => turn(false));
    expect(eye()).not.toBeNull();
    expect(host.textContent).not.toContain("old1-old2");
  });

  it("on the person's page too, and leaving the page hides it", async () => {
    const page = () => mount({ target: { name: veilText("carol") }, card: true });
    const inCard = (sel: string) => document.querySelector<HTMLElement>(`[data-card] ${sel}`);
    await page();
    await click(inCard("[data-act=show]"));
    expect(inCard("code")?.textContent).toBe("old1-old2");
    act(() => root!.unmount());
    host!.remove();
    await page();
    expect(inCard("code")).toBeNull();
  });
});

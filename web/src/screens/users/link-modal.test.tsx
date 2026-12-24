import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { App } from "@/gen/mistgate/admin/v1/common_pb";
import { PagePasswordAction } from "@/gen/mistgate/admin/v1/user_pb";
import { LinkModal, type LinkTarget } from "./link-modal";

const getSubscriptionLink = vi.fn();
const getSubscriptionSettings = vi.fn();
const updateUser = vi.fn();
vi.mock("@/lib/api", async (orig) => ({
  ...(await orig<object>()),
  users: { getSubscriptionLink: (...a: unknown[]) => getSubscriptionLink(...a), updateUser: (...a: unknown[]) => updateUser(...a) },
  subscriptions: { getSubscriptionSettings: (...a: unknown[]) => getSubscriptionSettings(...a) },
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
const written: string[] = [];
const shared: unknown[] = [];
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  getSubscriptionLink.mockReset();
  updateUser.mockReset();
  written.length = 0;
  shared.length = 0;
  delete (navigator as { share?: unknown }).share;
});

async function mount(props: { initialUrl?: string; initialPassword?: string; amnezia?: boolean; target?: Partial<LinkTarget> } = {}) {
  const { amnezia = false, target: over, ...rest } = props;
  Object.assign(navigator, { clipboard: { writeText: (s: string) => (written.push(s), Promise.resolve()) } });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const target: LinkTarget = { id: "usr_1", name: "carol", happ: true, amnezia, ...over };
  const render = async (more?: Partial<LinkTarget>) => {
    await act(async () => root!.render(<QueryClientProvider client={qc}><LinkModal target={{ ...target, ...more }} onClose={() => {}} {...rest} /></QueryClientProvider>));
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
      expect(el.className).not.toMatch(/truncate|text-ellipsis|overflow-hidden/);
    }
    const tail = [...document.querySelectorAll("span")].find((s) => s.textContent === long.slice(-10))!;
    expect(tail).toBeDefined();
    expect(tail.className).not.toContain("truncate");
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
    expect(text()).toContain("Page passwords are switched off for everyone.");
    expect(document.querySelector<HTMLAnchorElement>("a[href='/subscriptions']")?.dataset.search).toBe(JSON.stringify({ tab: "page" }));
    expect(button("Bring the password back")).toBeUndefined();
    expect(button("Change")).toBeUndefined();
    expect(byLabel("Copy the page password")).toBeNull();
    expect(text()).toContain("Send the link in a private message");
    expect(text()).not.toContain("carry the link and the password");
    await click(button("Copy to send"));
    expect(written).toEqual([url]);
  });

  it("with a password says what the message carries", async () => {
    await mount({ initialUrl: url, initialPassword: "aaaa-2345" });
    expect(text()).toContain("The message will carry the link and the password. Send it in a private message.");
  });

  it("explains how it works in a disclosure of three steps, the Amnezia one only for a user who has Amnezia", async () => {
    await mount({ initialUrl: url, initialPassword: "aaaa-2345" });
    expect(document.querySelector("details summary")?.textContent).toContain("How it works");
    expect(document.querySelectorAll("details ol li")).toHaveLength(2);
    expect(text()).toContain("The person opens the link in a browser");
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

  it("a new link asks first, in the window, and only the confirmation issues it, shows the new password and says the old link is gone", async () => {
    getSubscriptionLink.mockImplementation(async (req: { rotate?: boolean }) => (req.rotate ? { url: `${url}2`, pagePassword: "new1-new2" } : { url, pagePassword: "old1-old2" }));
    await mount();
    expect(text()).toContain("old1-old2");

    await click(button("New link"));
    const ask = document.querySelector("[role=alert]")!;
    expect(ask.textContent).toContain("Replace the link?");
    // a password page: the new link brings a new password
    expect(ask.textContent).toContain("the page password changes with it");
    expect(document.querySelectorAll("[role=dialog]")).toHaveLength(1);
    expect(button("New link")?.getAttribute("aria-disabled")).toBe("true");
    expect(getSubscriptionLink).not.toHaveBeenCalledWith({ userId: "usr_1", rotate: true });

    await click(button("Cancel"));
    await settle();
    expect(document.querySelector("[role=alert]")).toBeNull();
    expect(getSubscriptionLink).not.toHaveBeenCalledWith({ userId: "usr_1", rotate: true });
    expect(text()).toContain("old1-old2");

    await click(button("New link"));
    await click(button("Replace"));
    await settle();
    expect(getSubscriptionLink).toHaveBeenLastCalledWith({ userId: "usr_1", rotate: true });
    expect(text()).toContain("new1-new2");
    expect(text()).not.toContain("old1-old2");
    expect(document.querySelector("[role=alert]")).toBeNull();
    expect(text()).toContain("Link replaced. The old one no longer works.");
  });

  it("a page without a password asks about the link alone", async () => {
    getSubscriptionLink.mockResolvedValue({ url, pagePassword: "" });
    await mount();
    await click(button("New link"));
    expect(document.querySelector("[role=alert]")?.textContent).toContain("A new link replaces the old one at once. Everyone who had the old one needs the new one.");
  });
});

describe("the page password in the window", () => {
  const link = (pagePassword: string) => ({ url, pagePassword });
  const alert = () => document.querySelector("[role=alert]");
  const inAlert = (label: string) => [...(alert()?.querySelectorAll("button") ?? [])].find((b) => b.textContent === label);

  it("changes it only after the question, shows the new one with the hint, and puts it into the message", async () => {
    getSubscriptionLink.mockResolvedValue(link("old1-old2"));
    updateUser.mockResolvedValue({ user: { id: "usr_1", pageOpen: false } });
    await mount();
    expect(button("Change")).toBeDefined();
    await click(button("Change"));
    expect(alert()?.textContent).toContain("Change the page password?");
    expect(alert()?.textContent).toContain("The link and the apps stay as they are.");
    expect(updateUser).not.toHaveBeenCalled();
    await click(button("Cancel"));
    expect(alert()).toBeNull();
    expect(updateUser).not.toHaveBeenCalled();

    getSubscriptionLink.mockResolvedValue(link("new1-new2"));
    await click(button("Change"));
    await click(inAlert("Change"));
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
    await click(button("Remove"));
    expect(alert()?.textContent).toContain("Remove the page password?");
    expect(alert()?.textContent).toContain("Anyone with the link will open this person’s page without a question.");
    expect(updateUser).not.toHaveBeenCalled();
    getSubscriptionLink.mockResolvedValue(link(""));
    await click(inAlert("Remove"));
    await settle();
    expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", pagePasswordAction: PagePasswordAction.REMOVE });
    expect(text()).toContain("not set, anyone with the link can open the page");
    expect(text()).not.toContain("old1-old2");
    expect(button("Bring the password back")).toBeDefined();
    expect(button("Change")).toBeUndefined();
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
    expect(alert()).toBeNull();
    expect(updateUser).toHaveBeenCalledWith({ userId: "usr_1", pagePasswordAction: PagePasswordAction.RESTORE });
    expect(text()).toContain("back-0001");
    expect(text()).toContain("The password is back, and it is a new one. The old one no longer works");
    expect(byLabel("Copy the page password")).not.toBeNull();
  });

  it("a refusal of the panel leaves the block as it was", async () => {
    getSubscriptionLink.mockResolvedValue(link("old1-old2"));
    updateUser.mockRejectedValue(new Error("boom"));
    await mount();
    await click(button("Change"));
    await click(inAlert("Change"));
    await settle();
    expect(text()).toContain("old1-old2");
    expect(text()).not.toContain("The old one no longer works");
    expect(button("Change")).toBeDefined();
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
    await click(button("Remove"));
    await click(inAlert("Remove"));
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
    await click(button("Change"));
    await click(inAlert("Change"));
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
    await click(button("Remove"));
    await click(inAlert("Remove"));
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
    await mount();
    let answer: (v: unknown) => void = () => {};
    updateUser.mockReturnValueOnce(new Promise((r) => (answer = r)));
    await click(button("New link")); // asked, not answered
    await click(button("Change"));
    await click(inAlert("Change") ?? [...document.querySelectorAll("[data-pw] [role=alert] button")].find((b) => b.textContent === "Change"));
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
    expect(alert()?.textContent).toContain("A new link replaces the old one at once. Everyone who had the old one needs the new one.");
    await click(button("Replace"));
    await settle();
    expect(text()).toContain("not set, anyone with the link can open the page");
    expect(button("Bring the password back")).toBeDefined();
  });
});

describe("a link that gives nothing yet", () => {
  const nothing = { access: { happ: false, amnezia: false }, active: true, group: { id: "grp_f", name: "Friends", givesNothing: true } };

  it("says so in red above the button, with the way to the group", async () => {
    await mount({ initialUrl: url, initialPassword: "", target: nothing });
    const alert = document.querySelector("[role=alert]")!;
    expect(alert.textContent).toContain("carol gets nothing yet: no profile of the group “Friends” runs on a node.");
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
    expect(text()).toContain("Scan it with the phone camera: the page with the key opens.");
    expect(text()).toContain("Your friend makes the AmneziaVPN key on the page.");
    expect(document.querySelector("a[href='/users/$id']")).toBeNull();
  });

  it("with self-service off says to make the key and leads to “Add device” in the card", async () => {
    getSubscriptionSettings.mockResolvedValue({ settings: { userPage: { allowDeviceSelfService: false } }, effectiveTitle: "" });
    await mount({ initialUrl: url, target: keys });
    expect(text()).toContain("Self-service is off: make the key yourself.");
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

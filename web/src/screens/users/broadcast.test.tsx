import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { StepUpProvider } from "@/components/step-up";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { dictionaries, fill, pickForm, setLang } from "@/i18n";
import { userNotify } from "@/lib/api";
import { reloadPage } from "@/lib/unsaved";
import { APP, TG } from "@/lib/usernotify";
import { demoOf, seeded } from "../dev-kit-broadcast";
import { BroadcastScreen } from "./broadcast";

// Users -> Broadcast to people on the scenes' made-up data (the group Family: 12 by Telegram, 30 by the app, 4 with neither): who the
// button counts, what stops a send and what does not, who may send, and what the server's refusal of a link does.

vi.mock("@/lib/api", () => ({ basepath: "/", auth: { me: () => Promise.resolve({}) }, users: {}, userNotify: {}, nodes: {}, telegram: {}, instance: {} }));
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

const en = dictionaries.en as Record<string, string>;
const tn = (k: string, n: number, v?: Record<string, string | number>) => fill(pickForm(en[k]!, n, "en"), { n, ...v }, false);
const calls = () => userNotify as unknown as Record<string, unknown>;

const settle = async () => {
  for (let i = 0; i < 6; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
};
/** Past the screen's 300 ms debounce, so the server is asked about the draft as it is now. */
const debounced = async () => {
  await act(async () => void (await new Promise((r) => setTimeout(r, 350))));
  await settle();
};

async function draw(state: string, role = Role.OWNER) {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = seeded(state, role, "en");
  const send = vi.fn(async (_req: { audience: string; ids: string[]; channels: number; loud: boolean }) => ({ id: "bc_1", reach: { reach: 42 }, nextAllowedUnix: 0n }));
  calls().sendUserBroadcast = send;
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <StepUpProvider>
            <BroadcastScreen demo={demoOf(state, "en")} />
          </StepUpProvider>
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  await settle();
  return send;
}

const text = () => host!.textContent ?? "";
const sendButton = () => host!.querySelector<HTMLElement>(".nt-send button")!;
const status = () => host!.querySelector(".nt-sl")?.textContent ?? "";
const channel = (label: string) => [...host!.querySelectorAll<HTMLElement>(".nt-cb")].find((b) => b.textContent?.startsWith(label))!;
const click = async (el: HTMLElement) => {
  await act(async () => el.click());
  await settle();
};

describe("the broadcast to people", () => {
  it("the button counts the people a channel reaches; the people none reaches are said apart", async () => {
    await draw("c0");
    expect(sendButton().textContent).toBe(tn("bc.send", 42));
    expect(text()).toContain(tn("bc.none.both", 4));
  });

  it("sends what the owner composed, then offers a new broadcast", async () => {
    const send = await draw("c0");
    const asks = () => (reloadPage(), !window.dispatchEvent(new Event("beforeunload", { cancelable: true })));
    const box = host!.querySelector("textarea")!;
    const was = box.value;
    const enter = (v: string) =>
      act(async () => {
        Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(box, v);
        box.dispatchEvent(new Event("input", { bubbles: true }));
      });
    await act(async () => box.focus());
    await enter(`${was}!`);
    expect(asks()).toBe(true); // a text that is not sent is not lost with a reload
    await enter(was);
    await debounced();
    await click(sendButton());
    expect(asks()).toBe(false);
    expect(send).toHaveBeenCalledTimes(1);
    expect(send.mock.calls[0]![0]).toMatchObject({ audience: "group", ids: ["grp_family"], channels: TG | APP, loud: false });
    expect(sendButton().textContent).toBe(en["bc.new"]);
  });

  it("a link stops the send to Telegram, and goes once the broadcast is for the app alone", async () => {
    const send = await draw("c1");
    expect(text()).toContain(en["bc.err.link"]);
    await click(sendButton());
    expect(send).not.toHaveBeenCalled();

    await click(channel(en["pn.ch.tg"]!));
    await debounced();
    expect(text()).not.toContain(en["bc.err.link"]);
    await click(sendButton());
    expect(send).toHaveBeenCalledTimes(1);
    expect(send.mock.calls[0]![0]).toMatchObject({ channels: APP });
  });

  it("a count of other people is not sent: switched to Everybody, the button waits for the new count", async () => {
    const send = await draw("c0");
    const all = [...host!.querySelectorAll<HTMLElement>("[role=radio]")].find((b) => b.textContent === en["bc.to.all"])!;
    await click(all);
    expect(sendButton().textContent).toBe(en["bc.send.any"]);
    await click(sendButton());
    expect(send).not.toHaveBeenCalled();

    await debounced();
    expect(sendButton().textContent).not.toBe(tn("bc.send", 42));
    expect(sendButton().textContent).toMatch(/^Send to \d+ people$/);
    await click(sendButton());
    expect(send).toHaveBeenCalledTimes(1);
    expect(send.mock.calls[0]![0]).toMatchObject({ audience: "all" });
  });

  it("during the pause the button says when the next one can go, and does not send", async () => {
    const send = await draw("c3");
    expect(status()).toMatch(/^The next one can go at /);
    await click(sendButton());
    expect(send).not.toHaveBeenCalled();
  });

  it("only the owner sends; a helper sees the numbers", async () => {
    const send = await draw("c0", Role.HELPER);
    expect(status()).toBe(en["bc.why.owner"]);
    expect(text()).toContain(tn("bc.none.both", 4));
    await click(sendButton());
    expect(send).not.toHaveBeenCalled();
  });

  it("a link only the server finds is said under the text, and the text stays to be fixed", async () => {
    const send = await draw("c0");
    send.mockImplementation(async () => {
      throw new ConnectError("link", Code.InvalidArgument);
    });
    await click(sendButton());
    expect(send).toHaveBeenCalledTimes(1);
    expect(text()).toContain(en["bc.err.link"]);
    expect(host!.querySelector("textarea")!.value).not.toBe("");
    expect(sendButton().textContent).toBe(tn("bc.send", 42));
  });
});

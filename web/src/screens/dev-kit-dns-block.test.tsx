import { QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { langs, setLang, type Lang } from "@/i18n";
import { en } from "@/i18n/en";
import { blockScenes } from "./dev-kit-dns-block";
import { sceneOf, SceneScreen } from "./dev-kit-subs-page";

// The scenes of "Ad blocking" (/dev-kit?only=pn-dns) draw the real tab on made-up data, in every language.

vi.mock("@tanstack/react-router", async (orig) => ({ ...(await orig<object>()), useNavigate: () => vi.fn(), useSearch: () => ({}), useBlocker: () => ({ status: "idle" }) }));

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});
let root: Root | null = null;
let host: HTMLDivElement | null = null;
const drop = () => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
};
afterEach(() => {
  drop();
  setLang("en");
});
const wait = (ms = 0) => act(async () => void (await new Promise((r) => setTimeout(r, ms))));
async function draw(state: string, lang: Lang = "en") {
  setLang(lang);
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const scene = sceneOf(state);
  await act(async () =>
    root!.render(
      <QueryClientProvider client={scene.qc}>
        <ToastProvider>
          <SceneScreen tab={scene.tab} user={scene.user} />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  for (let i = 0; i < 5; i++) await wait();
}
const text = () => document.body.textContent ?? "";

const says: Record<string, () => void> = {
  "block-stale": () => expect(text()).toContain(en["err.resolver_rules_stale"]),
  "block-idn": () => expect([...document.querySelectorAll("textarea")][0]!.value).toContain("реклама.рф"),
  "block-many": () => expect([...document.querySelectorAll("textarea")][0]!.value.split("\n")).toHaveLength(1000),
  "block-who": () => expect(document.querySelectorAll(".bk-nd")).toHaveLength(4),
  "block-who-none": () => expect(document.querySelectorAll(".bk-nd")).toHaveLength(0),
  "block-helper": () => expect(text()).toContain(en["subs.dnsOpt.ownerOnly"]),
  "block-edge": () => expect(text()).toContain(en["dn.bk.edgeT"]),
  "block-load": () => expect(text()).toContain(en["common.loading"]),
  "block-err": () => expect(text()).toContain(en["common.retry"]),
};

describe("the scenes of Ad blocking", () => {
  it.each(blockScenes.map((s) => s.state))("%s draws", async (state) => {
    await draw(state);
    expect(text()).not.toMatch(/undefined|\bdn\.[a-z]+\./);
    says[state.replace(/-(light|phone|fa)$/, "")]?.();
  });
  it("draws in every language", async () => {
    for (const lang of langs) {
      await draw("block-who", lang);
      expect(text(), lang).not.toMatch(/undefined|\bdn\.[a-z]+\./);
      expect(document.querySelectorAll("textarea"), lang).toHaveLength(2);
      drop();
    }
  });
});

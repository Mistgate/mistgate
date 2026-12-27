import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { AssistantAudience, AssistantEffort, AssistantMemoryAudience, AssistantProvider } from "@/gen/mistgate/admin/v1/assistant_pb";
import { setLang } from "@/i18n";
import { AssistantTab } from "./settings";

const getAssistantSettings = vi.fn();
const updateAssistantSettings = vi.fn();
const setProviderKey = vi.fn();
const setAssistantNodeAddresses = vi.fn();
vi.mock("@/lib/api", async (orig) => ({
  ...(await orig<object>()),
  assistant: {
    getAssistantSettings: (...a: unknown[]) => getAssistantSettings(...a),
    updateAssistantSettings: (...a: unknown[]) => updateAssistantSettings(...a),
    setProviderKey: (...a: unknown[]) => setProviderKey(...a),
    setAssistantNodeAddresses: (...a: unknown[]) => setAssistantNodeAddresses(...a),
    listProviderModels: async () => ({ models: [{ id: "deepseek-v4.1-flash", name: "deepseek-v4.1-flash", contextTokens: 0n, inputUsdPerMtok: 0.3, outputUsdPerMtok: 1.2, recommended: true }] }),
  },
}));
vi.mock("@/components/step-up", () => ({
  useStepUp: () => async <T,>(call: () => Promise<T>) => call(),
  isStepUpCancelled: () => false,
}));

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});

let root: Root | null = null;
let host: HTMLDivElement | null = null;
afterEach(() => {
  setLang("en");
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  getAssistantSettings.mockReset();
  updateAssistantSettings.mockReset();
  setProviderKey.mockReset();
  setAssistantNodeAddresses.mockReset();
});

const status = (provider: AssistantProvider, connected: boolean) => ({
  provider,
  connected,
  keyHint: connected ? "JGpA" : "",
  addedUnix: 0n,
  choice: { provider, model: "", budgetUsdMonth: 20 },
  spentUsdMonth: 0,
  lastErrorCode: "",
  lastErrorUnix: 0n,
});

async function mount(includeCustom = false, nodeAddresses = false) {
  // what a panel answers before the owner ever picked a provider: none stored, only Ollama Cloud connected
  getAssistantSettings.mockResolvedValue({
    settings: { enabled: true, provider: AssistantProvider.UNSPECIFIED, effort: AssistantEffort.UNSPECIFIED, audience: AssistantAudience.UNSPECIFIED, panelNotes: "", retentionDays: 90, nodeAddresses },
    providers: [status(AssistantProvider.ANTHROPIC, false), status(AssistantProvider.DEEPSEEK, false), status(AssistantProvider.ZAI, false), status(AssistantProvider.OLLAMA_CLOUD, true), status(AssistantProvider.OPENCODE_GO, false), ...(includeCustom ? [status(AssistantProvider.CUSTOM_1, false)] : [])],
    usage: [],
  });
  updateAssistantSettings.mockResolvedValue({ settings: {}, providers: [] });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <AssistantTab />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  for (let i = 0; i < 6; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
}
const click = (b: Element | undefined | null) => act(async () => void b?.dispatchEvent(new MouseEvent("click", { bubbles: true })));

describe("the assistant's settings", () => {
  const saveButton = () => [...document.querySelectorAll("button")].find((b) => b.textContent?.trim() === "Save");

  it("offers Save only once something changed, then saves the provider the select shows and only the connected providers' choices", async () => {
    await mount();
    expect(saveButton()).toBeUndefined();
    const thorough = [...document.querySelectorAll("[role=radio]")].find((r) => r.textContent?.trim() === "Thorough");
    await click(thorough);
    expect(saveButton()).toBeDefined();
    await click(saveButton());
    for (let i = 0; i < 4; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
    expect(updateAssistantSettings).toHaveBeenCalledTimes(1);
    const req = updateAssistantSettings.mock.calls[0]![0] as { settings: { provider: number; effort: number; audience: number }; choices: { provider: number }[] };
    expect(req.settings.provider).toBe(AssistantProvider.OLLAMA_CLOUD);
    expect(req.settings.effort).toBe(AssistantEffort.THOROUGH);
    expect(req.settings.audience).toBe(AssistantAudience.OWNER);
    expect(req.choices.map((c) => c.provider)).toEqual([AssistantProvider.OLLAMA_CLOUD]);
  });

  it("the new memory is the owner's until it is opened to everybody", async () => {
    await mount();
    const choice = () => document.querySelector("[role=radiogroup][aria-label='New memory']")!;
    expect(choice().querySelector("[aria-checked=true]")?.textContent).toBe("Only me");
    await click([...choice().querySelectorAll("[role=radio]")][1]);
    await click(saveButton());
    for (let i = 0; i < 4; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
    expect((updateAssistantSettings.mock.calls[0]![0] as { settings: { memoryAudience: number } }).settings.memoryAudience).toBe(AssistantMemoryAudience.EVERYONE);
  });

  it("discards changes and lists the provider in use first", async () => {
    await mount();
    const names = [...document.querySelectorAll(".ai-pn > b")].map((b) => b.textContent);
    expect(names[0]).toContain("Ollama Cloud");
    expect(names[0]).toContain("In use");
    await click([...document.querySelectorAll("[role=radio]")].find((r) => r.textContent?.trim() === "Quick"));
    expect(saveButton()).toBeDefined();
    await click([...document.querySelectorAll("button")].find((b) => b.textContent?.trim() === "Discard"));
    expect(saveButton()).toBeUndefined();
  });

  it("draws the board's page: the three cards, the usage on the side, a provider opens to its model and budget", async () => {
    await mount();
    expect([...document.querySelectorAll(".pp-sh h3")].map((h) => h.textContent)).toEqual(["Assistant", "Access and history", "Providers", "This month"]);
    // the provider in use is open: its model, the budget and the month's spending, and the two actions on its key
    expect(document.querySelector("select[aria-label='Model']")).not.toBeNull();
    expect(document.querySelector("[role=progressbar]")).not.toBeNull();
    const texts = [...document.querySelectorAll(".ai-pd button")].map((b) => b.textContent);
    expect(texts).toEqual(["Replace key", "Delete key"]);
    // a provider with no key says so and offers to connect it
    const off = [...document.querySelectorAll(".ai-prov.off")];
    expect(off.length).toBe(4);
    expect(off[0]!.textContent).toContain("Not connected");
    expect([...off[0]!.querySelectorAll("button")].some((b) => b.textContent?.trim() === "Connect")).toBe(true);
  });

  it("lets the owner configure a local custom provider without a key", async () => {
    await mount(true);
    const card = [...document.querySelectorAll(".ai-prov")].find((el) => el.textContent?.includes("Custom provider 1"));
    expect(card).toBeTruthy();
    await click([...card!.querySelectorAll("button")].find((b) => b.textContent?.trim() === "Connect"));
    const win = document.querySelector<HTMLElement>("[role=dialog]")!;
    expect(win.textContent).toContain("Connect Custom provider 1");
    const fill = async (label: string, value: string) => {
      const input = [...win.querySelectorAll("label")].find((el) => el.textContent?.includes(label))?.querySelector("input") as HTMLInputElement;
      expect(input).toBeTruthy();
      await act(async () => {
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, value);
        input.dispatchEvent(new Event("input", { bubbles: true }));
      });
    };
    await fill("Name", "Local model");
    await fill("API address", "http://127.0.0.1:11434/v1");
    await fill("Model ID", "model-test");
    await click(win.querySelector('input[type="checkbox"]'));
    setProviderKey.mockResolvedValue({});
    await click([...win.querySelectorAll("button")].find((b) => b.textContent?.includes("Check and save")));
    expect(setProviderKey).toHaveBeenCalledWith(expect.objectContaining({ provider: AssistantProvider.CUSTOM_1, customName: "Local model", customModel: "model-test", allowLocal: true, apiKey: "" }));
  });

  it("sends a key once, from a password field, and says inline when the provider refuses it", async () => {
    await mount();
    const card = [...document.querySelectorAll(".ai-prov.off")].find((el) => el.textContent?.includes("Anthropic"));
    await click([...card!.querySelectorAll("button")].find((b) => b.textContent?.trim() === "Connect"));
    const win = document.querySelector<HTMLElement>("[role=dialog]")!;
    const input = win.querySelector<HTMLInputElement>('input[type="password"]')!;
    expect(input.getAttribute("autocomplete")).toBe("off");
    // nothing goes before there is a key
    await click([...win.querySelectorAll("button")].find((b) => b.textContent?.includes("Check and save")));
    expect(setProviderKey).not.toHaveBeenCalled();
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, "not-a-real-key");
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
    setProviderKey.mockResolvedValue({});
    await click([...win.querySelectorAll("button")].find((b) => b.textContent?.includes("Check and save")));
    expect(setProviderKey).toHaveBeenCalledWith(expect.objectContaining({ provider: AssistantProvider.ANTHROPIC, apiKey: "not-a-real-key" }));
  });

  describe("the node address switch", () => {
    const sw = () => document.querySelector<HTMLElement>("[role=switch][aria-label='The assistant sees node addresses']");
    const body = () => document.body.textContent ?? "";
    const tick = async () => {
      for (let i = 0; i < 4; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
    };

    it("is off and says what turning it on asks for; on, it saves allow: true by itself, not with the form", async () => {
      setAssistantNodeAddresses.mockResolvedValue({ nodeAddresses: true });
      await mount();
      expect(sw()?.getAttribute("aria-checked")).toBe("false");
      expect(body()).toContain("Turning it on is confirmed with a passkey or a code");
      await click(sw());
      await tick();
      expect(setAssistantNodeAddresses).toHaveBeenCalledWith({ allow: true });
      expect(updateAssistantSettings).not.toHaveBeenCalled();
      expect(saveButton()).toBeUndefined();
      expect(body()).toContain("The assistant sees node addresses");
    });

    it("turns off at once with allow: false", async () => {
      setAssistantNodeAddresses.mockResolvedValue({ nodeAddresses: false });
      await mount(false, true);
      expect(sw()?.getAttribute("aria-checked")).toBe("true");
      expect(body()).toContain("Turns off at once");
      await click(sw());
      await tick();
      expect(setAssistantNodeAddresses).toHaveBeenCalledWith({ allow: false });
      expect(body()).toContain("Node addresses are hidden from the assistant");
    });

    it("says the permission was not saved when the panel refuses", async () => {
      setAssistantNodeAddresses.mockRejectedValue(new Error("boom"));
      await mount();
      await click(sw());
      await tick();
      expect(body()).toContain("Couldn’t save the permission");
    });
  });
});

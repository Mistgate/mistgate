import { QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { setLang } from "@/i18n";
import { en } from "@/i18n/en";
import { setEffectsEnabled } from "@/lib/effects";
import { doctorQuery } from "@/lib/health";
import { nodePageData, type NState } from "../dev-kit-node-page";
import { NodeDoctorTab, type OldResolver } from "./doctor";

// The Doctor tab on the data of the dev-kit scene: the summary card with a cell per check, the problems as cards, the rest as lists.

const health = vi.hoisted(() => ({ runDoctor: vi.fn(), applyFix: vi.fn() }));
vi.mock("@/lib/api", async (orig) => ({ ...(await orig<typeof import("@/lib/api")>()), health: { ...(await orig<typeof import("@/lib/api")>()).health, ...health } }));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to, className }: { children?: ReactNode; to: string; className?: string }) => (
    <a href={to} className={className}>
      {children}
    </a>
  ),
  useNavigate: () => () => {},
  useSearch: () => ({}),
}));

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});
beforeEach(() => {
  setLang("en");
  health.runDoctor.mockReset();
  health.applyFix.mockReset();
});

let root: Root | null = null;
let host: HTMLDivElement | null = null;
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
});

async function mount(state: NState, oldResolver?: OldResolver, more: string[] = [], warp?: Record<string, string>) {
  const { qc } = nodePageData(state);
  // checks the scene does not have, made like its first one
  if (more.length) qc.setQueryData(doctorQuery("nod_de1").queryKey, (d) => d && { ...d, nodes: d.nodes.map((n) => ({ ...n, items: [...n.items, ...more.map((id) => ({ ...n.items[0]!, id, titleKey: `doctor.${id}.title` }))] })) });
  if (warp) qc.setQueryData(doctorQuery("nod_de1").queryKey, (d) => d && { ...d, nodes: d.nodes.map((n) => ({ ...n, items: [...n.items, { ...n.items[0]!, id: "warp_path", titleKey: "doctor.warp_path.title", detailCode: "warp_path.up", params: warp }] })) });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  await act(async () =>
    root!.render(
      <QueryClientProvider client={qc}>
        <ToastProvider>
          <NodeDoctorTab nodeId="nod_de1" nodeName="de1" country="DE" oldResolver={oldResolver} />
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
}
const text = () => host!.textContent ?? "";
const cells = () => [...host!.querySelectorAll(".nd-dr-strip i")].map((i) => i.className);
const buttons = (label: string) => [...host!.querySelectorAll("button")].filter((b) => b.textContent?.includes(label));

describe("the Doctor tab", () => {
  it("says where WARP comes out; a param it does not know, or an old node without the country, changes nothing else", async () => {
    await mount("calm", undefined, [], { state: "up", backend: "kernel", colo: "AMS", country: "NL", someday: "x" });
    expect(text()).toContain("Exit: Netherlands · AMS. The node is in Germany, sites see the Netherlands");
    act(() => root!.unmount());
    host!.remove();
    await mount("calm", undefined, [], { state: "up", backend: "kernel", colo: "FRA" });
    expect(text()).toContain("Exit: FRA, country unknown");
    act(() => root!.unmount());
    host!.remove();
    await mount("calm", undefined, [], { state: "up", backend: "kernel" });
    expect(text()).toContain("WARP is up via kernel");
  });

  it("says the node is healthy and draws a cell per check, the accepted one grey", async () => {
    await mount("calm");
    expect(host!.querySelector("h3")!.textContent).toBe("The node is healthy");
    expect(text()).toContain("14 of 14 are fine");
    expect(text()).toContain("Accepted by you"); // the warning accepted as normal says so, with the way back
    expect(buttons("Count it again")).toHaveLength(1);
    expect(cells()).toHaveLength(14);
    expect(cells().filter((c) => c === "mute")).toHaveLength(1); // CPU steal, accepted as normal
    expect(host!.querySelector(".nd-dr-sum")!.className).toContain("ok");
    expect(text()).toContain("The doctor inspects the host every 10 minutes");
    expect(buttons("Run again")).toHaveLength(1);
  });

  it("puts what needs attention in cards, with the reason and what can be done, and counts them", async () => {
    await mount("alerts");
    expect(host!.querySelector("h3")!.textContent).toBe("2 checks need attention");
    expect(text()).toContain("2 of 14");
    expect(host!.querySelectorAll("section h4").length).toBeGreaterThanOrEqual(2);
    expect(cells().filter((c) => c === "warn")).toHaveLength(2);
    expect(buttons("This is normal for this node").length).toBeGreaterThan(0);
  });

  it("is red when a check failed, and names it", async () => {
    await mount("limit");
    expect(host!.querySelector(".nd-dr-sum")!.className).toContain("crit");
    expect(host!.querySelector("h3")!.textContent).toContain("The node is at risk");
    expect(cells().filter((c) => c === "crit")).toHaveLength(1);
  });

  it("invites to the first inspection when there is no report yet", async () => {
    await mount("new");
    expect(host!.querySelector("h3")!.textContent).toBe("Doctor hasn’t inspected this node yet");
    expect(buttons("Inspect")).toHaveLength(1);
    expect(cells().every((c) => c === "wait")).toBe(true);
  });

  it("does not offer to inspect a node that does not answer, and says what it shows is the last report", async () => {
    await mount("down");
    expect(text()).toContain("Doctor can’t examine the node");
    expect(buttons("Run again")).toHaveLength(0);
  });

  it("fills the cells in turn while the node is looked at, and gives them back when it has answered", async () => {
    let answer: (v: unknown) => void = () => {};
    health.runDoctor.mockReturnValue(new Promise((r) => (answer = r)));
    await mount("alerts");
    await act(async () => buttons("Run again")[0]!.click());
    // the mutation turns pending on the render after the click: on a busy machine that is not yet the same tick
    await act(async () => vi.waitFor(() => expect(host!.querySelector("h3")!.textContent).toBe("Inspecting the node"), { timeout: 3000 }));
    expect(cells().filter((c) => c === "now")).toHaveLength(1);
    expect(buttons("Inspecting")[0]!.hasAttribute("disabled") || buttons("Inspecting")[0]!.getAttribute("data-disabled") !== null).toBe(true);
    expect(health.runDoctor).toHaveBeenCalledWith({ nodeId: "nod_de1" });
    await act(async () => answer({ nowUnix: 1, nodes: [] }));
  });

  it("with the reveal animation the card's edge has the look going round while the node is looked at, and a wave from the icon at the start (the board's dr-loop and dr-wave); without it, neither", async () => {
    let answer: (v: unknown) => void = () => {};
    health.runDoctor.mockReturnValue(new Promise((r) => (answer = r)));
    setEffectsEnabled(true);
    await mount("alerts");
    const card = () => host!.querySelector(".nd-dr-sum")!;
    expect(card().querySelector(".fl-loop, .fl-wv")).toBeNull();
    await act(async () => buttons("Run again")[0]!.click());
    await act(async () => vi.waitFor(() => expect(card().querySelector(".fl-loop")).not.toBeNull(), { timeout: 3000 }));
    await act(async () => void (await new Promise((r) => setTimeout(r, 20))));
    expect(card().querySelector(".fl-wv")).not.toBeNull();
    expect(card().querySelectorAll(".fl-eg")).toHaveLength(2);
    await act(async () => answer({ nowUnix: 1, nodes: [] }));
    // react-query hands the mutation's new state to the component on a setTimeout(0), which act() does not wait for
    await act(async () => vi.waitFor(() => expect(host!.querySelector(".fl-loop")).toBeNull(), { timeout: 3000 }));
    setEffectsEnabled(false);
    await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
    expect(host!.querySelector(".fl-wv, .fl-eg, .fl-loop")).toBeNull();
  });

  it("an agent too old for the node's own resolver has a quiet line for it beside the server's and a grey cell, and is not among the fine ones", async () => {
    const line = () => [...host!.querySelectorAll("li")].find((l) => l.querySelector("b")?.textContent === en["doctor.node_resolver.title"]);
    await mount("calm");
    expect(line()).toBeUndefined();
    act(() => root?.unmount());
    host?.remove();

    await mount("calm", { agent: "v0.1.71", on: false });
    expect(line()!.textContent).toContain(en["np.doc.resolverOld"]);
    expect(line()!.textContent).toContain("agent v0.1.71");
    expect(line()!.querySelector("a")!.getAttribute("href")).toBe("/updates");
    expect(line()!.previousElementSibling!.querySelector("b")!.textContent).toBe(en["doctor.resolver.title"]);
    expect(host!.querySelector("h3")!.textContent).toBe("The node is healthy");
    expect(text()).toContain("14 of 15 are fine");
    expect(cells()).toHaveLength(15);
    expect(cells().filter((c) => c === "mute")).toHaveLength(2); // and CPU steal, accepted as normal
    act(() => root?.unmount());
    host?.remove();

    // one that runs an early resolver has it, and only does not say how it does; a viewer has no updates to go to
    await mount("viewer", { agent: "v0.1.80", on: true });
    expect(line()!.textContent).toContain(en["rsv.why.oldOn"]);
    expect(line()!.querySelector("a")).toBeNull();
    act(() => root?.unmount());
    host?.remove();

    // its cell waits for its turn like the others while the node is looked at
    let answer: (v: unknown) => void = () => {};
    health.runDoctor.mockReturnValue(new Promise((r) => (answer = r)));
    await mount("alerts", { agent: "v0.1.71", on: false });
    await act(async () => buttons("Run again")[0]!.click());
    await act(async () => vi.waitFor(() => expect(host!.querySelector("h3")!.textContent).toBe("Inspecting the node"), { timeout: 3000 }));
    expect(cells()).toHaveLength(15);
    expect(cells()).not.toContain("mute");
    await act(async () => answer({ nowUnix: 1, nodes: [] }));
    act(() => root?.unmount());
    host?.remove();

    // the node sends the check itself (updated a moment ago, the page still has the old agent): its line is enough
    await mount("calm", { agent: "v0.1.71", on: false }, ["node_resolver"]);
    expect(line()).toBeDefined();
    expect(text()).not.toContain(en["np.doc.resolverOld"]);
    expect(cells()).toHaveLength(15);
    act(() => root?.unmount());
    host?.remove();

    // nothing was inspected yet: no lines at all
    await mount("new", { agent: "v0.1.71", on: false });
    expect(line()).toBeUndefined();
    expect(cells()).toHaveLength(14);
  });

  it("shakes the card of a repair that failed, once", async () => {
    await mount("alerts");
    health.applyFix.mockImplementation(async (r: { dryRun: boolean }) => (r.dryRun ? { planId: "p1", plan: { params: {}, labelKey: "", detail: "" } } : { applied: false, error: "refused", resultParams: {} }));
    const card = () => [...host!.querySelectorAll("section")].find((c) => c.textContent?.includes("Trim the journal"))!;
    await act(async () => buttons("Trim the journal")[0]!.click());
    await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
    expect(card().classList.contains("nd-shaking")).toBe(false);
    const apply = () => [...document.querySelectorAll("[role=dialog] button")].find((b) => b.textContent === "Apply");
    await act(async () => (apply() as HTMLElement | undefined)?.click());
    await act(async () => void (await new Promise((r) => setTimeout(r, 20))));
    expect(card().classList.contains("nd-shaking")).toBe(true);
  });
});

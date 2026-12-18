import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { CopyButton } from "@/components/copy-button";
import { ToastProvider } from "./toast";

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});

let root: Root | null = null;
let host: HTMLDivElement | null = null;
afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
});

function mount(ui: React.ReactElement) {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  act(() => root!.render(ui));
  return host;
}

describe("CopyButton", () => {
  it("holds the width of both words and shows one of them as text", async () => {
    vi.useFakeTimers();
    Object.defineProperty(navigator, "clipboard", { value: { writeText: () => Promise.resolve() }, configurable: true });
    const el = mount(
      <ToastProvider>
        <CopyButton value="x" label="Copy it" variant="secondary" />
      </ToastProvider>,
    );
    const b = el.querySelector("button")!;
    expect(b.textContent).toBe("Copy it");
    // the other word is the ::before of its own cell of the grid, so the button is as wide as the longer one
    expect([...b.querySelectorAll("[data-t]")].map((s) => s.getAttribute("data-t"))).toEqual(["Copy it", "Copied"]);
    expect(b.hasAttribute("data-copied")).toBe(false);
    await act(async () => {
      b.click();
    });
    expect(b.textContent).toBe("Copied");
    expect(b.hasAttribute("data-copied")).toBe(true);
    await act(async () => {
      vi.advanceTimersByTime(2100);
    });
    expect(b.textContent).toBe("Copy it");
    vi.useRealTimers();
  });
});

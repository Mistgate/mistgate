import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { Modal } from "./modal";
import { ToastProvider, useToast } from "./toast";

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

function Buttons() {
  const toast = useToast();
  return (
    <>
      <button onClick={() => toast.error("The node is not connected.")}>e1</button>
      <button onClick={() => toast.error("This name is taken.")}>e2</button>
      <button onClick={() => toast("Saved")}>n1</button>
      <button onClick={() => toast("Copied")}>n2</button>
    </>
  );
}

const press = (label: string) => act(() => [...document.querySelectorAll("button")].find((b) => b.textContent === label)!.click());
const shown = () => [...document.querySelectorAll("[role=dialog], [role=alertdialog]")].map((r) => `${r.getAttribute("role")}: ${r.textContent}`);

describe("toast", () => {
  it("keeps an error, read out at once and closable, above the note that came after it", () => {
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
    act(() =>
      root!.render(
        <ToastProvider>
          <Buttons />
        </ToastProvider>,
      ),
    );
    press("e1");
    press("n1");
    expect(shown()).toEqual(["alertdialog: !The node is not connected.", "dialog: Saved"]);
    expect(document.querySelector("[role=alert]")?.textContent).toBe("The node is not connected.");
    expect(document.querySelector("[role=alertdialog] button[aria-label=Close]")).not.toBeNull();

    // one of each: a new note replaces the note, a new error the error
    press("n2");
    press("e2");
    expect(shown()).toEqual(["alertdialog: !This name is taken.", "dialog: Copied"]);
  });

  // where they stand over the window is a rule of index.css, which jsdom does not lay out
  it("over an open window: its buttons work, the window and what was typed stay, a screen reader still gets it", () => {
    const undo = vi.fn();
    function Page() {
      const toast = useToast();
      const [open, setOpen] = useState(true);
      return (
        <Modal open={open} onOpenChange={setOpen} title="Add a person">
          <input aria-label="Name" />
          <button onClick={() => toast.error("This name is taken.")}>add</button>
          <button onClick={() => toast("User removed", { undo })}>remove</button>
        </Modal>
      );
    }
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
    act(() =>
      root!.render(
        <ToastProvider>
          <Page />
        </ToastProvider>,
      ),
    );
    const name = () => document.querySelector<HTMLInputElement>("input[aria-label=Name]");
    name()!.value = "alice";
    press("add");
    press("remove");
    expect(document.querySelector("[data-window][data-open]")).not.toBeNull(); // index.css finds the open window by it
    const viewport = document.querySelector("[data-toast-viewport]")!;
    expect(viewport.closest("[aria-hidden=true], [inert]")).toBeNull();
    expect(document.querySelector("[role=alert]")!.closest("[aria-hidden=true], [inert]")).toBeNull();

    const click = (el: Element) =>
      act(() => {
        for (const type of ["pointerdown", "mousedown", "pointerup", "mouseup", "click"]) el.dispatchEvent(new MouseEvent(type, { bubbles: true, cancelable: true }));
      });
    click(viewport.querySelector("button[aria-label=Close]")!);
    expect(viewport.textContent).not.toContain("This name is taken.");
    click([...viewport.querySelectorAll("button")].find((b) => b.textContent === "Undo")!);
    expect(undo).toHaveBeenCalledOnce();
    expect(name()?.value).toBe("alice");
  });
});

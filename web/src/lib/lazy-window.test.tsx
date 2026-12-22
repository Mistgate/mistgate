import { act, Suspense } from "react";
import { createRoot } from "react-dom/client";
import { beforeAll, expect, it, vi } from "vitest";
import { lazyWindow } from "./lazy-window";

beforeAll(() => void ((globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true));

it("a chunk that does not come closes the window, and the next opening asks for it again", async () => {
  const load = vi.fn<() => Promise<() => React.JSX.Element>>().mockRejectedValueOnce(new Error("no chunk")).mockResolvedValue(() => <p>here</p>);
  const Window = lazyWindow(load);
  const gone = vi.fn();
  const open = async () => {
    const host = document.createElement("div");
    const root = createRoot(host);
    await act(async () =>
      root.render(
        <Suspense fallback={null}>
          <Window onGone={gone} />
        </Suspense>,
      ),
    );
    const text = host.textContent;
    act(() => root.unmount());
    return text;
  };
  expect(await open()).toBe("");
  expect(gone).toHaveBeenCalled();
  expect(await open()).toBe("here");
  expect(load).toHaveBeenCalledTimes(2);
});

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { dictionaries, fill, pickForm } from "@/i18n";
import { noticeSettingsQuery } from "@/lib/usernotify";
import { BroadcastWarn } from "./broadcast-warn";

// The line under a broadcast an agent proposed: always that it needs the owner; then the pause still on, else the pause it starts.

vi.mock("@/lib/api", () => ({ userNotify: {} }));

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});
let root: Root | null = null;
afterEach(() => {
  act(() => root?.unmount());
  document.body.innerHTML = "";
});

const en = dictionaries.en as Record<string, string>;
const NOW = 1_800_000_000;

function line(gapMin: number, notBefore: number) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  qc.setQueryData(noticeSettingsQuery.queryKey, { broadcast: { gapMin, storedJson: "" } } as never);
  const host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
  act(() =>
    root!.render(
      <QueryClientProvider client={qc}>
        <BroadcastWarn notBefore={notBefore} nowMs={NOW * 1000} />
      </QueryClientProvider>,
    ),
  );
  return host.textContent;
}

describe("BroadcastWarn", () => {
  it("says the pause this broadcast starts", () => {
    expect(line(10, 0)).toBe(`${en["bc.ap.warn"]}. ${fill(pickForm(en["bc.ap.gap"]!, 10, "en"), { n: 10 }, false)}`);
  });

  it("while the last one's pause is on, says from when it can go instead", () => {
    expect(line(10, NOW + 360)).toMatch(new RegExp(`^${en["bc.ap.warn"]}[.] The pause is still on: it can go from `));
  });

  it("with no pause in the settings, says only that it needs the owner", () => {
    expect(line(0, NOW - 60)).toBe(en["bc.ap.warn"]);
  });
});

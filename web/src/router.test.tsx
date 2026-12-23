import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it } from "vitest";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { en } from "@/i18n/en";
import { meQuery, queryClient } from "@/lib/session";
import { router } from "./router";

it("a screen that fails to draw shows its own error, in place of the screen alone", async () => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  const Failed = router.options.defaultErrorComponent!;
  const host = document.createElement("div");
  const root = createRoot(host);
  await act(async () => root.render(<Failed error={new RangeError("Invalid time value")} reset={() => {}} />));
  expect(host.textContent).toBe(en["err.generic"] + en["common.retry"]);
  act(() => root.unmount());
});

it("an old link to the DNS tab of Subscriptions opens the DNS section, with the rest of the link and its anchor; the other tabs stay", async () => {
  queryClient.setQueryData(meQuery.queryKey, { admin: { id: "a", role: Role.OWNER } } as never);
  const at = async (href: string) => {
    router.history.push(href);
    await router.load();
    const { pathname, search, hash } = router.state.location;
    return { pathname: pathname.replace(/^.*(?=\/(dns|subscriptions))/, ""), search, hash };
  };
  expect(await at("/subscriptions?tab=dns&user=usr_1&x=2#presets")).toEqual({ pathname: "/dns", search: expect.objectContaining({ user: "usr_1", x: 2 }), hash: "presets" });
  expect((await at("/subscriptions?tab=dns")).search).not.toHaveProperty("tab");
  expect(await at("/subscriptions?tab=rules")).toEqual({ pathname: "/subscriptions", search: { tab: "rules" }, hash: "" });
  expect(await at("/dns?tab=blocking")).toEqual({ pathname: "/dns", search: { tab: "blocking" }, hash: "" });
}, 30_000);

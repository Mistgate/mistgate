import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { ToastProvider } from "@/components/ui/toast";
import { AwgSettings } from "./awg-settings";
import { noEffect } from "./no-effect";
import { PageFields } from "./page-fields";
import { allFields, parseSchema, type Settings } from "./schema";
import * as fixture from "./schema.fixtures";
import { SchemaForm } from "./schema-form";

// "Has no effect now": which values of a profile another setting makes useless (no-effect.ts), and that the forms say it without
// touching the value.

vi.mock("@/lib/api", () => ({ awg: { listMimicryPresets: async () => ({ presets: [], domains: [] }), generateObfuscation: vi.fn() } }));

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

const of = (protocol: string, s: Settings) => Object.fromEntries(noEffect(protocol, s));
const awg = (o: Record<string, unknown>, version = "3.1"): Settings => ({ version, obfuscation: { preset: "dns", jc: 5, per_device_signature: false, ...o } });

describe("which values have no effect", () => {
  it("Hysteria2: the ceilings while the client's speed is ignored, the password without obfuscation", () => {
    expect(of("hysteria2", { ignore_client_bandwidth: true, up_mbps: 100, down_mbps: 0, obfs: { type: "salamander", password: "x" } })).toEqual({ up_mbps: "bbr" });
    expect(of("hysteria2", { ignore_client_bandwidth: false, up_mbps: 100, down_mbps: 300, obfs: { type: "none", password: "••••" } })).toEqual({ "obfs.password": "obfsOff" });
    expect(of("hysteria2", { ignore_client_bandwidth: true, up_mbps: 0, down_mbps: 0, obfs: { type: "none", password: "" } })).toEqual({});
  });

  it("AmneziaWG 2.0: what only 3.1 knows, when it holds a value", () => {
    const v = { header_protection_key: "••••", random_trailers: true, disable_cookies: false, rekey_after_time: "", max_handshake_attempts: "18-22" };
    expect(of("awg", awg(v, "2.0"))).toEqual({ "obfuscation.header_protection_key": "only31", "obfuscation.random_trailers": "only31", "obfuscation.max_handshake_attempts": "only31" });
    expect(of("awg", awg(v))).toEqual({});
    const all = ["header_protection_key", "random_trailers", "disable_cookies", "content_padding_addition", "rekey_after_time", "rekey_timeout", "reject_after_time", "keepalive_timeout", "max_handshake_attempts"];
    expect(of("awg", awg(Object.fromEntries(all.map((k) => [k, "1-2"])), "2.0"))).toEqual(Object.fromEntries(all.map((k) => [`obfuscation.${k}`, "only31"])));
  });

  it("AmneziaWG: the junk sizes without junk", () => {
    expect(of("awg", awg({ jc: 0, jmin: 24, jmax: 71 }))).toEqual({ "obfuscation.jmin": "junkOff", "obfuscation.jmax": "junkOff" });
    expect(of("awg", awg({ jmin: 24, jmax: 71 }))).toEqual({});
    expect(of("awg", awg({ jc: "", jmin: 24, jmax: 71 }))).toEqual({}); // being typed
  });

  it("AmneziaWG: the seed or I1-I5, by who makes the signature", () => {
    const v = { signature_seed: "9f2c", i1: "<t>", i2: "" };
    expect(of("awg", awg(v))).toEqual({ "obfuscation.signature_seed": "sharedSignature" });
    expect(of("awg", awg({ ...v, per_device_signature: true }))).toEqual({ "obfuscation.i1": "ownSignature" });
    for (const preset of ["stun", "webrtc", "dtls", "custom"]) expect(of("awg", awg({ ...v, per_device_signature: true, preset }))).toEqual({ "obfuscation.signature_seed": "sameLook" });
    // a profile saved without a seed gets one
    expect(of("awg", awg({ ...v, signature_seed: "", per_device_signature: true }))).toEqual({ "obfuscation.i1": "ownSignature" });
  });

  it("plain WireGuard and the other protocols: nothing", () => {
    expect(of("awg", awg({ jc: 0, jmin: 1, signature_seed: "9f" }, "wg"))).toEqual({});
    expect(of("vless", { up_mbps: 5, ignore_client_bandwidth: true })).toEqual({});
  });
});

describe("the forms", () => {
  const draw = async (node: React.ReactNode) => {
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
    await act(async () =>
      root!.render(
        <QueryClientProvider client={new QueryClient()}>
          <ToastProvider>{node}</ToastProvider>
        </QueryClientProvider>,
      ),
    );
    return host;
  };
  const hy: Settings = { ignore_client_bandwidth: true, up_mbps: 100, down_mbps: 0, obfs: { type: "none", password: "" } };
  const common = { protocol: "hysteria2", groups: parseSchema(fixture.hy2), problems: [], onChange: () => {} };

  it.each([
    ["the profile's page", PageFields],
    ["the wizard", SchemaForm],
  ])("%s says it under the ceiling that has a value; the value stays in its box", async (_n, Form) => {
    const el = await draw(<Form {...common} settings={hy} base={hy} />);
    await act(async () => [...el.querySelectorAll("button")].find((b) => b.getAttribute("aria-expanded") === "false")!.click());
    expect(el.textContent!.split("Has no effect now: BBR sets the speed")).toHaveLength(2);
    const box = el.querySelector<HTMLInputElement>("input[aria-label='Upload ceiling']")!;
    expect([box.value, box.disabled]).toEqual(["100", false]);
    expect(document.getElementById(box.getAttribute("aria-describedby")!)!.textContent).toBe("Has no effect now: BBR sets the speed");
    expect(el.querySelector("input[aria-label='Download ceiling']")!.hasAttribute("aria-describedby")).toBe(false);
  });

  it("the AmneziaWG block: one line for the values of a group with the same reason", async () => {
    const s = awg({ jc: 0, jmin: 24, jmax: 71, signature_seed: "9f2c" });
    const el = await draw(
      <AwgSettings fields={allFields(parseSchema(fixture.awg))} settings={s} base={s} problems={[]} onChange={() => {}} onRow={() => {}} lead={null} locked={false} egressNote={() => null} twin={null} onGo={() => {}} scene={new Set(["adv"])} />,
    );
    expect([...el.querySelectorAll(".pp-hgr > .pp-q1")].map((x) => x.textContent)).toEqual([
      "Junk size, min (Jmin), Junk size, max (Jmax) · Has no effect now: junk packets are off",
      "Signature seed · Has no effect now: all devices share one signature",
    ]);
  });
});

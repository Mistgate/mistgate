import { act } from "react";
import { createRoot } from "react-dom/client";
import { describe, expect, it } from "vitest";
import type { ProfileSummary } from "@/gen/mistgate/admin/v1/profile_pb";
import { dictionaries, fill, intlLocaleOf, pickForm, type Lang } from "@/i18n";
import type { Tx } from "@/screens/users/t";
import { versionOf } from "./list-row";
import { buildDay, engineText, isBehind, lineOf, lineText, ProfileLine, versionRows } from "./engine";

const tx = (lang: Lang): Tx => {
  const dict = dictionaries[lang] as Record<string, string>;
  const t = (k: string, v?: Record<string, string | number>) => fill(dict[k] ?? k, v);
  return Object.assign(t, { n: (k: string, n: number, v?: object) => fill(pickForm(dict[k]!, n, lang), { n, ...v }), opt: t, lang, locale: intlLocaleOf(lang) }) as unknown as Tx;
};
const ru = tx("ru");
const e = (version = "", build = "", kernel = false) => ({ version, build, kernel });
const profile = (protocol: string, summary: string, engines: [string, string[]][] = []) => ({ protocol, summary, engines: engines.map(([version, nodeIds]) => ({ version, nodeIds })) }) as unknown as ProfileSummary;

describe("what a node runs a protocol with", () => {
  it("names the software by its own number, ours by the node's version, AmneziaWG by what it runs on", () => {
    expect(engineText("hysteria2", e("2.14.1"), ru)).toBe("Hysteria 2.14.1");
    expect(engineText("vless", e("26.11.9"), ru, { short: true })).toBe("Xray 26.11.9");
    expect(engineText("trusttunnel", e(), ru, { agent: "0.2.4" })).toBe("встроен в ноду v0.2.4");
    expect(engineText("mtproto", undefined, ru, { agent: "v0.2.4" })).toBe("встроен в ноду v0.2.4");
    expect(engineText("awg", e("", "", true), ru)).toBe("модуль ядра");
    expect(engineText("awg", e("3.1.20261116"), ru)).toBe("amneziawg-go 3.1.20261116");
    expect(engineText("dnstunnel", e("", "b996849"), ru)).toBe("MasterDnsVPN, сборка b996849");
  });

  it("says the day of a Mist build in the reader's order, and just Mist for a node that never said a number", () => {
    expect(engineText("mist", e("1.0.0-rc.1", "2026-12-22"), ru)).toBe("Mist 1.0.0-rc.1 · сборка 22.12.2026");
    expect(engineText("mist", e("1.0.0-rc.1"), ru)).toBe("Mist 1.0.0-rc.1");
    expect(engineText("mist", e(), ru)).toBe("Mist");
    expect(buildDay("2026-12-22", tx("en"))).toBe("Dec 22, 2026");
    expect(buildDay("2026-12-22", tx("tr"))).toBe("22.12.2026");
    expect(buildDay("soon", ru)).toBe("");
  });

  it("tells an AmneziaWG that has not run from a version nobody knows", () => {
    expect(engineText("awg", e(), ru, { idle: true })).toBe("не запущен");
    expect(engineText("awg", e(), ru)).toBe("версия неизвестна");
    expect(engineText("hysteria2", e(), ru, { idle: true })).toBe("версия неизвестна");
  });
});

describe("the line under a profile's name", () => {
  const line = (p: ProfileSummary, name: string) => lineText(lineOf(p, { displayName: name }, ru), ru);

  it("has the version right after the protocol's name", () => {
    expect(line(profile("hysteria2", "UDP 443 · Salamander", [["2.14.1", ["a"]]]), "Hysteria2")).toBe("Hysteria2 2.14.1 · UDP 443 · Salamander");
    expect(line(profile("vless", "TCP 8443 · REALITY · Vision", [["26.11.9", ["a"]]]), "VLESS")).toBe("VLESS · Xray 26.11.9 · TCP 8443 · REALITY · Vision");
    expect(line(profile("mist", "TCP 9443", [["1.0.0-rc.1", ["a"]]]), "Mist")).toBe("Mist 1.0.0-rc.1 · TCP 9443");
    expect(line(profile("awg", "UDP 47213 · AWG 3.1 · DNS"), "AmneziaWG")).toBe("AWG 3.1 · UDP 47213 · DNS");
    // on no node, or no node has said: no number, and none made up
    expect(line(profile("hysteria2", "UDP 443"), "Hysteria2")).toBe("Hysteria2 · UDP 443");
    expect(line(profile("trusttunnel", ""), "TrustTunnel")).toBe("TrustTunnel");
  });

  it("says the versions differ, and which node is behind", () => {
    const p = profile("hysteria2", "UDP 443", [["2.14.1", ["a", "b", "c", "d"]], ["2.14.0", ["e", "f"]]]);
    expect(line(p, "Hysteria2")).toBe("Hysteria2 · разные версии · UDP 443");
    expect(["a", "e", "z"].map((id) => isBehind(p, id))).toEqual([false, true, false]);
    const names: Record<string, string> = { a: "de1", e: "de2", f: "nl3" };
    expect(versionRows(p, (id) => names[id], ru)).toEqual([{ version: "2.14.1", where: "на 4 нодах" }, { version: "2.14.0", where: "на de2 и nl3" }]);
  });

  // the words of a server's row, in the opened profile of the list and on the tab Servers on nodes alike
  it("says just Mist by a node too old to tell its number, on the line and out of touch", () => {
    const row = (kind: string) => ({ kind, inbound: { protocol: "mist", engine: e() } }) as unknown as Parameters<typeof versionOf>[0];
    const node = { status: 0, agentVersion: "v0.2.4-dev.1" } as Parameters<typeof versionOf>[1];
    expect(versionOf(row("ok"), node, false, ru)).toEqual({ text: "Mist", quiet: false, behind: false, updating: false });
    expect(versionOf(row("gone"), node, false, ru).text).toBe("Mist");
  });

  it("draws the node's words as text", async () => {
    (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
    const box = document.createElement("div");
    const root = createRoot(box);
    const p = profile("hysteria2", "UDP 443", [["<img src=x>", ["a"]]]);
    await act(async () => root.render(<ProfileLine line={lineOf(p, { displayName: "Hysteria2" }, ru)} rows={[]} t={ru} />));
    expect(box.querySelector("img")).toBeNull();
    expect(box.textContent).toContain("<img src=x>");
    act(() => root.unmount());
  });
});

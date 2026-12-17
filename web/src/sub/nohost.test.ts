// @vitest-environment jsdom
import { describe, expect, it } from "vitest";
import { cases, devPage } from "./dev-data";
import { normalize } from "./logic";
import { actions, data, dialog, state, text } from "./test-kit";
import type { Lang, MgData } from "./types";
import { view } from "./view";

// The page never shows where a server is: no node host and no node IP, neither in the data it reads nor in anything it draws,
// in any of its five languages. What stays is what a person's own links and keys carry: the Telegram link (its `server=`),
// the subscription and app links (the page's own address), and the tunnel address a key gives the device.

const langs = ["ru", "en", "zh", "fa", "tr"] as Lang[];
/** A host of the dev data that is not the page's own (`sub.example.com`), or an IP address that is not a version number. */
const nodeAddr = /\b(?!sub\.)[a-z0-9-]+\.example\.(com|org)\b|\b(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]\d)(\.\d{1,3}){3}\b|\b2001:db8:/;
/** Where an address is the person's own and so allowed in the data. */
const own = /^\.(subscription_url|apps\[\]\.(add_url|download_url)|telegram\.links\[\]\.url|amnezia\.devices\[\]\.address)$/;

function strings(v: unknown, path: string, out: [string, string][] = []): [string, string][] {
  if (typeof v === "string") out.push([path, v]);
  else if (Array.isArray(v)) v.forEach((x) => strings(x, `${path}[]`, out));
  else if (v && typeof v === "object") for (const [k, x] of Object.entries(v)) strings(x, `${path}.${k}`, out);
  return out;
}
function keys(v: unknown, out = new Set<string>()): Set<string> {
  if (Array.isArray(v)) v.forEach((x) => keys(x, out));
  else if (v && typeof v === "object") for (const [k, x] of Object.entries(v)) {
    out.add(k);
    keys(x, out);
  }
  return out;
}

describe("the page data holds no node address", () => {
  const names = Object.keys(cases);

  it("walking the data of every dev case: no `host` field, and no host or IP in any string but the person's own links", () => {
    expect(names.length).toBeGreaterThan(20);
    for (const name of names) {
      const d = normalize(structuredClone(devPage(`case=${name}`)));
      expect(keys(d).has("host"), `${name} has a host field`).toBe(false);
      const bad = strings(d, "").filter(([p, s]) => !own.test(p) && nodeAddr.test(s));
      expect(bad, name).toEqual([]);
    }
  });

  it("an old cached page that still carries `host` is read without it, and the page it draws shows no address", () => {
    const raw = structuredClone(devPage("case=key-many")) as MgData;
    raw.servers.forEach((x, i) => Object.assign(x, { host: i % 2 ? "203.0.113.9" : "leak.example.org" }));
    const d = normalize(raw);
    expect(keys(d).has("host")).toBe(false);
    expect(JSON.stringify(d)).not.toMatch(/leak\.example\.org|203\.0\.113\.9/);
    const el = view(d, state("android", { returning: true }), actions());
    expect(el.textContent).not.toMatch(nodeAddr);
    // a page that has no `host` at all, as the panel sends now, is the same page
    const none = normalize(structuredClone(devPage("case=key-many")));
    expect(none.servers.map((s) => s.label)).toEqual(d.servers.map((s) => s.label));
  });
});

describe("the page draws no node address, in any language", () => {
  // one test a language: the whole page of every case is drawn (the table, on a computer and on a phone, is part of it)
  it.each(langs)("the page of every case, in %s", (lang) => {
    for (const name of Object.keys(cases)) {
      const el = view(data(name), state("android", { returning: true, lang }, lang), actions());
      expect(el.querySelector(".dom"), `${lang} ${name}`).toBeNull();
      expect(text(el).match(nodeAddr)?.[0] ?? "", `${lang} ${name}`).toBe("");
    }
  }, 30_000);

  it("the key form and its list of servers name a server by its country and mark", () => {
    for (const lang of langs) {
      const d = data("key-many");
      const box = dialog(d, { platform: "windows", lang, amz: { pane: "key", form: { profile: "p31", platform: "windows", label: "", list: true, route: "" } } }).box;
      const items = [...box.querySelectorAll(".a-srv li")];
      expect(items.length, lang).toBe(10);
      expect(box.querySelector(".dom"), lang).toBeNull();
      expect(text(box).match(nodeAddr)?.[0] ?? "", lang).toBe("");
    }
  });
});

import type { DescMessage, DescService } from "@bufbuild/protobuf";
import { describe, expect, test } from "vitest";
import apiSource from "./api.ts?raw";
import { fieldKinds, kindOf } from "./private-fields";

// The contract is the list of what can come to a screen. A new text field has to be given a kind here, or the build stops.
const gen = import.meta.glob<Record<string, unknown>>("../gen/**/*_pb.ts", { eager: true });
const services = new Map<string, DescService>();
for (const file of Object.values(gen))
  for (const [name, d] of Object.entries(file)) if ((d as DescService | undefined)?.kind === "service") services.set(name, d as DescService);

const used = [...apiSource.matchAll(/createClient\((\w+), transport\)/g)].map((m) => services.get(m[1]!));

const answers = new Map<string, DescMessage>();
function reach(m: DescMessage) {
  if (answers.has(m.typeName)) return;
  answers.set(m.typeName, m);
  for (const f of m.fields) if (f.message) reach(f.message);
}
for (const s of used) for (const m of s?.methods ?? []) reach(m.output);

const STRING = 9;
const texts = [...answers.values()].flatMap((m) =>
  m.fields
    .filter((f) => f.scalar === STRING || (f.fieldKind === "map" && f.mapKey === STRING))
    .map((f) => ({ type: m.typeName.slice(m.typeName.lastIndexOf(".") + 1), typeName: m.typeName, field: f.localName })),
);

describe("the table of private fields", () => {
  test("every client of api.ts is read", () => {
    expect(used.length).toBeGreaterThan(40);
    expect(used).not.toContain(undefined);
    expect(texts.length).toBeGreaterThan(1000);
  });

  test("every text of every answer has a kind", () => {
    const missing = texts.filter((f) => !fieldKinds.has(f.field) && !fieldKinds.has(`${f.type}.${f.field}`)).map((f) => `${f.type}.${f.field}`);
    expect(missing).toEqual([]);
  });

  test("a line of the table that no answer has is a mistake", () => {
    const names = new Set(texts.flatMap((f) => [f.field, `${f.type}.${f.field}`]));
    expect([...fieldKinds.keys()].filter((k) => !names.has(k))).toEqual([]);
  });

  // A name can mean something else in another message ("rule" of a list, "nodes" as ids and as names). Every text that is not
  // hidden whole is in the snapshot with its kind: a new line in its diff has to be read in the contract before `vitest -u`.
  test("every text that is not hidden whole was looked at", () => {
    expect(texts.filter((f) => kindOf(f.typeName, f.field) !== "text").map((f) => `${f.type}.${f.field} ${kindOf(f.typeName, f.field)}`).sort()).toMatchSnapshot();
  });

  test("a field nobody listed is hidden", () => {
    expect(kindOf("mistgate.admin.v1.Node", "somethingNew")).toBe("text");
  });

  // names that say by themselves what they hold: none of them may be shown without a line of its own
  test("nothing that sounds personal is shown by its bare name", () => {
    const personal = /^(name|note|notes|email|login|username|address|ip|ipv4|ipv6|domain|host|hostname|url|link|password|secret|token|telegram|title|text|message|comment|description|city)$|(Name|Url|Address|Password|Secret|Token|Ip|Domain|Host|Link|Email|Login)$/;
    const shown = [...fieldKinds].filter(([k, v]) => v === "shown" && !k.includes(".") && personal.test(k)).map(([k]) => k);
    expect(shown).toEqual(["awgProfileName", "effectiveDnsPresetName", "effectivePresetName", "nextPageToken", "presetName", "profileName", "sourceUrl", "tosUrl"].sort());
  });
});

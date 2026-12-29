import { create, type DescMessage, type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError, createClient, createRouterTransport } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";
import { AssistantService } from "@/gen/mistgate/admin/v1/assistant_pb";
import { ListOutdatedDevicesResponseSchema } from "@/gen/mistgate/admin/v1/client_compat_pb";
import { NodeCardSchema } from "@/gen/mistgate/admin/v1/fleet_pb";
import { GroupService } from "@/gen/mistgate/admin/v1/group_pb";
import { actionOf } from "@/lib/ui-actions";
import { ToolCallSchema } from "@/gen/mistgate/admin/v1/assistant_pb";
import { AlertSchema } from "@/gen/mistgate/admin/v1/health_pb";
import { GetNodeResponseSchema, NodeService } from "@/gen/mistgate/admin/v1/node_pb";
import { GetProfileResponseSchema, ProfileSummarySchema } from "@/gen/mistgate/admin/v1/profile_pb";
import { UserService } from "@/gen/mistgate/admin/v1/user_pb";
import { LatencyPointSchema } from "@/gen/mistgate/nodecheck/v1/nodecheck_pb";
import { TaskRunSchema } from "@/gen/mistgate/tasks/v1/tasks_pb";
import { dictionaries, fill, setLang, setVeil, type T } from "@/i18n";
import { errorText } from "./errors";
import { DOTS, endHere, hideForTest, hideMessage, installPrivate, privateInterceptor, reveal, revealDeep, setHidden, veil, veilText, warmWith } from "./private";

const seen = (s: string) => s.replace(/[\u2060-\u2064]/g, "").replaceAll("\u00a0", " ");
const hide = <D extends DescMessage>(d: D, init: MessageInitShape<D>) => {
  const m = create(d, init);
  hideMessage(d, m as never);
  return m;
};

beforeEach(() => {
  setLang("ru");
  hideForTest(true);
});
afterEach(() => hideForTest(false));

/** The admin's own transport over a panel that lives in the test. */
function panel(routes: Parameters<typeof createRouterTransport>[0]) {
  return createRouterTransport(routes, { transport: { interceptors: [privateInterceptor] } });
}

describe("what a screen gets", () => {
  test("people, nodes and groups by number, the rest as eight dots", async () => {
    warmWith(async () => ({ nodes: [{ name: "de1", countryCode: "de" }] }));
    const users = createClient(
      UserService,
      panel(({ service }) =>
        void service(UserService, {
          listUsers: () => ({
            users: [
              { id: "usr_1", name: "alice", subscriptionName: "for Alice", groupName: "Family", currentNodeName: "de1" },
              { id: "usr_2", name: "bob", subscriptionName: "", groupName: "Family" },
            ],
          }),
        }),
      ),
    );
    const { users: list } = await users.listUsers({});
    expect(list.map((u) => seen(u.name))).toEqual(["Человек 1", "Человек 2"]);
    expect(list.map((u) => seen(u.groupName))).toEqual(["Группа 1", "Группа 1"]);
    expect(seen(list[0]!.currentNodeName)).toBe("Нода DE 1");
    expect(seen(list[0]!.subscriptionName)).toBe(DOTS);
    expect(list[1]!.subscriptionName).toBe("");
    expect(list[0]!.id).toBe("usr_1");
    expect(JSON.stringify(list, (_, v) => (typeof v === "bigint" ? String(v) : v))).not.toMatch(/alice|bob|for Alice|Family|de1/);
  });

  test("a city becomes its country and the numbers of nodes go by country", () => {
    const one = hide(NodeCardSchema, { name: "de1", countryCode: "DE", location: "Frankfurt" });
    const two = hide(NodeCardSchema, { name: "nl1", countryCode: "NL", location: "Amsterdam" });
    const three = hide(NodeCardSchema, { name: "de2", countryCode: "DE", location: "Nuremberg" });
    expect([one, two, three].map((n) => seen(n.name))).toEqual(["Нода DE 1", "Нода NL 1", "Нода DE 2"]);
    expect(seen(one.location)).toBe("Германия");
  });

  test("a name inside a text that is shown otherwise", () => {
    expect(hide(ListOutdatedDevicesResponseSchema, { helloKexNodesWithout: ["de1"], fingerprints: ["chrome"] })).toMatchObject({ helloKexNodesWithout: [expect.stringMatching(/^Нода/)], fingerprints: ["chrome"] });
    const point = (kind: string, name: string) => seen(hide(LatencyPointSchema, { kind, name }).name);
    expect([point("fleet-node", "de1"), point("ownprobe-home", "home of alice"), point("eyeball", "Rostelecom")]).toEqual(["Нода 1", DOTS, "Rostelecom"]);
    const alert = hide(AlertSchema, { params: { networks: "MTS · “home of alice” (AS8359, Moscow), Tele2", via: "msk1" } });
    expect(seen(alert.params.networks!)).toBe(`MTS · “${DOTS}” (AS8359, Moscow), Tele2`);
    expect(seen(alert.params.via!)).toBe("Нода 2"); // a name met here first
    expect(seen(hide(ProfileSummarySchema, { summary: "TCP 8443 · Fake TLS · example.com" }).summary)).toBe(`TCP 8443 · Fake TLS · ${DOTS}`);
  });

  test("what a task of the assistant says is hidden whole", () => {
    expect(seen(hide(TaskRunSchema, { summary: "nl1 is down · alice has no access" }).summary)).toBe(DOTS);
  });

  test("what a model tells a tool", () => {
    const { argsJson } = hide(ToolCallSchema, { argsJson: JSON.stringify({ reason: "alice asked", provider: "Hoster", titles: { ru: "Привет, alice" }, mode: "all of alice", country: "RU", action: "enable", hours: 24, node: "de1" }) });
    const seenArgs = JSON.parse(seen(argsJson)) as unknown;
    const form = hide(ToolCallSchema, { tool: "ui_secret_form", argsJson: '{"kind":"provider_key","provider":"deepseek"}', done: true, ok: true });
    expect(actionOf(form)).toMatchObject({ provider: "deepseek" }); // the card of a secure field still knows whose key it takes
    const ids = JSON.parse(seen(hide(ToolCallSchema, { argsJson: JSON.stringify({ node_id: "de1", add_node_ids: ["nl1", "nod_0123456789ABCDEFGH0"], id: "Маша", user_id: "usr_0123456789ABCDEFGH0" }) }).argsJson)) as unknown;
    expect(ids).toEqual({ node_id: "Нода 1", add_node_ids: [DOTS, "nod_0123456789ABCDEFGH0"], id: DOTS, user_id: "usr_0123456789ABCDEFGH0" });
    const open = actionOf(hide(ToolCallSchema, { tool: "ui_open", argsJson: '{"page":"node","id":"nod_0123456789ABCDEFGH0","name":"de1"}', done: true, ok: true }));
    expect(open).toMatchObject({ kind: "open" }); // the card is still there
    expect(seen(JSON.stringify(open))).not.toContain("de1");
    expect(seenArgs).toEqual({ reason: DOTS, provider: DOTS, titles: { ru: DOTS }, mode: DOTS, country: "RU", action: "enable", hours: 24, node: "Нода 1" });
  });

  test("a message inside a message, one or many", () => {
    const r = hide(GetNodeResponseSchema, { node: { name: "de1" }, inbounds: [{ nodeName: "de1" }] });
    expect([seen(r.node!.name), seen(r.inbounds[0]!.nodeName)]).toEqual(["Нода 1", "Нода 1"]);
  });

  test("a stored secret keeps the four dots the forms know it by", () => {
    const { settingsJson } = hide(GetProfileResponseSchema, { settingsJson: JSON.stringify({ obfs: { password: "••••" }, key: "s3cret", port: 443 }) });
    const s = JSON.parse(settingsJson) as { obfs: { password: string }; key: string; port: number };
    expect([s.obfs.password, seen(s.key), s.port]).toEqual(["••••", DOTS, 443]);
  });

  test("the same name is the same text, two names are two", () => {
    expect(veilText("x")).toBe(veilText("x"));
    expect(veilText("x")).not.toBe(veilText("y"));
    expect(seen(veilText("x"))).toBe(seen(veilText("a much longer note")));
  });

  test("the answer of the assistant is dots once, however many pieces it comes in", async () => {
    const chat = createClient(
      AssistantService,
      panel(({ service }) =>
        void service(AssistantService, {
          async *chat() {
            yield { event: { case: "textDelta" as const, value: "alice is " } };
            yield { event: { case: "textDelta" as const, value: "on de1" } };
          },
        }),
      ),
    );
    let text = "";
    for await (const e of chat.chat({ text: "hi" })) if (e.event.case === "textDelta") text += e.event.value;
    expect(text).toBe(DOTS);
  });

  test("a refusal keeps its code and hides its values, a sentence is hidden whole", async () => {
    const answers = ["device_limit: 3/3: alice-phone, laptop", "node_held: node=nod_0123456789abcdefXY&name=alice", "dial tcp 203.0.113.7: refused"];
    const groups = createClient(
      GroupService,
      panel(({ service }) =>
        void service(GroupService, {
          listGroups: () => {
            throw new ConnectError(answers.shift()!, Code.FailedPrecondition);
          },
        }),
      ),
    );
    const refused = async () => ConnectError.from(await groups.listGroups({}).catch((e: unknown) => e));
    const first = await refused();
    expect(seen(first.rawMessage)).toBe(`device_limit: ${DOTS}`);
    expect(first.code).toBe(Code.FailedPrecondition);
    const values = new URLSearchParams((await refused()).rawMessage.split(": ")[1]);
    expect(values.get("node")).toBe("nod_0123456789abcdefXY");
    expect(seen(values.get("name")!)).toBe(DOTS);
    expect(seen((await refused()).rawMessage)).toBe(DOTS);
  });

  test("off: nothing is touched", async () => {
    hideForTest(false);
    const nodes = createClient(NodeService, panel(({ service }) => void service(NodeService, { listNodes: () => ({ nodes: [{ name: "de1" }] }) })));
    expect((await nodes.listNodes({})).nodes[0]!.name).toBe("de1");
    expect(veilText("alice")).toBe("alice");
  });
});

describe("what leaves the page", () => {
  test("a request carries the real values, inside a JSON text too", async () => {
    let got: unknown;
    const users = createClient(
      UserService,
      panel(({ service }) =>
        void service(UserService, {
          updateUser: (req) => {
            got = [req.userId, req.name, req.subscriptionName];
            return {};
          },
        }),
      ),
    );
    await users.updateUser({ userId: "usr_1", name: veilText('al"ice'), subscriptionName: `was ${veilText("bob")}, now ${veilText("carol")}` });
    expect(got).toEqual(["usr_1", 'al"ice', "was bob, now carol"]);
    expect(revealDeep(JSON.stringify({ a: [veilText('say "hi"')] }))).toBe(JSON.stringify({ a: ['say "hi"'] }));
  });

  test("a hidden value the page cannot name is never sent", async () => {
    const call = vi.fn(() => ({}));
    const users = createClient(UserService, panel(({ service }) => void service(UserService, { updateUser: call })));
    const name = veilText("alice");
    for (const bad of [name.slice(3), `${DOTS}\u2060\u2064\u2064\u2064\u2064`]) await expect(users.updateUser({ userId: "usr_1", name: bad })).rejects.toThrow("hidden_value");
    expect(call).not.toHaveBeenCalled();
  });

  test("ended in place: what the page was given before still goes out as the real text, and an answer on its way comes as it is", async () => {
    let answer!: () => void;
    const got: string[] = [];
    const users = createClient(
      UserService,
      panel(({ service }) =>
        void service(UserService, {
          updateUser: async (req) => {
            got.push(req.name ?? "");
            if (got.length === 1) await new Promise<void>((r) => (answer = r));
            return { user: { name: "alice" } };
          },
        }),
      ),
    );
    const name = veilText("alice");
    const first = users.updateUser({ userId: "usr_1", name });
    await vi.waitFor(() => expect(got).toHaveLength(1));
    endHere();
    answer();
    expect((await first).user?.name).toBe("alice");
    expect((await users.updateUser({ userId: "usr_1", name })).user?.name).toBe("alice");
    expect(got).toEqual(["alice", "alice"]);
  });

  test("the caller's own request object is left alone", () => {
    const req = { list: [{ name: veilText("alice") }] };
    const sent = revealDeep(req);
    expect(sent.list[0]!.name).toBe("alice");
    expect(req.list[0]!.name).not.toBe("alice");
  });
});

describe("a refusal in words", () => {
  const t = ((key, vars) => fill(dictionaries.ru[key], vars)) as T;

  test("its numbers are read from the real text, its names stay hidden", () => {
    const said = errorText(new ConnectError(`device_limit: ${veilText("3/3: alice-phone, laptop")}`, Code.FailedPrecondition), t);
    expect(seen(said)).toContain("3");
    expect(seen(said)).toContain(DOTS);
    expect(said).not.toContain("alice");
    expect(said).not.toContain("?");
  });

  test("a hidden text edited past recognition says what to do", () => {
    expect(errorText(new ConnectError("hidden_value", Code.InvalidArgument), t)).toBe("Персональная информация скрыта. Нажми «Показать» вверху");
  });
});

describe("the page around it", () => {
  test.each([true, false])("the mode is kept for the tab only when the page is left: turned to %s and stayed, it is as it was", (on) => {
    const KEY = "mg-hide-personal";
    const was = on ? null : "1";
    const ask = () => window.dispatchEvent(new Event("beforeunload", { cancelable: true }));
    const leave = () => window.dispatchEvent(new Event("pagehide"));
    if (was) sessionStorage.setItem(KEY, was);
    try {
      setHidden(on);
      ask();
      expect(sessionStorage.getItem(KEY)).toBe(was);
      ask(); // stayed, and later loads the page for another cause
      leave();
      expect(sessionStorage.getItem(KEY)).toBe(was);
      setHidden(on);
      ask();
      leave();
      expect(sessionStorage.getItem(KEY)).toBe(on ? "1" : null);
    } finally {
      sessionStorage.removeItem(KEY);
    }
  });

  test("a field holds the real text, Copy copies it, a link leads where it led", async () => {
    const input = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!;
    const area = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!;
    const writeText = vi.fn(async () => undefined);
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText } });
    try {
      installPrivate();
      const el = document.createElement("input");
      el.value = veilText("alice");
      expect(el.value).toBe("alice");
      document.body.append(el);
      el.value = "Granny";
      el.dispatchEvent(new Event("input", { bubbles: true }));
      expect(seen(fill("Привет, {name}", { name: "Granny" }))).toBe(`Привет, ${DOTS}`);
      el.remove();
      await navigator.clipboard.writeText(`https://x/${veilText("t0ken")}`);
      expect(writeText).toHaveBeenCalledWith("https://x/t0ken");
      const a = document.createElement("a");
      a.setAttribute("href", veilText("https://example.com/"));
      document.body.append(a);
      let led = "";
      a.addEventListener("click", (e) => {
        led = a.href;
        e.preventDefault();
      });
      a.click();
      expect(led).toBe("https://example.com/");
      a.remove();
    } finally {
      Object.defineProperty(HTMLInputElement.prototype, "value", input);
      Object.defineProperty(HTMLTextAreaElement.prototype, "value", area);
      delete document.documentElement.dataset.hide;
      setVeil((v) => v);
    }
  });

  test("a field is open only while the person is in it, not when a window puts the cursor there", () => {
    installPrivate();
    const el = document.body.appendChild(document.createElement("input"));
    const key = (type: string, k: string) => el.dispatchEvent(new KeyboardEvent(type, { key: k, bubbles: true }));
    el.focus();
    key("keyup", "Enter"); // the key that opened the window
    expect(el.dataset.own).toBeUndefined();
    key("keyup", "Tab");
    expect(el.dataset.own).toBe("");
    el.blur();
    expect(el.dataset.own).toBeUndefined();
    el.click();
    expect(el.dataset.own).toBe("");
    el.remove();
    delete document.documentElement.dataset.hide;
    setVeil((v) => v);
  });

  test("a name typed here is hidden in the sentence after the save", () => {
    setVeil(veil);
    hide(NodeCardSchema, { name: "de1", countryCode: "DE" });
    expect(seen(fill("{name} сохранена", { name: "de1" }))).toBe("Нода DE 1 сохранена");
    setVeil((v) => v);
  });

  test("reveal gives back what it does not know", () => {
    expect(reveal("no marks")).toBe("no marks");
    expect(reveal(`${DOTS}\u2060\u2064\u2064`)).toBe(`${DOTS}\u2060\u2064\u2064`);
  });
});

// The two roads past lib/api.ts: another transport, and a request by hand. Each file that has one is known by name.
test("nothing asks the panel past the common place", () => {
  const src = import.meta.glob<string>(["../**/*.{ts,tsx}", "!../**/*.test.*", "!../gen/**", "!../sub/**", "!../screens/dev-kit*/**", "!../screens/dev-kit*"], { eager: true, query: "?raw", import: "default" });
  const files = (re: RegExp) => Object.entries(src).filter(([, s]) => re.test(s)).map(([f]) => f.replace("../", "").replace("./", "lib/")).sort(); // prettier-ignore
  expect(files(/create(Connect|GrpcWeb)Transport\(/)).toEqual(["lib/api.ts"]);
  // a file to save, a file to send, the owner's logo, the way in with a recovery link: none of them comes back as text for a screen
  expect(files(/(?<![\w.])fetch\(|new XMLHttpRequest|new EventSource|new WebSocket/)).toEqual(["lib/api.ts", "lib/backup-download.ts", "lib/backup-restore.ts", "lib/instance.ts"]);
  // the panel's own address is a domain too: a file that reads it either sends or opens it, or shows it through veilText
  expect(files(/document\.baseURI|(?<![\w])location\.(host|hostname|origin|href)\b/)).toMatchInlineSnapshot(`
    [
      "components/ssh-node-install.tsx",
      "lib/api.ts",
      "lib/backup-download.ts",
      "lib/backup-restore.ts",
      "lib/integrations.ts",
      "screens/integrations/telegram.tsx",
      "screens/login.tsx",
      "screens/node/guard-firewall.tsx",
      "screens/profiles/dnstunnel-model.ts",
      "screens/settings-pages/cloudflare.tsx",
      "screens/subscriptions/page.tsx",
      "screens/updates/cards.tsx",
      "screens/updates/update-dialog.tsx",
    ]
  `);
  // so is the name of a file picked on this computer (a copy is named after the panel): on a screen it goes through veilText
  const picks = files(/type="file"|dataTransfer/).flatMap((f) => (src[`../${f}`] ?? "").split("\n").filter((l) => /\b(?:file|f|meta|ownKey)\??\.name\b/.test(l)).map((l) => `${f}: ${l.trim()}`)); // prettier-ignore
  expect(picks).toMatchInlineSnapshot(`
    [
      "components/ssh-login.tsx: if (!gone.current) take(text, f.name);",
      "components/ssh-login.tsx: {login.ownKey.name && (",
      "components/ssh-login.tsx: {veilText(login.ownKey.name)}",
      "screens/decoys/create.tsx: mutationFn: async (f: File) => plain(await decoySites.createDecoySite({ name: nameFromFile(f.name, sites.map((s) => s.name)), note: "", bundleArchive: new Uint8Array(await f.arrayBuffer()), state: "ready", source: "upload" })),",
      "screens/decoys/create.tsx: setFile({ name: f.name, size: f.size });",
      "screens/decoys/create.tsx: {veilText(file.name)}",
      "screens/decoys/site-dialogs.tsx: setMeta({ name: f.name, size: f.size });",
      "screens/decoys/site-dialogs.tsx: <b dir="auto" className={meta ? "dz-m" : undefined}>{meta ? veilText(meta.name) : t("dz.drop.title")}</b>",
      "screens/decoys/site-files.tsx: if (f.size > maxBundleBytes) return setProblem(t("dz.v.big", { name: veilText(f.name), size: fmt.bytes(f.size, 1024) }));",
      "screens/node/decoy.tsx: const made = await decoySites.createDecoySite({ name: nameFromFile(f.name, taken), bundleArchive: new Uint8Array(await f.arrayBuffer()), state: "ready", source: "upload" });",
      "screens/node/decoy.tsx: if (f.size > maxBundleBytes) return setProblem(t("decoy.own.tooBig", { name: veilText(f.name), size: Math.ceil((f.size / 1048576) * 10) / 10 }));",
      "screens/settings-pages/restore.tsx: const sourceName = source === "file" ? veilText(file?.name ?? demo?.fileName ?? "") : r2Key;",
      "screens/settings-pages/restore.tsx: const name = veilText(file?.name ?? fallback ?? "");",
    ]
  `);
  // what the browser keeps: ids, numbers and choices, but for the hint of a key (secret-card.tsx) and the brand
  expect(files(/localStorage\.(?:get|set)Item/)).toMatchInlineSnapshot(`
    [
      "components/assistant/secret-card.tsx",
      "components/graph/graph.tsx",
      "lib/backup-download.ts",
      "lib/storage.ts",
    ]
  `);
  expect(src["./api.ts"]!.match(/createConnectTransport\(/g)).toHaveLength(2);
  expect(src["./api.ts"]).toContain("interceptors: [privateInterceptor, versionInterceptor]");
});

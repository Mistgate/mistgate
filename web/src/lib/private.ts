import { Code, ConnectError, type Interceptor } from "@connectrpc/connect";
import type { DescField, DescMessage } from "@bufbuild/protobuf";
import { currentLang, dictionaries, fill, intlLocaleOf, setVeil } from "@/i18n";
import { kindOf, paramKinds, type Kind } from "./private-fields";
import { reloadPage } from "./unsaved";

// "Hide personal info": the admin without people and addresses, for a screenshot. Everything the admin shows comes through the one
// transport of lib/api.ts, so this is where names, addresses and free text are replaced, before any screen has them: a screen
// cannot show a name past it. What to do with which field is lib/private-fields.ts.
//
// A replacement carries an invisible number, so the real value is one lookup away: a field shows it (the setters below), "Copy" copies
// it, a request sends it. Nothing is changed on the server and nothing hidden can be saved in place of the real text.
//
// The mode belongs to this tab and ends with it. Turning it on or off loads the page again: no screen keeps what it had read before.
// The pages before the sign-in have read nothing of the panel, and hold what a reload would lose: there it ends in place (endHere).

const KEY = "mg-hide-personal";
const read = () => {
  try {
    return sessionStorage.getItem(KEY) === "1";
  } catch {
    return false;
  }
};

/** Is personal data hidden in this tab? Fixed for the life of the page, but for endHere. */
export let hidden = read();

export function setHidden(on: boolean) {
  try {
    sessionStorage.getItem(KEY);
  } catch {
    return; // no storage: the page would come back as it was
  }
  // written only when the page is left: with "Stay" to the browser's question the next loading of it, of any cause, finds the mode as it is
  reloadPage(() => (on ? sessionStorage.setItem(KEY, "1") : sessionStorage.removeItem(KEY)));
}

const watchers = new Set<() => void>();
export const onHidden = (f: () => void) => {
  watchers.add(f);
  return () => void watchers.delete(f);
};

/** The mode ends with no loading. Only for a page that keeps no answers of the panel, or drops them: see showSignIn. */
export function endHere() {
  try {
    sessionStorage.removeItem(KEY);
  } catch {
    // no storage: it ends on this page alone
  }
  hidden = false;
  delete document.documentElement.dataset.hide;
  watchers.forEach((f) => f());
}

/** Tests and the dev kit only. */
export function hideForTest(on: boolean) {
  hidden = on;
  tokens.clear();
  reals.length = 0;
  counts.clear();
  typed.clear();
  countryOf.clear();
  warm = undefined;
}

export const DOTS = "••••••••";

// The number of a value, in invisible characters (default-ignorable: they take no width in any font), after a mark of its own.
const MARK = "\u2060";
const DIGITS = "\u2061\u2062\u2063\u2064";
const tail = (n: number) => MARK + [...n.toString(4)].map((d) => DIGITS[Number(d)]).join("");
const TAIL = new RegExp(`${MARK}([${DIGITS}]+)`, "g");

const tokens = new Map<string, string>(); // kind + real value -> what is shown
const reals: { real: string; shown: string; short?: string }[] = []; // short: a node without the word "Node"
const counts = new Map<string, number>();
const countryOf = new Map<string, string>(); // a node's name -> its country

function token(space: string, real: string, label: () => string, short?: (shown: string) => string): string {
  const key = `${space}\n${real}`;
  let out = tokens.get(key);
  if (out === undefined) {
    const shown = label();
    out = shown + tail(reals.length);
    reals.push({ real, shown, short: short?.(shown) });
    tokens.set(key, out);
  }
  return out;
}

const next = (what: string) => {
  const n = (counts.get(what) ?? 0) + 1;
  counts.set(what, n);
  return n;
};
const word = (key: "hide.person" | "hide.group" | "hide.node" | "hide.nodeIn", vars: Record<string, string | number>) => fill(dictionaries[currentLang()][key], vars).replaceAll(" ", "\u00a0"); // one word on every screen: a table does not break it

const text = (v: string) => (v === "" ? v : token("text", v, () => DOTS));
const person = (v: string) => (v === "" ? v : token("person", v, () => word("hide.person", { n: next("person") })));
const group = (v: string) => (v === "" ? v : token("group", v, () => word("hide.group", { n: next("group") })));
function node(v: string) {
  if (v === "") return v;
  const cc = countryOf.get(v);
  return token(
    "node",
    v,
    () => (cc ? word("hide.nodeIn", { cc, n: next(`node ${cc}`) }) : word("hide.node", { n: next("node") })),
    (shown) => (cc ? shown.slice(shown.indexOf(cc)) : /\d+/.exec(shown)![0]),
  );
}
function place(v: string, cc: string) {
  if (v === "" || !cc) return text(v);
  return token(`place ${cc}`, v, () => {
    try {
      return new Intl.DisplayNames(intlLocaleOf(currentLang()), { type: "region" }).of(cc) ?? cc;
    } catch {
      return cc;
    }
  });
}

// a phone number is a name too: only a short number passes
const isId = /^(?:[a-z]{2,8}_[A-Za-z0-9]{16,}|[0-9A-HJKMNP-TV-Z]{26})$/;
const isNumber = /^[-+]?\d{1,6}(?:[.,]\d+)?%?$/;
const isWord = /^[a-z][a-z0-9_]*$/;
const ours = new Set(["panel", "globalping", "true", "false", "all", "none", "yes", "no", "ok", "failed", "partial", "unknown", "self", "site", "ssh_session", "install", "builtin", "panel_dir"]);

/** A name, when it is one that is known by now. */
function known(v: string): string | undefined {
  return tokens.get(`node\n${v}`) ?? tokens.get(`person\n${v}`) ?? tokens.get(`group\n${v}`);
}
/** Not a name at all: an id, a small number, a word of the panel. */
const notName = (v: string) => v === "" || isId.test(v) || isNumber.test(v) || ours.has(v) || /^hop \d+$/.test(v);
function any(v: string): string {
  if (notName(v)) return v;
  return known(v) ?? (v.includes(", ") ? v.split(", ").map(any).join(", ") : text(v));
}
/** Networks with the name of an own probe in quotes after them: "MTS · “home of alice” (AS8359, Moscow)". */
const networks = (v: string) => v.replace(/“([^”]*)”/g, (_, name: string) => `“${text(name)}”`);
const list = (v: string, one: (s: string) => string) => (v.includes(", ") ? v.split(", ").map(one).join(", ") : one(v));

function code(v: string): string {
  if (v === "" || isWord.test(v)) return v;
  const m = /^([a-z][a-z0-9_]*): ([\s\S]*)$/.exec(v);
  if (!m) return text(v);
  if (!/^[a-z0-9_]+=/.test(m[2]!)) return `${m[1]}: ${text(m[2]!)}`;
  // the values of a refusal are a query string: "code: k=v&k=v"
  const q = new URLSearchParams(m[2]);
  return `${m[1]}: ${[...q].map(([k, x]) => `${k}=${encodeURIComponent(param(k, x))}`).join("&")}`;
}

const idKey = /(?:^|_)(?:ids?|unix)$/;
function param(key: string, v: string): string {
  if (idKey.test(key)) return v;
  switch (paramKinds.get(key)) {
    case "shown":
      return v;
    case "person":
      return list(v, (s) => (notName(s) ? s : person(s)));
    case "node":
      return list(v, (s) => (notName(s) ? s : node(s)));
    case "group":
      return list(v, (s) => (notName(s) ? s : group(s)));
    case "networks":
      return networks(v);
    default:
      return any(v);
  }
}

/** What a model gave a tool: its own words under some keys, and where a word is expected, whatever it wrote. */
const said = new Set(["reason", "provider", "profile", "en", "ru", "zh"]);
function arg(key: string, v: string): string {
  if (said.has(key)) return text(v);
  if (idKey.test(key)) return any(v); // it may write the name there
  return paramKinds.get(key) === "shown" && (/\s/.test(v) || address.test(v)) ? text(v) : param(key, v);
}

const address = /(?:[a-z][a-z0-9+.-]*:\/\/\S+|[\w.+-]+@[\w-]+(?:\.[\w-]+)+|(?:\d{1,3}\.){3}\d{1,3}|(?=[0-9a-f:.]*:[0-9a-f:.]*:)[0-9a-f:.]{3,}|(?:[\p{L}\p{N}_-]+\.)+\p{L}[\p{L}\p{N}-]+)/iu;
const secret = /key|secret|password|token|uuid|seed|short_?id/i;
const MASK = "••••"; // the server's own "a secret is stored": the forms compare with it
const setting = (key: string, v: string) => (v !== MASK && (secret.test(key) || address.test(v)) ? text(v) : v);
/** "TCP 8443 · Fake TLS · example.com": the parts that are an address. */
const summary = (v: string) => v.split(" · ").map((s) => setting("", s)).join(" · ");

/** The strings of a JSON text, each by the key it stands under. A text that is not JSON is hidden whole. */
function json(v: string, leaf: (key: string, v: string) => string): string {
  if (v === "") return v;
  let parsed: unknown;
  try {
    parsed = JSON.parse(v);
  } catch {
    return text(v);
  }
  return JSON.stringify(walkJson(parsed, "", leaf));
}
function walkJson(v: unknown, key: string, leaf: (key: string, v: string) => string): unknown {
  if (typeof v === "string") return leaf(key, v);
  if (Array.isArray(v)) return v.map((x) => walkJson(x, key, leaf));
  if (v && typeof v === "object") return Object.fromEntries(Object.entries(v).map(([k, x]) => [k, walkJson(x, k, leaf)]));
  return v;
}

type Obj = Record<string, unknown>;
type Stream = { wrote?: boolean };
/** What a field needs of the message around it. */
type Around = { cc: string; kind: string };

function hide(kind: Kind, v: string, { cc, kind: of }: Around, stream: Stream): string {
  switch (kind) {
    case "shown":
      return v;
    case "person":
      return person(v);
    case "node":
      return ours.has(v) ? v : node(v);
    case "group":
      return group(v);
    case "place":
      return place(v, cc);
    case "any":
      return any(v);
    case "code":
      return code(v);
    case "params":
      return json(v, param);
    case "args":
      return json(v, arg);
    case "config":
      return json(v, setting);
    case "summary":
      return summary(v);
    case "networks":
      return networks(v);
    case "point": // where a delay was measured from: a node, an own probe, or a public network
      return of === "fleet-node" ? node(v) : of.startsWith("ownprobe") ? text(v) : v;
    case "brand":
      return /^(mist|gate)$/i.test(v) ? v : text(v);
    case "delta":
      if (v === "" || stream.wrote) return "";
      stream.wrote = true;
      return DOTS;
    default:
      return text(v);
  }
}

const STRING = 9; // ScalarType.STRING

function hideField(m: DescMessage, f: DescField, v: unknown, around: Around, stream: Stream): unknown {
  const kind = () => kindOf(m.typeName, f.localName);
  const one = (x: unknown) => hide(kind(), x as string, around, stream);
  switch (f.fieldKind) {
    case "scalar":
      return f.scalar === STRING ? one(v) : v;
    case "message":
      hideMessage(f.message, v as Obj, stream);
      return v;
    case "list":
      if (f.listKind === "message") (v as Obj[]).forEach((x) => hideMessage(f.message, x, stream));
      return f.listKind === "scalar" && f.scalar === STRING ? (v as string[]).map(one) : v;
    case "map": {
      const k = kind();
      const entries = Object.entries(v as Obj).map(([key, x]) => {
        if (f.mapKind === "message") hideMessage(f.message, x as Obj, stream);
        const out = f.mapKind === "scalar" && f.scalar === STRING ? (k === "params" ? param(key, x as string) : hide(k, x as string, around, stream)) : x;
        return [k === "text" && f.mapKey === STRING ? text(key) : key, out];
      });
      return Object.fromEntries(entries);
    }
    default:
      return v;
  }
}

/** Hides the texts of an answer in place, by the contract's own description of it. */
export function hideMessage(desc: DescMessage, msg: Obj | undefined, stream: Stream = {}): void {
  if (!msg) return;
  const cc = typeof msg.countryCode === "string" ? msg.countryCode.toUpperCase() : "";
  const around = { cc, kind: typeof msg.kind === "string" ? msg.kind : "" };
  if (cc) {
    for (const f of desc.fields) {
      const v = msg[f.localName];
      if (typeof v === "string" && v && kindOf(desc.typeName, f.localName) === "node" && !countryOf.has(v)) countryOf.set(v, cc);
    }
  }
  for (const f of desc.fields) {
    if (f.oneof) {
      const o = msg[f.oneof.localName] as { case?: string; value?: unknown } | undefined;
      if (o?.case === f.localName) o.value = hideField(desc, f, o.value, around, stream);
    } else if (msg[f.localName] !== undefined) {
      msg[f.localName] = hideField(desc, f, msg[f.localName], around, stream);
    }
  }
}

/** The real text of what a screen shows. A text with nothing hidden in it comes back as it is. */
export function reveal(v: string): string {
  if (!v.includes(MARK)) return v;
  let out = "";
  let from = 0;
  for (const m of v.matchAll(TAIL)) {
    const r = reals[parseInt([...m[1]!].map((d) => DIGITS.indexOf(d)).join(""), 4)];
    const before = v.slice(from, m.index);
    // a label that was cut or rewritten is not turned back: the invisible number stays, and a request with it is refused
    if (!r || !before.endsWith(r.shown)) out += before + m[0];
    else out += before.slice(0, -r.shown.length) + r.real;
    from = m.index + m[0].length;
  }
  return out + v.slice(from);
}

const nodeBefore = /(?:\bnodes?|(?<!\p{L})нод\p{L}*|节点|نود\p{L}*)[\s\u2066-\u2069]*$/iu; // Persian sets a name apart with invisible marks
const nodeAfter = /^\s*düğüm/iu;
/**
 * A finished sentence with its hidden nodes named shortly: "Node DE 1" as "DE 1", so that "Node {node}" does not say the word twice. A node
 * of no known country is a bare number then: it loses the word only next to the sentence's own. For reading alone: the real name is not
 * behind a short one.
 */
export function shortNodes(v: string): string {
  let out = "";
  let from = 0;
  for (const m of v.matchAll(TAIL)) {
    const r = reals[parseInt([...m[1]!].map((d) => DIGITS.indexOf(d)).join(""), 4)];
    const before = v.slice(from, m.index);
    const end = m.index + m[0].length;
    const lead = r?.short && before.endsWith(r.shown) ? before.slice(0, -r.shown.length) : undefined;
    out += lead !== undefined && (/\D/.test(r!.short!) || nodeBefore.test(lead) || nodeAfter.test(v.slice(end))) ? lead + r!.short! : before + m[0];
    from = end;
  }
  return out + v.slice(from);
}

/** A request with the real values in it. A hidden value this page cannot name is never sent. */
export function revealDeep<V>(v: V): V {
  if (typeof v === "string") {
    if (!v.includes(MARK)) return v;
    let out: string;
    try {
      // inside a JSON text the real value has to be written as JSON again
      out = /^\s*[[{]/.test(v) ? JSON.stringify(walkJson(JSON.parse(v), "", (_, s) => reveal(s))) : reveal(v);
    } catch {
      out = reveal(v);
    }
    if (out.includes(MARK)) throw new ConnectError("hidden_value", Code.InvalidArgument);
    return out as V;
  }
  if (Array.isArray(v)) return v.map(revealDeep) as V;
  if (v && typeof v === "object" && !ArrayBuffer.isView(v)) {
    const copy = Object.create(Object.getPrototypeOf(v)) as Obj;
    for (const [k, x] of Object.entries(v)) copy[reveal(k)] = revealDeep(x);
    return copy as V;
  }
  return v;
}

/** The refusal of a call: its code stays, the values in it are hidden as in an answer, a sentence is hidden whole. */
function hideError(e: unknown): unknown {
  const c = ConnectError.from(e);
  const out = new ConnectError(code(c.rawMessage), c.code, c.metadata, undefined, c.cause);
  out.details = c.details;
  return out;
}

/** A value typed on this page, on its way into a sentence (the toast after a save, "Greeting: ..."): hidden there, as a name known by now is. */
const typed = new Set<string>();
export const veil = (v: string) => (hidden ? (known(v) ?? (typed.has(v.trim()) ? text(v) : v)) : v);
/** Words the person typed that the page shows back (a message to the assistant). */
export const veilText = (v: string) => (hidden ? text(v) : v);

// The nodes are read once before the first answer is hidden, so that each has its country in its name wherever it is met first.
let warm: Promise<void> | undefined;
let readNodes: (() => Promise<unknown>) | undefined;
export function warmWith(get: () => Promise<{ nodes: { name: string; countryCode: string }[] }>) {
  readNodes = () => get().then((r) => r.nodes.forEach((n) => countryOf.set(n.name, n.countryCode.toUpperCase())));
}
function warmed() {
  warm ??= Promise.resolve(readNodes?.()).then(
    () => undefined,
    () => void (warm = undefined), // not signed in yet, or no network: the next answer tries again
  );
  return warm;
}

/** The one place names pass on their way to the screens: the first interceptor of the transport (the outermost). */
export const privateInterceptor: Interceptor = (call) => async (req) => {
  // the mode has ended in place: what the page was given before that still goes out as the real text
  if (!hidden) return call(reals.length && !req.stream ? { ...req, message: revealDeep(req.message) } : req);
  if (req.service.typeName !== "mistgate.admin.v1.AuthService") await warmed();
  try {
    if (req.stream) {
      const messages = req.message;
      const res = await call({
        ...req,
        message: (async function* () {
          for await (const m of messages) yield revealDeep(m);
        })(),
      });
      if (!res.stream) return res;
      const answers = res.message;
      const out = req.method.output;
      return {
        ...res,
        message: (async function* () {
          const stream: Stream = {};
          try {
            for await (const m of answers) {
              hideMessage(out, m as unknown as Obj, stream);
              yield m;
            }
          } catch (e) {
            throw hideError(e);
          }
        })(),
      };
    }
    const res = await call({ ...req, message: revealDeep(req.message) });
    if (!res.stream && hidden) hideMessage(req.method.output, res.message as unknown as Obj);
    return res;
  } catch (e) {
    throw hidden ? hideError(e) : e;
  }
};

/**
 * What the page does with a hidden value besides drawing it. A field holds the real text (its dots are CSS, gone while the
 * person is in it), "Copy" and "Share" give the real text, a link leads where it led. Set once, for every screen there is and will be.
 */
export function installPrivate() {
  if (!hidden) return;
  setVeil(veil);
  document.documentElement.dataset.hide = "";
  for (const proto of [HTMLInputElement.prototype, HTMLTextAreaElement.prototype]) {
    const d = Object.getOwnPropertyDescriptor(proto, "value")!;
    Object.defineProperty(proto, "value", { ...d, set: (function (this: HTMLInputElement, v: string) { d.set!.call(this, typeof v === "string" ? reveal(v) : v); }) }); // prettier-ignore
  }
  const clip = navigator.clipboard;
  if (clip?.writeText) {
    const write = clip.writeText.bind(clip);
    clip.writeText = (v) => write(reveal(v));
  }
  if (typeof navigator.share === "function") {
    const share = navigator.share.bind(navigator);
    navigator.share = (d) => share(d && { ...d, ...(d.text && { text: reveal(d.text) }), ...(d.url && { url: reveal(d.url) }) });
  }
  document.addEventListener(
    "input",
    (e) => {
      const v = (e.target as HTMLInputElement).value;
      if (typeof v !== "string" || notName(v)) return;
      typed.add(v.trim());
    },
    true, // before React has drawn it
  );
  // a field a window puts the cursor in by itself stays hidden until the person clicks it, comes by Tab or types
  const fieldOf = ({ target: f }: Event) => (f instanceof HTMLInputElement || f instanceof HTMLTextAreaElement ? f : null);
  const enter = (e: Event) => {
    if (e.type !== "keyup" || (e as KeyboardEvent).key === "Tab") fieldOf(e)?.setAttribute("data-own", "");
  };
  for (const type of ["click", "keydown", "keyup", "input"]) document.addEventListener(type, enter, true);
  document.addEventListener("focusout", (e) => fieldOf(e)?.removeAttribute("data-own"), true);
  const follow = (e: Event) => {
    const a = e.target instanceof Element ? e.target.closest("a[href]") : null;
    const href = a?.getAttribute("href");
    if (!a || !href?.includes(MARK)) return;
    a.setAttribute("href", reveal(href));
    setTimeout(() => a.setAttribute("href", href));
  };
  document.addEventListener("click", follow, true);
  document.addEventListener("auxclick", follow, true);
}

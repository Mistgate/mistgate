import { QueryClientProvider } from "@tanstack/react-query";
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { AddNodeProvider } from "@/components/add-node";
import { ToastProvider } from "@/components/ui/toast";
import { Role } from "@/gen/mistgate/admin/v1/auth_pb";
import { dictionaries, setLang } from "@/i18n";
import { frames, recordStates, sceneOf, SceneScreen } from "./dev-kit-dnstunnel";

// The scenes of /dev-kit?only=dnstunnel: every state a scene names must draw, in every language, on the made-up data of the board.

// the scenes' own calls are put on these objects by `sceneOf`
vi.mock("@/lib/api", async (orig) => ({ ...(await orig<object>()), basepath: "/", auth: { me: () => Promise.resolve({}) }, profiles: {}, groups: {}, awg: {} }));
vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, className }: { children?: ReactNode; className?: string }) => <a className={className}>{children}</a>,
  useBlocker: () => ({ status: "idle" }),
  useSearch: () => ({}),
  useParams: () => ({}),
  useNavigate: () => vi.fn(),
}));

beforeAll(() => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
});

let root: Root | null = null;
let host: HTMLDivElement | null = null;
const clear = () => {
  act(() => root?.unmount());
  host?.remove();
  root = host = null;
  document.body.innerHTML = "";
};
afterEach(() => {
  clear();
  localStorage.clear();
  setLang("en");
});

const states = [...new Set(frames.map((f) => f.state))];

async function draw(state: string, role = Role.OWNER) {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  const made = sceneOf(state, role);
  await act(async () =>
    root!.render(
      <QueryClientProvider client={made.qc}>
        <ToastProvider>
          <AddNodeProvider>
            <SceneScreen made={made} state={state} />
          </AddNodeProvider>
        </ToastProvider>
      </QueryClientProvider>,
    ),
  );
  for (let i = 0; i < 10; i++) await act(async () => void (await new Promise((r) => setTimeout(r, 0))));
}

const text = () => document.body.textContent ?? "";
const clean = () => {
  expect(text()).not.toContain("undefined");
  expect(text()).not.toMatch(/dnst\.|wiz\.|profiles\.f\./);
};
const cardOf = (node: string) => document.querySelector<HTMLElement>(`[data-dns-records=inb_dn1_${node}]`)!;

describe("the scenes of the DNS tunnel", () => {
  it("has a scene for every state of a server's records", () => {
    expect(recordStates.filter((r) => !states.includes(`rec-${r}`))).toEqual([]);
  });

  it.each(states)("%s draws", async (state) => {
    await draw(state);
    clean();
  });

  it("the wizard offers the task, asks for the domain and refuses what is not one", async () => {
    await draw("w-task");
    expect(document.querySelectorAll("[role=radiogroup] [role=radio]")).toHaveLength(8);
    expect(document.querySelector("[role=radio][aria-checked=true]")?.textContent).toContain("Through DNS when all else is closed");
    // the DNS tunnel stays the last card, Mist stands before it
    expect([...document.querySelectorAll("[role=radiogroup] [role=radio] b")].slice(-2).map((b) => b.textContent)).toEqual(["Mistgate's own protocol", "Through DNS when all else is closed"]);
    clear();
    await draw("w-form");
    expect(document.querySelector<HTMLInputElement>("input[data-w=domain]")!.value).toBe("t.example.net");
    expect(document.querySelector("[role=note]")!.textContent).toContain("An emergency channel");
    expect(document.querySelectorAll(".dt-apps li")).toHaveLength(4);
    expect(document.querySelector(".pw-go")!.getAttribute("aria-disabled")).toBe("false");
    clear();
    await draw("w-empty");
    expect(text()).toContain("Write a domain: the channel does not work without one");
    expect(document.querySelector(".pw-go")!.getAttribute("aria-disabled")).toBe("true");
    clear();
    await draw("w-ip");
    expect(text()).toContain("A domain name like t.example.net: not an IP address, no port");
    clear();
    // the panel's own domain: the server's answer (it comes after the pause of typing)
    await draw("w-panel");
    await act(async () => void (await new Promise((r) => setTimeout(r, 450))));
    expect(text()).toContain("This is the panel’s own domain, or the one above it.");
    expect(document.querySelector(".pw-go")!.getAttribute("aria-disabled")).toBe("true");
    clear();
    await draw("w-done");
    expect(text()).toContain("Now add the two DNS records: open the profile, the Servers tab");
  });

  it("the profile page warns, says who gets the channel, and that another domain means new records", async () => {
    await draw("settings");
    expect(document.querySelector(".dt-wcard")!.textContent).toContain("experimental");
    expect(document.querySelector(".dt-wcard [role=note]")!.textContent).toContain("Only the Mistgate app on Windows and macOS");
    expect(document.querySelectorAll(".dt-apps li")).toHaveLength(4);
    // no format carries it by design: the four formats are not drawn as crossed out
    expect(document.querySelector(".pr-fm")).toBeNull();
    expect(text()).not.toContain("A new domain means new zones");
    expect(text()).toContain("Records for the registrar");
    clear();
    await draw("settings-moved");
    expect(text()).toContain("A new domain means new zones: the records of every node have to be added again");
  });

  it.each([
    ["idle", "idle"],
    ["checking", "checking"],
    ["ok", "ok"],
    ["one", "one"],
    ["none", "none"],
    ["wait", "wait"],
    ["taken", "taken"],
    ["failed", "failed"],
    ["aaaa", "aaaa"],
    ["unreached", "notReached"],
    ["nokey", "idle"],
    ["noip", "noIp"],
  ])("the Servers tab has a card of records per server: de1 %s", async (state, verdict) => {
    await draw(`rec-${state}`);
    expect(cardOf("de1").dataset.verdict).toBe(verdict);
    expect(cardOf("de1").querySelector("h3")!.textContent).toBe("DNS records · de1");
    expect(cardOf("fi1").dataset.verdict).toBe("idle");
    expect(cardOf("fi1").textContent).toContain("q7m2wd.t.example.net");
    expect(!!cardOf("de1").querySelector(".dt-key")).toBe(state === "nokey");
    expect(cardOf("fi1").querySelector(".dt-key")).toBeNull();
  });

  it("the card of records says so while they load, and when they did not", async () => {
    await draw("rec-loading");
    expect(cardOf("de1").getAttribute("aria-busy")).toBe("true");
    expect(cardOf("de1").querySelectorAll(".dt-rec")).toHaveLength(0);
    clear();
    await draw("rec-error");
    expect(cardOf("de1").querySelector("[role=alert]")!.textContent).toContain("The records did not load");
    expect(cardOf("fi1").querySelectorAll(".dt-rec:not(.hd)")).toHaveLength(2);
  });

  it("an observer reads the records and may check them", async () => {
    await draw("rec-ok", Role.READONLY);
    expect(cardOf("de1").textContent).toContain("Both found, the node answers for its zone");
    expect([...cardOf("de1").querySelectorAll("button")].some((b) => b.textContent === "Check again")).toBe(true);
  });

  it("the list marks the profile at once, and does not count the formats that never carry it as remarks", async () => {
    await draw("list");
    const row = [...document.querySelectorAll<HTMLElement>(".pv-rows > .pv-r")].find((r) => r.textContent!.includes("*.t.example.net"))!;
    expect(row.querySelector(".pv-g")!.className).toContain("dn");
    expect([...row.querySelectorAll(".dt-tag")].map((x) => x.textContent)).toEqual(["experimental · for getting past whitelists", "exp. · for getting past whitelists"]);
    expect(row.querySelector(".pv-2 b")!.textContent).toBe("4 · in the Mistgate app");
    expect(row.querySelector(".pv-rm")!.textContent).toBe("");
    // the row of another protocol is as it was
    expect(document.querySelectorAll(".pv-rows .dt-name")).toHaveLength(1);
  });

  it("a node's row of the server names its zone and the one app that gets it, with its records under", async () => {
    await draw("node-nokey");
    const rows = [...document.querySelectorAll<HTMLElement>("dl")];
    const mine = rows.find((dl) => dl.textContent!.includes("Zone"))!;
    expect(mine.textContent).toContain("k3x9ab.t.example.net");
    expect(mine.textContent).toContain("Who gets it");
    expect(mine.textContent).toContain("Mistgate app");
    expect(mine.textContent).not.toContain("Certificate");
    expect(rows.filter((dl) => dl.textContent!.includes("Certificate"))).toHaveLength(1);
    expect(cardOf("de1").querySelector(".dt-key")).not.toBeNull();
    expect(document.querySelectorAll(".dt-tag.dt-short")).toHaveLength(1);
  });

  it.each(["ru", "zh", "fa", "tr"] as const)("draws the scenes in %s", async (lang) => {
    setLang(lang);
    for (const s of ["w-form", "w-empty", "settings", "rec-one", "rec-taken", "rec-nokey", "list", "node"]) {
      await draw(s);
      clean();
      if (s === "w-form") expect(text()).toContain(dictionaries[lang]["dnst.warn.title"]);
      if (s === "rec-taken") expect(cardOf("de1").textContent).toContain("fi1");
      clear();
    }
  });
});

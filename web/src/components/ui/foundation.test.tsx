import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it } from "vitest";
import { Check, SectionLabel } from "./bits";
import { PopFooter, PopRow, Popover } from "./popover";
import { ProtocolTag } from "./protocol-tag";
import { Row, RowHead } from "./row";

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

function mount(ui: React.ReactElement) {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  act(() => root!.render(ui));
  return host;
}

describe("Check", () => {
  function Demo() {
    const [on, setOn] = useState(false);
    return <Check label="Send mail" checked={on} onCheckedChange={setOn} />;
  }

  it("ticks when its words are clicked, and says so as a checkbox", () => {
    const el = mount(<Demo />);
    const box = el.querySelector<HTMLElement>('[role="checkbox"]')!;
    expect(box.getAttribute("aria-checked")).toBe("false");
    expect(el.querySelector("svg")).toBeNull();
    act(() => el.querySelector("label")!.click());
    expect(box.getAttribute("aria-checked")).toBe("true");
    expect(el.querySelector("svg")).not.toBeNull();
  });
});

describe("Row", () => {
  it("is a plain grid line by default and a whole-row button when asked", () => {
    const el = mount(
      <>
        <RowHead className="grid-cols-2">
          <span>Name</span>
          <span>State</span>
        </RowHead>
        <Row className="grid-cols-2">plain</Row>
        <Row as="button" className="grid-cols-2">
          target
        </Row>
      </>,
    );
    const [head, plain, target] = [...el.children] as HTMLElement[];
    expect(head!.getAttribute("role")).toBe("row");
    expect(plain!.tagName).toBe("DIV");
    expect(target!.tagName).toBe("BUTTON");
    expect(target!.getAttribute("type")).toBe("button");
  });
});

describe("ProtocolTag", () => {
  it("names the protocol, takes the short ids too, and keeps the name in a compact tag", () => {
    const el = mount(
      <>
        <ProtocolTag protocol="hysteria2" />
        <ProtocolTag protocol="amneziawg" />
        <ProtocolTag protocol="relay" label="Relay" compact />
        <ProtocolTag protocol="trusttunnel" />
      </>,
    );
    const tags = [...el.children] as HTMLElement[];
    expect(tags.map((t) => t.textContent)).toEqual(["Hysteria2", "AmneziaWG", "Relay", "TrustTunnel"]);
    expect(tags[2]!.getAttribute("title")).toBe("Relay");
    expect(tags[2]!.getAttribute("tabindex")).toBe("0");
    // a tag in a list is plain, with no glyph; only the compact one draws the glyph
    expect(tags[0]!.querySelector("svg")).toBeNull();
    expect(tags[2]!.querySelector("svg")).not.toBeNull();
  });

  it("falls back to the raw id for a protocol it does not know", () => {
    const el = mount(<ProtocolTag protocol="quic9" />);
    expect(el.textContent).toBe("quic9");
  });
});

describe("Popover", () => {
  it("opens on its trigger and shows its rows and footer, then closes on Escape", async () => {
    mount(
      <Popover trigger={<button type="button">Fleet</button>}>
        <PopRow>de1</PopRow>
        <PopFooter href="#all">All nodes</PopFooter>
      </Popover>,
    );
    expect(document.body.textContent).not.toContain("de1");
    await act(async () => host!.querySelector("button")!.click());
    expect(document.body.textContent).toContain("de1");
    expect(document.querySelector<HTMLAnchorElement>("a[href='#all']")).not.toBeNull();
    await act(async () => {
      document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    });
    await act(async () => {});
    expect(document.querySelector("a[href='#all']")).toBeNull();
  });
});

describe("SectionLabel", () => {
  it("shows its count after the words", () => {
    const el = mount(<SectionLabel count={3}>Nodes</SectionLabel>);
    expect(el.textContent).toBe("Nodes3");
  });
});

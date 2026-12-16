import { describe, expect, it } from "vitest";
import { nodeAddressValid, nodeFieldOfCode, nodeNameValid, nodeTextValid } from "./node-fields";

// The same cases as provision.NodeFieldProblem's test: the page refuses what the panel would.
describe("the node fields the panel accepts", () => {
  it("takes 2 to 24 of a-z, 0-9 and a dash as a name, and not a host name", () => {
    for (const ok of ["de1", "de-1", "ro", "a".repeat(24), "DE1"]) expect(nodeNameValid(ok), ok).toBe(true);
    for (const bad of ["a", "a".repeat(25), "shop.example.org", "shop_1", "de 1", ""]) expect(nodeNameValid(bad), bad).toBe(false);
  });

  it("takes a host name of two labels or an IP address as the address, and nothing the panel refuses", () => {
    for (const ok of ["shop.example.org", "Shop.Example.org.", "203.0.113.7", "2001:db8::1", "a-b.example.org", "xn--e1afmkfd.example.org"]) expect(nodeAddressValid(ok), ok).toBe(true);
    for (const bad of ["", "localhost", "shop.example.org:443", "https://shop.example.org", "shop.example.org/path", "shop_1.example.org", "-a.example.org", "a-.example.org", "a..example.org", `${"a".repeat(64)}.example.org`, "[2001:db8::1]", "fe80::1%eth0"]) {
      expect(nodeAddressValid(bad), bad).toBe(false);
    }
  });

  it("takes 100 characters of plain text, counted as characters, for the location and the provider", () => {
    expect(nodeTextValid("")).toBe(true);
    expect(nodeTextValid("я".repeat(100))).toBe(true);
    expect(nodeTextValid("я".repeat(101))).toBe(false);
    expect(nodeTextValid("a\tb")).toBe(false);
    expect(nodeTextValid("a\nb")).toBe(false);
    expect(nodeTextValid("Frankfurt am Main")).toBe(true);
  });

  it("knows which field a refusal code of the panel is about", () => {
    expect(nodeFieldOfCode("invalid_node_name")).toBe("name");
    expect(nodeFieldOfCode("invalid_node_address")).toBe("address");
    expect(nodeFieldOfCode("invalid_country_code")).toBe("country");
    expect(nodeFieldOfCode("invalid_node_location")).toBe("location");
    expect(nodeFieldOfCode("invalid_node_provider")).toBe("provider");
    expect(nodeFieldOfCode("name_taken")).toBeUndefined();
    expect(nodeFieldOfCode("toString")).toBeUndefined();
  });
});

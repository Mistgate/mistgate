// The rules the panel applies to the metadata of a new node (internal/panel/provision NodeFieldProblem), so the wizard
// refuses a field before it is sent, in the field's own words. Keep both in step.

import { reveal } from "./private";

/** The refusals StartNodeProvision answers with, one per field. */
export type NodeField = "name" | "address" | "country" | "location" | "provider";

const fieldOfCode: Record<string, NodeField> = {
  invalid_node_name: "name",
  invalid_node_address: "address",
  invalid_country_code: "country",
  invalid_node_location: "location",
  invalid_node_provider: "provider",
};

/** The field a refusal code of the panel is about; undefined for any other message. */
export function nodeFieldOfCode(code: string): NodeField | undefined {
  return Object.hasOwn(fieldOfCode, code) ? fieldOfCode[code] : undefined;
}

const namePattern = /^[a-z0-9-]{2,24}$/;
const labelPattern = /^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/;

/** 2 to 24 of a-z, 0-9 and a dash, after lower-casing (the wizard lower-cases what is typed). */
export function nodeNameValid(name: string): boolean {
  return namePattern.test(reveal(name).trim().toLowerCase());
}

function ipv6(value: string): boolean {
  if (!value.includes(":") || /[^0-9a-fA-F:.]/.test(value)) return false;
  try {
    return new URL(`http://[${value}]/`).hostname !== "";
  } catch {
    return false;
  }
}

/**
 * An IP address, or a host name of at least two labels (letters, digits and dashes, a label not starting or ending with a
 * dash, 63 characters at most): no scheme, port, path or spaces, and no bare name such as "localhost".
 */
export function nodeAddressValid(address: string): boolean {
  const value = reveal(address).trim();
  if (!value || value.length > 253) return false;
  if (ipv6(value)) return true;
  const host = (value.endsWith(".") ? value.slice(0, -1) : value).toLowerCase();
  const labels = host.split(".");
  return labels.length >= 2 && labels.every((label) => label.length <= 63 && labelPattern.test(label));
}

/** Location and provider: at most 100 characters, no control characters (a line break, a tab). */
export function nodeTextValid(text: string): boolean {
  const value = reveal(text).trim();
  return [...value].length <= 100 && ![...value].some((ch) => ch.charCodeAt(0) < 0x20 || ch.charCodeAt(0) === 0x7f);
}

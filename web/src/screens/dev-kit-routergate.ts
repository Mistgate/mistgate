import type { Gate, GateCheck } from "@/lib/routergate";
import type { GateDemo } from "@/screens/settings-pages/router-gate";
import { NOW } from "./dev-kit-profiles-data";

// Development only: remote sign-in to the routers in the Domains scenes (dev-kit-settings-page.tsx, the states "rg-…"). Made-up: de1 on a documentation address.

const none: Gate = { nodeId: "", nodeName: "", domain: "", caaRequired: true, gateName: "", nodeOnline: false, agentSupported: false, status: undefined, caa: [], caaExtra: [] };
const caa = (id: string, userName: string, account: number, state: string) => ({ deviceId: id, userName, model: userName === "carol" ? "" : "Keenetic Giga", state, record: `r.example.com. CAA 0 issue "letsencrypt.org; validationmethods=tls-alpn-01; accounturi=https://acme-v02.api.letsencrypt.org/acme/acct/${account}"` });
const works: Gate = {
  nodeId: "nod_de1", nodeName: "de1", domain: "r.example.com", caaRequired: true, gateName: "gate.r.example.com", nodeOnline: true, agentSupported: true,
  status: { reportedUnix: NOW - 5, error: "", routers: 1, browsers: 0 }, caa: [caa("dev_4f1c", "alice", 1234567890, "present"), caa("dev_9b07", "bob", 1234567891, "absent"), caa("dev_c2e5", "carol", 1234567892, "unknown")], caaExtra: [],
};
const GATES: Record<string, Gate> = {
  "rg-works": works,
  "rg-off": works,
  "rg-edit": works,
  "rg-wait": { ...works, status: undefined, caa: [] },
  "rg-stopped": { ...works, status: { ...works.status!, error: "reality_foreign_target" } },
  "rg-old": { ...works, agentSupported: false, status: undefined },
  "rg-offline": { ...works, nodeOnline: false, status: undefined },
  "rg-extra": { ...works, caa: works.caa.slice(0, 2), caaExtra: ['issue "letsencrypt.org; validationmethods=tls-alpn-01; accounturi=https://acme-v02.api.letsencrypt.org/acme/acct/1234560000"', 'issue "ca.example.com"'] },
  "rg-nocaa": { ...works, caaRequired: false, caa: works.caa.slice(0, 1) },
};
export const gateOf = (state: string) => GATES[state] ?? none;

const right: GateCheck = { unfit: "", dnsMatches: true, found: ["203.0.113.7"], expected: ["203.0.113.7"] };
const CHECKS: Record<string, GateCheck> = {
  "rg-dns": { ...right, dnsMatches: false, found: ["203.0.113.99"] },
  "rg-dns-none": { ...right, dnsMatches: false, found: [] },
  "rg-dns-partly": { ...right, dnsMatches: false },
  "rg-unfit": { ...right, unfit: "site_name_required" },
};
export const gateCheck = (state: string) => CHECKS[state] ?? right;

/** The window a scene opens; what is typed in it is checked as if a person had typed it. */
export function gateDemo(state: string): GateDemo | undefined {
  if (state === "rg-off") return { window: "off" };
  if (state === "rg-edit") return { window: "set", form: { domain: "r2.example.com" } };
  if (state === "rg-new") return { window: "set" };
  if (state === "rg-badname") return { window: "set", form: { domain: "r example" } };
  if (state === "rg-form" || state in CHECKS) return { window: "set", form: { domain: "r.example.com", caa: state === "rg-dns-partly" ? false : undefined } };
  return undefined;
}

import type { T } from "@/i18n";

export function subHostBridgeReason(t: T, code: string) {
  return code === "connect" || code === "unreachable" || code === "tls"
    || code === "pin_mismatch" || code === "refused" || code === "no_verification"
    ? t(`set.domains.subHost.bridge.${code}`)
    : t("set.domains.subHost.bridge.other");
}

export function subHostBridgeDown(t: T, code: string, host: "current" | "previous", ago = "") {
  const reason = subHostBridgeReason(t, code);
  return t(host === "previous" ? "set.domains.subHost.bridge.previousDown" : "set.domains.subHost.bridgeDown", { ago, reason }).replace(/\s+([:：])/u, "$1");
}

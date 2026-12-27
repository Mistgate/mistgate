import type { Tx } from "@/screens/users/t";
import { getAt, type Settings } from "./schema";

// Which settings of a profile do nothing now because of another setting, and why: the line "Has no effect now: …" under them. The
// value stays, can be changed and is saved; a field without a value says nothing. What the code does with each:
//   ceilings    third_party/hysteria-core/server/server.go: with the client's speed ignored both are zeroed and BBR is used
//   obfs        internal/node/hysteria2/settings.go: the password is read only when there is an obfuscation
//   3.1 only    internal/panel/protocols/awg/settings.go nodeSettings: a 2.0 server is not told of them
//   junk        the core sends jc packets, so with 0 their size is not used
//   signature   awg/score.go perDeviceInEffect: a chain of its own for every device, or the profile's I1-I5 for all (a profile saved
//               without a seed gets one, normalize.go)

export type NoEffectReason = "bbr" | "obfsOff" | "only31" | "junkOff" | "sharedSignature" | "sameLook" | "ownSignature";

/** The looks whose packets are the same for every device (awg/generate.go PresetVaries). */
const sameForAll = new Set(["stun", "webrtc", "dtls", "custom"]);
const only31 = ["header_protection_key", "random_trailers", "disable_cookies", "content_padding_addition", "rekey_after_time", "rekey_timeout", "reject_after_time", "keepalive_timeout", "max_handshake_attempts"];

const isSet = (v: unknown) => v !== undefined && v !== null && v !== "" && v !== 0 && v !== "0" && v !== false;

/** The fields (dotted ids) that hold a value which has no effect now, with the reason. */
export function noEffect(protocol: string, settings: Settings): ReadonlyMap<string, NoEffectReason> {
  const out = new Map<string, NoEffectReason>();
  const at = (id: string) => getAt(settings, id.split("."));
  const put = (reason: NoEffectReason, ...ids: string[]) => ids.forEach((id) => isSet(at(id)) && out.set(id, reason));
  if (protocol === "hysteria2") {
    if (at("ignore_client_bandwidth") === true) put("bbr", "up_mbps", "down_mbps");
    if (at("obfs.type") === "none") put("obfsOff", "obfs.password");
  }
  if (protocol === "awg" && at("version") !== "wg") {
    const o = (name: string) => `obfuscation.${name}`;
    if (at("version") === "2.0") put("only31", ...only31.map(o));
    if (at(o("jc")) === 0) put("junkOff", o("jmin"), o("jmax"));
    const same = sameForAll.has(String(at(o("preset")) ?? ""));
    if (at(o("per_device_signature")) !== true) put("sharedSignature", o("signature_seed"));
    else if (same) put("sameLook", o("signature_seed"));
    else put("ownSignature", ...["i1", "i2", "i3", "i4", "i5"].map(o));
  }
  return out;
}

export const noEffectText = (t: Tx, reason: NoEffectReason | undefined) => (reason ? t("profiles.noEffect", { reason: t(`profiles.noEffect.${reason}`) }) : "");

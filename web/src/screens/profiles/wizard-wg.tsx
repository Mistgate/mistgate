import type { ReactNode } from "react";
import { wgKeepalive, withWgKeepalive } from "@/lib/awg";
import { useTx } from "@/screens/users/t";
import { ConfImportBox } from "./conf-import";
import { problemText } from "./problem-text";
import type { Settings } from "./schema";
import type { Problem } from "./schema-form";

const KEEPALIVE = "/obfuscation/persistent_keepalive";
const nets = [
  { key: "subnet4", label: "wiz.wg.net4", ph: "10.66.4.0/22" },
  { key: "subnet6", label: "wiz.wg.net6", ph: "fd66:66:0:1::/64" },
] as const;
const own = ["/mtu", KEEPALIVE, ...nets.map((n) => `/${n.key}`)];

function Row({ label, hint, children }: { label: string; hint: string; children: ReactNode }) {
  return (
    <div className="pw-row">
      <div className="pw-lb">
        <b>{label}</b>
        <span>{hint}</span>
      </div>
      <div className="pw-ct">{children}</div>
    </div>
  );
}

/** "Advanced" of a plain WireGuard profile: all there is besides the port and the exit, and "Fill from .conf", which takes the first two. */
export function WgAdvanced({ settings, problems, onChange }: { settings: Settings; problems: readonly Problem[]; onChange: (next: Settings) => void }) {
  const t = useTx();
  const at = (pointer: string) => problems.filter((x) => x.pointer === pointer);
  const said = (list: readonly Problem[]) =>
    list.map((x, i) => (
      <p key={i} className="pw-q1 bad" role="alert">
        {/* whatever is wrong with the keepalive, WireGuard takes one number: the general words speak of a range */}
        {problemText(t, "awg", x.pointer === KEEPALIVE ? { ...x, code: "not_in_wg" } : x) ?? x.message}
      </p>
    ));
  const setNet = (key: string, v: string) => {
    const next = { ...settings };
    if (v) next[key] = v;
    else delete next[key]; // the server picks a free pair
    onChange(next);
  };
  return (
    <div className="pw-rows pw-wg">
      <Row label={t("profiles.f.awg.mtu.title")} hint={t("wiz.wg.mtuHint")}>
        <div className="pw-ib pw-short">
          <input
            className="pw-i-field mono"
            type="text"
            inputMode="numeric"
            value={settings.mtu ? String(settings.mtu) : ""}
            autoComplete="off"
            aria-label={t("profiles.f.awg.mtu.title")}
            aria-invalid={at("/mtu").length > 0}
            onChange={(e) => onChange({ ...settings, mtu: Number(e.target.value.replace(/\D/g, "").slice(0, 5)) })}
          />
          <em>{t("wiz.wg.bytes")}</em>
        </div>
        {said(at("/mtu"))}
      </Row>
      <Row label={t("profiles.f.awg.obfuscation.persistent_keepalive.title")} hint={t("wiz.wg.keepaliveHint")}>
        <div className="pw-ib pw-short">
          <input
            className="pw-i-field mono"
            type="text"
            inputMode="numeric"
            value={wgKeepalive(settings)}
            autoComplete="off"
            aria-label={t("profiles.f.awg.obfuscation.persistent_keepalive.title")}
            aria-invalid={at(KEEPALIVE).length > 0}
            onChange={(e) => onChange(withWgKeepalive(settings, e.target.value.trim()))}
          />
          <em>{t("wiz.wg.seconds")}</em>
        </div>
        {said(at(KEEPALIVE))}
      </Row>
      <Row label={t("awg.nets.title")} hint={t("wiz.wg.netsHint")}>
        {nets.map((n) => (
          <input
            key={n.key}
            className="pw-i-field mono"
            type="text"
            dir="ltr"
            placeholder={n.ph}
            value={String(settings[n.key] ?? "")}
            autoComplete="off"
            spellCheck={false}
            aria-label={t(n.label)}
            aria-invalid={at(`/${n.key}`).length > 0}
            onChange={(e) => setNet(n.key, e.target.value.trim())}
          />
        ))}
        {said(nets.flatMap((n) => at(`/${n.key}`)))}
        {!settings.subnet4 && !settings.subnet6 && <p className="pw-q1">{t("awg.subnet.auto")}</p>}
      </Row>
      {/* a refusal of a field this form does not show must not lock it in silence */}
      {said(problems.filter((x) => !own.includes(x.pointer)))}
      <ConfImportBox
        wg
        onApply={(imp) => {
          if (imp.version === "wg") {
            const next = { ...settings, ...(imp.mtu !== undefined && { mtu: imp.mtu }) };
            onChange(imp.obfuscation.persistent_keepalive === undefined ? next : withWgKeepalive(next, String(imp.obfuscation.persistent_keepalive)));
          }
          return true;
        }}
      />
    </div>
  );
}

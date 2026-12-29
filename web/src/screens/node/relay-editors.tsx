import { useQueryClient } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { Notice } from "@/components/ui/notice";
import { TextField } from "@/components/ui/text-field";
import { useToast } from "@/components/ui/toast";
import { useT } from "@/i18n";
import type { MessageKey } from "@/i18n/en";
import { relays as relaysApi } from "@/lib/api";
import { cx } from "@/lib/cx";
import { errorText } from "@/lib/errors";
import { useFmt } from "@/lib/format";
import { legFamilies, otherLegPasses, type RelayMsg, type Stage } from "@/lib/relay";
import { blockedOf, blockedText, modeOf, modes, wantsReach, type Mode } from "@/lib/relay-bridge";
import { shownAs } from "@/lib/series";
import { useNow } from "@/lib/time";
import { useUnsaved } from "@/lib/unsaved";

// The two editors that open under a relay's row (the board's .nq-ed, replacing the windows of the older page): the port on the entry and
// the way the server works (auto, forwarding only, bridge only). Both go through the same UpdateRelay the switch uses, and the panel
// checks the port is free. Owner's, like every relay screen.

/** The board's rule for a port: two to five digits, up to 65535, and not the one it has. The panel refuses what it does not take (443 or 1024 and up). */
export const portText = (text: string, now: number): "ok" | "bad" | "same" | "" => {
  if (text === "") return "";
  if (!/^\d{2,5}$/.test(text) || Number(text) > 65535) return "bad";
  return Number(text) === now ? "same" : "ok";
};

/** "Change port…": a field with the port, what it does to people and the two buttons. */
export function PortEditor({ r, onClose }: { r: RelayMsg; onClose: () => void }) {
  const t = useT();
  const toast = useToast();
  const qc = useQueryClient();
  const [text, setText] = useState(String(r.port));
  const [error, setError] = useState<unknown>(null);
  const [pending, setPending] = useState(false);
  // what is there to begin with is no mistake: the hint says what a change does, and the error comes with the first key
  const [typed, setTyped] = useState(false);
  const state = portText(text, r.port);
  const save = async () => {
    if (state !== "ok" || pending) return;
    setPending(true);
    setError(null);
    try {
      await relaysApi.updateRelay({ id: r.id, port: Number(text) });
      onClose();
      toast(t("common.saved"));
    } catch (e) {
      setError(e);
    } finally {
      setPending(false);
      void qc.invalidateQueries({ queryKey: ["relays"] });
    }
  };
  return (
    <form
      className="wy-ed"
      data-testid="relay-port-editor"
      onSubmit={(e) => {
        e.preventDefault();
        void save();
      }}
    >
      <TextField
        label={t("wy.ed.port", { entry: r.viaNodeName })}
        mono
        inputMode="numeric"
        autoFocus
        className="max-w-40"
        value={text}
        onChange={(e) => {
          setText(e.target.value.replace(/\D/g, "").slice(0, 5));
          setTyped(true);
          setError(null);
        }}
        error={!typed ? undefined : state === "bad" ? t("wy.ed.portBad") : state === "same" ? t("wy.ed.portSame") : undefined}
        hint={t("wy.ed.portHint")}
      />
      {r.protocol === "awg" && <small>{t(shownAs(r) === "wg" ? "awg.wg.portHint" : "relay.dlg.portAwg")}</small>}
      {error != null && (
        <Notice tone="danger" className="items-start">
          {errorText(error, t)}
        </Notice>
      )}
      <div>
        <Button size="md" type="button" disabled={pending} onClick={onClose}>
          {t("common.cancel")}
        </Button>
        <Button variant="primary" size="md" type="submit" disabled={pending || state !== "ok"}>
          {t("wy.ed.change")}
        </Button>
      </div>
    </form>
  );
}

/**
 * "Address family…": the family of the hop from the entry to the exit, three buttons; the IPv6 one is greyed when the entry's agent
 * cannot carry it. Under them, what is known of the leg over each family: the one in use from the last check, the other from the
 * probe "Check" makes (CheckRelay with other_leg), which changes nothing in the relay.
 */
const legs = ["auto", "ipv4", "ipv6"] as const;
type Leg = (typeof legs)[number];
// the codes of a failed leg that have a short word; another code is shown as it is
const legCodes = ["timeout", "refused", "no_route"];

/** One family's line: "passes · IPv4 · checked 3 min ago", with the button of the other family's probe at its end. */
function FamilyLine({ fam, s, checking, exit, ago, children }: { fam: "4" | "6"; s?: Stage; checking?: boolean; exit: string; ago: (u: number) => string; children?: ReactNode }) {
  const t = useT();
  const name = t(fam === "6" ? "nw.leg.opt.ipv6" : "nw.leg.opt.ipv4");
  const checked = s && s.atUnix > 0 ? t("nw.leg.fam.checked", { ago: ago(s.atUnix) }) : "";
  let tone = "idle";
  let word = t("wy.hop.nodata");
  let notes = [checked || t("nw.leg.fam.never")];
  if (checking) [word, notes] = [t("nw.leg.fam.checking"), [t("nw.leg.fam.now")]];
  else if (s?.code === "no_ipv6_address") [word, notes] = [t("nw.leg.fam.noaddr"), [t("nw.leg.fam.noaddrNote", { exit, fam: name })]];
  else if (s?.status === "ok") [tone, word] = ["ok", t("wy.hop.passes")];
  else if (s?.status === "fail") {
    const why = legCodes.includes(s.code) ? t(`nw.leg.code.${s.code}` as MessageKey) : s.code === "failed" ? "" : s.code;
    [tone, word, notes] = ["crit", t("wy.hop.fails"), [why, checked].filter(Boolean)];
  }
  return (
    <div data-testid={`relay-leg-fam-${fam}`} className="flex min-h-7 flex-wrap items-center gap-x-3 text-[13px]">
      <span>
        <span className={cx("wy-gs", tone)}>
          <i className={cx("wy-dot", checking ? "busy" : tone === "ok" ? "" : tone)} aria-hidden />
          {word}
        </span>
        <span className="text-sec">{` · ${[name, ...notes].join(" · ")}`}</span>
      </span>
      {children}
    </div>
  );
}

export function LegEditor({ r, onClose }: { r: RelayMsg; onClose: () => void }) {
  const t = useT();
  const toast = useToast();
  const qc = useQueryClient();
  const fmt = useFmt();
  const nowMs = useNow(15_000);
  const [value, setValue] = useState<Leg>((r.leg || "auto") as Leg);
  useUnsaved(value !== (r.leg || "auto"));
  const [error, setError] = useState<unknown>(null);
  const [pending, setPending] = useState(false);
  const [checking, setChecking] = useState(false);
  const { cur, other, curStage, otherStage } = legFamilies(r);
  const famName = (f: "4" | "6") => t(f === "6" ? "nw.leg.opt.ipv6" : "nw.leg.opt.ipv4");
  const ago = (u: number) => fmt.ago(u, nowMs);
  const stages = { [cur]: curStage, [other]: otherStage } as Record<"4" | "6", Stage | undefined>;
  // A relay that may go the direct way carries an IPv6 leg in userspace at the entry (relay-forward/2); only a TCP relay pinned
  // to the bridge does not (the panel's store.Relay.NeedsForwarderV6).
  const v6Blocked = (r.mode !== "reverse" || r.network !== "tcp") && !r.ipv6LegSupported;
  const pick = async (m: Leg) => {
    if (m === value || pending || (m === "ipv6" && v6Blocked)) return;
    setPending(true);
    setError(null);
    try {
      await relaysApi.updateRelay({ id: r.id, leg: m });
      setValue(m);
      toast(t("common.saved"));
    } catch (e) {
      setError(e);
    } finally {
      setPending(false);
      void qc.invalidateQueries({ queryKey: ["relays"] });
    }
  };
  // the leg over the family not in use, probed beside the relay's own check: nothing of the relay changes
  const checkOther = async () => {
    if (checking) return;
    setChecking(true);
    setError(null);
    try {
      await relaysApi.checkRelay({ id: r.id, otherLeg: true, ...(wantsReach(r) ? { reverseReach: true } : {}) });
    } catch (e) {
      setError(e);
    } finally {
      await qc.invalidateQueries({ queryKey: ["relays"] });
      setChecking(false);
    }
  };
  return (
    <div className="wy-ed" data-testid="relay-leg-editor">
      <span className="wy-sl">
        {t("nw.leg.title")}
        <span className="mono tracking-normal normal-case">
          {r.viaNodeName} → {r.exitNodeName}
        </span>
      </span>
      <div role="group" aria-label={t("nw.s.leg")} className="flex w-fit max-w-full gap-0.5 rounded-field border border-line bg-canvas p-0.5 max-[720px]:w-full max-[720px]:flex-col">
        {legs.map((m) => (
          <button
            key={m}
            type="button"
            aria-pressed={value === m}
            aria-disabled={m === "ipv6" && v6Blocked}
            title={m === "ipv6" && v6Blocked ? t("relay.err.agent_old", { entry: r.viaNodeName }) : undefined}
            onClick={() => void pick(m)}
            className={cx(
              "h-7 rounded-ctl px-3 text-[13px] transition-colors duration-150 ease-out hover:text-fg aria-disabled:cursor-default aria-disabled:opacity-45 aria-disabled:hover:text-sec",
              value === m ? "bg-surface-2 text-fg" : "text-sec",
            )}
          >
            {t(`nw.leg.opt.${m}` as const)}
          </button>
        ))}
      </div>
      <small>{t("nw.leg.hint")}</small>
      {r.leg !== "auto" && r.leg !== "" && (
        <b data-testid="relay-leg-sum" className="text-[13px] font-medium">
          {t(curStage?.status === "fail" ? "nw.leg.sum.pinnedFail" : "nw.leg.sum.pinned", { fam: famName(cur) })}
        </b>
      )}
      <div>
        {(["4", "6"] as const).map((f) => (
          <FamilyLine key={f} fam={f} s={stages[f]} checking={f === other && checking} exit={r.exitNodeName} ago={ago}>
            {f === other && !checking && stages[f]?.code !== "no_ipv6_address" && (
              <Button size="sm" className="ms-auto" onClick={() => void checkOther()}>
                {t("nw.leg.fam.check")}
              </Button>
            )}
          </FamilyLine>
        ))}
      </div>
      {otherLegPasses(r) && !checking && (
        <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2 text-[13px]">
          <span>{t("relay.line.otherPasses", { cur: famName(cur), other: famName(other) })}</span>
          <Button size="md" disabled={pending || (other === "6" && v6Blocked)} onClick={() => void pick(other === "6" ? "ipv6" : "ipv4")}>
            {t("nw.leg.switch", { fam: famName(other) })}
          </Button>
        </div>
      )}
      <small>{t("nw.leg.v6note")}</small>
      {error != null && (
        <Notice tone="danger" className="items-start">
          {errorText(error, t)}
        </Notice>
      )}
      <div>
        <Button size="md" type="button" onClick={onClose}>
          {t("common.done")}
        </Button>
      </div>
    </div>
  );
}

/** "Method…": the three ways in a row of buttons, a click saves it; the bridge is greyed with its reason where the server cannot use one. */
export function ModeEditor({ r, onClose }: { r: RelayMsg; onClose: () => void }) {
  const t = useT();
  const toast = useToast();
  const qc = useQueryClient();
  const [value, setValue] = useState<Mode>(modeOf(r));
  const [error, setError] = useState<unknown>(null);
  const [pending, setPending] = useState(false);
  const n = { entry: r.viaNodeName, exit: r.exitNodeName };
  const blocked = blockedText(t, blockedOf(r), n);
  const pick = async (m: Mode) => {
    if (m === value || pending || (m === "reverse" && blocked)) return;
    setPending(true);
    setError(null);
    try {
      await relaysApi.updateRelay({ id: r.id, mode: m });
      setValue(m);
      toast(t("relay.way.saved"));
    } catch (e) {
      setError(e);
    } finally {
      setPending(false);
      void qc.invalidateQueries({ queryKey: ["relays"] });
    }
  };
  return (
    <div className="wy-ed" data-testid="relay-mode-editor">
      <span className="wy-sl">{t("nw.s.mode")}</span>
      <div role="group" aria-label={t("nw.s.mode")} className="flex w-fit max-w-full gap-0.5 rounded-field border border-line bg-canvas p-0.5 max-[720px]:w-full max-[720px]:flex-col">
        {modes.map((m) => (
          <button
            key={m}
            type="button"
            aria-pressed={value === m}
            aria-disabled={m === "reverse" && !!blocked}
            title={m === "reverse" && blocked ? blocked : undefined}
            onClick={() => void pick(m)}
            className={cx(
              "h-7 rounded-ctl px-3 text-[13px] transition-colors duration-150 ease-out hover:text-fg aria-disabled:cursor-default aria-disabled:opacity-45 aria-disabled:hover:text-sec",
              value === m ? "bg-surface-2 text-fg" : "text-sec",
            )}
          >
            {t(`nw.mode.opt.${m}` as const)}
          </button>
        ))}
      </div>
      <small>{blocked || t("wy.ed.drop")}</small>
      {error != null && (
        <Notice tone="danger" className="items-start">
          {errorText(error, t)}
        </Notice>
      )}
      <div>
        <Button size="md" type="button" onClick={onClose}>
          {t("common.done")}
        </Button>
      </div>
    </div>
  );
}

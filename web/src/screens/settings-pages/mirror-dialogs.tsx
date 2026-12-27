import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ConnectError } from "@connectrpc/connect";
import { useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from "react";
import { CopyButton } from "@/components/copy-button";
import { isStepUpCancelled, useStepUp } from "@/components/step-up";
import { Button } from "@/components/ui/button";
import { FilterChips } from "@/components/ui/chips";
import { Flag } from "@/components/ui/flag";
import { useToast } from "@/components/ui/toast";
import { useT } from "@/i18n";
import { subMirror } from "@/lib/api";
import { cx } from "@/lib/cx";
import { errorCode, errorText, errorVars, isTransient, listVar, mirrorDns, mirrorUnfit } from "@/lib/errors";
import { plain } from "@/lib/plain";
import { mirrorsQuery, nodesQuery } from "@/lib/queries";
import { lostSave, mirrorNodes, type Mirror, type MirrorCheck } from "@/lib/submirror";
import { dnsLine, dnsRecord, shareName, validShareName, type DnsRecord } from "@/lib/tcpshare";
import { G } from "../users/user-bits";
import { BusyButton, ICONS, Pb, slots } from "./sx-bits";
import { SxWindow } from "./sx-dlg";
import "./mirrors.css";
import { hidden, reveal } from "@/lib/private";

export const EYE = "M2.5 12S6 5.5 12 5.5 21.5 12 21.5 12 18 18.5 12 18.5 2.5 12 2.5 12zM12 14.5a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5z";
export const LINK = "M10 14a4 4 0 0 0 5.7 0l3-3a4 4 0 0 0-5.7-5.7l-1 1M14 10a4 4 0 0 0-5.7 0l-3 3a4 4 0 0 0 5.7 5.7l1-1";
const PLUG = "M9 3v5M15 3v5M6 8h12v3a6 6 0 0 1-12 0zM12 17v4";

/** What a dev-kit scene opens the window with. */
export type MirrorFormDemo = { nodeId?: string; name?: string; check?: MirrorCheck; force?: boolean; nodeError?: string; nameError?: string; failure?: string; busy?: "check" | "save" };

export const Ltr = ({ children }: { children: ReactNode }) => <bdi dir="ltr">{children}</bdi>;

const moment = () => Date.now();
/** Sooner than a person reads what a window has just said: a double click. */
const justAfter = (at: number) => moment() - at < 500;

/** The last line of a window, brought into view: on a phone the window is longer than the screen, and the buttons would hide it. */
const intoView = (el: HTMLElement | null) => el?.scrollIntoView?.({ block: "nearest" });
/** The warnings that "anyway" brings up take the focus: the button that had it is gone. */
const takeFocus = (el: HTMLElement | null) => el?.focus();
export const Failure = ({ children }: { children: ReactNode }) => (
  <p ref={intoView} className="mr-m bad" role="alert"><i className="rw-gl bad" aria-hidden /><span>{children}</span></p>
);

/** The records to make in the DNS, to be copied. */
export function DnsRecords({ records }: { records: DnsRecord[] }) {
  const t = useT();
  return (
    <>
      <div className="mr-bh">
        <b>{t("set.domains.mirror.dns")}</b>
        <CopyButton value={records.map(dnsLine).join("\n")} label={t("set.domains.mirror.copyRecords")} />
      </div>
      <table className="mr-t">
        <thead>
          <tr><th>{t("share.dns.type")}</th><th>{t("share.dns.name")}</th><th>{t("share.dns.value")}</th></tr>
        </thead>
        <tbody>
          {records.map((r) => (
            <tr key={r.value}>
              <td className="mono">{r.type}</td>
              <td className="mono"><Ltr>{r.name}</Ltr></td>
              <td className="mono"><Ltr>{r.value}</Ltr></td>
            </tr>
          ))}
        </tbody>
      </table>
      <p className="mr-h">{t("set.domains.mirror.cloud")}</p>
    </>
  );
}

/** A new mirror, or (`mirror`) another name for one: the node, the name, a check of both, and what turning it on means. */
export function MirrorDialog({ mirror, mirrors, onClose, demo }: { mirror?: Mirror; mirrors: readonly Mirror[]; onClose: () => void; demo?: MirrorFormDemo }) {
  const t = useT();
  const id = useId();
  const qc = useQueryClient();
  const guard = useStepUp();
  const nodes = useQuery(nodesQuery);
  const options = mirrorNodes(nodes.data?.nodes ?? [], mirrors);
  const [picked, setPicked] = useState(demo?.nodeId ?? "");
  const node = mirror ? nodes.data?.nodes.find((n) => n.id === mirror.nodeId) : (options.find((n) => n.id === picked) ?? options.find((n) => n.countryCode.toUpperCase() === "RU") ?? options[0]);
  const nodeId = mirror?.nodeId ?? node?.id ?? "";
  const [text, setText] = useState(demo?.name ?? mirror?.name ?? "");
  const name = shareName(text);
  // What the window says is about the node it asked of: the lists are read again behind it, and the choice may fall on another node.
  const [asked, setAsked] = useState("");
  const about = !asked || asked === nodeId;
  const [gotCheck, setCheck] = useState<MirrorCheck | null>(demo?.check ?? null);
  const [gotForce, setForce] = useState(demo?.force ?? false);
  const [gotNodeError, setNodeError] = useState(demo?.nodeError ?? "");
  const [gotNameError, setNameError] = useState(demo?.nameError ?? "");
  const [gotFailure, setFailure] = useState(demo?.failure ?? "");
  const check = about ? gotCheck : null;
  const force = about && gotForce;
  const nodeError = about ? gotNodeError : "";
  const nameError = about ? gotNameError : "";
  const failure = about ? gotFailure : "";
  const [busy, setBusy] = useState<"check" | "save" | null>(demo?.busy ?? null);
  const lock = useRef(false);
  const quiet = useRef(0);

  // One button checks and then turns on, so a held Enter presses once: the key may begin to repeat only after the warnings are there.
  useEffect(() => {
    const held = (e: KeyboardEvent) => {
      if (e.repeat && e.key === "Enter") e.preventDefault();
    };
    document.addEventListener("keydown", held, true);
    return () => document.removeEventListener("keydown", held, true);
  }, []);

  // a save that seemed lost has landed after all: the mirror is there, and a window left open would be about the next node
  const [lost, setLost] = useState<{ nodeId: string; name: string } | null>(null);
  const landed = !busy && lost?.name === name && mirrors.some((m) => m.nodeId === lost.nodeId && reveal(m.name) === reveal(name));
  useEffect(() => {
    if (landed) onClose();
  }, [landed, onClose]);

  const matches = !!check && (!check.dnsChecked || check.dnsMatches);
  const ready = matches || force;
  const empty = !mirror && !!nodes.data && options.length === 0;

  function reset() {
    setCheck(null);
    setForce(false);
    setNodeError("");
    setNameError("");
    setFailure("");
  }

  /** A refusal stands next to what it is about: the node, the name, the DNS records; the rest is the last line of the window. */
  function refuse(e: unknown) {
    const message = ConnectError.from(e).rawMessage;
    const said = errorText(e, t);
    switch (errorCode(message)) {
      case "sub_mirror_node_unfit":
        reset();
        if (errorVars(message).reason === "name_taken") return setNameError(t("err.sub_mirror_name_taken")); // as the check says it
        return setNodeError(said);
      case "sub_mirror_name_taken":
      case "sub_mirror_name_invalid":
        reset();
        return setNameError(said);
      case "sub_mirror_dns_mismatch": {
        const { found, expected } = errorVars(message);
        setForce(false);
        return setCheck((c) => c && { ...c, dnsChecked: true, dnsMatches: false, dnsFound: listVar(found), dnsExpected: listVar(expected) });
      }
    }
    setFailure(said);
  }

  async function runCheck() {
    reset();
    setAsked(nodeId);
    if (!validShareName(name)) return setNameError(t("err.sub_mirror_name_invalid"));
    setBusy("check");
    const c = plain(await subMirror.checkSubscriptionMirror({ nodeId, name }));
    // the panel says it of a name anything holds, not of the node
    if (c.unfit === "name_taken") setNameError(t("err.sub_mirror_name_taken"));
    else if (c.unfit) setNodeError(mirrorUnfit(t, c.unfit));
    else setCheck(c);
  }

  async function save() {
    setFailure("");
    setBusy("save");
    try {
      await guard(() => subMirror.setSubscriptionMirror({ nodeId, name, skipDns: force }), t(mirror ? "set.domains.mirror.ask.rename" : "set.domains.mirror.ask.on", { name }));
    } catch (e) {
      if (isStepUpCancelled(e) || !isTransient(e)) throw e;
      const end = await lostSave(qc, (list) => list.some((m) => m.nodeId === nodeId && reveal(m.name) === reveal(name)));
      if (end !== "saved") {
        setLost({ nodeId, name });
        return setFailure(t(end === "failed" ? "set.domains.mirror.saveFailed" : "set.domains.mirror.saveUnknown"));
      }
    }
    await qc.invalidateQueries({ queryKey: mirrorsQuery.queryKey });
    onClose();
  }

  async function submit(e: FormEvent) {
    e.preventDefault();
    // a double click on "Check" must not go on past the warnings it has just brought up
    if (lock.current || blocked || justAfter(quiet.current)) {
      quiet.current = moment();
      return;
    }
    lock.current = true;
    try {
      await (ready ? save() : runCheck());
    } catch (err) {
      if (!isStepUpCancelled(err)) refuse(err);
    } finally {
      lock.current = false;
      quiet.current = moment();
      setBusy(null);
    }
  }

  const blocked = !nodeId || !name || (!!mirror && reveal(name) === reveal(mirror.name));
  const records = !check
    ? []
    : (check.dnsChecked ? check.dnsExpected : [node?.address ?? ""]).map((a) => dnsRecord(name, a)).filter((r) => r !== null);
  const wrong = check && check.dnsChecked && !check.dnsMatches ? mirrorDns(check.dnsFound, check.dnsExpected) : null;
  const warnings = [
    ...(mirror ? [[LINK, t("set.domains.mirror.warn.oldLinks")]] : []),
    [EYE, t("set.domains.mirror.warn.reads")],
    ...(check?.takesOverPort ? [[PLUG, t("set.domains.mirror.warn.port")]] : []),
    ...(check?.strangersSeeMirror ? [[ICONS.globe, t("set.domains.mirror.warn.strangers")]] : []),
  ] as [string, string][];
  const action = failure && ready
    ? t("sx.err.retry")
    : ready
      ? t(mirror ? "set.domains.mirror.rename" : "set.domains.mirror.turnOn")
      : busy === "check"
        ? t("set.domains.mirror.checking")
        : t(check || nodeError ? "set.domains.mirror.checkAgain" : "set.domains.mirror.check");

  return (
    <SxWindow
      open
      onOpenChange={(o) => !o && busy !== "save" && onClose()}
      title={t(mirror ? "set.domains.mirror.renameTitle" : "set.domains.mirror.new")}
      shot="mirror"
      locked={busy === "save"}
      footer={
        <>
          {wrong && !ready && (
            <Button variant="ghost" size="lg" className="mr-any" disabled={!!busy} onClick={() => setForce(true)}>
              {t(mirror ? "set.domains.mirror.renameAnyway" : "set.domains.mirror.anyway")}
            </Button>
          )}
          <Button size="lg" disabled={busy === "save"} onClick={onClose}>
            {t("common.cancel")}
          </Button>
          <BusyButton variant="primary" size="lg" type="submit" form={id} busy={!!busy} disabled={blocked}>
            {action}
          </BusyButton>
        </>
      }
    >
      <form id={id} onSubmit={(e) => void submit(e)} className="contents" noValidate>
        <div className={cx("an-f", nodeError && "err")}>
          <span>{t("set.domains.mirror.fig.node")}</span>
          {mirror ? (
            <div className="mr-one">
              <Flag code={node?.countryCode ?? ""} size={14} />
              <b className="mono" dir="ltr">{mirror.nodeName}</b>
            </div>
          ) : nodes.isError && !nodes.data ? (
            <Pb tone="bad" action={<BusyButton onClick={() => void nodes.refetch()}>{t("sx.err.retry")}</BusyButton>}>{errorText(nodes.error, t)}</Pb>
          ) : !nodes.data ? (
            <p className="mr-h" role="status">{t("set.domains.subHost.wizard.loadingNodes")}</p>
          ) : empty ? (
            <p className="mr-m"><i className="rw-gl part" aria-hidden />{t("set.domains.mirror.noNodes")}</p>
          ) : (
            <FilterChips
              aria-label={t("set.domains.mirror.fig.node")}
              className="gap-1.5 *:data-checked:border-accent-line! *:data-checked:bg-[color-mix(in_srgb,var(--accent-mark)_8%,transparent)]!"
              value={nodeId}
              onValueChange={(v) => {
                if (busy) return;
                setPicked(v);
                reset();
              }}
              options={options.map((n) => ({ value: n.id, label: <><Flag code={n.countryCode} size={12} /><span className="mono" dir="ltr">{n.name}</span></> }))}
            />
          )}
          <small className={cx(nodeError && "e")} role={nodeError ? "alert" : undefined}>{nodeError || (!mirror && !empty && t("set.domains.mirror.nodeHint"))}</small>
        </div>

        <div className={cx("an-f", nameError && "err")}>
          <label htmlFor={`${id}-name`} className="mr-lb">{t("set.domains.mirror.name")}</label>
          <input
            id={`${id}-name`}
            className="an-i mono"
            dir="ltr"
            value={text}
            placeholder="m1.example.net"
            autoCapitalize="none"
            autoComplete="off"
            spellCheck={false}
            autoFocus={!!mirror && !hidden}
            readOnly={!!busy}
            aria-invalid={!!nameError || undefined}
            aria-describedby={`${id}-error ${id}-hint`}
            onChange={(e) => {
              setText(e.target.value);
              reset();
            }}
          />
          <small id={`${id}-error`} className="e" role={nameError ? "alert" : undefined}>{nameError}</small>
          <small id={`${id}-hint`}>{t("set.domains.mirror.nameHint")}</small>
        </div>

        {check && (
          <div className="mr-b">
            {records.length > 0 && <DnsRecords records={records} />}
            <div role="status">
              {wrong ? (
                <p className="mr-m part">
                  <i className="rw-gl part" aria-hidden />
                  <span>{slots(t(wrong.key), Object.fromEntries(Object.entries(wrong.vars).map(([k, v]) => [k, <Ltr key={k}>{v}</Ltr>])))}</span>
                </p>
              ) : check.dnsChecked ? (
                <p className="mr-m"><i className="rw-gl ok" aria-hidden /><span>{t("set.domains.mirror.dnsOk")}</span></p>
              ) : (
                <p className="mr-m part"><i className="rw-gl part" aria-hidden /><span>{t("set.domains.mirror.dnsUnchecked")}</span></p>
              )}
            </div>
          </div>
        )}

        {ready && (
          <div className="mr-b" ref={force ? takeFocus : undefined} tabIndex={-1}>
            <b className="mr-bt">{t(mirror ? "set.domains.mirror.beforeRename" : "set.domains.mirror.before")}</b>
            <ul className="mr-q">
              {warnings.map(([d, words]) => (
                <li key={d}><G d={d} size={16} stroke={1.5} />{words}</li>
              ))}
            </ul>
          </div>
        )}
        {failure && <Failure>{failure}</Failure>}
      </form>
    </SxWindow>
  );
}

/** Turning a mirror off: what its links lose, and that a node out of touch keeps answering until it is back. */
export function MirrorOffDialog({ mirror, onClose }: { mirror: Mirror; onClose: () => void }) {
  const t = useT();
  const toast = useToast();
  const qc = useQueryClient();
  const guard = useStepUp();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState("");
  const { nodeId, name } = mirror;

  async function off() {
    setBusy(true);
    setFailure("");
    try {
      try {
        await guard(() => subMirror.removeSubscriptionMirror({ nodeId }), t("set.domains.mirror.ask.off", { name }));
      } catch (e) {
        if (isStepUpCancelled(e) || !isTransient(e)) throw e;
        const end = await lostSave(qc, (list) => !list.some((m) => m.nodeId === nodeId));
        if (end !== "saved") return setFailure(t(end === "failed" ? "set.domains.mirror.saveFailed" : "set.domains.mirror.saveUnknown"));
      }
      await qc.invalidateQueries({ queryKey: mirrorsQuery.queryKey });
      toast(t("set.domains.mirror.off.done"));
      onClose();
    } catch (e) {
      if (!isStepUpCancelled(e)) setFailure(errorText(e, t));
    } finally {
      setBusy(false);
    }
  }

  return (
    <SxWindow
      open
      onOpenChange={(o) => !o && !busy && onClose()}
      title={slots(t("set.domains.mirror.off.title"), { name: <Ltr>{name}</Ltr> })}
      shot="mirror-off"
      locked={busy}
      footer={
        <>
          <Button size="lg" disabled={busy} onClick={onClose}>{t("common.cancel")}</Button>
          <BusyButton variant="primary" size="lg" className="sx-dng" busy={busy} onClick={() => void off()}>{t("set.domains.mirror.turnOff")}</BusyButton>
        </>
      }
    >
      <p className="sx-dp">{t("set.domains.mirror.off.body")}</p>
      <p className="sx-dp">{t("set.domains.mirror.off.port")}</p>
      {!mirror.nodeOnline && <p className="mr-m part"><i className="rw-gl none" aria-hidden /><span>{t("set.domains.mirror.off.offline")}</span></p>}
      {failure && <Failure>{failure}</Failure>}
    </SxWindow>
  );
}

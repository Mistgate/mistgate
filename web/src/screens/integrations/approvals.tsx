import { useEffect, useRef, useState } from "react";
import { cx } from "@/lib/cx";
import { PanelSSHKey, usePanelKeyInUse } from "@/components/panel-ssh-key";
import { PlanTitle } from "@/components/plan-title";
import { Button } from "@/components/ui/button";
import { Icon } from "@/components/ui/icons";
import { Segmented } from "@/components/ui/segmented";
import { SecureField } from "@/components/assistant/secure-field";
import { useT } from "@/i18n";
import { useFmt } from "@/lib/format";
import { safeHttpUrl } from "@/lib/warp";
import { approvalTitle, clockText, dangerText, factLabel, factWords, pieceText, secondsLeft, useApprovalActions, type Approval, type Approvals, type Fact } from "@/lib/integrations";
import { ProfileChip } from "./parts";

/** One fact. A value that came from data (a name, a node's own text) is quoted and apart from the panel's wording, so it cannot pass for it. */
export function FactRow({ fact }: { fact: Fact }) {
  const t = useT();
  const fmt = useFmt();
  const termsUrl = fact.key === "terms_url" ? safeHttpUrl(fact.value) : "";
  return (
    <div className="flex flex-col gap-0.5 text-[13px] sm:flex-row sm:items-baseline sm:gap-3">
      <dt className="text-xs text-muted sm:w-36 sm:flex-none">{factLabel(t, fact.key)}</dt>
      {/* a host key fingerprint or an id has no spaces: it breaks anywhere instead of running off a phone's screen */}
      <dd className="min-w-0 flex-1 text-pretty wrap-anywhere">
        {termsUrl && (
          <a href={termsUrl} target="_blank" rel="noopener noreferrer" className="font-bold text-accent-text underline decoration-dotted underline-offset-2">
            {t("warp.tosLink")}
          </a>
        )}
        {!termsUrl && factWords(t, fmt, fact).map((p, i) =>
          typeof p === "string" ? (
            <span key={i}>{p}</span>
          ) : (
            <span key={i} title={t("int.ap.untrusted")} className="inline-block max-w-full rounded-ctl border border-line bg-canvas px-2 py-0.5 break-words whitespace-pre-wrap">
              {t("common.quoted", { name: p.data })}
            </span>
          ),
        )}
      </dd>
    </div>
  );
}

/**
 * node_install: the owner compares the host key the panel read (its fact, never the agent's word) and picks how the panel
 * logs in: its own key (offered when the plan names it), or the server password typed here. The agent never sees the
 * password; the panel seals the choice to this plan for its apply.
 */
function NodeInstallFields({ a, keyInUse, viaKey, setViaKey, password, setPassword, confirmed, setConfirmed }: {
  a: Approval;
  keyInUse: boolean;
  viaKey: boolean;
  setViaKey: (v: boolean) => void;
  password: string;
  setPassword: (v: string) => void;
  confirmed: boolean;
  setConfirmed: (v: boolean) => void;
}) {
  const t = useT();
  const fact = (key: string) => a.facts.find((f) => f.key === key)?.value ?? "";
  const [howTo, setHowTo] = useState<boolean | null>(null);
  return (
    <div className="flex flex-col gap-3 rounded-field border border-line bg-canvas p-3">
      <p className="text-xs leading-snug text-pretty text-muted">{t(viaKey ? "int.ap.ssh.bodyKey" : "int.ap.ssh.body")}</p>
      <div className="flex flex-col gap-1">
        <span className="text-[11px] font-bold tracking-[0.1em] text-muted uppercase">{t("int.ap.ssh.fingerprint", { algorithm: fact("host_key_algorithm") || "?" })}</span>
        <code data-testid="host-key" className="block font-mono text-xs break-all wrap-anywhere select-all">{fact("host_key")}</code>
      </div>
      <label className="flex cursor-pointer items-start gap-2 text-[13px] leading-snug">
        <input type="checkbox" checked={confirmed} onChange={(e) => setConfirmed(e.target.checked)} className="mt-0.5 size-4 flex-none accent-accent" />
        <span>{t("int.ap.ssh.confirmKey")}</span>
      </label>
      {fact("panel_ssh_key") && (
        <div className="flex flex-col gap-2 border-t border-line pt-3 sm:flex-row sm:items-center sm:justify-between sm:gap-4">
          <span className="text-[11px] font-bold tracking-[0.1em] text-muted uppercase">{t("node.ssh.method")}</span>
          <Segmented
            variant="thumb"
            aria-label={t("node.ssh.method")}
            value={viaKey ? "key" : "password"}
            onValueChange={(m) => {
              setViaKey(m === "key");
              setPassword("");
            }}
            options={[
              { value: "key", label: t("panelKey.title") },
              { value: "password", label: t("node.ssh.methodPassword") },
            ]}
            className="w-full sm:w-72"
          />
        </div>
      )}
      {viaKey ? (
        <PanelSSHKey howTo={howTo ?? !keyInUse} onHowTo={setHowTo} />
      ) : (
        <>
          <SecureField label={t("int.ap.ssh.password")} value={password} onChange={setPassword} maxLength={1024} />
          {/* an approved password install always adds the panel key too (the panel decides it, not the agent) */}
          <p className="flex items-start gap-2 text-xs leading-snug text-pretty text-muted">
            <Icon name="key" size={14} className="mt-px flex-none" />
            {t("int.ap.ssh.alsoKey")}
          </p>
        </>
      )}
    </div>
  );
}

/** What an agent asked for, in the panel's words, with Approve and Reject. The countdown is the panel's 10 minutes from the plan. */
export function ApprovalCard({ a, data, nowMs, focused, onDecided }: { a: Approval; data: Approvals; nowMs: number; focused?: boolean; onDecided?: () => void }) {
  const t = useT();
  const { approve, reject, busy } = useApprovalActions();
  const left = secondsLeft(a, data, nowMs);
  const expired = left === 0;
  const fmt = useFmt();
  const title = approvalTitle(t, fmt, a);
  const tool = pieceText(title);
  const install = a.tool === "node_install";
  // opened from the assistant's card ("Open and confirm"): this plan is brought into view once (not on every redraw of the countdown)
  const card = useRef<HTMLElement>(null);
  useEffect(() => {
    if (focused) card.current?.scrollIntoView?.({ block: "center", behavior: "smooth" });
  }, [focused]);
  const hostKey = a.facts.find((f) => f.key === "host_key")?.value ?? "";
  // a plan from before the panel key has no panel_ssh_key fact: the panel refuses the key for it, so only the password
  const keyOffered = install && a.facts.some((f) => f.key === "panel_ssh_key" && f.value !== "");
  const keyInUse = usePanelKeyInUse(keyOffered);
  const [chosenKey, setChosenKey] = useState<boolean | null>(null);
  const viaKey = keyOffered && (chosenKey ?? keyInUse);
  const [password, setPassword] = useState("");
  const [keyConfirmed, setKeyConfirmed] = useState(false);
  const installReady = !install || ((viaKey || password !== "") && keyConfirmed && hostKey !== "");
  const onApprove = () =>
    approve.mutate(
      !install ? { id: a.id } : viaKey ? { id: a.id, usePanelKey: true, confirmedFingerprint: hostKey } : { id: a.id, sshPassword: password, confirmedFingerprint: hostKey },
      {
        onSuccess: onDecided,
        onSettled: () => {
          setPassword("");
          approve.reset(); // the mutation's variables held the password; gcTime 0 drops it from the cache now
        },
      },
    );
  // the panel key is shown under the login choice; in the facts it would be the same long line twice
  const facts = install ? a.facts.filter((f) => f.key !== "panel_ssh_key") : a.facts;

  return (
    <article
      id={`approval-${a.id}`}
      ref={card}
      data-focused={focused || undefined}
      className={cx("flex min-w-0 flex-col gap-3.5 rounded-card-lg border border-warn-line bg-warn-soft p-4 md:p-[18px]", focused && "ring-2 ring-accent")}
    >
      <div className="flex flex-wrap items-start gap-x-3 gap-y-1.5">
        <div className="flex min-w-[200px] flex-1 flex-col gap-1.5">
          <h3 className="text-[17px] leading-tight font-extrabold tracking-[-0.02em]">
            <PlanTitle pieces={title} />
          </h3>
          <span className="flex flex-wrap items-center gap-2 text-xs text-muted">
            {t("int.ap.by", { token: a.tokenName })}
            <ProfileChip profile={a.tokenProfile} />
          </span>
        </div>
        <span className="inline-flex h-[22px] items-center gap-1.5 rounded-ctl bg-canvas px-2 font-mono text-[11px] font-bold text-warn-text">
          <Icon name="clock" size={12} />
          {expired ? t("int.ap.expired") : t("int.ap.left", { time: clockText(left) })}
        </span>
      </div>
      {facts.length > 0 && (
        <dl className="flex flex-col gap-1.5">
          {facts.map((f, i) => (
            <FactRow key={`${f.key}-${i}`} fact={f} />
          ))}
        </dl>
      )}
      {a.danger.length > 0 && (
        <ul className="flex flex-col gap-1">
          {a.danger.map((code) => (
            <li key={code} className="flex items-start gap-2 text-xs leading-snug font-semibold text-warn-text">
              <Icon name="info" size={14} className="mt-px block flex-none" />
              {dangerText(t, code)}
            </li>
          ))}
        </ul>
      )}
      {a.reason && (
        <figure className="flex flex-col gap-1">
          <figcaption className="text-[11px] font-bold tracking-[0.1em] text-muted uppercase">{t("int.ap.reason")}</figcaption>
          <blockquote className="border-s-2 border-line ps-3 text-[13px] leading-normal break-words whitespace-pre-wrap text-muted italic">{t("common.quoted", { name: a.reason })}</blockquote>
          <span className="text-[11px] text-faint">{t("int.ap.reason.note")}</span>
        </figure>
      )}
      {install && (
        <NodeInstallFields a={a} keyInUse={keyInUse} viaKey={viaKey} setViaKey={setChosenKey} password={password} setPassword={setPassword} confirmed={keyConfirmed} setConfirmed={setKeyConfirmed} />
      )}
      <div className="flex flex-wrap items-center gap-2">
        <Button variant="primary" size="md" disabled={busy || expired || !installReady} aria-label={t("int.ap.approve.aria", { tool })} onClick={onApprove}>
          {t("int.ap.approve")}
        </Button>
        <Button variant="secondary" size="md" disabled={busy || expired} aria-label={t("int.ap.reject.aria", { tool })} onClick={() => reject.mutate(a.id, { onSuccess: onDecided })}>
          {t("int.ap.reject")}
        </Button>
        <span className="text-xs text-muted">{installReady ? t("int.ap.approve.hint") : t(viaKey ? "int.ap.ssh.neededKey" : "int.ap.ssh.needed")}</span>
      </div>
    </article>
  );
}

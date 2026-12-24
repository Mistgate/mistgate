import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useEffect, useRef, useState } from "react";
import { CopyButton } from "@/components/copy-button";
import { Button } from "@/components/ui/button";
import { useToast } from "@/components/ui/toast";
import { PagePasswordAction } from "@/gen/mistgate/admin/v1/user_pb";
import { users } from "@/lib/api";
import { cx } from "@/lib/cx";
import { errorText } from "@/lib/errors";
import { useTx } from "./t";
import { hadPassword, linkChange, linkKey, linkScope, putLink, secretGc, type SubLink } from "./sub-link";
import { G, P } from "./user-bits";

/** What can be done to the password of a person's page. */
export type PwAction = "change" | "remove" | "restore";
const wire = { change: PagePasswordAction.CHANGE, remove: PagePasswordAction.REMOVE, restore: PagePasswordAction.RESTORE } as const;

/**
 * Changes, removes or brings back the page password of one person. The password is computed from the link and a small number the panel
 * keeps, so the update carries none back: after it the new one is read (GetSubscriptionLink, never cached) and put on every screen that
 * shows it; when only that reading fails, the change is made and the old password is not shown any more. After a failed update both are read
 * again: its answer may have been lost after the change. Every list of people is refreshed.
 */
export function usePagePasswordAction(userId: string) {
  const t = useTx();
  const toast = useToast();
  const qc = useQueryClient();
  return useMutation({
    mutationKey: linkChange(userId, "password"),
    scope: linkScope(userId),
    gcTime: secretGc,
    onMutate: () => hadPassword(qc, userId),
    mutationFn: async (action: PwAction): Promise<{ action: PwAction; link?: SubLink }> => {
      await users.updateUser({ userId, pagePasswordAction: wire[action] });
      const l = await users.getSubscriptionLink({ userId }).catch(() => null);
      return { action, link: l ? { url: l.url, password: l.pagePassword } : undefined };
    },
    onSuccess: async (r) => {
      await putLink(qc, userId, r.link, r.action === "remove");
      toast(t(r.action === "change" ? "ppw.doneChange" : r.action === "remove" ? "ppw.doneRemove" : "ppw.doneRestore"));
      void qc.invalidateQueries({ queryKey: ["users"] });
    },
    onError: (e, _action, had) => {
      toast.error(errorText(e, t));
      void qc.invalidateQueries({ queryKey: ["users"], predicate: (q) => q.queryKey[1] !== "link" });
      return putLink(qc, userId, undefined, had);
    },
  });
}

/**
 * The page password of a person (the board's .us-pw) in every state it has:
 *  - with a password: hidden dots, "Show", "Change" and "Remove" (each asks first, in the block);
 *  - just changed (or brought back): the new password shown and copyable, with "the old one no longer works";
 *  - removed: "not set, anyone with the link can open the page" and "Bring the password back";
 *  - the instance asks for none (the setting is off for every page): said so, with the way to the setting.
 * `open` is the person's own state (their password was removed); `password` is what the panel gives for their link ("" when the instance
 * asks for none or the password was removed); `ready` is false while it is being read or changed. `stacked` puts the buttons under the text (a
 * narrow card); `revealed` starts with the password shown.
 */
export function PagePasswordBlock({
  userId,
  open,
  password,
  ready = true,
  readonly,
  stacked,
  revealed,
  onDone,
  className,
}: {
  userId: string;
  open: boolean;
  password: string;
  ready?: boolean;
  readonly?: boolean;
  stacked?: boolean;
  /** The password starts shown (the send window: the point is to copy it); else it starts as dots. */
  revealed?: boolean;
  /** After a change that was made. */
  onDone?: () => void;
  className?: string;
}) {
  const t = useTx();
  const run = usePagePasswordAction(userId);
  const [shown, setShown] = useState(!!revealed);
  const [ask, setAsk] = useState<"change" | "remove" | null>(null);
  const [fresh, setFresh] = useState<"change" | "restore" | null>(null);
  const state = password ? "set" : open ? "removed" : "off"; // `open` may come later than the password: the row of the person is read on its own
  const busy = run.isPending;
  // removed by someone else: the row of the person is read all the time, the link is not
  const qc = useQueryClient();
  const stale = open && !!password;
  useEffect(() => {
    if (stale) void qc.invalidateQueries({ queryKey: linkKey(userId) });
  }, [stale, qc, userId]);

  async function act(a: PwAction) {
    setAsk(null);
    try {
      await run.mutateAsync(a);
      setFresh(a === "remove" ? null : a);
      setShown(a !== "remove");
      onDone?.();
    } catch {
      // the toast of the mutation says why; the block shows what is read after it
    }
  }

  const value =
    !ready ? (
      <span className="truncate text-xs leading-4 text-muted">…</span>
    ) : state === "set" ? (
      <code dir="ltr" className="text-start font-mono text-xs leading-4 font-medium break-all text-sec select-all">
        {shown ? password : "••••••••••••"}
      </code>
    ) : state === "removed" ? (
      <span className="text-xs leading-4 text-muted">{t("up.pwNone")}</span>
    ) : (
      <span className="text-xs leading-4 text-muted">
        {t("ppw.off")}{" "}
        <Link to="/subscriptions" search={{ tab: "page" }} className="text-fg underline decoration-line underline-offset-4 hover:decoration-current">
          {t("ppw.offLink")}
        </Link>
      </span>
    );

  return (
    <div className={cx("grid items-center gap-x-3 gap-y-2 rounded-field border border-line py-2 ps-2.5 pe-2", stacked ? "grid-cols-[28px_minmax(0,1fr)]" : "grid-cols-[28px_minmax(0,1fr)_auto] @max-[520px]/ust:grid-cols-[28px_minmax(0,1fr)]", className)} data-pw={ready ? state : "loading"}>
      <span aria-hidden className={cx("grid size-7 place-items-center rounded-ctl", ready && state === "set" ? "bg-tone-mint-bg text-accent-text" : "bg-step text-sec")}>
        <G d={P.lock} size={16} stroke={1.5} />
      </span>
      <div className="flex min-w-0 flex-col">
        <b className="text-[13px] font-medium">{t("users.pagePassword")}</b>
        {value}
        {ready && state === "set" && fresh && <small className="text-xs leading-4 text-accent-text">{t(fresh === "change" ? "ppw.fresh" : "ppw.freshRestore")}</small>}
      </div>
      {ready && !readonly && state !== "off" && (
        <div className={cx("flex flex-wrap items-center gap-1.5", stacked ? "col-span-full" : "@max-[520px]/ust:col-span-full")}>
          {state === "set" ? (
            <>
              <Button size="md" data-act="show" aria-pressed={shown} disabled={busy} onClick={() => setShown(!shown)}>
                {shown ? t("up.pwHide") : t("up.pwShow")}
              </Button>
              {shown && <CopyButton iconOnly value={password} size="md" label={t("users.copyPassword")} />}
              <Button size="md" data-act="change" disabled={busy} aria-expanded={ask === "change"} onClick={() => setAsk("change")}>
                {t("up.pwChange")}
              </Button>
              <Button size="md" data-act="remove" disabled={busy} aria-expanded={ask === "remove"} className="hover:border-danger! hover:text-danger-text!" onClick={() => setAsk("remove")}>
                {t("ppw.remove")}
              </Button>
            </>
          ) : (
            <Button size="md" data-act="restore" disabled={busy} onClick={() => void act("restore")}>
              {t("ppw.restore")}
            </Button>
          )}
        </div>
      )}
      {ask && <Ask what={ask} busy={busy} onNo={() => setAsk(null)} onYes={() => void act(ask)} />}
    </div>
  );
}

/** "Change the password?" / "Remove the password?" in the block itself, in red, with its own two buttons (like "Replace the link?" of the send window). */
function Ask({ what, busy, onNo, onYes }: { what: "change" | "remove"; busy: boolean; onNo: () => void; onYes: () => void }) {
  const t = useTx();
  const el = useRef<HTMLDivElement>(null);
  useEffect(() => {
    el.current?.scrollIntoView?.({ block: "nearest" });
  }, []);
  return (
    <div ref={el} role="alert" className="col-span-full flex flex-wrap items-center justify-end gap-x-3 gap-y-2 rounded-xl bg-danger-soft p-3">
      <div className="flex min-w-48 flex-1 basis-56 flex-col gap-0.5">
        <b className="text-[13px] font-medium">{t(what === "change" ? "ppw.askChangeT" : "ppw.askRemoveT")}</b>
        <span className="text-xs leading-[17px] text-sec">{t(what === "change" ? "ppw.askChangeBody" : "ppw.askRemoveBody")}</span>
      </div>
      <div className="flex items-center gap-2">
        <Button size="md" data-act="no" disabled={busy} onClick={onNo}>
          {t("users.cancel")}
        </Button>
        <Button size="md" variant="primary" data-act="yes" disabled={busy} className="bg-danger! hover:bg-danger!" onClick={onYes}>
          {t(what === "change" ? "up.pwChange" : "ppw.remove")}
        </Button>
      </div>
    </div>
  );
}

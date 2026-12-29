import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useEffect, useId, useRef, useState, type RefObject } from "react";
import { CopyButton } from "@/components/copy-button";
import { Button } from "@/components/ui/button";
import { IconButton } from "@/components/ui/icon-button";
import { Menu, MenuItem } from "@/components/ui/menu";
import { useToast } from "@/components/ui/toast";
import { PagePasswordAction } from "@/gen/mistgate/admin/v1/user_pb";
import { users } from "@/lib/api";
import { cx } from "@/lib/cx";
import { errorText } from "@/lib/errors";
import { hidden, reveal } from "@/lib/private";
import { useTx } from "./t";
import { hadPassword, linkChange, linkOf, linkScope, putLink, secretGc, type SubLink } from "./sub-link";
import { G, P } from "./user-bits";
import "./send.css";

const D = {
  refresh: "M19 12a7 7 0 1 1-2.05-4.95M19.3 4.75v3.8h-3.8",
  unlock: "M7 11V8a5 5 0 0 1 9.6-2M6 11h12v9H6z",
  show: "M2.5 12S6 5.5 12 5.5 21.5 12 21.5 12 18 18.5 12 18.5 2.5 12 2.5 12zM12 14.5a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5z",
  hide: "M4 4l16 16M9.9 5.8A9 9 0 0 1 12 5.5c6 0 9.5 6.5 9.5 6.5a16 16 0 0 1-2.6 3.3M6.2 7.7A15.5 15.5 0 0 0 2.5 12S6 18.5 12 18.5a9 9 0 0 0 4.2-1M10.2 10.3a2.5 2.5 0 0 0 3.5 3.5",
};

/** What can be done to the password of a person's page. */
export type PwAction = "change" | "remove" | "restore";
const wire = { change: PagePasswordAction.CHANGE, remove: PagePasswordAction.REMOVE, restore: PagePasswordAction.RESTORE } as const;

/**
 * Changes, removes or brings back the page password of one person. The password is computed from the link and a small number the panel
 * keeps, so the update carries none back: after it the new one is read (GetSubscriptionLink, never cached) and put on every screen that
 * shows it; when only that reading fails, the change is made and the old password is not shown any more. After a failed update both are read
 * again: its answer may have been lost after the change. Every list of people is refreshed. `onFail` says why it failed in place of the toast.
 */
export function usePagePasswordAction(userId: string, onFail?: (message: string) => void) {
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
      return { action, link: l ? linkOf(l) : undefined };
    },
    onSuccess: async (r) => {
      await putLink(qc, userId, r.link, { gone: r.action === "remove" });
      toast(t(r.action === "change" ? "ppw.doneChange" : r.action === "remove" ? "ppw.doneRemove" : "ppw.doneRestore"));
      void qc.invalidateQueries({ queryKey: ["users"] });
    },
    onError: (e, _action, had) => {
      (onFail ?? toast.error)(errorText(e, t));
      void qc.invalidateQueries({ queryKey: ["users"], predicate: (q) => q.queryKey[1] !== "link" });
      return putLink(qc, userId, undefined, { gone: had });
    },
  });
}

/**
 * The password block's state: what it asks, whether the password is shown, and what was just done to it. It is apart from the block because the
 * send window draws the question itself, in the place of its QR.
 */
export function usePagePassword(userId: string, { revealed = false, onStart, onDone, onFail }: { revealed?: boolean; onStart?: () => void; onDone?: () => void; onFail?: (message: string) => void } = {}) {
  const run = usePagePasswordAction(userId, onFail);
  const [shown, setShown] = useState(revealed);
  const [ask, setAsk] = useState<"change" | "remove" | null>(null);
  const [fresh, setFresh] = useState<"change" | "restore" | null>(null);
  const block = useRef<HTMLDivElement>(null);
  const menu = useRef<HTMLButtonElement>(null);
  async function act(a: PwAction) {
    block.current?.focus(); // the buttons go while it changes
    setAsk(null);
    onStart?.();
    try {
      await run.mutateAsync(a);
      setFresh(a === "remove" ? null : a);
      setShown(a !== "remove");
      onDone?.();
    } catch {
      // the mutation says why; the block shows what is read after it
    }
  }
  return { block, menu, busy: run.isPending, shown, setShown, ask, setAsk, fresh, setFresh, act };
}

/**
 * The page password of a person (the board's PnPw) in every state it has:
 *  - with a password: dots or the password, "Show" / "Hide", copy, and "Change" and "Remove" in the menu (each asks first);
 *  - just changed (or brought back): the new password shown and copyable, with "the old one no longer works";
 *  - removed: "not set, anyone with the link can open the page" and "Bring the password back";
 *  - the instance asks for none (the setting is off for every page): said so, with the way to the setting.
 * `open`: there is no password because it was removed from this person; `password` is what the panel gives for their link ("" when the instance
 * asks for none or the password was removed); `ready` is false while it is being read or changed.
 */
export function PagePasswordBlock({
  pw,
  open,
  password,
  ready = true,
  readonly,
  row,
  lite,
  className,
}: {
  pw: ReturnType<typeof usePagePassword>;
  open: boolean;
  password: string;
  ready?: boolean;
  readonly?: boolean;
  /** A row of the send window's card: no frame of its own, and the window draws the question. */
  row?: boolean;
  /** Only the password and its copy button. */
  lite?: boolean;
  className?: string;
}) {
  const t = useTx();
  const { block, menu, ask, fresh } = pw;
  // while personal data is hidden, the password opened here by its eye: it starts hidden everywhere, and is hidden again when
  // it changes and in the view that has no eye (`lite`)
  const [opened, setOpened] = useState("");
  if (opened && (lite || opened !== password)) setOpened("");
  const shown = hidden ? opened !== "" : pw.shown;
  const hint = useId();
  const state = password ? "set" : open ? "removed" : "off"; // `open` may come later than the password: the row of the person is read on its own
  const hinted = hidden && !shown;
  const does = t(shown ? "up.pwHide" : "up.pwShow");
  const eye = (
    <IconButton variant="field" aria-label={does} title={hinted ? undefined : does} aria-describedby={hinted ? hint : undefined} data-act="show" disabled={!!ask} onClick={() => (hidden ? setOpened(shown ? "" : password) : pw.setShown(!shown))}>
      <G d={shown ? D.hide : D.show} size={16} stroke={1.5} />
    </IconButton>
  );

  return (
    <div ref={block} tabIndex={-1} className={cx("snd-pw", !row && "box", className)} data-pw={ready ? state : "loading"}>
      <div className="snd-r">
        <div className="t">
          <span className="l">{t("users.pagePassword")}</span>
          {!ready ? (
            <span role="img" aria-busy="true" aria-label={t(pw.busy ? "ppw.busy" : "common.loading")} className="snd-sk" />
          ) : state === "removed" ? (
            <span className="n">{t("up.pwNone")}</span>
          ) : state === "off" ? (
            <span className="n">{t("ppw.off")}</span>
          ) : shown ? (
            <code dir="ltr" className="select-all">
              {reveal(password)}
            </code>
          ) : (
            <span role="img" aria-label={t("ppw.hidden")} className="snd-dots">
              {Array.from({ length: 10 }, (_, i) => (
                <i key={i} />
              ))}
            </span>
          )}
          {ready && state === "set" && fresh && !lite && (
            <span className="h" role="status">
              <G d={P.check} size={14} stroke={2} />
              {t(fresh === "change" ? "ppw.fresh" : "ppw.freshRestore")}
            </span>
          )}
        </div>
        {ready && state === "off" && (
          <Link to="/subscriptions" search={{ tab: "page" }} className="pe-2 text-[13px] text-fg underline decoration-line underline-offset-4 hover:decoration-current">
            {t("users.openSettings")}
          </Link>
        )}
        {ready && !readonly && state !== "off" && (
          <div className="a">
            {state === "removed" ? (
              <Button size="md" data-act="restore" onClick={() => void pw.act("restore")}>
                {t("ppw.restore")}
              </Button>
            ) : (
              <>
                {!lite && (
                  <>
                    <Menu
                      pop
                      className="w-[200px] min-w-0!"
                      aria-label={t("ppw.menu")}
                      trigger={
                        <IconButton ref={menu} variant="field" aria-label={t("ppw.menu")} data-act="menu" disabled={!!ask}>
                          <G d={P.dots} size={16} stroke={3.5} />
                        </IconButton>
                      }
                    >
                      <MenuItem data-act="change" onClick={() => pw.setAsk("change")}>
                        <G d={D.refresh} size={16} stroke={1.5} />
                        {t("ppw.menuChange")}
                      </MenuItem>
                      <MenuItem danger className="mt-0! text-danger-text! [&>svg]:text-danger-text!" data-act="remove" onClick={() => pw.setAsk("remove")}>
                        <G d={D.unlock} size={16} stroke={1.5} />
                        {t("ppw.menuRemove")}
                      </MenuItem>
                    </Menu>
                    {hidden ? (
                      <span className="hid-tp">
                        {eye}
                        {!shown && (
                          <span role="tooltip" id={hint}>
                            {t("hide.on")}
                          </span>
                        )}
                      </span>
                    ) : (
                      eye
                    )}
                  </>
                )}
                {(shown || lite || hidden) && <CopyButton iconOnly size="md" label={t("users.copyPassword")} value={password} disabled={!!ask} />}
              </>
            )}
          </div>
        )}
      </div>
      {ask && !row && <PwQuestion pw={pw} ask={ask} />}
    </div>
  );
}

/** "Change the password?" / "Remove the password?"; `stage`: see Question. */
export function PwQuestion({ pw, ask, stage }: { pw: ReturnType<typeof usePagePassword>; ask: "change" | "remove"; stage?: boolean }) {
  const t = useTx();
  const change = ask === "change";
  return (
    <Question
      stage={stage}
      title={t(change ? "ppw.askChangeT" : "ppw.askRemoveT")}
      body={t(change ? "ppw.askChangeBody" : "ppw.askRemoveBody")}
      yes={t(change ? "up.pwChange" : "ppw.remove")}
      danger={!change}
      opener={pw.menu}
      onNo={() => pw.setAsk(null)}
      onYes={() => void pw.act(ask)}
    />
  );
}

/**
 * A question with its two buttons: a strip under the row that asked, or (`stage`) in the place of the send window's QR. It takes the focus, to
 * "Cancel", and gives it back to what opened it; Esc is "Cancel" and leaves the window open.
 */
export function Question({ title, body, yes, danger, stage, opener, onNo, onYes }: { title: string; body: string; yes: string; danger?: boolean; stage?: boolean; opener: RefObject<HTMLElement | null>; onNo: () => void; onYes: () => void }) {
  const t = useTx();
  const id = useId();
  const el = useRef<HTMLDivElement>(null);
  const no = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    const back = opener.current;
    no.current?.focus({ preventScroll: true });
    el.current?.scrollIntoView?.({ block: "nearest" });
    return () => back?.focus();
  }, [opener]);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || !(stage || el.current?.contains(document.activeElement))) return;
      e.stopPropagation(); // or the window would close too
      onNo();
    };
    document.addEventListener("keydown", onKey, true);
    return () => document.removeEventListener("keydown", onKey, true);
  }, [stage, onNo]);
  const size = stage ? "lg" : "md";
  return (
    <div ref={el} role="alertdialog" aria-labelledby={`${id}t`} aria-describedby={`${id}b`} className={stage ? "snd-k" : "snd-q"}>
      <b id={`${id}t`}>{title}</b>
      <p id={`${id}b`}>{body}</p>
      <div>
        <Button ref={no} size={size} data-act="no" onClick={onNo}>
          {t("users.cancel")}
        </Button>
        <Button size={size} variant="primary" data-act="yes" className={danger ? "tone-bad bg-(--c)! text-(--c-ink)! hover:bg-(--c)!" : undefined} onClick={onYes}>
          {yes}
        </Button>
      </div>
    </div>
  );
}

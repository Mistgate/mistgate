import { Dialog } from "@base-ui/react/dialog";
import { ConnectError } from "@connectrpc/connect";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { UserStatus } from "@/gen/mistgate/admin/v1/user_pb";
import { Avatar, avatarIndex } from "@/components/ui/bits";
import { Logo } from "@/components/brand";
import { CopyButton } from "@/components/copy-button";
import { Flourish, Glints } from "@/components/fx/flourish";
import { QrCode } from "@/components/qr-code";
import { Button, buttonClass } from "@/components/ui/button";
import { IconButton } from "@/components/ui/icon-button";
import { Modal } from "@/components/ui/modal";
import { Notice } from "@/components/ui/notice";
import { useToast } from "@/components/ui/toast";
import { users } from "@/lib/api";
import { cx } from "@/lib/cx";
import { prefersReducedMotion } from "@/lib/effects";
import { errorCode, errorText, noAnswer } from "@/lib/errors";
import { settingsQuery, useLinkAppNames } from "@/screens/subscriptions/queries";
import type { UserN } from "./model";
import { PagePasswordBlock, PwQuestion, Question, usePagePassword } from "./page-password";
import { mapDots } from "./send-map";
import { linkChange, linkScope, putLink, secretGc, usePersonLink, type SubLink } from "./sub-link";
import { G, P } from "./user-bits";
import { plainText } from "@/i18n";
import { useTx } from "./t";

export function SubscriptionAddressNotice() {
  const t = useTx();
  return (
    <Notice tone="warn">
      {t("set.domains.subHost.linkMissing")}{" "}
      <Link to="/settings/$section" params={{ section: "domains" }} className="font-bold whitespace-nowrap text-accent-text hover:underline">
        {t("set.domains.subHost.linkMissingGo", { settings: t("nav.settings"), tab: t("settings.domains") })}
      </Link>
    </Notice>
  );
}

/**
 * Whom the window is for: the apps switched on, and (when known) what the person's page offers now (`access`) and the
 * group, so an empty page is said before the link goes out.
 */
export type LinkTarget = {
  id: string;
  name: string;
  happ: boolean;
  amnezia: boolean;
  /** Active and the page offers nothing: the red line. Absent = unknown, nothing is said. */
  access?: { happ: boolean; amnezia: boolean };
  active?: boolean;
  /** The person's page password was removed: their page opens on the link alone. Absent = it was not. */
  pageOpen?: boolean;
  group?: { id: string; name: string; givesNothing: boolean };
};

export const linkTargetOf = (u: UserN, group?: { happNodes: number; amneziaNodes: number }): LinkTarget & { access: { happ: boolean; amnezia: boolean } } => ({
  id: u.id,
  name: u.name,
  happ: !!u.apps?.happ,
  amnezia: !!u.apps?.amnezia,
  access: { happ: u.accessHapp, amnezia: u.accessAmnezia },
  active: u.status === UserStatus.ACTIVE,
  pageOpen: u.pageOpen,
  group: { id: u.groupId, name: u.groupName, givesNothing: !group || (group.happNodes === 0 && group.amneziaNodes === 0) },
});

// The glyphs of the board's send window that the panel's sets do not draw the same way.
const D = {
  link: "M10 14a4 4 0 0 0 5.7 0l3-3a4 4 0 0 0-5.7-5.7l-1 1M14 10a4 4 0 0 0-5.7 0l-3 3a4 4 0 0 0 5.7 5.7l1-1",
  bad: "M12 8v5M12 16.5v.01M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18z",
  share: "M12 15V4M8 8l4-4 4 4M5 13v6h14v-6",
  external: "M8 16L16 8M9 8h7v7",
  refresh: "M19 12a7 7 0 1 1-2.05-4.95M19.3 4.75v3.8h-3.8",
  chevron: "M9 6l6 6-6 6",
};
const glyph = (d: string, size = 16) => <G d={d} size={size} stroke={1.5} />;

/**
 * "QR and send" from the list and from the person's card: the send window opened at "Link and QR", with no way back. The link and the password
 * are read when it opens (`initialUrl` and `initialPassword` only start that reading, for the dev kit).
 */
export function LinkModal({ target, initialUrl, initialPassword, onClose }: { target: LinkTarget | null; initialUrl?: string; initialPassword?: string; onClose: () => void }) {
  // the window is built anew for every opening (its state, the new link and "Copied", starts fresh); the last target is kept so the
  // title does not go blank during the closing animation, then the window is gone, and the link with it
  const [last, setLast] = useState(target);
  const [opening, setOpening] = useState(0);
  if (target && (target.id !== last?.id || !last)) setLast(target);
  const [was, setWas] = useState(target !== null);
  if (was !== (target !== null)) {
    setWas(target !== null);
    if (target) setOpening(opening + 1);
  }
  const shown = target ?? last;
  if (!shown) return null;
  return <LinkWindow key={`${opening}-${shown.id}`} open={target !== null} target={shown} initialUrl={initialUrl} initialPassword={initialPassword} onClose={onClose} onClosed={() => setLast(null)} />;
}

function LinkWindow({ open, target, initialUrl, initialPassword, onClose, onClosed }: { open: boolean; target: LinkTarget; initialUrl?: string; initialPassword?: string; onClose: () => void; onClosed: () => void }) {
  return (
    <Modal bare open={open} onOpenChange={(o) => !o && onClose()} onClosed={onClosed} className={sendSize} shot="link-modal">
      <SendWindow open={open} target={target} known={initialUrl ? { url: initialUrl, password: initialPassword ?? "" } : undefined} />
    </Modal>
  );
}

/** The width of the window in both views, and as tall as the screen lets it: the QR, the card and the footer fit without scrolling. */
export const sendSize = "md:max-w-[480px]! md:max-h-full!";

/**
 * The send window (the board's PnSend), drawn inside a bare Modal. Its job is "send the friend what they need": the main button copies a
 * ready-to-paste message (the link, and the page password when the person has one), in both views:
 *  - "Done", right after a person was made (`created`: the facts of the person and the two buttons of the foot). "QR code" turns the window
 *    into the other view, with the way back;
 *  - "Link and QR": the QR for a phone in the room, the password block, Share where the browser has it, and "New link", apart from the sending.
 * The questions (a new link, a new password, no password), the wait and what went wrong stand in the place of the QR: the window keeps its size.
 * `known` is what the panel has just answered for the link: it only starts the query.
 */
export function SendWindow({ open, target, known, created }: { open: boolean; target: LinkTarget; known?: SubLink; created?: { facts: string[]; onAgain: () => void } }) {
  const t = useTx();
  const toast = useToast();
  const qc = useQueryClient();
  const apps = useLinkAppNames();
  const [done, setDone] = useState(!!created);
  const [turned, setTurned] = useState(false);
  const [askLink, setAskLink] = useState(false);
  const [replaced, setReplaced] = useState(false);
  const [copies, setCopies] = useState(0);
  // what failed is said in the window (the toast is behind its scrim), or by the toast when the window was closed meanwhile
  const [trouble, setTrouble] = useState<{ text: string; n: number } | null>(null);
  const troubleBox = useRef<HTMLDivElement>(null);
  const onScreen = useRef(false);
  useEffect(() => {
    onScreen.current = open;
    return () => void (onScreen.current = false);
  }, [open]);
  useEffect(() => {
    if (!trouble) return;
    troubleBox.current?.scrollIntoView?.({ block: "nearest" });
    const id = window.setTimeout(() => setTrouble(null), 8000); // as long as an error toast
    return () => window.clearTimeout(id);
  }, [trouble]);
  const say = (text: string) => (onScreen.current ? setTrouble((was) => ({ text, n: (was?.n ?? 0) + 1 })) : toast.error(text));
  const pw = usePagePassword(target.id, {
    revealed: true,
    onStart: () => setTrouble(null),
    onDone: () => setReplaced(false),
    onFail: say,
  });

  const { url, password, hasPassword, removed, ready, replacing, unsure, error, retry } = usePersonLink(target.id, { pageOpen: target.pageOpen, known });
  const rotate = useMutation({
    mutationKey: linkChange(target.id, "link"),
    scope: linkScope(target.id),
    gcTime: secretGc,
    mutationFn: async () => {
      const r = await users.getSubscriptionLink({ userId: target.id, rotate: true });
      return { url: r.url, password: r.pagePassword };
    },
    onSuccess: async (r) => {
      await putLink(qc, target.id, r); // the new link has its own password (and the person's removed state stays as it was)
      setReplaced(true);
    },
    onError: (e) => {
      // a closed window reads nothing, so it does not say that it checks
      say(noAnswer(e) ? t(onScreen.current ? "users.swNoAnswer" : "users.linkMaybe") : errorText(e, t));
      return putLink(qc, target.id, undefined, { replacing: true });
    },
  });
  function noAsk() {
    setAskLink(false);
    pw.setAsk(null);
  }
  function replace() {
    newLink.current?.focus();
    setAskLink(false);
    setReplaced(false);
    setTrouble(null);
    pw.setFresh(null); // the password changes with the link
    rotate.mutate();
  }

  // the person's circle moves to its place in the other view, and the focus to the button that leads back
  const circle = useRef<HTMLSpanElement>(null);
  const from = useRef<DOMRect>(null);
  const title = useRef<HTMLHeadingElement>(null);
  const other = useRef<HTMLButtonElement>(null);
  const newLink = useRef<HTMLButtonElement>(null);
  function turn() {
    from.current = circle.current!.getBoundingClientRect();
    noAsk();
    setReplaced(false);
    setTurned(true);
    setDone(!done);
  }
  useLayoutEffect(() => {
    const a = from.current;
    const el = circle.current;
    if (!a || !el) return;
    from.current = null;
    other.current?.focus({ preventScroll: true });
    if (prefersReducedMotion() || !el.animate) return;
    const b = el.getBoundingClientRect();
    const move = `translate(${a.left + a.width / 2 - b.left - b.width / 2}px, ${a.top + a.height / 2 - b.top - b.height / 2}px) scale(${a.width / b.width})`;
    el.animate([{ transform: move }, { transform: "none" }], { duration: 420, easing: "cubic-bezier(0.22, 1, 0.36, 1)" });
  }, [done]);
  // what had the focus is gone (the form after "Create", "Try again", the foot of a window that has failed): it stays in the window
  useEffect(() => {
    if (open && document.activeElement === document.body) title.current?.focus({ preventScroll: true });
  });

  const nothing = givesNothing(target);
  const asking = askLink || !!pw.ask;
  if (error && asking) noAsk(); // there is no link to ask about
  const na = !!error && errorCode(ConnectError.from(error).rawMessage) === "sub_address_missing";
  const why = !error ? "" : unsure ? t("users.linkMaybe") : na ? t("users.linkNa") : noAnswer(error) ? t("users.linkErrNet") : errorText(error, t);
  const bad = !done && !!error;
  const keysOnly = target.amnezia && !target.happ;
  // what the friend gets: both lines when there is a page password, else the bare link (the setting is off, or the person's was removed)
  const message = !ready || asking ? "" : password ? t("users.shareText", { url, password }) : url;
  const latest = useRef(message);
  useEffect(() => {
    latest.current = open ? message : "";
    return () => void (latest.current = ""); // a closed window does not hear of a change
  });
  const canShare = !done && typeof navigator !== "undefined" && typeof navigator.share === "function";
  async function share() {
    try {
      await navigator.share({ text: plainText(message) });
    } catch (e) {
      // closing the share sheet is not an error; anything else falls back to the clipboard
      if (e instanceof DOMException && e.name === "AbortError") return;
      try {
        if (!latest.current) throw e; // the link is being changed, or the window is closed
        await navigator.clipboard.writeText(plainText(latest.current)); // it may have changed while the sheet was open
        toast(t("users.copied"));
      } catch {
        toast(t("common.copyFailed"));
      }
    }
  }

  const name = (
    <Dialog.Title ref={title} tabIndex={-1}>
      {target.name}
    </Dialog.Title>
  );
  const avatar = (size: number, fontSize: number) => (
    <span ref={circle} className="block">
      <Avatar name={target.name} index={avatarIndex(target.name)} size={size} fontSize={fontSize} />
    </span>
  );
  return (
    <div className="snd">
      {done && !turned && <Flourish x="50%" y={92} />}
      {replaced && <Flourish key={url} x="50%" y={196} />}
      <header className={cx("snd-h", done && "over")}>
        {!done && created && (
          <IconButton ref={other} aria-label={t("auth.back")} className="bk" onClick={turn}>
            {glyph(P.back)}
          </IconButton>
        )}
        {!done && (
          <>
            {avatar(40, 16)}
            <div className="t">
              {name}
              <Dialog.Description>{target.happ && target.amnezia ? t("users.qrSubBoth", { apps }) : target.happ ? t("users.qrSubHapp", { apps }) : t("users.qrSubAwg")}</Dialog.Description>
            </div>
          </>
        )}
        <Dialog.Close render={<IconButton aria-label={t("common.close")} />}>{glyph(P.x)}</Dialog.Close>
      </header>

      <div className="snd-b">
        {done ? (
          <div className="snd-hero">
            <DotMap />
            <div className="snd-av">
              {avatar(72, 28)}
              <i aria-hidden>
                <G d={P.check} size={14} stroke={2.5} />
              </i>
            </div>
            {name}
            <Dialog.Description>{t("users.added")}</Dialog.Description>
            <ul>
              {created?.facts.map((f) => (
                <li key={f}>
                  <span title={f}>{f}</span>
                </li>
              ))}
            </ul>
          </div>
        ) : (
          <div className="snd-s" data-stage={bad ? "bad" : asking ? "ask" : url ? "qr" : "busy"}>
            <DotMap />
            {bad ? (
              <div role="alert" className="snd-k">
                <i aria-hidden className={na ? "warn" : undefined}>
                  {glyph(na ? D.link : D.bad, 22)}
                </i>
                <b>{t(na ? "users.linkNaT" : "users.linkErrT")}</b>
                <p>{why}</p>
                {na ? (
                  <Link to="/settings/$section" params={{ section: "domains" }} className={buttonClass("primary", "lg")}>
                    {t("users.openSettings")}
                  </Link>
                ) : (
                  <Button size="lg" variant="primary" onClick={retry}>
                    {t("common.retry")}
                  </Button>
                )}
              </div>
            ) : askLink ? (
              <Question stage title={t("users.swT")} body={t(hasPassword ? "users.swBodyPw" : "users.swBody")} yes={t("users.swYes")} danger opener={newLink} onNo={noAsk} onYes={replace} />
            ) : pw.ask ? (
              <PwQuestion stage pw={pw} ask={pw.ask} />
            ) : url ? (
              <div className="qr">
                <QrCode value={url} label={t("users.qrLabel")} size={224} />
              </div>
            ) : (
              <div role="status" aria-label={replacing ? undefined : t("common.loading")} className="snd-g">
                <span>
                  <Logo size={48} />
                </span>
                {replacing && <b>{t("users.swRun")}</b>}
              </div>
            )}
          </div>
        )}
        {!done && !bad && keysOnly && (
          <div className="snd-cap">
            <span>{t("users.qrHintAwg")}</span>
            <SelfService target={target} />
          </div>
        )}
        {!bad && (
          <>
            {nothing && <Nothing name={target.name} group={target.group!} />}
            <div className="snd-p" inert={asking}>
              {copies > 0 && <Glints key={copies} />}
              <div className="snd-r">
                <div className="t">
                  <span className="l">{t("users.linkQr")}</span>
                  {url ? <MiddleText text={url} /> : error ? <span className="n e">{t("users.linkUnread")}</span> : <span role="img" aria-busy="true" aria-label={t(replacing ? "users.swRun" : "common.loading")} className="snd-sk w" />}
                </div>
                <div className="a">
                  {url && <CopyButton iconOnly size="md" label={t("users.copyUrl")} value={url} />}
                  {error && (
                    <Button size="md" onClick={retry}>
                      {t("common.retry")}
                    </Button>
                  )}
                </div>
              </div>
              {(!done || hasPassword) && <PagePasswordBlock row lite={done} pw={pw} open={target.pageOpen || removed} password={password} ready={ready} />}
              <div className="snd-a">
                {/* another message is not "Copied" yet */}
                <CopyButton key={message} variant={nothing || !message ? "secondary" : "primary"} size="lg" label={t("users.copyShare")} value={message} disabled={!message} onCopied={() => setCopies((n) => n + 1)} />
                {done && (
                  <Button ref={other} size="lg" className="qr" data-act="qr" disabled={!url} onClick={turn}>
                    {glyph(P.qr)}
                    {t("users.qrCode")}
                  </Button>
                )}
                {canShare && (
                  // on a phone the word steps aside, so the long main button keeps its room
                  <Button size="lg" className="sh" disabled={!message} aria-label={t("users.share")} title={t("users.share")} onClick={() => void share()}>
                    {glyph(D.share)}
                    <span>{t("users.share")}</span>
                  </Button>
                )}
              </div>
            </div>
          </>
        )}
        <div className="snd-tw">
          {trouble && (
            <div key={trouble.n} ref={troubleBox} role="alert" className="snd-t">
              <i aria-hidden>{glyph(D.bad)}</i>
              <span>{trouble.text}</span>
              <IconButton variant="flat" aria-label={t("common.close")} onClick={() => setTrouble(null)}>
                {glyph(P.x, 14)}
              </IconButton>
            </div>
          )}
        </div>
        {!bad && (
          <p role="status" className={cx("snd-n", replaced && "ok")}>
            {replaced && <G d={P.check} size={16} stroke={2} />}
            <span>{done ? why || t("users.doneNote") : t(replaced ? "users.sendDone" : hasPassword ? "users.sendNotePw" : "users.sendNote")}</span>
          </p>
        )}
        {!done && !bad && (
          <details className="snd-how">
            <summary>
              {t("users.howT")}
              {glyph(D.chevron, 14)}
            </summary>
            <ol>
              <li>{t("users.how1")}</li>
              <li>{t("users.how2")}</li>
              {target.amnezia && <li>{t("users.how3")}</li>}
            </ol>
          </details>
        )}
      </div>

      {created && done && (
        <footer className="snd-f">
          <Button size="lg" variant="ghost" className="add" onClick={created.onAgain}>
            {glyph(P.plus)}
            {t("ul.new.again")}
          </Button>
          <Dialog.Close render={<Button size="lg" className="end" />}>{t("ul.done")}</Dialog.Close>
        </footer>
      )}
      {!done && !bad && (
        <footer className="snd-f qr">
          {url && (
            <a href={url} target="_blank" rel="noopener noreferrer">
              {glyph(D.external)}
              {t("users.openPage")}
            </a>
          )}
          <Button ref={newLink} size="lg" className="end" data-act="new-link" disabled={!ready || asking} focusableWhenDisabled onClick={() => setAskLink(true)}>
            {glyph(D.refresh)}
            {t("users.rotate")}
          </Button>
        </footer>
      )}
    </div>
  );
}

/** An active person whose page gives nothing yet: said before the link goes out, or the friend would open an empty page and the owner would hear it from them. */
const givesNothing = ({ access: a, active, group }: LinkTarget) => !!a && !a.happ && !a.amnezia && active !== false && !!group;

/** That warning, with the way to the group. */
function Nothing({ name, group: g }: { name: string; group: NonNullable<LinkTarget["group"]> }) {
  const t = useTx();
  return (
    <div role="alert" className="snd-w">
      <i aria-hidden />
      <div>
        <span>{t(g.givesNothing ? "users.linkNothing" : "users.linkNothingApps", { name, group: g.name })}</span>
        <Link to="/users/groups/$id" params={{ id: g.id }} className={buttonClass("secondary", "md")}>
          {t("users.groupOpen", { name: g.name })}
        </Link>
      </div>
    </div>
  );
}

/**
 * A person of AmneziaVPN keys only: whether the page lets them make the key themselves (the subscription settings say),
 * and when it does not, the way to make one in the card.
 */
function SelfService({ target }: { target: LinkTarget }) {
  const t = useTx();
  const s = useQuery({ ...settingsQuery, retry: false });
  if (!s.data) return null;
  const on = s.data.settings.userPage?.allowDeviceSelfService ?? true; // absent = on (settings older than the switch)
  return (
    <>
      <span>{t(on ? "users.selfOn" : "users.selfOff")}</span>
      {!on && (
        <Link to="/users/$id" params={{ id: target.id }} search={{ add: "device" }} className={cx(buttonClass("secondary", "sm"), "mt-2")}>
          {t("awg.dev.add")}
        </Link>
      )}
    </>
  );
}

/** A long link cut in the middle: the start (the host) shrinks with an ellipsis, the last characters (the token) stay. */
function MiddleText({ text, keep = 10 }: { text: string; keep?: number }) {
  const cut = text.length > keep * 2 ? text.length - keep : text.length;
  return (
    <code title={text} dir="ltr" className="snd-lk select-all">
      <span>{text.slice(0, cut)}</span>
      <span>{text.slice(cut)}</span>
    </code>
  );
}

const DotMap = () => (
  <svg aria-hidden viewBox="0 0 480 272" className="snd-m">
    {mapDots.map((d) => (
      <path key={d.length} d={d} />
    ))}
  </svg>
);

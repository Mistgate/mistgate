import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useId, useImperativeHandle, useRef, useState, type Ref } from "react";
import { flushSync } from "react-dom";
import { Button } from "@/components/ui/button";
import { useToast } from "@/components/ui/toast";
import { dns } from "@/lib/api";
import { cx } from "@/lib/cx";
import { errorText } from "@/lib/errors";
import { plain } from "@/lib/plain";
import { useLeaveGuard } from "@/screens/subscriptions/guard";
import { Svg } from "@/screens/subscriptions/parts";
import { useTx } from "@/screens/users/t";
import { rulesDemo } from "./demo";
import { bkPath } from "./parts";
import { fieldChanged, isStaleRules, linesOf, namesOf, rangeOf, rebase, refusedField, resolverRulesQuery, rulesFrom, sides, textOf, type Rules, type Side } from "./rules-model";
import { reveal } from "@/lib/private";

type Edit = Record<Side, string> & { from: Rules };

/** Writes a name into a field of the form, as if it was typed there: nothing is saved. The domain check does that. */
export type RulesHandle = { put: (side: Side, name: string) => void };

/** 1000 names of the longest kind (253 letters) and their line ends. A longer text is refused here, also when it is long only by repeats. */
const maxText = 1000 * 255;

/**
 * The owner's own rules: two fields, a name per line. Until something is typed they show what the panel holds. From the first key the text
 * is the person's own and remembers the rules it started from (`from`), so a poll, a focus or somebody else's save never touches it. When
 * the panel's rules have moved on meanwhile, the card says so and puts the person's edits on the new ones at a click; saving over them is
 * refused by the panel anyway.
 */
export function RulesCard({ rules, owner, ref }: { rules: Rules; owner: boolean; ref?: Ref<RulesHandle> }) {
  const t = useTx();
  const toast = useToast();
  const qc = useQueryClient();
  const id = useId();
  const [edit, setEdit] = useState<Edit | null>(() => (rulesDemo.draft ? { block: textOf(rules, "block"), allow: textOf(rules, "allow"), ...rulesDemo.draft, from: rulesDemo.from ?? rules } : null));
  const [bad, setBad] = useState<{ side: Side; text: string } | null>(null);
  const [refused, setRefused] = useState(false);
  const [fail, setFail] = useState("");
  const [note, setNote] = useState("");
  const boxes = { block: useRef<HTMLTextAreaElement>(null), allow: useRef<HTMLTextAreaElement>(null) };
  const saveButton = useRef<HTMLButtonElement>(null);

  const text = (side: Side) => (edit ? edit[side] : textOf(rules, side));
  const dirty = edit !== null && sides.some((s) => fieldChanged(edit[s], edit.from, s));
  useLeaveGuard(dirty && owner);

  const clear = () => {
    setBad(null);
    setRefused(false);
    setFail("");
    setNote("");
  };
  const type = (side: Side, value: string) => {
    setEdit((e) => ({ ...(e ?? { block: textOf(rules, "block"), allow: textOf(rules, "allow"), from: rules }), [side]: value }));
    if (bad?.side === side) setBad(null);
    setFail("");
    setNote("");
  };

  const save = useMutation({
    mutationFn: async (e: Edit) => plain(await dns.setResolverRules({ rules: { block: namesOf(e.block, e.from), allow: namesOf(e.allow, e.from) }, version: e.from.version })),
    onSuccess: async (r) => {
      // a read that left before the save would bring the old rules back
      await qc.cancelQueries({ queryKey: resolverRulesQuery.queryKey });
      qc.setQueryData(resolverRulesQuery.queryKey, rulesFrom(r, true));
      await new Promise((done) => setTimeout(done)); // the query tells the screen a tick later: the old names must not flash in between
      setEdit(null);
      clear();
      toast(t("subs.saved"));
    },
    onError: (e, sent) => {
      const at = refusedField(e);
      if (at) {
        setBad({ side: at.side, text: errorText(e, t) });
        const box = boxes[at.side].current;
        const range = rangeOf(sent[at.side], at.line);
        if (range) box?.setSelectionRange(...range); // before the focus: the browser scrolls a long field to the caret then
        box?.focus();
      } else if (isStaleRules(e)) {
        setRefused(true);
        void qc.invalidateQueries({ queryKey: resolverRulesQuery.queryKey }); // Discard must show the new rules, not the ones that were refused
      }
      else setFail(errorText(e, t));
    },
  });
  const reload = useMutation({
    mutationFn: () => qc.fetchQuery({ ...resolverRulesQuery, staleTime: 0 }),
    onSuccess: (fresh) => {
      setEdit((e) => e && { block: rebase(e.block, e.from, fresh, "block"), allow: rebase(e.allow, e.from, fresh, "allow"), from: fresh });
      clear();
      setNote(t("dn.bk.reloaded"));
      saveButton.current?.focus();
    },
    onError: (e) => setFail(errorText(e, t)),
  });
  const send = () => {
    if (!edit) return;
    // a whole hosts file: the panel would refuse the request for its size, in words about something else
    const huge = sides.find((s) => reveal(edit[s]).length > maxText);
    if (huge) setBad({ side: huge, text: t("err.resolver_rules_too_many") });
    else save.mutate(edit);
  };
  const busy = save.isPending || !!rulesDemo.busy;
  // edits are being moved to the new rules: nothing typed or discarded now may meet that answer
  const locked = busy || reload.isPending;
  const stale = dirty && !busy && (refused || edit.from.version !== rules.version);
  useImperativeHandle(ref, () => ({
    put: (side, shown) => {
      const name = reveal(shown);
      const box = boxes[side].current;
      if (!owner || !box) return;
      const lines = linesOf(text(side));
      if (!locked && !lines.includes(name)) flushSync(() => type(side, [...lines, name].join("\n"))); // the caret goes to it below
      const range = rangeOf(box.value, name);
      if (range) box.setSelectionRange(...range); // before the focus, as after a refusal
      box.focus();
    },
  }));

  return (
    <section className="card bk-rl" aria-labelledby={`${id}-t`} aria-busy={busy || undefined}>
      <div className="bk-h">
        <div>
          <h3 id={`${id}-t`}>{t("dn.bk.rules")}</h3>
          <span>{t("dn.bk.rulesSub")}</span>
        </div>
      </div>
      <div className="bk-rg">
        {sides.map((side) => {
          const wrong = bad?.side === side ? bad.text : "";
          return (
            <div key={side} className={cx("bk-f", wrong && "bad")}>
              <label htmlFor={`${id}-${side}`}>{t(`dn.bk.${side}`)}</label>
              <textarea
                id={`${id}-${side}`}
                ref={boxes[side]}
                className="an-i mono"
                dir="ltr"
                spellCheck={false}
                autoCapitalize="off"
                autoCorrect="off"
                value={text(side)}
                // what is sent is what is seen: nothing typed during a save can be lost with its answer
                readOnly={!owner || locked}
                onChange={(e) => type(side, e.target.value)}
                // nothing really changed (a line added and taken out): the field follows the panel again, but not under the caret
                onBlur={() => {
                  if (dirty || locked) return;
                  setEdit(null);
                  clear();
                }}
                aria-invalid={wrong ? true : undefined}
                aria-describedby={cx(wrong && `${id}-${side}-e`, `${id}-${side}-h`)}
              />
              {wrong && (
                <small id={`${id}-${side}-e`} className="bad" role="alert">
                  {wrong}
                </small>
              )}
              <small id={`${id}-${side}-h`}>{t(`dn.bk.${side}Hint`)}</small>
            </div>
          );
        })}
      </div>
      <p className="bk-n warn">
        <Svg d={bkPath.warn} />
        <span>{t("dn.bk.cname")}</span>
      </p>
      <p className="bk-n">
        <Svg d={bkPath.shield} />
        <span>{t("dn.bk.safe")}</span>
      </p>
      {!owner ? (
        <p className="bk-ro">{t("subs.dnsOpt.ownerOnly")}</p>
      ) : (
        <>
          {stale && (
            <div className="bk-st" role="alert">
              <span>{t("dn.bk.stale")}</span>
              <Button className="sb-btn" disabled={reload.isPending} focusableWhenDisabled onClick={() => reload.mutate()}>
                {t("dn.bk.reload")}
              </Button>
            </div>
          )}
          <div className="bk-sv">
            <span role="status">{note}</span>
            {fail && (
              <span className="bad" role="alert">
                {fail}
              </span>
            )}
            <Button
              className="sb-btn"
              disabled={!dirty || locked}
              onClick={() => {
                setEdit(null);
                clear();
              }}
            >
              {t("subs.discard")}
            </Button>
            <Button ref={saveButton} variant="primary" className="sb-btn" disabled={!dirty || busy || stale} focusableWhenDisabled onClick={send}>
              {t("subs.save")}
            </Button>
          </div>
        </>
      )}
    </section>
  );
}

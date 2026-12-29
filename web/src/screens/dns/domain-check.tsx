import { Code, ConnectError } from "@connectrpc/connect";
import { useMutation } from "@tanstack/react-query";
import { useId, useState } from "react";
import { Button } from "@/components/ui/button";
import { QueryError } from "@/components/ui/query-error";
import { AdblockVerdict } from "@/gen/mistgate/admin/v1/dns_pb";
import type { MessageKey } from "@/i18n/en";
import { listName, type DomainCheckResult } from "@/lib/adblock";
import { dns } from "@/lib/api";
import { errorText } from "@/lib/errors";
import { plain } from "@/lib/plain";
import { unicodeSuffix } from "@/screens/subscriptions/model";
import { Glyph } from "@/screens/subscriptions/parts";
import { useTx } from "@/screens/users/t";
import { rulesDemo } from "./demo";
import type { Side } from "./rules-model";
import "./adblock.css";
import { reveal } from "@/lib/private";

// other: the field of the owner's rules that turns the answer round. "Never block" is above everything, and a protected name is never blocked.
// cname: a node still looks where the name leads; it does not for a name that an exception covers
const verdicts: Partial<Record<AdblockVerdict, { blocked: boolean; why: MessageKey; other?: Side; cname?: true }>> = {
  [AdblockVerdict.NOT_BLOCKED]: { blocked: false, why: "dn.ck.none", other: "block", cname: true },
  [AdblockVerdict.BLOCKED_BY_LIST]: { blocked: true, why: "dn.ck.byList", other: "allow" },
  [AdblockVerdict.BLOCKED_BY_OWN_RULE]: { blocked: true, why: "dn.ck.byRule", other: "allow" },
  [AdblockVerdict.ALLOWED_BY_LIST]: { blocked: false, why: "dn.ck.listLets", other: "block" },
  [AdblockVerdict.ALLOWED_BY_OWN_RULE]: { blocked: false, why: "dn.ck.ruleLets" },
  [AdblockVerdict.PROTECTED]: { blocked: false, why: "dn.ck.safe", cname: true },
};

/**
 * What the block list does with a name, and which rule decides (CheckAdblockDomain, for every admin). The name goes to the panel only: not
 * into the address of the page, nor into the query cache. `ready`: the panel holds a copy of a list, without one there is nothing to look in.
 * `onRule`: writes the name into a field of the owner's rules, for the owner. `version`: of those rules; an answer goes once they are changed, as after "Never block" is saved for the name.
 */
export function DomainCheck({ ready, version, onRule }: { ready: boolean; version: string; onRule?: (side: Side, name: string) => void }) {
  const t = useTx();
  const id = useId();
  const [name, setName] = useState(() => rulesDemo.check?.name ?? "");
  const [last, setLast] = useState<{ version: string; result: DomainCheckResult } | null>(() => (rulesDemo.check?.result ? { version, result: rulesDemo.check.result } : null));
  const result = last?.version === version ? last.result : null;
  const check = useMutation({
    // the answer is about the rules at the time of the question
    mutationFn: async ({ typed }: { typed: string; version: string }) => plain(await dns.checkAdblockDomain({ domain: typed })),
    onSuccess: (answer, asked) => setLast({ version: asked.version, result: { typed: asked.typed, answer } }),
    onError: (error, asked) => setLast({ version: asked.version, result: { error } }),
  });
  const domain = name.trim();
  const ask = () => {
    if (!domain || !ready || check.isPending) return;
    setLast(null);
    check.mutate({ typed: domain, version });
  };
  const error = result && "error" in result ? result.error : null;
  const wrongName = error !== null && ConnectError.from(error).code === Code.InvalidArgument;

  return (
    <section className="card bl-ck" aria-labelledby={`${id}-t`} aria-busy={check.isPending || undefined}>
      <div className="bk-h">
        <h3 id={`${id}-t`}>{t("dn.ck.title")}</h3>
      </div>
      <form
        className="bl-q"
        noValidate
        onSubmit={(e) => {
          e.preventDefault();
          ask();
        }}
      >
        <input
          data-find
          className="an-i mono"
          type="text"
          dir="ltr"
          inputMode="url"
          enterKeyHint="go"
          autoComplete="off"
          autoCapitalize="off"
          autoCorrect="off"
          spellCheck={false}
          placeholder="example.com"
          aria-label={t("dn.ck.domain")}
          aria-invalid={wrongName || undefined}
          aria-describedby={wrongName ? `${id}-e` : ready ? undefined : `${id}-w`}
          disabled={!ready}
          // the answer that comes is about what is seen in the field
          readOnly={check.isPending}
          value={name}
          onChange={(e) => {
            setName(e.target.value);
            setLast(null);
          }}
        />
        <Button type="submit" size="lg" className="sb-btn" disabled={!ready || !domain || check.isPending} focusableWhenDisabled={check.isPending}>
          {t("dn.ck.go")}
        </Button>
      </form>
      {!ready && (
        <p id={`${id}-w`} className="bl-w">
          {t("dn.ck.wait")}
        </p>
      )}
      {wrongName && (
        <p id={`${id}-e`} className="bl-w bad" role="alert">
          {errorText(error, t)}
        </p>
      )}
      {error !== null && !wrongName && <QueryError compact className="bl-we" error={error} onRetry={ask} />}
      <div role="status">{result && "answer" in result && <Answer {...result} onRule={onRule} />}</div>
    </section>
  );
}

function Answer({ typed, answer, onRule }: Extract<DomainCheckResult, { typed: string }> & { onRule?: (side: Side, name: string) => void }) {
  const t = useTx();
  const verdict = verdicts[answer.verdict];
  if (!verdict) return <p className="bl-w">{t("err.generic")}</p>; // a verdict of a newer panel
  const checked = unicodeSuffix(answer.domain);
  const { other } = verdict;
  const same = [reveal(answer.domain), reveal(checked)].includes(reveal(typed).toLowerCase());
  // a line of a list as it stands there; the owner's rule as "Your own rules" shows it
  const rule = answer.listId ? answer.rule : unicodeSuffix(answer.rule);
  return (
    <>
      <div className="bl-res">
        <Glyph kind={verdict.blocked ? "bad" : "ok"} />
        <div>
          {/* the address of a page was typed: which name of it was looked up */}
          {!same && (
            <bdi className="mono" dir="ltr">
              {checked}
            </bdi>
          )}
          <b>{t(verdict.blocked ? "dn.ck.blocked" : "dn.ck.free")}</b>
          <span>{t(verdict.why, { list: listName(answer.listId) })}</span>
          {rule && (
            <code className="mono" dir="ltr">
              {rule}
            </code>
          )}
        </div>
      </div>
      {verdict.cname && <p className="bl-w">{t("dn.ck.cname")}</p>}
      {other && onRule && (
        <button type="button" className="an-lk bl-nb" onClick={() => onRule(other, checked)}>
          {t(`dn.bk.${other}`)}
        </button>
      )}
    </>
  );
}

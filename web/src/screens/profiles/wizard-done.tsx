import { useQueries } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useState, type CSSProperties, type ReactNode } from "react";
import { Avatar } from "@/components/ui/bits";
import { Button, buttonClass } from "@/components/ui/button";
import { Flag } from "@/components/ui/flag";
import { UserSort, UserStatus } from "@/gen/mistgate/admin/v1/user_pb";
import { users } from "@/lib/api";
import { cx } from "@/lib/cx";
import { avatarIndex, devicesView } from "@/screens/users/format";
import { usersPageN, type UserN } from "@/screens/users/model";
import type { Tx } from "@/screens/users/t";
import { GroupDot } from "@/screens/users/user-bits";
import type { Fix } from "./wizard-check";
import { Gl, P, State } from "./wizard-bits";
import type { Tone } from "./wizard-model";
import { progressOf, runDone, runSending, type RunNode, type RunState } from "./wizard-run";

const Lnk = Link as unknown as (props: Record<string, unknown>) => ReactNode;

const Retry = ({ n, t, onClick }: { n: RunNode; t: Tx; onClick: () => void }) => (
  <Button size="md" aria-label={`${t("wiz.run.retry")}: ${n.name}`} onClick={onClick}>
    {t("wiz.run.retry")}
  </Button>
);

/** What a node that failed is tried again with, in its row: the port or the domain, and "Retry". */
function Mend({ n, t, onRetry }: { n: RunNode; t: Tx; onRetry: (fix: Fix) => void }) {
  const [port, setPort] = useState(n.fix.port ?? n.free ?? "");
  const [sni, setSni] = useState(n.fix.sni ?? "");
  const lossy = n.lossy && port === n.lossy;
  const go = () => onRetry({ ...n.fix, ...(n.mend === "port" && port && { port, anyway: !!lossy }), ...(n.mend === "domain" && sni && { sni: sni.trim() }) });
  return (
    <div className="pw-dn-f">
      {n.mend === "port" && <input className="pw-i-field mono pw-pt" type="text" inputMode="numeric" value={port} aria-label={t("wiz.pt.aria")} onChange={(e) => setPort(e.target.value.replace(/\D/g, "").slice(0, 5))} />}
      {n.mend === "domain" && <input className="pw-i-field mono" type="text" placeholder="vpn.example.com" aria-label={t("wiz.dom.aria")} value={sni} autoCapitalize="off" spellCheck={false} onChange={(e) => setSni(e.target.value.trim())} />}
      {n.mend === "port" && n.lossy && !lossy && (
        <Button size="md" variant="ghost" onClick={() => setPort(n.lossy!)}>
          {t("ports.anyway.put")} · {n.lossy}
        </Button>
      )}
      <Retry n={n} t={t} onClick={go} />
    </div>
  );
}

const phaseWord = { wait: "wiz.run.waiting", put: "wiz.run.putting", apply: "wiz.run.applying", ok: "wiz.run.ok" } as const;

/** What is left to do once the profile runs: a title and the lines under it. `deliv` is what the step before said of the way to the people. */
function nextOf(proto: string, deliv: string, t: Tx): string[] {
  switch (proto) {
    case "awg":
      return [t("wiz.next.app"), t("wiz.next.awg")];
    case "mist":
      return [t("wiz.next.app")];
    case "trusttunnel":
      return [t("wiz.next.app"), t("wiz.next.tt")];
    case "mtproto":
      return [t("wiz.next.tg")];
    case "dnstunnel":
      return [t("wiz.next.dns"), t("wiz.next.dnsOnly"), deliv];
    default:
      return [t("wiz.next.none"), deliv];
  }
}

const SHOWN = 4;
const PAGE = 200;
const isFull = (u: UserN) => devicesView(u).full;

/**
 * Whom a key can be given to: each person once, by name, those with no place left for a device last. The server gives none to a
 * person who is off or has AmneziaVPN off, so they are not offered.
 */
export const keyPeople = (lists: UserN[][]): UserN[] =>
  [...new Map(lists.flat().map((u) => [u.id, u])).values()].filter((u) => u.status !== UserStatus.DISABLED && u.apps?.amnezia !== false).sort((a, b) => Number(isFull(a)) - Number(isFull(b)) || a.name.localeCompare(b.name));

/** The first people of the profile's groups, each with "Issue key"; nothing while they load or when they cannot be read. */
function KeyPeople({ t, groupIds }: { t: Tx; groupIds: string[] }) {
  const asks = useQueries({
    queries: groupIds.map((groupId) => ({
      // not under "users": a try again that fails at once brings the list back before the run refreshes those, and it would be asked twice
      queryKey: ["wizard-key-people", groupId],
      queryFn: ({ signal }: { signal: AbortSignal }) => users.listUsers({ groupId, pageSize: PAGE, sort: UserSort.NAME }, { signal }).then(usersPageN),
    })),
  });
  if (!asks.every((q) => q.data)) return null;
  const people = keyPeople(asks.map((q) => q.data!.users));
  if (people.length === 0) return null;
  // ponytail: past the first page of a group people are only counted, not checked or matched with the other groups
  const more = people.length + asks.reduce((a, q) => a + Math.max(0, (q.data!.counts?.all ?? 0) - PAGE), 0) - SHOWN;
  return (
    <>
      <ul className="pw-dk-l">
        {people.slice(0, SHOWN).map((u) => (
          <li key={u.id}>
            <Avatar name={u.name} index={avatarIndex(u.name)} size={36} fontSize={14} />
            <p>
              <b>{u.name}</b>
              <span className={cx(isFull(u) && "full")}>{u.deviceLimit > 0 ? t("up.devMeta", { n: u.devicesUsed, limit: u.deviceLimit }) : u.devicesUsed > 0 ? t.n("ul.devicesN", u.devicesUsed) : t("ul.noDevices")}</span>
            </p>
            {!isFull(u) && (
              <Lnk to="/users/$id" params={{ id: u.id }} search={{ tab: "devices" }} className={buttonClass()} aria-label={`${t("tt.issue")}: ${u.name}`}>
                {t("tt.issue")}
              </Lnk>
            )}
          </li>
        ))}
      </ul>
      {more > 0 && (
        <Lnk to="/users" className="pw-dk-m">
          {t.n("wiz.wg.others", more)}
        </Lnk>
      )}
    </>
  );
}

type Props = {
  t: Tx;
  /** The protocol, plain WireGuard as "wg". */
  proto: string;
  glyph: string;
  tone: Tone;
  name: string;
  port: string;
  net: string;
  run: RunState;
  /** The country of a node, for its flag. */
  ccOf: (nodeId: string) => string;
  deliv: string;
  onRetry: (id: string, fix: Fix) => void;
  /** Back to the settings: the profile itself was refused. */
  onFix: () => void;
  onDone: () => void;
};

/**
 * Step 5: how the making goes and how it ended, each node a chip, those in trouble a row with the way to mend it (the board's `.pdn`);
 * then what is left to do (`.pdk`). The key of plain WireGuard only the admin gives out, so there the people are listed.
 */
export function DoneStep({ t, proto, glyph, tone, name, port, net, run, ccOf, deliv, onRetry, onFix, onDone }: Props) {
  const done = runDone(run);
  const wg = proto === "wg";
  const made = run.profile.phase === "ok";
  const refused = run.profile.phase === "bad";
  const g = run.groups;
  const ok = run.nodes.filter((n) => n.phase === "ok").length;
  const bad = run.nodes.filter((n) => n.phase === "bad").map((n) => n.name);
  const chips = run.nodes.filter((n) => n.phase !== "bad" && n.phase !== "off");
  const rows = run.nodes.filter((n) => n.phase === "bad" || n.phase === "off" || n.notes?.length);
  const title = !done
    ? t("wiz.run.title", { name })
    : refused
      ? t("wiz.run.badTitle", { name })
      : run.nodes.length === 0
        ? t("wiz.run.noNodes")
        : t.n("wiz.run.on", ok, { total: run.nodes.length }) + (bad.length > 0 ? t("wiz.run.onFail", { ids: bad.join(", ") }) : proto === "dnstunnel" ? t("wiz.run.onDns") : "");
  // the page can be left once every node has been asked, not before
  const now = run.profile.phase === "busy" ? t("wiz.run.making") : g.phase === "wait" || g.phase === "busy" ? t("wiz.run.groupsDoing", { names: g.list.map((x) => x.name).join(", ") }) : runSending(run) ? t("wiz.run.putting") : t("wiz.bar.running");
  // the port stands beside the name: the name the wizard gave ends with it
  const tail = ` · ${port}`;
  const next = nextOf(proto, deliv, t);
  // with no group, no node or none that took it nobody gets the server: the first card has said why, and there is nothing to do next
  const reaches = done && made && g.phase === "ok" && run.nodes.some((n) => n.phase !== "bad");
  const flag = (id: string) => (ccOf(id) ? <Flag code={ccOf(id)} size={14} /> : <i className="pw-fl" aria-hidden="true" />);
  return (
    <>
      <section className={cx("pw-card pw-dn", done && ok > 0 && bad.length === 0 && g.phase !== "bad" && "ok")}>
        <div className="pw-dn-w" aria-hidden="true">
          <i />
          <i />
          <i />
          <i />
        </div>
        <div className="pw-dn-h">
          <span className={cx("pw-g", tone)} aria-hidden="true">
            <Gl d={glyph} />
          </span>
          <div className="pw-dn-t" role="status">
            <h2>{title}</h2>
            {!done ? (
              <p>{now}</p>
            ) : refused ? (
              <p className="bad">{run.profile.text}</p>
            ) : (
              <p>
                <span>{name.endsWith(tail) ? name.slice(0, -tail.length) : name}</span>
                <span className="mono" dir="ltr">
                  {net.toUpperCase()} {port}
                </span>
                {g.phase === "none" && <span>{t("wiz.run.groupsNone")}</span>}
                {g.phase === "ok" &&
                  g.list.map((x) => (
                    <span key={x.id}>
                      <GroupDot id={x.id} color={x.color} />
                      {x.name}
                    </span>
                  ))}
              </p>
            )}
          </div>
          {done && (
            <div className="pw-dn-a">
              {made && (
                <Lnk to="/profiles/$id" params={{ id: run.profile.id }} className={buttonClass("secondary", "lg")}>
                  {t("wiz.open")}
                </Lnk>
              )}
              {made && !(wg && reaches) && (
                <Button variant="primary" size="lg" onClick={onDone}>
                  {t("wiz.done")}
                </Button>
              )}
              {refused && run.profile.fields && (
                <Button variant="primary" size="lg" onClick={onFix}>
                  {t("wiz.run.fixProfile")}
                </Button>
              )}
            </div>
          )}
        </div>
        {!done && <i className="pw-pg" style={{ "--w": `${progressOf(run)}%` } as CSSProperties} aria-hidden="true" />}
        {chips.length > 0 && (
          <ul className="pw-dn-n" aria-busy={!done}>
            {chips.map((n) => (
              <li key={n.id} className={cx(n.phase === "wait" && "wait")}>
                {flag(n.id)}
                <b className="mono">{n.name}</b>
                {n.phase === "ok" ? <Gl d={P.check} /> : n.phase !== "wait" && <State kind="busy" />}
                <span className="sr-only">{t(phaseWord[n.phase as keyof typeof phaseWord])}</span>
              </li>
            ))}
          </ul>
        )}
        {(rows.length > 0 || g.phase === "bad") && (
          <ul className="pw-dn-b">
            {g.phase === "bad" && (
              <li className="bad">
                <span>{t("wiz.run.groupsBad", { why: g.text })}</span>
              </li>
            )}
            {rows.map((n) => (
              <li key={n.id} className={cx(n.phase === "bad" && "bad")}>
                {flag(n.id)}
                <b className="mono">{n.name}</b>
                <span>
                  {(n.phase === "bad" || n.phase === "off") && n.text}
                  {n.notes?.map((x) => (
                    <small key={x}>{x}</small>
                  ))}
                </span>
                {n.phase === "bad" && (n.mend ? <Mend n={n} t={t} onRetry={(fix) => onRetry(n.id, fix)} /> : <Retry n={n} t={t} onClick={() => onRetry(n.id, n.fix)} />)}
              </li>
            ))}
          </ul>
        )}
      </section>
      {reaches && (
        <section className="pw-card pw-dk">
          <header>
            <div>
              <h3>{wg ? t("wiz.wg.left") : next[0]}</h3>
              {wg ? <p>{deliv}</p> : next.slice(1).map((x) => <p key={x}>{x}</p>)}
            </div>
            {wg && (
              <Lnk to="/users" className={buttonClass("primary", "lg")}>
                {t("wiz.wg.toUsers")}
              </Lnk>
            )}
          </header>
          {/* the server gives no key while the profile runs on no node */}
          {wg && ok > 0 && <KeyPeople t={t} groupIds={g.list.flatMap((x) => x.id || [])} />}
        </section>
      )}
    </>
  );
}

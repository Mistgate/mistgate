import { Fragment, useId, type KeyboardEvent } from "react";
import type { ProtocolInfo } from "@/gen/mistgate/admin/v1/profile_pb";
import { Button } from "@/components/ui/button";
import { dirOf, useLang } from "@/i18n";
import { cx } from "@/lib/cx";
import type { Tx } from "@/screens/users/t";
import { engineText } from "./engine";
import { Gl, Rad } from "./wizard-bits";
import { taskGroups, type Task, type TaskId } from "./wizard-model";

/** What a node of this release would run the task's protocol with. Plain WireGuard has no version to speak of; AmneziaWG's 3.1 or 2.0 is chosen a step later; a protocol with no number of its own says nothing. */
function versionOf(k: Task, protocols: readonly ProtocolInfo[], t: Tx): string {
  if (k.id === "wg") return "";
  if (k.protocol === "awg") return t("wiz.ver.awg");
  const engine = protocols.find((p) => p.id === k.protocol)?.engine;
  return engine?.version ? engineText(k.protocol, engine, t) : "";
}

/** What the chosen task is: the description, its apps, what it needs and the version. The side card on a wide page, under the row on a narrow one. */
function About({ k, version, t }: { k: Task; version: string; t: Tx }) {
  return (
    <>
      <p>{t(`wiz.t.${k.id}.w`)}</p>
      <dl>
        <div>
          <dt>{t(k.id === "wg" ? "wiz.wg.fit" : k.apps.length === 1 ? "wiz.app" : "wiz.apps")}</dt>
          <dd>
            {k.id === "wg" && t("wiz.wg.apps")}
            {k.apps.map((name, i) => (
              <Fragment key={name}>
                {i > 0 && t("profiles.fmt.sep")}
                <bdi>{name}</bdi>
              </Fragment>
            ))}
          </dd>
        </div>
        <div>
          <dt>{t("wiz.need")}</dt>
          <dd>{t(`wiz.t.${k.id as Exclude<TaskId, "own">}.need`)}</dd>
        </div>
        {version && (
          <div>
            <dt>{t("wiz.ver")}</dt>
            <dd>
              <bdi>{version}</bdi>
            </dd>
          </div>
        )}
      </dl>
    </>
  );
}

/**
 * Step 1, "What is this profile for?": the tasks as rows in three titled cards (the board's `.wz`), all of them one radio group, and the
 * chosen one told in full beside them. Arrows move the choice through every row in the order they are drawn, across the cards and round;
 * left and right follow the direction of writing, as in the panel's other radio groups.
 */
export function TaskStep({ tasks, protocols, value, onValue, onNext, t }: { tasks: Task[]; protocols: readonly ProtocolInfo[]; value: TaskId; onValue: (id: TaskId) => void; onNext: () => void; t: Tx }) {
  const rtl = dirOf(useLang()) === "rtl";
  const about = useId();
  const move = (e: KeyboardEvent<HTMLElement>) => {
    const step = e.key === "ArrowDown" || e.key === (rtl ? "ArrowLeft" : "ArrowRight") ? 1 : e.key === "ArrowUp" || e.key === (rtl ? "ArrowRight" : "ArrowLeft") ? -1 : 0;
    if (!step) return;
    e.preventDefault();
    const rows = [...e.currentTarget.querySelectorAll<HTMLElement>("[role=radio]")];
    const next = rows[(rows.indexOf(e.target as HTMLElement) + step + rows.length) % rows.length];
    next?.focus();
    next?.click();
  };
  const chosen = tasks.find((k) => k.id === value);
  return (
    <>
      <h2 className="pw-q">{t("wiz.q1")}</h2>
      <div className="wz">
        <div className="wz-l" role="radiogroup" aria-label={t("wiz.tasks")} onKeyDown={move}>
          {taskGroups.map((g) => {
            const list = tasks.filter((k) => k.group === g);
            if (list.length === 0) return null;
            return (
              <section key={g} role="group" aria-label={t(`wiz.grp.${g}`)}>
                <h3>{t(`wiz.grp.${g}`)}</h3>
                <div className="pw-card wz-c">
                  {list.map((k) => {
                    const on = k.id === value;
                    return (
                      <div key={k.id} className={cx("wz-i", on && "on")}>
                        {/* the whole description is the row's own, wherever the page has room to draw it */}
                        <button type="button" role="radio" aria-checked={on} aria-describedby={on ? about : undefined} tabIndex={on ? 0 : -1} className="wz-b" onClick={() => onValue(k.id)}>
                          <span className={cx("pw-g", k.tone)} aria-hidden="true">
                            <Gl d={k.glyph} />
                          </span>
                          <span className="wz-t">
                            <b>{t(`wiz.t.${k.id}.t`)}</b>
                            <span>{t(`wiz.t.${k.id as Exclude<TaskId, "own">}.s`)}</span>
                          </span>
                          <span className="wz-p">
                            <span>{t(`wiz.t.${k.id}.p`)}</span>
                            {k.mark && <em className={k.mark.tone}>{t(k.mark.key)}</em>}
                          </span>
                          <Rad />
                        </button>
                        {on && (
                          <div className="wz-x" id={about}>
                            <About k={k} version={versionOf(k, protocols, t)} t={t} />
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
              </section>
            );
          })}
        </div>
        {chosen && (
          <aside className="pw-card wz-d" aria-label={t(`wiz.t.${chosen.id}.t`)}>
            <span className={cx("pw-g", chosen.tone)} aria-hidden="true">
              <Gl d={chosen.glyph} />
            </span>
            <h3>{t(`wiz.t.${chosen.id}.t`)}</h3>
            <span className="wz-dp">{t(`wiz.t.${chosen.id}.p`)}</span>
            <About k={chosen} version={versionOf(chosen, protocols, t)} t={t} />
            <Button variant="primary" size="lg" full onClick={onNext}>
              {t("wiz.go")}
            </Button>
          </aside>
        )}
      </div>
    </>
  );
}

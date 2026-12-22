import { Fragment, type KeyboardEvent } from "react";
import { dirOf, useLang } from "@/i18n";
import { cx } from "@/lib/cx";
import type { Tx } from "@/screens/users/t";
import { Gl, Rad } from "./wizard-bits";
import { taskGroups, type Task, type TaskId } from "./wizard-model";

/**
 * Step 1, "What is this profile for?": the tasks as cards in three titled groups (the board's `.px`), all of them one radio group.
 * Arrows move the choice through every card in the order they are drawn, across the groups and round; left and right follow the
 * direction of writing, as in the panel's other radio groups.
 */
export function TaskStep({ tasks, value, onValue, t }: { tasks: Task[]; value: TaskId; onValue: (id: TaskId) => void; t: Tx }) {
  const rtl = dirOf(useLang()) === "rtl";
  const move = (e: KeyboardEvent<HTMLElement>) => {
    const step = e.key === "ArrowDown" || e.key === (rtl ? "ArrowLeft" : "ArrowRight") ? 1 : e.key === "ArrowUp" || e.key === (rtl ? "ArrowRight" : "ArrowLeft") ? -1 : 0;
    if (!step) return;
    e.preventDefault();
    const cards = [...e.currentTarget.querySelectorAll<HTMLElement>("[role=radio]")];
    const next = cards[(cards.indexOf(e.target as HTMLElement) + step + cards.length) % cards.length];
    next?.focus();
    next?.click();
  };
  return (
    <>
      <h2 className="pw-q">{t("wiz.q1")}</h2>
      <div className="pw-x" role="radiogroup" aria-label={t("wiz.tasks")} onKeyDown={move}>
        {taskGroups.map((g) => {
          const list = tasks.filter((k) => k.group === g);
          if (list.length === 0) return null;
          return (
            <section key={g} className="pw-xg" role="group" aria-label={t(`wiz.grp.${g}`)}>
              <h3>{t(`wiz.grp.${g}`)}</h3>
              <div className="pw-xr">
                {list.map((k) => {
                  const on = k.id === value;
                  return (
                    <button key={k.id} type="button" role="radio" aria-checked={on} tabIndex={on ? 0 : -1} className="pw-xc" onClick={() => onValue(k.id)}>
                      <span className="pw-xh">
                        <span className={cx("pw-g", k.tone)} aria-hidden="true">
                          <Gl d={k.glyph} />
                        </span>
                        <span className="pw-xt">
                          <b>{t(`wiz.t.${k.id}.t`)}</b>
                          <span>
                            {t(`wiz.t.${k.id}.p`)}
                            {k.mark && <em className={k.mark.tone}>{t(k.mark.key)}</em>}
                          </span>
                        </span>
                        <Rad />
                      </span>
                      <span className="pw-xw">{t(`wiz.t.${k.id}.w`)}</span>
                      <span className="pw-xf">
                        <span>
                          <em>{t(k.apps.length === 1 ? "wiz.app" : "wiz.apps")}</em>
                          <span>
                            {k.apps.length === 0 && t("wiz.appsOwn")}
                            {k.apps.map((name, i) => (
                              <Fragment key={name}>
                                {i > 0 && t("profiles.fmt.sep")}
                                <bdi>{name}</bdi>
                              </Fragment>
                            ))}
                          </span>
                        </span>
                        <span>
                          <em>{t("wiz.need")}</em>
                          <span>{t(`wiz.t.${k.id}.need`)}</span>
                        </span>
                      </span>
                    </button>
                  );
                })}
              </div>
            </section>
          );
        })}
      </div>
    </>
  );
}

import { ApiError } from "./api";
import type { TgActions, TgState } from "./state";
import type { MgData, TgInfo } from "./types";

// What the block "Notifications in Telegram" does: read the block, make a link and wait for Telegram, cancel, disconnect a chat,
// switch the announcements of one. Every call answers the block as it is now, and that is what the page keeps. While a link waits,
// one timer asks the panel every few seconds (the person links the chat in Telegram, not here) and one counts the seconds down;
// both stop with the wait. The calls are injected so a test can use a fake.

export type TgApi = {
  tgState(url: string): Promise<TgInfo>;
  tgLink(url: string): Promise<TgInfo>;
  tgCancel(url: string): Promise<TgInfo>;
  tgUnlink(url: string, chat: string): Promise<TgInfo>;
  tgMute(url: string, chat: string, muted: boolean): Promise<TgInfo>;
};

type Deps = {
  data: MgData;
  st: { tg: TgState };
  render: () => void;
  api: TgApi;
  locked?: () => void;
  /** The clock (ms) and the pause between two looks at the panel; a test sets its own. */
  now?: () => number;
  pollMs?: number;
};

/** "14:32": what is left of the wait. */
export const countdown = (ms: number): string => {
  const s = Math.max(0, Math.ceil(ms / 1000));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
};

export function tgActions({ data, st, render, api, locked, now = Date.now, pollMs = 4000 }: Deps): TgActions {
  const tg = () => st.tg;
  const endpoint = () => data.tg_notify?.endpoint ?? "";
  let pollTimer = 0;
  let tickTimer = 0;

  const stop = () => {
    clearTimeout(pollTimer);
    clearInterval(tickTimer);
    pollTimer = tickTimer = 0;
  };

  /** What the panel said becomes the page's copy; the wait's clock follows it. */
  function take(info: TgInfo) {
    tg().info = info;
    tg().until = info.expires_in > 0 ? now() + info.expires_in * 1000 : 0;
  }

  function fail(e: unknown) {
    if (e instanceof ApiError && e.code === "locked") return locked?.();
    tg().error = { code: e instanceof ApiError ? e.code : "failed", retryMin: e instanceof ApiError ? Math.ceil(e.retryAfter / 60) : 0 };
  }

  /** Ends the wait, with a new chat (`expired` false) or without one. */
  function done(expired: boolean) {
    stop();
    tg().url = "";
    tg().until = 0;
    tg().expired = expired;
  }

  function watch() {
    stop();
    const look = () => {
      pollTimer = window.setTimeout(async () => {
        if (!document.hidden) await actions.poll(); // a tab nobody looks at does not ask
        if (tg().url) look();
      }, pollMs);
    };
    look();
    tickTimer = window.setInterval(actions.tick, 1000);
  }

  /** A call that changes the block: the answer replaces the copy, a failure is said under the block. */
  async function call(busy: string, run: (url: string) => Promise<TgInfo>, then?: (info: TgInfo) => void) {
    if (!endpoint() || tg().busy) return;
    tg().busy = busy;
    tg().error = null;
    render();
    try {
      const info = await run(endpoint());
      take(info);
      then?.(info);
    } catch (e) {
      fail(e);
    }
    tg().busy = "";
    render();
  }

  const actions: TgActions = {
    read() {
      const url = endpoint();
      if (!url) return;
      api.tgState(url).then(
        (info) => {
          take(info);
          render();
        },
        (e) => {
          // a block that could not be read is not drawn; only a lost password matters
          if (e instanceof ApiError && e.code === "locked") locked?.();
        },
      );
    },
    link() {
      return void call(
        "link",
        api.tgLink.bind(api),
        (info) => {
          tg().url = info.url;
          tg().expired = false;
          tg().ttl = Math.max(1, Math.round(info.expires_in / 60));
          // the chats the person has now do not count as the one that is linked next
          tg().before = info.chats.map((c) => c.id);
          if (info.url) watch();
        },
      );
    },
    cancel() {
      stop();
      return void call("cancel", api.tgCancel.bind(api), () => done(false));
    },
    unlink(id) {
      return void call(`unlink:${id}`, (u) => api.tgUnlink(u, id));
    },
    mute(id, muted) {
      return void call(`mute:${id}`, (u) => api.tgMute(u, id, muted));
    },
    async poll() {
      if (!tg().url || !endpoint()) return;
      try {
        const info = await api.tgState(endpoint());
        if (!tg().url) return; // cancelled or ended while the answer was on its way
        take(info);
        if (info.chats.some((c) => !tg().before.includes(c.id))) done(false);
        else if (info.expires_in === 0) done(true); // the link is gone and no chat came of it
        render();
      } catch (e) {
        // a lost network is tried again at the next look; a lost password ends the wait
        if (e instanceof ApiError && e.code === "locked") {
          stop();
          locked?.();
        }
      }
    },
    tick() {
      if (!tg().url) return stop();
      const left = tg().until - now();
      if (left <= 0) {
        done(true);
        render();
        return actions.read(); // a chat linked in the last second
      }
      for (const el of document.querySelectorAll("[data-tg-left]")) el.textContent = countdown(left);
    },
  };
  return actions;
}

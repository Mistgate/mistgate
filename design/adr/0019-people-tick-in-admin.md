# 0019. Run the people tick on the admin Worker

Status: accepted, 2026-12-04. Extends [0009](0009-edge-six-scripts-behind-a-js-front.md).

## Context

The jobs Worker is close to its size limit, while admin has room. People notifications and Telegram polling add code to jobs. The CPU and memory concern in 0009 applies to heavy work, not a few D1 reads and Telegram HTTP requests.

## Decision

The admin Worker has its own minute cron for people status notices, owner drafts, sending notices and polling both Telegram bots. The owner's bot has one consumer under the existing `telegram-poll` lease for link codes and draft buttons. The jobs Worker keeps its other scheduled work.

No heavy background work goes to admin: stats ingestion and health evaluation remain outside it. VPS loops are unchanged.

## Consequences

The jobs wasm has more room and the admin wasm grows. Both schedules are deployed and restored on rollback; the combined development role runs both ticks.

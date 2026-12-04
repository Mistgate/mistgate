-- The owner's cards for the drafts of the notices to people (store/user_draft.go, telegram/user_draft.go). In mode ask the producers
-- write user_notice rows with approval 'pending'; the admin bot shows the owner one card per draft with the buttons "Send" and
-- "Don't send". A row here is that card: the draft it stands for is the user_notice rows that carry its id in draft_id (the status
-- kinds make one row per person, so the panel gives the rows of one kind that wait together one id when it shows them).
--
--   * shown_at is 0 until every owner chat has its card; msgs is a JSON object admin id -> id of the card message in that admin's
--     chat (0: Telegram refused it), kept to edit the card and to know which button press belongs to which message.
--   * closed_at is 0 while the draft may still be answered. The card is closed when no row of the draft waits any more (the owner
--     decided, the draft burned, or the panel sent it by itself) and the cards show how it ended: outcome, and people (how many).
--   * a draft that was shown is never shown again: the id is the key, so a restart or a second isolate finds the row. The row also
--     fixes what the draft is: a notice written later with its id is a draft of its own (EnqueueUserNotice), so the buttons decide
--     exactly the rows the card counted.
--   * decided_at is when the panel first failed to close a decided card (the copies could not be edited); it gives up 6 hours after.

-- +goose Up
CREATE TABLE user_draft (
    id         TEXT PRIMARY KEY,
    kind       TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    shown_at   INTEGER NOT NULL DEFAULT 0,
    msgs       TEXT NOT NULL DEFAULT '{}',
    closed_at  INTEGER NOT NULL DEFAULT 0,
    decided_at INTEGER NOT NULL DEFAULT 0,
    outcome    TEXT NOT NULL DEFAULT '' CHECK (outcome IN ('', 'sent', 'dismissed', 'expired')),
    people     INTEGER NOT NULL DEFAULT 0,
    CHECK ((closed_at = 0) = (outcome = ''))
) STRICT;
-- The cards still to answer (the work check of every tick) and the retention purge.
CREATE INDEX user_draft_open ON user_draft (created_at) WHERE closed_at = 0;
CREATE INDEX user_draft_closed ON user_draft (closed_at) WHERE closed_at > 0;

-- +goose Down
DROP TABLE user_draft;

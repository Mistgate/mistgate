-- The assistant's new memory (design/adr/0014-assistant.md, "Memory"). assistant_memory_state is one sealed record per admin: the
-- notes and the last day's changes, which an undo needs. rev is random on every save and never counted up: a record made again after
-- it was forgotten must not look like the old one. purge_at is when the record has something to clean, in Unix milliseconds, 0: nothing.
-- assistant_memory_count holds numbers only, never text; a row per counter, so that a new failure code needs no migration.
--
-- memory_audience says who uses the new memory: 1 the owner only, 2 everybody the assistant is open to. moved_id marks a note of the
-- old table that was carried over: the id it got in the new memory, 0 not yet, -1 refused (it looks like a secret).
-- The Cloudflare edition has the tables and leaves them empty.
--
-- Going down deletes the new notes and forgets which old ones were carried over; the old notes stay.

-- +goose Up
CREATE TABLE assistant_memory_state (
    admin_id   TEXT PRIMARY KEY,
    state_enc  BLOB NOT NULL CHECK (length(state_enc) > 0),
    rev        INTEGER NOT NULL CHECK (rev > 0),
    purge_at   INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL
) STRICT;
CREATE INDEX assistant_memory_state_purge ON assistant_memory_state(purge_at) WHERE purge_at > 0;
CREATE TABLE assistant_memory_count (
    admin_id TEXT NOT NULL,
    day      TEXT NOT NULL,
    counter  TEXT NOT NULL,
    value    INTEGER NOT NULL,
    PRIMARY KEY (admin_id, day, counter)
) STRICT;
CREATE INDEX assistant_memory_count_day ON assistant_memory_count(day);
ALTER TABLE assistant_settings ADD COLUMN memory_audience INTEGER NOT NULL DEFAULT 1 CHECK (memory_audience IN (1, 2));
ALTER TABLE assistant_memory ADD COLUMN moved_id INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE assistant_memory DROP COLUMN moved_id;
ALTER TABLE assistant_settings DROP COLUMN memory_audience;
DROP TABLE assistant_memory_count;
DROP TABLE assistant_memory_state;

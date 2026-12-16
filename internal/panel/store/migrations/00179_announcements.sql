-- +goose Up
-- The announcements of the user page (backend-checks-plan PR6): a date, a tag, a title and a text in each language of the panel, a pin and an
-- end date. titles_json and texts_json are JSON objects by language code ({"en": "...", "ru": "..."}); the panel checks them on write.
-- ends_unix 0 = the announcement stays until it is deleted. pinned ones are listed before the rest.
CREATE TABLE announcement (
    id TEXT PRIMARY KEY,
    date_unix INTEGER NOT NULL,
    tag TEXT NOT NULL CHECK (tag IN ('new', 'work', 'important', 'servers', 'update')),
    pinned INTEGER NOT NULL DEFAULT 0 CHECK (pinned IN (0, 1)),
    ends_unix INTEGER NOT NULL DEFAULT 0,
    titles_json TEXT NOT NULL DEFAULT '{}',
    texts_json TEXT NOT NULL DEFAULT '{}',
    created_unix INTEGER NOT NULL,
    updated_unix INTEGER NOT NULL
) STRICT;
CREATE INDEX announcement_date ON announcement (pinned DESC, date_unix DESC);

-- +goose Down
DROP INDEX announcement_date;
DROP TABLE announcement;

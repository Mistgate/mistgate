-- The number a router's next poll has to bring (client-api.md, "router"): the panel changes it with every poll it takes, so a poll
-- that is sent again changes nothing. '' = the router never brought one: its version does not know the field, it was bound a moment
-- ago, or the database came out of a backup.

-- +goose Up
ALTER TABLE router ADD COLUMN turn TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE router DROP COLUMN turn;

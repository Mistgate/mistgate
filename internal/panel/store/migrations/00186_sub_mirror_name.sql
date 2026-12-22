-- The DNS name of each subscription mirror and what its node last reported (StatsBatch.sub_mirror, protojson; '' = nothing
-- yet with this name). A row without a name (none was ever written) is a node that keeps the records and serves nothing.

-- +goose Up
ALTER TABLE sub_mirror ADD COLUMN name TEXT NOT NULL DEFAULT '';
ALTER TABLE sub_mirror ADD COLUMN status_json TEXT NOT NULL DEFAULT '' CHECK (status_json = '' OR json_valid(status_json));
ALTER TABLE sub_mirror ADD COLUMN status_at INTEGER NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX sub_mirror_name ON sub_mirror (name) WHERE name <> '';

-- +goose Down
DROP INDEX sub_mirror_name;
ALTER TABLE sub_mirror DROP COLUMN status_at;
ALTER TABLE sub_mirror DROP COLUMN status_json;
ALTER TABLE sub_mirror DROP COLUMN name;

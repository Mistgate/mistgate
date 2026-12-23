-- When the node was first marked to answer at its resolver's addresses always, switched on or off (0 = never;
-- NodeSettings.node_resolver_standby). Set BEFORE the address may go out to people, so it does not say that it did. The
-- panel only ever sets it; it goes with the row.

-- +goose Up
ALTER TABLE node ADD COLUMN resolver_given_unix INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE node DROP COLUMN resolver_given_unix;

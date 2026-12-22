-- When the address of this node's resolver was first given out to people (0 = never): from then on the node has to answer
-- there also with the switch off (NodeSettings.node_resolver_standby). The panel only ever sets it; it goes with the row.

-- +goose Up
ALTER TABLE node ADD COLUMN resolver_given_unix INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE node DROP COLUMN resolver_given_unix;

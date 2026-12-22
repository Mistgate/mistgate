-- Per-node switch "Mistgate resolver on this node" (NodeSettings.node_resolver_enabled). Off (the default, for every node):
-- the agent opens no resolver socket and sets no firewall rule for it. Only the owner changes it.

-- +goose Up
ALTER TABLE node ADD COLUMN node_resolver INTEGER NOT NULL DEFAULT 0
    CHECK (node_resolver IN (0, 1));

-- +goose Down
ALTER TABLE node DROP COLUMN node_resolver;

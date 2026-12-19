-- +goose Up
-- Whether a token may see the addresses and certificate pins of the nodes in the answers of the admin API. The owner grants it per
-- token, from a signed-in session with a step-up; no token has it until then.
ALTER TABLE api_token ADD COLUMN allow_node_addresses INTEGER NOT NULL DEFAULT 0 CHECK (allow_node_addresses IN (0, 1));

-- +goose Down
ALTER TABLE api_token DROP COLUMN allow_node_addresses;

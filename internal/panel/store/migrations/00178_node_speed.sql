-- +goose Up
-- The weekly speed measurement of a node to the fleet's own node in Russia (backend-checks-plan PR5): one row per run, so that the
-- weeks can be compared. No address is kept: target_id is a node id, target_name the name the node had.
CREATE TABLE node_speed (
    node_id TEXT NOT NULL REFERENCES node (id) ON DELETE CASCADE,
    at_unix INTEGER NOT NULL,
    started_unix INTEGER NOT NULL,
    trigger TEXT NOT NULL CHECK (trigger IN ('schedule', 'button')),
    state TEXT NOT NULL CHECK (state IN ('done', 'error')),
    error TEXT NOT NULL DEFAULT '',
    target_id TEXT NOT NULL DEFAULT '',
    target_name TEXT NOT NULL DEFAULT '',
    down_kbit INTEGER NOT NULL DEFAULT 0,
    up_kbit INTEGER NOT NULL DEFAULT 0,
    ping_us INTEGER NOT NULL DEFAULT 0,
    jitter_us INTEGER NOT NULL DEFAULT 0,
    bytes INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (node_id, at_unix)
) STRICT;
CREATE INDEX node_speed_at ON node_speed (at_unix);

-- +goose Down
DROP INDEX node_speed_at;
DROP TABLE node_speed;

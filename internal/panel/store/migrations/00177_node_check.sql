-- +goose Up
CREATE TABLE node_check (
    node_id TEXT NOT NULL REFERENCES node (id) ON DELETE CASCADE,
    kind TEXT NOT NULL CHECK (kind IN ('ip_region', 'site_reach')),
    family INTEGER NOT NULL CHECK (family IN (4, 6)),
    at_unix INTEGER NOT NULL,
    started_unix INTEGER NOT NULL,
    trigger TEXT NOT NULL CHECK (trigger IN ('schedule', 'button', 'ip_changed')),
    state TEXT NOT NULL CHECK (state IN ('done', 'partial', 'error', 'no_ipv6')),
    addr_tag TEXT NOT NULL DEFAULT '',
    result_json TEXT NOT NULL,
    PRIMARY KEY (node_id, kind, family)
) STRICT;
CREATE TABLE node_check_change (
    node_id TEXT NOT NULL REFERENCES node (id) ON DELETE CASCADE,
    kind TEXT NOT NULL,
    family INTEGER NOT NULL,
    at_unix INTEGER NOT NULL,
    old_value TEXT NOT NULL,
    new_value TEXT NOT NULL
) STRICT;
CREATE INDEX node_check_change_node ON node_check_change (node_id, at_unix);

-- +goose Down
DROP INDEX node_check_change_node;
DROP TABLE node_check_change;
DROP TABLE node_check;

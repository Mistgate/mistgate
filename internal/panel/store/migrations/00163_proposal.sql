-- Proposals of the panel (store/proposal.go): one open (awaiting or applying) per kind and subject, enforced by the partial
-- unique index. No foreign key on node_id: a row outlives a retired node. automation_mode holds the modes off / suggest / auto;
-- no row means inherited (below the panel) or suggest (the panel), so this migration writes none, and none may ever write auto.

-- +goose Up
CREATE TABLE proposal (
    id             TEXT PRIMARY KEY,
    kind           TEXT NOT NULL,
    node_id        TEXT NOT NULL,
    subject        TEXT NOT NULL,
    reason         TEXT NOT NULL,
    status         TEXT NOT NULL CHECK (status IN ('awaiting', 'applying', 'applied', 'rejected', 'stale', 'failed')),
    change_json    TEXT NOT NULL,
    facts_json     TEXT NOT NULL DEFAULT '[]',
    why_json       TEXT NOT NULL DEFAULT '[]',
    created_at     INTEGER NOT NULL,
    decided_by     TEXT NOT NULL DEFAULT '',
    decided_at     INTEGER NOT NULL DEFAULT 0,
    retry_after    INTEGER NOT NULL DEFAULT 0,
    applied_at     INTEGER NOT NULL DEFAULT 0,
    outcome_code   TEXT NOT NULL DEFAULT '',
    outcome_params TEXT NOT NULL DEFAULT '{}',
    reverts        TEXT NOT NULL DEFAULT ''
) STRICT;
CREATE UNIQUE INDEX proposal_open ON proposal (kind, subject) WHERE status IN ('awaiting', 'applying');
CREATE INDEX proposal_node ON proposal (node_id, created_at);
CREATE INDEX proposal_status ON proposal (status, created_at);

CREATE TABLE automation_mode (
    kind     TEXT NOT NULL,
    scope    TEXT NOT NULL CHECK (scope IN ('panel', 'node', 'profile', 'server')),
    scope_id TEXT NOT NULL,
    mode     TEXT NOT NULL CHECK (mode IN ('off', 'suggest', 'auto')),
    set_by   TEXT NOT NULL,
    set_at   INTEGER NOT NULL,
    PRIMARY KEY (kind, scope, scope_id)
) STRICT;

-- +goose Down
DROP TABLE automation_mode;
DROP TABLE proposal;

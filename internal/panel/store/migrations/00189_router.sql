-- Routers with Mistgate that talk to the panel (client-api.md, "router"; internal/panel/routers). A row of router is the key of one
-- device's router and what it said last. The binding is good only while device_key_hash is the device's current key hash: a device
-- that got a new key has to give its router's key again. last_seq is the greatest command number given or reported; it never goes
-- back. trusted = 0: the router holds another key of the panel and takes no commands. state_json is routerlink.State ('' = none).
-- router_command are the owner's commands. seq is 0 until the command is handed out for the first time,
-- taken_at until the router says it has it, closed_at until it ends: closed_at = 0 is an open command, and a poll reads only those,
-- not the history. args_json never holds a secret. No foreign keys, as in client_debug: the retention sweep removes what belongs to a device that is gone.

-- +goose Up
CREATE TABLE router (
    device_id       TEXT    PRIMARY KEY,
    device_key_hash BLOB    NOT NULL CHECK (length(device_key_hash) = 32),
    public_key      BLOB    NOT NULL CHECK (length(public_key) = 32),
    bound_at        INTEGER NOT NULL,
    seen_at         INTEGER NOT NULL DEFAULT 0,
    last_seq        INTEGER NOT NULL DEFAULT 0,
    trusted         INTEGER NOT NULL DEFAULT 1 CHECK (trusted IN (0, 1)),
    level           TEXT    NOT NULL DEFAULT 'unset' CHECK (level IN ('full', 'consent', 'subscription', 'unset')),
    remote_login    INTEGER NOT NULL DEFAULT 0 CHECK (remote_login IN (0, 1)),
    acme_account    TEXT    NOT NULL DEFAULT '',
    state_json      TEXT    NOT NULL DEFAULT '' CHECK (state_json = '' OR json_valid(state_json)),
    state_at        INTEGER NOT NULL DEFAULT 0,
    watch_until     INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE TABLE router_command (
    id         TEXT    PRIMARY KEY,
    device_id  TEXT    NOT NULL,
    seq        INTEGER NOT NULL DEFAULT 0,
    act        TEXT    NOT NULL,
    args_json  TEXT    NOT NULL DEFAULT '{}' CHECK (json_valid(args_json)),
    actor      TEXT    NOT NULL DEFAULT '',
    state      TEXT    NOT NULL DEFAULT 'queued'
        CHECK (state IN ('queued', 'given', 'waiting', 'started', 'done', 'failed', 'expired', 'cancelled', 'unknown')),
    code       TEXT    NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    taken_at   INTEGER NOT NULL DEFAULT 0,
    closed_at  INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX router_command_device ON router_command (device_id, created_at);
CREATE INDEX router_command_closed ON router_command (device_id, closed_at);
CREATE UNIQUE INDEX router_command_seq ON router_command (device_id, seq) WHERE seq > 0;

-- +goose Down
DROP INDEX router_command_seq;
DROP INDEX router_command_closed;
DROP INDEX router_command_device;
DROP TABLE router_command;
DROP TABLE router;

-- The gate of the owner's routers and the remote sign-ins through it (agent.proto "ROUTER GATE"; internal/panel/routergate).
-- router_gate is at most one row: the node, the gate's domain and what the node said of its gate last. set_at is when this node and
-- domain were chosen: the secret path comes from it. router_login is one sign-in; closed_at = 0 is an open one, and a router has at
-- most one of those. public_key is the router key it was opened for (the router's name comes from it), command_id the
-- router_command that carries login.open, which exists only once the node confirmed the sign-in. No ticket, token, path or name is
-- stored: each is computed from the panel's key. No foreign keys, as in router.

-- +goose Up
CREATE TABLE router_gate (
    one          INTEGER PRIMARY KEY CHECK (one = 1),
    node_id      TEXT    NOT NULL,
    domain       TEXT    NOT NULL,
    caa_required INTEGER NOT NULL CHECK (caa_required IN (0, 1)),
    set_at       INTEGER NOT NULL,
    status_error TEXT    NOT NULL DEFAULT '',
    pin_sha256   TEXT    NOT NULL DEFAULT '',
    routers      INTEGER NOT NULL DEFAULT 0,
    browsers     INTEGER NOT NULL DEFAULT 0,
    status_at    INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE TABLE router_login (
    id          TEXT    PRIMARY KEY,
    device_id   TEXT    NOT NULL,
    public_key  BLOB    NOT NULL CHECK (length(public_key) = 32),
    command_id  TEXT    NOT NULL,
    addrs_json  TEXT    NOT NULL CHECK (json_valid(addrs_json)),
    actor       TEXT    NOT NULL DEFAULT '',
    state       TEXT    NOT NULL DEFAULT 'preparing'
        CHECK (state IN ('preparing', 'asking', 'waiting_consent', 'connecting', 'certificate', 'ready', 'active', 'closed')),
    code        TEXT    NOT NULL DEFAULT '',
    caa_present INTEGER NOT NULL DEFAULT 0 CHECK (caa_present IN (0, 1)),
    created_at  INTEGER NOT NULL,
    asked_at    INTEGER NOT NULL DEFAULT 0,
    ready_at    INTEGER NOT NULL DEFAULT 0,
    closed_at   INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE UNIQUE INDEX router_login_open ON router_login (device_id) WHERE closed_at = 0;
CREATE INDEX router_login_device ON router_login (device_id, created_at);

-- +goose Down
DROP INDEX router_login_device;
DROP INDEX router_login_open;
DROP TABLE router_login;
DROP TABLE router_gate;

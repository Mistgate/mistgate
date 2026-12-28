-- Replacing the panel's SSH key (internal/panel/provision/rotate.go). The new key is the row of panel_ssh_key from the start;
-- panel_ssh_key_rotation keeps the old one, sealed as it was (AAD "panel-ssh-key"), until no live node depends on it. finished_at = 0
-- is a replacement that goes on, and it always has the old key; a finished one never has, its row stays as the last result.
-- held = 1: the database came out of a backup, the owner has to say that the replacement goes on.
--
-- panel_ssh_key_rotation_node are the nodes that had the old key at the start. waiting: the new key is not proven there; cleaning: it
-- is, the old one is still to be removed; done. The owner may finish without the rest: lost (from waiting), old_left (from cleaning).
--
-- Going down is refused while a replacement goes on: it would erase the only key of the nodes that wait.

-- +goose Up
CREATE TABLE panel_ssh_key_rotation (
    id              INTEGER PRIMARY KEY CHECK (id = 1),
    old_key_enc     BLOB    NOT NULL,
    old_public_key  TEXT    NOT NULL,
    old_fingerprint TEXT    NOT NULL,
    new_fingerprint TEXT    NOT NULL,
    started_by      TEXT    NOT NULL,
    started_at      INTEGER NOT NULL,
    held            INTEGER NOT NULL DEFAULT 0 CHECK (held IN (0, 1)),
    finished_at     INTEGER NOT NULL DEFAULT 0,
    CHECK ((finished_at = 0) = (length(old_key_enc) > 0))
) STRICT;
CREATE TABLE panel_ssh_key_rotation_node (
    node_id      TEXT    PRIMARY KEY REFERENCES node(id) ON DELETE CASCADE,
    state        TEXT    NOT NULL CHECK (state IN ('waiting', 'cleaning', 'done', 'lost', 'old_left')),
    error_code   TEXT    NOT NULL DEFAULT '',
    attempts     INTEGER NOT NULL DEFAULT 0,
    attempted_at INTEGER NOT NULL DEFAULT 0,
    next_at      INTEGER NOT NULL DEFAULT 0
) STRICT;

-- +goose Down
CREATE TABLE panel_ssh_key_rotation_down_guard (unfinished INTEGER NOT NULL CHECK (unfinished = 0)) STRICT;
INSERT INTO panel_ssh_key_rotation_down_guard SELECT 1 FROM panel_ssh_key_rotation WHERE finished_at = 0;
DROP TABLE panel_ssh_key_rotation_down_guard;
DROP TABLE panel_ssh_key_rotation_node;
DROP TABLE panel_ssh_key_rotation;

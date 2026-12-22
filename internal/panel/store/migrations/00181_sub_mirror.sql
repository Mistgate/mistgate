-- +goose Up
CREATE TABLE sub_mirror (
    node_id TEXT PRIMARY KEY REFERENCES node (id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE sub_mirror_record (
    mirror_id BLOB NOT NULL CHECK (length(mirror_id) = 32),
    device BLOB NOT NULL CHECK (length(device) = 16),
    format INTEGER NOT NULL CHECK (format BETWEEN 0 AND 5),
    seq INTEGER NOT NULL UNIQUE CHECK (seq > 0),
    issued_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    user_id TEXT NOT NULL,
    token_hash BLOB NOT NULL,
    hwid_hash BLOB,
    content_hash BLOB NOT NULL,
    record BLOB NOT NULL,
    PRIMARY KEY (mirror_id, device, format),
    CHECK (
        format <> 0 OR
        (user_id = '' AND length(token_hash) = 0 AND hwid_hash IS NULL AND length(content_hash) = 0)
    )
) STRICT;

-- +goose Down
DROP TABLE sub_mirror_record;
DROP TABLE sub_mirror;

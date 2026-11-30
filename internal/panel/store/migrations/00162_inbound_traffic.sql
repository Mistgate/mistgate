-- The running total of the traffic a server (inbound) has carried, up and down, for /metrics counters. The panel adds each
-- reliable stats report to it in the same batch that books the buckets, under the same sequence guard, so a replayed report
-- adds nothing. It counts from the update that brought this table, not from the beginning of the server.
-- A table of its own, not columns of inbound: that row is read wide and rewritten by many paths, and this one is touched by
-- every report. The row goes with its server.

-- +goose Up
CREATE TABLE inbound_traffic (
    inbound_id TEXT PRIMARY KEY REFERENCES inbound (id) ON DELETE CASCADE,
    bytes_up   INTEGER NOT NULL DEFAULT 0 CHECK (bytes_up >= 0),
    bytes_down INTEGER NOT NULL DEFAULT 0 CHECK (bytes_down >= 0)
) STRICT, WITHOUT ROWID;

-- +goose Down
DROP TABLE inbound_traffic;

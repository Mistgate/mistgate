-- An idle device whose person has no free place is parked: the nodes do not get its keys (device_park.go). The rest is what
-- the panel needs to know before it takes silence for disuse: when it last heard the statistics of a node, when it last
-- missed some, when a server was switched on, and when AmneziaWG traffic of a server was last seen.

-- +goose Up
ALTER TABLE device ADD COLUMN parked_at INTEGER NOT NULL DEFAULT 0;            -- 0 = the nodes get its keys
ALTER TABLE device ADD COLUMN last_try_at INTEGER NOT NULL DEFAULT 0;          -- a subscription fetch that did not count as use
CREATE INDEX device_parked ON device (id) WHERE parked_at <> 0;
ALTER TABLE node ADD COLUMN stats_at INTEGER NOT NULL DEFAULT 0;               -- the last StatsBatch, by the panel's clock
ALTER TABLE node ADD COLUMN stats_gap_at INTEGER NOT NULL DEFAULT 0;           -- the end of the last gap in them
ALTER TABLE node ADD COLUMN stats_blind_at INTEGER NOT NULL DEFAULT 0;         -- the end of the last gap longer than a day
-- The panel before this version kept the start of a connection as its last use, and the hourly counters that know better live
-- a week. So the silence from before the update proves nothing: every node there is waits a whole idle term.
UPDATE node SET stats_blind_at = strftime('%s', 'now');
ALTER TABLE inbound ADD COLUMN enabled_at INTEGER NOT NULL DEFAULT 0;          -- when it was created or last switched on
ALTER TABLE inbound_traffic ADD COLUMN used_at INTEGER NOT NULL DEFAULT 0;     -- the last traffic from a device
ALTER TABLE inbound_traffic ADD COLUMN blind_at INTEGER NOT NULL DEFAULT 0;    -- the end of the last week without any

-- +goose Down
ALTER TABLE inbound_traffic DROP COLUMN blind_at;
ALTER TABLE inbound_traffic DROP COLUMN used_at;
ALTER TABLE inbound DROP COLUMN enabled_at;
ALTER TABLE node DROP COLUMN stats_blind_at;
ALTER TABLE node DROP COLUMN stats_gap_at;
ALTER TABLE node DROP COLUMN stats_at;
DROP INDEX device_parked;
ALTER TABLE device DROP COLUMN last_try_at;
ALTER TABLE device DROP COLUMN parked_at;

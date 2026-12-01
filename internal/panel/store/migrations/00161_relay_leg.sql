-- The address family of a relay's leg between the entry and the exit (relay.proto Relay.leg): the entry may reach the exit's
-- server over IPv4 (what every relay did until now) or over IPv6, while people still connect to the entry as before. 'auto'
-- is IPv4 for now.
-- The address itself is not stored: the panel takes the exit's IPv6 entry when it is on, else the doctor's stable address, and
-- the leg check proves that this entry reaches it.

-- +goose Up
ALTER TABLE relay ADD COLUMN leg TEXT NOT NULL DEFAULT 'auto' CHECK (leg IN ('auto', 'ipv4', 'ipv6'));

-- +goose Down
ALTER TABLE relay DROP COLUMN leg;

-- The family the leg of a relay uses now (relay.proto Relay.active_leg) and the owner's option to let the panel take an
-- automatic move back (Relay.leg_return). For a pinned leg ('ipv4', 'ipv6') the family is the owner's word; for 'auto' it is
-- what the panel last chose, which only a move of the panel changes (store.MoveRelayLeg). Every relay keeps the family it had:
-- an 'auto' relay is IPv4, a relay pinned to IPv6 is '6'.

-- +goose Up
ALTER TABLE relay ADD COLUMN active_leg TEXT NOT NULL DEFAULT '4' CHECK (active_leg IN ('4', '6'));
UPDATE relay SET active_leg = '6' WHERE leg = 'ipv6';
ALTER TABLE relay ADD COLUMN leg_return INTEGER NOT NULL DEFAULT 0 CHECK (leg_return IN (0, 1));

-- +goose Down
-- A relay the panel moved to IPv6 stays on IPv6: it becomes pinned, as the older panel knows no other way to say it.
UPDATE relay SET leg = 'ipv6' WHERE leg = 'auto' AND active_leg = '6';
ALTER TABLE relay DROP COLUMN leg_return;
ALTER TABLE relay DROP COLUMN active_leg;

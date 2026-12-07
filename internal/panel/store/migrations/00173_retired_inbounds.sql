-- A node that was retired before RetireNode deleted its inbounds still holds rows that can never be applied, and they kept
-- their profiles from being deleted (profile_deployed named a retired node). Clear them once, with the stats tombstone a
-- deleted inbound gets (DeleteInbound), so old installs follow the same rule as new ones. Relays go with the inbounds by
-- their foreign key. No schema changes.

-- +goose Up
INSERT OR REPLACE INTO node_inbound_stats_tombstone (node_id, inbound_id, protocol)
SELECT i.node_id, i.id, p.protocol
FROM inbound i JOIN profile p ON p.id = i.profile_id JOIN node n ON n.id = i.node_id
WHERE n.state = 'retired';
DELETE FROM inbound WHERE node_id IN (SELECT id FROM node WHERE state = 'retired');

-- +goose Down
-- The rows were not deployments and cannot be restored; nothing to do.

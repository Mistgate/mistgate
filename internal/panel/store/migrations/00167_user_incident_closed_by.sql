-- Why an incident of a person closed (store/user_incident.go): only a recovery is told to the person ("restored", an edit of the
-- message that said there was a problem). The other ends close without a word, and no later reading of the alerts may turn
-- one of them into "restored". '' = closed before this column existed (never told).
--   recovered: a node of the incident worked for the recovery time; inactive: the person is no longer active;
--   retired: every node of the incident left the fleet; silent: no node had a down alert for an hour or more, and nothing
--   said the node was back (the panel was blind when its last alert ended).
--
-- health_alert is read by node: the incident detector asks for the down alerts of the nodes of every open incident, and of the
-- servers of every person with a chat. The unique index of the active alerts starts with the kind, and the other one is
-- partial, so an ended alert of a node was found by a scan. The edit rows look at the incidents that closed in the last hour.

-- +goose Up
ALTER TABLE user_incident ADD COLUMN closed_by TEXT NOT NULL DEFAULT '' CHECK (closed_by IN ('', 'recovered', 'inactive', 'retired', 'silent'));
CREATE INDEX health_alert_node ON health_alert (node_id, kind, resolved_at);
CREATE INDEX user_incident_resolved ON user_incident (resolved_at) WHERE resolved_at > 0;

-- +goose Down
DROP INDEX user_incident_resolved;
DROP INDEX health_alert_node;
ALTER TABLE user_incident DROP COLUMN closed_by;

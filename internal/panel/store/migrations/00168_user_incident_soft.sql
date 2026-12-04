-- A soft incident (soft = 1) is the notice to a person who is not affected but whose group (scope "group") or fleet (scope "all")
-- has an affected person: "access may be interrupted", later edited to "restored" like the affected one's. nodes_json is '[]'.
-- A person has at most one open incident of each kind (the index below). closed_by of a soft one: recovered (an incident that
-- covered the person ended by a recovery: told "restored"), silent (the person became affected, or none of those incidents
-- recovered: closed without a word), inactive.

-- +goose Up
ALTER TABLE user_incident ADD COLUMN soft INTEGER NOT NULL DEFAULT 0 CHECK (soft IN (0, 1));
DROP INDEX user_incident_open;
CREATE UNIQUE INDEX user_incident_open ON user_incident (user_id, soft) WHERE resolved_at = 0;

-- +goose Down
DROP INDEX user_incident_open;
DELETE FROM user_incident WHERE soft = 1;
CREATE UNIQUE INDEX user_incident_open ON user_incident (user_id) WHERE resolved_at = 0;
ALTER TABLE user_incident DROP COLUMN soft;

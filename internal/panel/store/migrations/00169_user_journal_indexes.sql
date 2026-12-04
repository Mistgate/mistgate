-- The retention of the journal (store/user_journal.go) reads by age and by what points at a row, and must not scan the journal to do it.
--   * user_incident_notice: an incident points at its message by notice_id; the purge keeps the message of an open incident, and of
--     one that closed lately (the edit "restored" is made from it), so it asks the incident table by that column, per candidate row.
--   * user_notice_app_old: the notices of the app alone (channels = 2) never finish, so they are found by age; only the unfinished
--     rows of that one channel are in the index, which is a small part of the journal.

-- +goose Up
CREATE INDEX user_incident_notice ON user_incident (notice_id) WHERE notice_id IS NOT NULL;
CREATE INDEX user_notice_app_old ON user_notice (created_at) WHERE done_at = 0 AND channels = 2;

-- +goose Down
DROP INDEX user_notice_app_old;
DROP INDEX user_incident_notice;

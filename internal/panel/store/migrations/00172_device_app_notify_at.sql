-- The time a device switched the notifications of the app on (0: not on), so that an incident that began before it is not told to the
-- person. A device that is on already has the time it was made, the closest there is.
-- device_app_notify holds just the devices an incident can be told to (store/user_incident.go): with none, the tick's
-- question "does anyone have the app" is one probe, not a walk of the table. The condition is the one of the queries, word for word,
-- or SQLite will not use it.

-- +goose Up
ALTER TABLE device ADD COLUMN app_notify_at INTEGER NOT NULL DEFAULT 0;
UPDATE device SET app_notify_at = created_at WHERE app_notify = 'on';
CREATE INDEX device_app_notify ON device (user_id, app_notify_at) WHERE app_notify = 'on' AND key_hash IS NOT NULL AND revoked_at IS NULL;

-- +goose Down
DROP INDEX device_app_notify;
ALTER TABLE device DROP COLUMN app_notify_at;

-- +goose Up
ALTER TABLE device ADD COLUMN app_notify TEXT NOT NULL DEFAULT '' CHECK (app_notify IN ('', 'on', 'off'));
-- app_text: the text for the app made by the people tick; NULL = not made yet, '' = nothing to show.
ALTER TABLE user_notice ADD COLUMN app_text TEXT;
CREATE INDEX user_notice_app_render ON user_notice (created_at) WHERE app_text IS NULL AND (channels & 2) <> 0 AND kind IN ('broadcast', 'incident_all_down', 'incident_primary_down', 'torrent');
CREATE TABLE user_notice_taken (
    notice_id TEXT NOT NULL REFERENCES user_notice (id) ON DELETE CASCADE,
    device_id TEXT NOT NULL REFERENCES device (id) ON DELETE CASCADE,
    PRIMARY KEY (notice_id, device_id)
) STRICT, WITHOUT ROWID;
-- +goose StatementBegin
CREATE TRIGGER user_notice_taken_insert AFTER INSERT ON user_notice_taken
BEGIN
    UPDATE user_notice SET app_taken_count = app_taken_count + 1 WHERE id = NEW.notice_id;
END;
-- +goose StatementEnd

-- +goose Down
DROP INDEX user_notice_app_render;
ALTER TABLE user_notice DROP COLUMN app_text;
DROP TRIGGER user_notice_taken_insert;
DROP TABLE user_notice_taken;
ALTER TABLE device DROP COLUMN app_notify;

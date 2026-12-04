-- +goose Up
ALTER TABLE device ADD COLUMN app_notify TEXT NOT NULL DEFAULT '' CHECK (app_notify IN ('', 'on', 'off'));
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
DROP TRIGGER user_notice_taken_insert;
DROP TABLE user_notice_taken;
ALTER TABLE device DROP COLUMN app_notify;

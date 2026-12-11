-- +goose Up
DROP INDEX user_notice_app_render;
CREATE INDEX user_notice_app_render ON user_notice (created_at) WHERE app_text IS NULL AND (channels & 2) <> 0 AND kind IN ('broadcast', 'incident_all_down', 'incident_key_down', 'incident_primary_down', 'torrent');

-- +goose Down
DROP INDEX user_notice_app_render;
CREATE INDEX user_notice_app_render ON user_notice (created_at) WHERE app_text IS NULL AND (channels & 2) <> 0 AND kind IN ('broadcast', 'incident_all_down', 'incident_primary_down', 'torrent');

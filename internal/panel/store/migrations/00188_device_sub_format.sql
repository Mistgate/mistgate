-- The format a link device last took its subscription in (plugin.ClientFormat: "uri-list", "mihomo-yaml", "xray-json",
-- "singbox"). The admin's user card says from it which servers the app does not get. '' = not known yet, and always so for the
-- shared place: the apps there differ, and the last of them says nothing about the others.

-- +goose Up
ALTER TABLE device ADD COLUMN sub_format TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE device DROP COLUMN sub_format;

-- +goose Up
ALTER TABLE inbound ADD COLUMN dns_check_json TEXT;

-- +goose Down
ALTER TABLE inbound DROP COLUMN dns_check_json;

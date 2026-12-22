-- One new built-in: Mistgate resolver. The address a person gets depends on their nodes (the node's own resolver,
-- DnsPreset.node_resolver, decided by the panel); Quad9 and Cloudflare are the servers until it can be given. Listed
-- first. Nobody is moved onto it (users, groups, the default and the offers keep their presets); the owner picks it where
-- it is wanted. If a custom preset already took the name, the built-in gets a suffix instead of failing the migration.
-- Description: Russian, newline, English; the Chinese and English names live in the code, keyed by id.

-- +goose Up
INSERT INTO dns_preset (id, name, description, builtin, servers, split, ipv4_only, split_direct, preferred_transport, block_ads, sort, created_at, updated_at)
SELECT 'dns_builtin_node',
 CASE WHEN EXISTS (SELECT 1 FROM dns_preset WHERE name = 'Резолвер Mistgate' COLLATE NOCASE) THEN 'Резолвер Mistgate (встроенный)' ELSE 'Резолвер Mistgate' END,
 'Нода сама находит адреса сайтов. Quad9 и Cloudflare остаются в запасе' || char(10) || 'The node finds the addresses of sites itself. Quad9 and Cloudflare stay as a backup',
 1, '[{"variant":"quad9/standard"},{"variant":"cloudflare/standard"}]', '[]', 0, 0, 'plain', 0, 5, strftime('%s', 'now'), strftime('%s', 'now');

-- +goose Down
-- Whoever used the preset falls back to the default, as when a preset is deleted.
UPDATE user SET dns_preset_id = NULL WHERE dns_preset_id = 'dns_builtin_node';
UPDATE user_group SET dns_preset_id = NULL WHERE dns_preset_id = 'dns_builtin_node';
DELETE FROM setting WHERE k = 'dns.default_preset' AND v = 'dns_builtin_node';
DELETE FROM node_dns_option WHERE preset_id = 'dns_builtin_node';
DELETE FROM user_node_dns WHERE preset_id = 'dns_builtin_node';
DELETE FROM link_dns_option WHERE preset_id = 'dns_builtin_node';
DELETE FROM user_link_dns WHERE preset_id = 'dns_builtin_node';
DELETE FROM dns_preset WHERE id = 'dns_builtin_node';

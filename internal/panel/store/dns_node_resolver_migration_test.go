//go:build !js

package store

import (
	"context"
	"testing"
)

// 00185 adds the built-in "Mistgate resolver", listed first, on a new database and on one that is upgraded. Nobody is moved
// onto it, and a custom preset that has its name keeps it.
func TestDNSNodeResolverMigration(t *testing.T) {
	ctx := context.Background()
	const id = "dns_builtin_node"
	s := openTemp(t)
	d := s.DNS()
	first := func() DNSPreset {
		t.Helper()
		all, err := d.List(ctx)
		if err != nil || len(all) == 0 {
			t.Fatal(err)
		}
		return all[0]
	}
	r := first()
	if r.ID != id || r.Name != "Резолвер Mistgate" || !r.Builtin || r.BlockAds || r.BlockMax || r.TorrentDirect || r.SplitDirect || r.IPv4Only || r.Transport != "plain" ||
		r.SplitJSON != "[]" || r.ServersJSON != `[{"variant":"quad9/standard"},{"variant":"cloudflare/standard"}]` ||
		r.Description != "Нода сама находит адреса сайтов. Quad9 и Cloudflare остаются в запасе\nThe node finds the addresses of sites itself. Quad9 and Cloudflare stay as a backup" {
		t.Errorf("a new database: %+v", r)
	}

	p := cnProvider(t, s)
	if _, err := p.DownTo(ctx, 184); err != nil {
		t.Fatalf("down to 184: %v", err)
	}
	execT(t, s, `INSERT INTO dns_preset (id, name, builtin, servers, split, created_at, updated_at) VALUES ('dns_own', 'Резолвер Mistgate', 0, '[]', '[]', 1, 1)`)
	execT(t, s, `INSERT INTO user_group (id, name, created_at, dns_preset_id) VALUES ('grp_a', 'a', 1, 'dns_own')`)
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("up: %v", err)
	}
	if r := first(); r.ID != id || r.Name != "Резолвер Mistgate (встроенный)" {
		t.Errorf("upgraded: %+v", r)
	}
	if own, err := d.Get(ctx, "dns_own"); err != nil || own.Name != "Резолвер Mistgate" {
		t.Errorf("the owner's preset: %+v %v", own, err)
	}
	if l, err := d.Lookup(ctx); err != nil || l.DefaultID != DNSBuiltinDefaultID {
		t.Errorf("default = %q %v", l.DefaultID, err)
	}
	var moved int
	if err := s.R.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM user_group WHERE dns_preset_id = ?1) + (SELECT count(*) FROM link_dns_option WHERE preset_id = ?1)
		+ (SELECT count(*) FROM node_dns_option WHERE preset_id = ?1)`, id).Scan(&moved); err != nil || moved != 0 {
		t.Errorf("moved onto it: %d %v", moved, err)
	}

	// Back with the preset assigned everywhere it can be: nothing keeps pointing at it.
	fixtureInbound(t, s, "a")
	execT(t, s, `INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at, dns_preset_id) VALUES ('usr_a', 'u', 'grp_a', 1, x'01', x'02', 1, ?)`, id)
	execT(t, s, `UPDATE user_group SET dns_preset_id = ? WHERE id = 'grp_a'`, id)
	execT(t, s, `INSERT INTO setting (k, v) VALUES ('dns.default_preset', ?)`, id)
	execT(t, s, `INSERT INTO node_dns_option (node_id, preset_id, position, is_default) VALUES ('nod_a', ?, 0, 1)`, id)
	execT(t, s, `INSERT INTO user_node_dns (user_id, node_id, preset_id, updated_at) VALUES ('usr_a', 'nod_a', ?, 1)`, id)
	execT(t, s, `INSERT INTO link_dns_option (preset_id, position, is_default) VALUES (?, 0, 1)`, id)
	execT(t, s, `INSERT INTO user_link_dns (user_id, preset_id, updated_at) VALUES ('usr_a', ?, 1)`, id)
	if _, err := p.DownTo(ctx, 184); err != nil {
		t.Fatalf("down with the preset in use: %v", err)
	}
	var left int
	if err := s.R.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM user WHERE dns_preset_id = ?1) + (SELECT count(*) FROM user_group WHERE dns_preset_id = ?1)
		+ (SELECT count(*) FROM setting WHERE v = ?1) + (SELECT count(*) FROM node_dns_option WHERE preset_id = ?1) + (SELECT count(*) FROM user_node_dns WHERE preset_id = ?1)
		+ (SELECT count(*) FROM link_dns_option WHERE preset_id = ?1) + (SELECT count(*) FROM user_link_dns WHERE preset_id = ?1)
		+ (SELECT count(*) FROM dns_preset WHERE id = ?1)`, id).Scan(&left); err != nil || left != 0 {
		t.Errorf("left behind: %d %v", left, err)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
}

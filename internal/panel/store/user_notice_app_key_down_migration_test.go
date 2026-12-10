//go:build !js

package store

import (
	"context"
	"strings"
	"testing"
)

func TestUserNoticeAppKeyDownMigration(t *testing.T) {
	ctx := context.Background()
	s, p := openProvider(t)
	check := func(want bool) {
		t.Helper()
		var sql string
		if err := s.W.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE name = 'user_notice_app_render'`).Scan(&sql); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(sql, "'incident_key_down'") != want {
			t.Fatalf("index: %s", sql)
		}
	}
	if _, err := p.UpTo(ctx, 174); err != nil {
		t.Fatal(err)
	}
	check(false)
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	check(true)
	if _, err := p.DownTo(ctx, 174); err != nil {
		t.Fatal(err)
	}
	check(false)
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	check(true)
}

//go:build !js

package app

import (
	"context"
	"crypto/sha256"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/fleet"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// An app's fetch through the assembled panel leaves a snapshot, and the work each edition runs by itself revokes it.
func TestMirrorSnapshotsAreKeptAndRevoked(t *testing.T) {
	for name, c := range map[string]struct {
		remote fleet.Remote
		sweep  func(t *testing.T, p *Panel, done func() bool)
	}{
		"edge": {&edgeTickRemote{}, func(t *testing.T, p *Panel, done func() bool) {
			at := time.Date(2026, 12, 22, 12, 4, 0, 0, time.UTC)
			if err := p.EdgeTick(context.Background(), at); err != nil || done() {
				t.Fatalf("minute 4: %v, revoked %v", err, done())
			}
			if err := p.EdgeTick(context.Background(), at.Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
		}},
		"vps": {nil, func(t *testing.T, p *Panel, done func() bool) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			for _, job := range p.BackgroundJobs {
				if job.Name == "mirrors" {
					go job.Run(ctx) // the first sweep is at once, not after the first ten minutes
				}
			}
			for range 200 {
				if done() {
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			p := buildEdgeTickPanel(t, c.remote)
			now := time.Now().UTC()
			nodeID := addSilentNodeA(t, p, now)
			const token = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQ"
			hash := sha256.Sum256([]byte(token))
			if err := p.Store.Access().CreateGroup(ctx, store.AccessGroup{ID: "grp_m", Name: "m", CreatedAt: now}); err != nil {
				t.Fatal(err)
			}
			if err := p.Store.Access().CreateUser(ctx, store.AccessUser{
				ID: "usr_m", Name: "bob", GroupID: "grp_m", Status: "active", AppHapp: true, AllNodes: true, QuotaReset: "none",
				PeriodStart: now, DeviceLimit: 5, SubTokenHash: hash[:], SubTokenEnc: []byte("sealed"), CreatedAt: now,
			}, store.AccessDevice{}, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := p.Store.W.ExecContext(ctx, `INSERT INTO sub_mirror (node_id, created_at) VALUES (?, 1)`, nodeID); err != nil {
				t.Fatal(err)
			}
			count := func(where string) (n int) {
				if err := p.Store.R.QueryRowContext(ctx, `SELECT count(*) FROM sub_mirror_record WHERE `+where).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			req := httptest.NewRequest("GET", "https://example.com/sub/"+token, nil)
			req.Header.Set("User-Agent", "Happ/3.0")
			rec := httptest.NewRecorder()
			p.Handler.ServeHTTP(rec, req)
			if rec.Code != 200 || count("format <> 0") != 1 {
				t.Fatalf("the fetch answered %d and left %d snapshots", rec.Code, count("format <> 0"))
			}
			if _, err := p.Store.W.ExecContext(ctx, `UPDATE user SET disabled = 1, status = 'disabled' WHERE id = 'usr_m'`); err != nil {
				t.Fatal(err)
			}
			done := func() bool { return count("format = 0") == 1 && count("format <> 0") == 0 }
			c.sweep(t, p, done)
			if !done() {
				t.Fatal("the snapshot was not revoked")
			}
		})
	}
}

//go:build !js

package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A write that requires the files it was decided on, or a draft, writes nothing once the site has moved on.
func TestDecoyWritesLandOnWhatWasExpected(t *testing.T) {
	ctx, now := context.Background(), time.Now()
	s := openTemp(t)
	seen, newer, late := siteBundle(t, "seen"), siteBundle(t, "newer"), siteBundle(t, "late")
	site := newSite(t, s, "tea", seen, DecoyStateDraft)
	// saved again after the owner looked at "seen"
	if _, _, _, err := s.AddDecoySiteVersion(WithDecoyDraft(ctx), now, site.ID, newer, "tok"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetDecoySiteReady(WithDecoyBundle(ctx, seen.Hash()), now, site.ID, true, "tok"); !errors.Is(err, ErrDecoySiteChanged) {
		t.Fatalf("ready over other files: %v", err)
	}
	if got, _ := s.DecoySite(ctx, site.ID); got.State != DecoyStateDraft {
		t.Fatalf("the refused write made the site %s", got.State)
	}
	if _, err := s.SetDecoySiteReady(WithDecoyBundle(ctx, newer.Hash()), now, site.ID, true, "tok"); err != nil {
		t.Fatal(err)
	}
	// a draft save that was let through before the site became ready
	if _, _, _, err := s.AddDecoySiteVersion(WithDecoyDraft(ctx), now, site.ID, late, "tok"); !errors.Is(err, ErrDecoySiteNotDraft) {
		t.Fatalf("a draft save on a ready site: %v", err)
	}
	if got, _ := s.DecoySite(ctx, site.ID); got.BundleHash != newer.Hash() {
		t.Fatal("the refused draft save changed the files")
	}
	if err := s.SetPanelDecoySource(WithDecoyBundle(ctx, seen.Hash()), "site:"+site.ID); !errors.Is(err, ErrDecoySiteChanged) {
		t.Fatalf("panel assignment over other files: %v", err)
	}
	node, _ := fixtureInbound(t, s, "a")
	if _, err := s.AssignDecoySite(WithDecoyBundle(ctx, seen.Hash()), site.ID, []string{node}); !errors.Is(err, ErrDecoySiteChanged) {
		t.Fatalf("assignment over other files: %v", err)
	}
	if _, _, _, err := s.RevertDecoySite(WithDecoyBundle(ctx, seen.Hash()), now, site.ID, 1, "tok"); !errors.Is(err, ErrDecoySiteChanged) {
		t.Fatalf("revert over other files: %v", err)
	}
	if _, err := s.AssignDecoySite(WithDecoyBundle(ctx, newer.Hash()), site.ID, []string{node}); err != nil {
		t.Fatal(err)
	}
}

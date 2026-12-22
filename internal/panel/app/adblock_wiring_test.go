//go:build !js

package app

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/store"
)

type adblockSink struct{ calls []string }

func (s *adblockSink) SetDataFile(name string, data []byte) {
	s.calls = append(s.calls, "serve "+name+" "+string(data))
}

func (s *adblockSink) StateChanged() { s.calls = append(s.calls, "state changed") }

// The lists are needed while a node has the resolver on and an agent that blocks; a built list is served and then the
// nodes are sent their settings again.
func TestAdblockWiring(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "panel.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	sink := &adblockSink{}
	cfg := adblockConfig(st, sink, sink)

	needed := func(want bool, what string) {
		t.Helper()
		if got, err := cfg.Needed(ctx); err != nil || got != want {
			t.Fatalf("%s: needed = %v, %v", what, got, err)
		}
	}
	hello := func(session uint64, caps ...string) {
		t.Helper()
		if _, _, err := st.NodeHello(ctx, "nod_a", session, store.HelloInfo{Instance: "one", Caps: caps}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	resolver := func(on bool) {
		t.Helper()
		if _, err := st.UpdateNode(ctx, "nod_a", store.NodePatch{NodeResolver: &on}); err != nil {
			t.Fatal(err)
		}
	}
	needed(false, "no node")
	if _, err := st.W.ExecContext(ctx, `INSERT INTO node (id, name, address, state, created_at) VALUES ('nod_a', 'a', 'a.example.com', 'pending', 1)`); err != nil {
		t.Fatal(err)
	}
	hello(1, agentcap.NodeResolver)
	resolver(true)
	needed(false, "an agent that does not block")
	hello(2, agentcap.NodeResolver, agentcap.ResolverBlock)
	needed(true, "a blocking agent")
	resolver(false)
	needed(false, "the resolver off")

	cfg.Publish([]byte("list"))
	if want := []string{"serve mistgate-adblock-data-any list", "state changed"}; !slices.Equal(sink.calls, want) {
		t.Fatalf("publish did %q, want %q", sink.calls, want)
	}
}

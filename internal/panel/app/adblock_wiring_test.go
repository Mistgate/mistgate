//go:build !js

package app

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/dns"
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

// The rules DnsService saves are cleaned as the names of the lists are, ask for a build at once and are what the lists are
// built with. A panel that builds no list saves none.
func TestAdblockOwnersRules(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "panel.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	save := func(s *dns.Service, version string) error {
		_, err := s.SetResolverRules(ctx, connect.NewRequest(&adminv1.SetResolverRulesRequest{Version: version, Rules: &adminv1.ResolverRules{
			Block: []string{"https://Ads.Example/x"}, Allow: []string{"ok.example."},
		}}))
		return err
	}
	read := func(s *dns.Service) *adminv1.GetResolverRulesResponse {
		t.Helper()
		r, err := s.GetResolverRules(ctx, connect.NewRequest(&adminv1.GetResolverRulesRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return r.Msg
	}

	none := dns.New(st)
	(&core{}).resolverRules(none)
	if r := read(none); r.Supported || connect.CodeOf(save(none, r.Version)) != connect.CodeFailedPrecondition {
		t.Fatalf("without blocking: %v", r)
	}

	builds := 0
	s := dns.New(st)
	(&core{reloadBlocklist: func() { builds++ }}).resolverRules(s)
	r := read(s)
	if err := save(s, r.Version); err != nil || !r.Supported || builds != 1 {
		t.Fatalf("save: %v, supported %v, %d builds asked", err, r.Supported, builds)
	}
	sink := &adblockSink{}
	rules, err := adblockConfig(st, sink, sink).Rules(ctx)
	if err != nil || !slices.Equal(rules.Block, []string{"ads.example"}) || !slices.Equal(rules.Allow, []string{"ok.example"}) {
		t.Fatalf("the lists are built with %v, %v", rules, err)
	}
}

// A panel with a data directory gives DnsService its lists; one without answers that it has none.
func TestAdblockListsReachDnsService(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "panel.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	for _, dir := range []string{"", t.TempDir()} {
		k := &core{base: base{c: Config{DataDir: dir}, st: st}}
		k.addAdblock()
		s := dns.New(st)
		k.resolverRules(s)
		r, err := s.GetAdblockLists(ctx, connect.NewRequest(&adminv1.GetAdblockListsRequest{}))
		if dir == "" {
			if connect.CodeOf(err) != connect.CodeUnimplemented {
				t.Errorf("without a data directory: %v", err)
			}
		} else if err != nil || len(r.Msg.Lists) != 2 {
			t.Errorf("with one: %v, %v", r, err)
		}
	}
}

package fleet

import (
	"strings"
	"testing"

	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The digest of the ad block list is sent only to an agent that blocks, on a node with the resolver on; every other node
// keeps its settings and their signature. A new digest wakes the recompute once, the same one again does not.
func TestResolverBlocklistSetting(t *testing.T) {
	f := &Fleet{kick: make(chan struct{}, 1)}
	on := store.NodeRow{DialTimeoutS: 30, CountryCode: "DE", AwgBackend: "userspace", NodeResolver: true}
	off := on
	off.NodeResolver = false
	blocking := []string{agentcap.NodeResolver, agentcap.ResolverBlock}
	older := []string{agentcap.NodeResolver}
	cases := []struct {
		name string
		node store.NodeRow
		caps []string
	}{{"an agent without resolver-block/1", on, older}, {"an old agent", on, nil}, {"a node with the resolver off", off, blocking}}
	var before []string
	for _, c := range cases {
		before = append(before, settingsSig(f.nodeSettings(c.node, c.caps)))
	}
	plain := settingsSig(f.nodeSettings(on, blocking))

	woken := func() bool {
		select {
		case <-f.kick:
			return true
		default:
			return false
		}
	}
	f.SetResolverBlocklist(testNetworkSHA)
	if !woken() {
		t.Fatal("a new digest did not wake the recompute")
	}
	f.SetResolverBlocklist(testNetworkSHA)
	if woken() {
		t.Fatal("the same digest woke the recompute")
	}
	for i, c := range cases {
		s := f.nodeSettings(c.node, c.caps)
		if s.ResolverBlocklistSha256 != "" || settingsSig(s) != before[i] {
			t.Errorf("%s: digest %q, signature %q want %q", c.name, s.ResolverBlocklistSha256, settingsSig(s), before[i])
		}
	}
	s := f.nodeSettings(on, blocking)
	sig := settingsSig(s)
	if s.ResolverBlocklistSha256 != testNetworkSHA || sig == plain {
		t.Fatalf("a blocking agent: digest %q, signature %q", s.ResolverBlocklistSha256, sig)
	}
	f.SetResolverBlocklist(strings.Repeat("a", 64))
	if !woken() || settingsSig(f.nodeSettings(on, blocking)) == sig {
		t.Fatal("another digest did not change the signature")
	}
}

// A connected node is told the new digest with a settings-only delta.
func TestResolverBlocklistReachesALiveNode(t *testing.T) {
	x, a := newL3Env(t)
	on := true
	if _, err := x.st.UpdateNode(x.ctx, a.nodeID, store.NodePatch{NodeResolver: &on}); err != nil {
		t.Fatal(err)
	}
	c, _, initial := connectCaps(a, "block", agentcap.NodeResolver, agentcap.ResolverBlock)
	if initial.Settings == nil || initial.Settings.ResolverBlocklistSha256 != "" {
		t.Fatalf("initial settings = %v", initial.Settings)
	}
	x.f.SetResolverBlocklist(testNetworkSHA)
	delta := c.desired()
	if delta.Settings == nil || delta.Settings.ResolverBlocklistSha256 != testNetworkSHA || len(delta.Inbounds) != 0 {
		t.Fatalf("delta = %v", delta)
	}
}

package fleet

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/store"
	panelupdate "github.com/mistgate/mistgate/internal/panel/update"
)

// listServer is the real updates module of a panel without a bundle: what serves the list is what names its digest.
func listServer(t *testing.T, e *env) *panelupdate.Service {
	t.Helper()
	upd, err := panelupdate.New(e.st, e.f, nil, panelupdate.Config{StepUp: func(context.Context) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	e.f.SetUpdates(upd)
	return upd
}

// servedSHA is the digest of what a node gets now when it asks for the list.
func servedSHA(t *testing.T, upd *panelupdate.Service, nodeID string) string {
	t.Helper()
	sum := sha256.New()
	if err := upd.Serve(context.Background(), nodeID, panelupdate.BlocklistFile, 0, func(chunk []byte, _ uint64) error {
		sum.Write(chunk)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// The digest of the ad block list is sent only to an agent that blocks, on a node with the resolver on, and only while the
// file it names is served; every other node keeps its settings and their signature.
func TestResolverBlocklistSetting(t *testing.T) {
	e := newCoreEnv(t)
	upd := listServer(t, e) // a panel that was just started: nothing is built yet
	on := store.NodeRow{DialTimeoutS: 30, CountryCode: "DE", AwgBackend: "userspace", NodeResolver: true}
	off := on
	off.NodeResolver = false
	blocking := []string{agentcap.NodeResolver, agentcap.ResolverBlock}
	others := []struct {
		name string
		node store.NodeRow
		caps []string
	}{{"an agent without resolver-block/1", on, []string{agentcap.NodeResolver}}, {"an old agent", on, nil}, {"a node with the resolver off", off, blocking}}
	var before []string
	for _, c := range others {
		before = append(before, settingsSig(e.f.nodeSettings(c.node, c.caps)))
	}
	empty := e.f.nodeSettings(on, blocking)
	if empty.ResolverBlocklistSha256 != "" {
		t.Fatalf("a digest of a list that is not served: %q", empty.ResolverBlocklistSha256)
	}

	last := settingsSig(empty)
	for _, list := range []string{"one", "two"} {
		upd.SetDataFile(panelupdate.BlocklistFile, []byte(list))
		s := e.f.nodeSettings(on, blocking)
		if sha := s.ResolverBlocklistSha256; sha == "" || sha != servedSHA(t, upd, "nod_a") || settingsSig(s) == last {
			t.Fatalf("list %q: digest %q, signature %q", list, sha, settingsSig(s))
		}
		last = settingsSig(s)
		for i, c := range others {
			s := e.f.nodeSettings(c.node, c.caps)
			if s.ResolverBlocklistSha256 != "" || settingsSig(s) != before[i] {
				t.Errorf("%s: digest %q, signature %q want %q", c.name, s.ResolverBlocklistSha256, settingsSig(s), before[i])
			}
		}
	}
}

// A connected node is told the new digest with a settings-only delta, and the file it can then fetch has that digest.
func TestResolverBlocklistReachesALiveNode(t *testing.T) {
	x, a := newL3Env(t)
	upd := listServer(t, x.env)
	on := true
	if _, err := x.st.UpdateNode(x.ctx, a.nodeID, store.NodePatch{NodeResolver: &on}); err != nil {
		t.Fatal(err)
	}
	c, _, initial := connectCaps(a, "block", agentcap.NodeResolver, agentcap.ResolverBlock)
	if initial.Settings == nil || initial.Settings.ResolverBlocklistSha256 != "" {
		t.Fatalf("initial settings = %v", initial.Settings)
	}
	upd.SetDataFile(panelupdate.BlocklistFile, []byte("the list"))
	x.f.StateChanged()
	delta := c.desired()
	if delta.Settings == nil || len(delta.Inbounds) != 0 {
		t.Fatalf("delta = %v", delta)
	}
	if sha := delta.Settings.ResolverBlocklistSha256; sha == "" || sha != servedSHA(t, upd, a.nodeID) {
		t.Fatalf("told %q, served %q", sha, servedSHA(t, upd, a.nodeID))
	}
}

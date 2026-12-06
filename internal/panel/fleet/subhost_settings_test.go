package fleet

import (
	"strings"
	"testing"
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// A host's role reaches its agent only, and only one with sub-host/1; nobody else's settings or signature change, and the
// signature holds the role's hash, never the bridge path.
func TestSubHostRoleInNodeSettings(t *testing.T) {
	host := store.NodeRow{ID: "nod_host", DialTimeoutS: 30, CountryCode: "DE", AwgBackend: "userspace"}
	other := store.NodeRow{ID: "nod_other", DialTimeoutS: 30, CountryCode: "DE", AwgBackend: "userspace"}
	capable := []string{agentcap.SubHost}
	f := &Fleet{}
	base := settingsSig(f.nodeSettings(host, capable))

	const path = "/sub-host-bridge-path-0123"
	role := &agentv1.SubHostRole{Names: []string{"sub.example.com"}, Path: path, SiteName: "de1.example.com"}
	f.SetSubHostSettings(map[string]*agentv1.SubHostRole{host.ID: role}, nil)
	s := f.nodeSettings(host, capable)
	if s.GetSubHost().GetPath() != path {
		t.Fatalf("the host's agent got %+v", s.GetSubHost())
	}
	sig := settingsSig(s)
	if sig == base || strings.Contains(sig, path) || !strings.Contains(sig, "|sub-host=") {
		t.Fatalf("signature %q", sig)
	}
	if got := f.nodeSettings(host, nil); got.SubHost != nil || settingsSig(got) != base {
		t.Fatal("an agent without sub-host/1 must get no role")
	}
	if got := f.nodeSettings(other, capable); got.SubHost != nil || settingsSig(got) != base {
		t.Fatal("another node must get no role")
	}
	role.Path = "/changed" // the fleet keeps its own copy for what it sends
	if f.nodeSettings(host, capable).GetSubHost() == role {
		t.Fatal("the settings must not share the caller's message")
	}
	f.SetSubHostSettings(map[string]*agentv1.SubHostRole{}, nil)
	if got := f.nodeSettings(host, capable); got.SubHost != nil || settingsSig(got) != base {
		t.Fatal("no role once cleared")
	}
}

func TestSubHostControlSettingsDistinguishUnknownAndOff(t *testing.T) {
	f := &Fleet{}
	node := store.NodeRow{ID: "nod_other"}
	caps := []string{agentcap.SubHostControl}
	base := settingsSig(f.nodeSettings(node, caps))
	f.SetSubHostSettings(nil, nil)
	unknown := f.nodeSettings(node, caps)
	if !unknown.GetSubHostPending() || settingsSig(unknown) == base {
		t.Fatal("a failed state read must not look like an empty role update")
	}
	access := &agentv1.SubHostAccess{Domain: "sub.example.com", Hosts: []*agentv1.BridgeDial{{Path: "/agent-route"}}}
	f.SetSubHostSettings(map[string]*agentv1.SubHostRole{}, access)
	got := f.nodeSettings(node, caps)
	if got.GetSubHostPending() || got.GetSubHostAccess().GetHosts()[0].GetPath() != "/agent-route" ||
		strings.Contains(settingsSig(got), "/agent-route") || settingsSig(got) == base {
		t.Fatal("authoritative routes must be delivered without a secret in the signature")
	}
	if old := f.nodeSettings(node, nil); settingsSig(old) != base {
		t.Fatal("old agents must not receive control settings")
	}
}

func TestSubHostMoveReceiptRequiresCurrentAdvertisedSettingsAndStream(t *testing.T) {
	e, core, ctx, state, now := coreFixture(t, "move-receipt")
	nodeID := state.NodeID
	advertise := func(receipt string) {
		e.f.SetSubHostSettings(map[string]*agentv1.SubHostRole{}, &agentv1.SubHostAccess{
			Domain: "sub.example.com", MoveReceipt: receipt,
			Hosts: []*agentv1.BridgeDial{{EntryNodeId: "nod_active"}, {EntryNodeId: "nod_successor"}},
		})
	}
	h := hello("instance-move", 0, "").GetHello()
	h.Capabilities = []string{agentcap.SubHostControl}
	advertise("old-move")
	tr := stepHello(t, core, ctx, state, now, h)
	if !e.f.register(newTestSession(e, ctx, core, tr.State)) {
		t.Fatal("register old session")
	}
	stats := func(s *session, seq uint64, receipt string) {
		t.Helper()
		at := now.Add(time.Duration(seq) * time.Second)
		frame := &agentv1.ConnectRequest{Seq: seq, Message: &agentv1.ConnectRequest_Stats{
			Stats: &agentv1.StatsBatch{IntervalStartUnix: at.Add(-time.Second).Unix(), IntervalEndUnix: at.Unix(), SubHostMoveReceipt: receipt},
		}}
		if result, err := s.stepCore(s.ctx, SessionEvent{Kind: EventAgentFrame, At: at, Frame: frame}); err != nil || result.Close != nil {
			t.Fatalf("stats closed = %v, err = %v", result.Close, err)
		}
	}
	old := e.f.session(nodeID)
	stats(old, 1, "old-move")
	if !e.f.HasSubHostMoveReceipt(nodeID, "old-move") {
		t.Fatal("the live stream's advertised receipt was not recorded")
	}

	advertise("current-move")
	stats(old, 2, "current-move") // the core has not sent the new settings to this stream
	if e.f.HasSubHostMoveReceipt(nodeID, "old-move") || e.f.HasSubHostMoveReceipt(nodeID, "current-move") {
		t.Fatal("accepted a previous move or a receipt not sent on the current stream")
	}
	old.coreState = reconcilePrepared(t, e, core, ctx, testTransition{State: old.coreState}, now.Add(2*time.Second)).State
	stats(old, 3, "current-move")
	if !e.f.HasSubHostMoveReceipt(nodeID, "current-move") {
		t.Fatal("receipt after a settings update was not recorded")
	}

	owner, newCtx := e.f.claimOwner(nodeID, e.ctx)
	state.OwnerGeneration = owner
	tr = stepHello(t, core, newCtx, state, now.Add(3*time.Second), h)
	current := newTestSession(e, newCtx, core, tr.State)
	if !e.f.register(current) || e.f.HasSubHostMoveReceipt(nodeID, "current-move") {
		t.Fatal("the superseded session's receipt was attributed to its replacement")
	}
	stats(current, 4, "current-move")
	stats(current, 5, "old-move")
	stats(current, 6, "")
	// Simulate an obsolete event that passed DB ingest before the replacement claimed the node.
	e.f.recordSubHostMoveReceipt(nodeID, old.owner, "current-move")
	if !e.f.HasSubHostMoveReceipt(nodeID, "current-move") {
		t.Fatal("a stale or empty report erased the current acknowledgement")
	}
	e.f.unregister(current)
	if e.f.HasSubHostMoveReceipt(nodeID, "current-move") {
		t.Fatal("reported a receipt without a connected session")
	}
}

package agent

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
)

// The role is saved to agent.json before anything runs on it, so the agent comes back with it after a restart (before its
// first session, which runs through the role); a panel that sends none clears it; the path never reaches the log.
func TestSubHostRoleIsKeptInAgentJSON(t *testing.T) {
	dir := t.TempDir()
	var logs bytes.Buffer
	a := &Agent{cfg: Config{StateDir: dir}, log: slog.New(slog.NewTextHandler(&logs, nil)), meta: Meta{NodeID: "nod_host", Link: "wss://sub.example.com/" + "p0123456789abcdefghijk" + "/"}}
	role := &pb.SubHostRole{Names: []string{"sub.example.com"}, Path: "/secret-bridge-path-0123", SiteName: "de1.example.com"}
	access := &pb.SubHostAccess{Domain: "sub.example.com", Hosts: []*pb.BridgeDial{{Path: "/secret-agent-path"}}}
	settings := &pb.NodeSettings{SubHost: role, SubHostAccess: access}
	readBack := func() Meta {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(dir, fileMeta))
		if err != nil {
			t.Fatal(err)
		}
		var m Meta
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}

	if !a.applySubHost(settings) {
		t.Fatal("a new role is a change")
	}
	saved := readBack()
	if saved.SubHost == nil || saved.SubHost.Path != role.Path || saved.SubHost.SiteName != "de1.example.com" || saved.Link != a.meta.Link {
		t.Fatalf("agent.json: %+v", saved.SubHost)
	}
	got, ok := a.hostRole()
	if !ok || len(got.Names) != 1 || got.Names[0] != access.Domain {
		t.Fatalf("role %+v", got)
	}
	restarted := &Agent{meta: saved}
	if r, ok := restarted.hostRole(); !ok || r.Path != role.Path {
		t.Fatal("a restarted agent must route with the saved role")
	}

	if a.applySubHost(settings) || a.applySubHost(nil) || a.applySubHost(&pb.NodeSettings{SubHostPending: true}) {
		t.Fatal("unchanged or unknown settings must not clear the role")
	}
	if saved := readBack(); saved.SubHost == nil || saved.SubHostAccess.GetHosts()[0].GetPath() != "/secret-agent-path" {
		t.Fatal("stored role or access lost after a pending update")
	}
	if !a.applySubHost(&pb.NodeSettings{}) || readBack().SubHost != nil || readBack().SubHostAccess != nil {
		t.Fatal("settings without a role clear it, in agent.json too")
	}
	if _, ok := a.hostRole(); ok {
		t.Fatal("no role after it was cleared")
	}
	if bytes.Contains(logs.Bytes(), []byte(role.Path)) || bytes.Contains(logs.Bytes(), []byte("/secret-agent-path")) {
		t.Fatal("the bridge path reached the log")
	}
}

func TestSubHostMoveReceiptOnlyFromDurableAccess(t *testing.T) {
	h := newHarness(t, harnessOpts{noStart: true})
	a := h.a
	now := time.Now()
	settings := func(path, receipt string) *pb.NodeSettings {
		return &pb.NodeSettings{
			SubHost: &pb.SubHostRole{Names: []string{"sub.example.com"}, Path: path},
			SubHostAccess: &pb.SubHostAccess{Domain: "sub.example.com", MoveReceipt: receipt, Hosts: []*pb.BridgeDial{
				{EntryNodeId: "nod_active"}, {EntryNodeId: "nod_successor", Path: path},
			}},
		}
	}
	check := func(a *Agent, path, receipt string) {
		t.Helper()
		role, hasRole := a.hostRole()
		if access := a.subHostAccess(); !hasRole || role.Path != path || len(access.GetHosts()) != 2 || access.GetHosts()[1].GetPath() != path {
			t.Fatal("role and successor access were not updated together")
		}
		if got := a.buildBatch(t.Context(), now, now).GetSubHostMoveReceipt(); got != receipt {
			t.Fatalf("stats receipt = %q, want %q", got, receipt)
		}
	}

	a.applySubHost(settings("/old", "old-move"))
	a.cfg.StateDir = filepath.Join(h.dir, "missing") // fail even when running as root
	if a.applySubHost(settings("/new", "new-move")) {
		t.Fatal("reported a role change that could not be saved")
	}
	check(a, "/old", "old-move")
	check(h.newAgent(), "/old", "old-move")

	a.cfg.StateDir = h.dir
	a.retrySubHost() // no settings retransmission is needed
	check(a, "/new", "new-move")
	check(h.newAgent(), "/new", "new-move")

	// A non-host can also acknowledge durable access; once the move is over the receipt must go away.
	next := settings("/new", "new-move")
	next.SubHost = nil
	a.applySubHost(next)
	if got := a.buildBatch(t.Context(), now, now).GetSubHostMoveReceipt(); got != "new-move" {
		t.Fatalf("non-host receipt = %q, want new-move", got)
	}
	a.applySubHost(&pb.NodeSettings{})
	if got := a.buildBatch(t.Context(), now, now).GetSubHostMoveReceipt(); got != "" {
		t.Fatalf("stats still acknowledges the finished move: %q", got)
	}
}

func TestSubHostRecoveryUsesSSHMetadataBeforeFirstSession(t *testing.T) {
	h := newHarness(t, harnessOpts{noStart: true})
	now := time.Now()
	path := filepath.Join(h.dir, fileMeta)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	doc["sub_host"] = json.RawMessage(`{"names":["sub.example.com"],"path":"/successor-panel-path","site_name":"node.example.com","control_capacity":16,"control_agents":[{"node_id":"nod_other","serial":"a1","valid_until_unix":4102444800}]}`)
	doc["sub_host_access"] = json.RawMessage(`{"domain":"sub.example.com","hosts":[{"entry_node_id":"nod_new","host":"node.example.com","port":443,"sni":"node.example.com","path":"/successor-agent-path"}],"move_receipt":"the-current-move"}`)
	patched, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, patched, 0600); err != nil {
		t.Fatal(err)
	}
	// No NodeSettings or session has reached this restarted agent.
	a := h.newAgent()
	if r, ok := a.hostRole(); !ok || r.Path != "/successor-panel-path" || r.ControlCapacity != 16 ||
		!a.authorizeSubHostAgent("nod_other", "a1") || a.authorizeSubHostAgent("nod_other", "a2") {
		t.Fatal("agent did not activate the SSH-prepared host role and certificate allowlist")
	}
	hosts := a.subHostAccess().GetHosts()
	if len(hosts) != 1 || hosts[0].Host != "node.example.com" || hosts[0].Path != "/successor-agent-path" ||
		a.buildBatch(t.Context(), now, now).GetSubHostMoveReceipt() != "the-current-move" {
		t.Fatal("agent ignored the durable replacement route or its move receipt")
	}
	if a.meta.NodeID != h.a.meta.NodeID || a.meta.Link != h.a.meta.Link {
		t.Fatal("agent's existing registration or link address changed")
	}
}

func TestSubHostAgentAuthorizationUsesPersistedLiveSerials(t *testing.T) {
	dir := t.TempDir()
	a := &Agent{cfg: Config{StateDir: dir}, log: slog.Default(), meta: Meta{NodeID: "nod_host"}}
	now := time.Now()
	expiry := now.Add(time.Hour).Unix()
	first := &pb.SubHostRole{Names: []string{"sub.example.com"}, Path: "/private", ControlAgents: []*pb.SubHostAgentIdentity{
		{NodeId: "nod_agent", Serial: "a1", ValidUntilUnix: expiry},
		{NodeId: "nod_agent", Serial: "a2", ValidUntilUnix: expiry},
		{NodeId: "nod_agent", Serial: "expired", ValidUntilUnix: now.Add(-time.Hour).Unix()},
		{NodeId: "nod_agent", Serial: "no-expiry"},
	}}
	a.applySubHost(&pb.NodeSettings{SubHost: first})
	saved, err := readMetaFile(dir)
	if err != nil {
		t.Fatal(err)
	}
	restarted := &Agent{meta: saved}
	if !restarted.authorizeSubHostAgent("nod_agent", "a1") || !restarted.authorizeSubHostAgent("nod_agent", "a2") {
		t.Fatal("the saved allowlist did not retain both active serials of one node")
	}
	if restarted.authorizeSubHostAgent("nod_other", "a1") || restarted.authorizeSubHostAgent("nod_agent", "expired") ||
		restarted.authorizeSubHostAgent("nod_agent", "no-expiry") {
		t.Fatal("admitted an identity with a different node or no active lifetime")
	}
	next := &pb.SubHostRole{Names: first.Names, Path: first.Path, ControlAgents: first.ControlAgents[1:2]}
	if a.applySubHost(&pb.NodeSettings{SubHost: next}) {
		t.Fatal("an allowlist-only change does not require replanning the front")
	}
	if a.authorizeSubHostAgent("nod_agent", "a1") || !a.authorizeSubHostAgent("nod_agent", "a2") {
		t.Fatal("the live authorizer did not switch to the new allowlist")
	}
}

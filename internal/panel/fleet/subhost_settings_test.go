package fleet

import (
	"strings"
	"testing"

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

package fleet

import (
	"encoding/hex"
	"net/netip"
	"slices"
	"strings"
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/store"
	"google.golang.org/protobuf/proto"
)

type networkBundleInfo interface {
	NetworkTableFile() (name, sha256 string)
}

type networkTableReader interface {
	Lookup(netip.Addr) uint32
	Name(asn uint32) (country, name string, ok bool)
	Built() time.Time
}

// nodeSettings is what one agent is sent: the node's own settings, the operating-system status request for agents
// with os-status/1, the network settings for agents with nets/1 and a set panel link address for agents with
// panel-link/1. An agent without a capability gets nothing of it, so its settings and their signature stay what they were.
func (f *Fleet) nodeSettings(n store.NodeRow, caps []string) *agentv1.NodeSettings {
	s := nodeSettingsFor(n, caps, f.osStatusAllowed())
	if l := f.panelLink.Load(); l != nil && *l != "" && store.CapabilityPresent(caps, agentcap.PanelLink) {
		s.PanelLinkUrl = *l
	}
	if n.SubMirror && store.CapabilityPresent(caps, agentcap.SubMirror) {
		s.SubMirrorKey = slices.Clone(f.cfg.SubMirrorKey)
	}
	if l := f.resolverBlocklist.Load(); l != nil && n.NodeResolver && store.CapabilityPresent(caps, agentcap.ResolverBlock) {
		s.ResolverBlocklistSha256 = *l
	}
	if routing := f.subHostRouting.Load(); routing != nil {
		if store.CapabilityPresent(caps, agentcap.SubHost) {
			if r := routing.roles[n.ID]; r != nil {
				s.SubHost = proto.Clone(r).(*agentv1.SubHostRole)
			}
		}
		if store.CapabilityPresent(caps, agentcap.SubHostControl) {
			s.SubHostPending = routing.roles == nil
			if routing.access != nil {
				s.SubHostAccess = proto.Clone(routing.access).(*agentv1.SubHostAccess)
			}
		}
	}
	if !store.CapabilityPresent(caps, agentcap.Nets) {
		return s
	}
	s.Networks = f.NetworkMode()
	if s.Networks != 0 {
		if updater := f.updates(); updater != nil {
			if bundle, ok := updater.(networkBundleInfo); ok {
				s.NetworksDbName, s.NetworksDbSha256 = bundle.NetworkTableFile()
			}
		}
	}
	return s
}

type subHostRouting struct {
	roles  map[string]*agentv1.SubHostRole
	access *agentv1.SubHostAccess
}

// SetSubHostSettings sets the outgoing role and agent routes as one snapshot. A nil role map means storage is
// unreadable; ask capable agents to retain the role and routes on disk. The caller calls StateChanged.
func (f *Fleet) SetSubHostSettings(roles map[string]*agentv1.SubHostRole, access *agentv1.SubHostAccess) {
	f.subHostRouting.Store(&subHostRouting{roles: roles, access: access})
}

// SetPanelLink sets the link address agents with panel-link/1 are told to move to; "" (the default) sends nothing.
// The caller calls StateChanged so connected agents get their new settings.
func (f *Fleet) SetPanelLink(linkURL string) { f.panelLink.Store(&linkURL) }

// SetResolverBlocklist sets the digest of the ad block list the panel serves and, when it differs from the one before,
// sends connected nodes their new settings. Until it is called (and on the edge edition, always) no node is told of a list.
func (f *Fleet) SetResolverBlocklist(sha256 string) {
	if old := f.resolverBlocklist.Swap(&sha256); old == nil || *old != sha256 {
		f.StateChanged()
	}
}

// NetworkMode returns the in-memory operator setting. The edge edition always returns zero.
func (f *Fleet) NetworkMode() uint32 { return f.networkMode.Load() }

// SetNetworkMode updates the stream setting cache and reports whether it changed.
func (f *Fleet) SetNetworkMode(mode uint32) bool {
	if mode > 2 {
		mode = 1
	}
	if f.cfg.Remote != nil {
		mode = 0
	}
	return f.networkMode.Swap(mode) != mode
}

func validNetworksDigest(value string) string {
	if len(value) != 64 || value != strings.ToLower(value) {
		return ""
	}
	if _, err := hex.DecodeString(value); err != nil {
		return ""
	}
	return value
}

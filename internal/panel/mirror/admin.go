package mirror

import (
	"context"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/plugin"
)

// Admin is what the service that chooses the mirrors needs of the panel (mirrorrpc.Handler). It is here, without a generated
// message in it, so that the Workers that do not serve it never link them (app.Config.SubMirrorAPI).
type Admin struct {
	Store  *store.Store
	StepUp func(context.Context) error // nil denies every change
	// Base is the start of the subscription links of the moment, https://host/prefix.
	Base func() string
	// OwnHosts are the names in use by the panel, its nodes, their services and the mirrors: no other mirror can have one.
	OwnHosts func(context.Context) ([]string, error)
	// Specs are the enabled inbounds of a node, and Live what the nodes are doing now.
	Specs func(ctx context.Context, nodeID string) ([]plugin.InboundSpec, error)
	Live  func(context.Context) ([]store.NodeLiveRow, error)
	// HostRole is the subscription host role of a node; nil: this edition has no hosts.
	HostRole func(nodeID string) (plugin.SubHostRole, bool)
	// CheckDNS says whether name leads to the node; nil: this edition cannot look names up.
	CheckDNS func(ctx context.Context, n store.NodeRow, name string) (matches bool, found, expected []string, err error)
	// Changed tells the nodes.
	Changed func()
	Now     func() time.Time
	Log     *slog.Logger
}

// UsableBase says whether a mirror can pass requests on to subscriptions that start with base: https with a secret prefix.
// The node asks the same of its role (internal/node/agent mirrorRole.valid).
func UsableBase(base string) bool {
	u, err := url.Parse(base)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" &&
		strings.Trim(u.Path, "/") != ""
}

// URL is where the subscriptions of base are on the mirror called name, "" when there are none.
func URL(base, name string) string {
	u, err := url.Parse(base)
	if err != nil || name == "" || !UsableBase(base) {
		return ""
	}
	return "https://" + name + strings.TrimRight(u.EscapedPath(), "/") + "/"
}

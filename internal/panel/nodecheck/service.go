//go:build !js

package nodecheck

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"connectrpc.com/connect"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1/nodecheckv1connect"
	"github.com/mistgate/mistgate/internal/panel/fleet"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// agentLink is what the checks need of the fleet: the command. The fleet is the production one; the tests bring their own. Who is
// connected, and with which capabilities, is read from the store (NodeLive), as the other checks do.
type agentLink interface {
	NodeCheck(ctx context.Context, nodeID string, req *agentv1.NodeCheck, wait time.Duration) (*agentv1.CommandResult, error)
}

// maxFleetRuns is how many checks run on the whole fleet at once (backend-checks-plan, section 0).
const maxFleetRuns = 2

type Service struct {
	st    *store.Store
	fl    *fleet.Fleet
	link  agentLink
	speed speedLink // nil without a fleet
	log   *slog.Logger
	now   func() time.Time

	ip      IPRegionConfig
	geo     *geoData
	resolve func(ctx context.Context, host string) ([]netip.Addr, error)

	mu        sync.Mutex
	life      context.Context       // the lifetime of the service (Run's context): a run of the button lives in it, not in the request
	active    map[string]*activeRun // node id -> the run that holds the node
	retryAt   map[string]time.Time  // node id + kind -> not before: the last run got no answer
	backoffs  map[string]backoff    // node id + kind -> the runs in a row that got no answer or found the agent busy (in memory: a restart starts over)
	idling    map[string]string     // node id + kind -> the tag of the address a family with nothing to ask was left alone at (a change of address ends that wait)
	startedAt map[string]time.Time  // node id + kind -> the last start (the in-memory part of the button's pause)
	sem       chan struct{}         // the runs of the fleet
	wg        sync.WaitGroup        // the runs in flight (tests wait for it)
	pruneAt   time.Time
	nodecheckv1connect.UnimplementedNodeCheckServiceHandler
}

func New(st *store.Store, fl *fleet.Fleet, log *slog.Logger, now func() time.Time) *Service {
	s := &Service{st: st, fl: fl, log: log, now: now, life: context.Background(),
		active: map[string]*activeRun{}, retryAt: map[string]time.Time{}, backoffs: map[string]backoff{}, idling: map[string]string{}, startedAt: map[string]time.Time{}, sem: make(chan struct{}, maxFleetRuns)}
	if fl != nil {
		s.link, s.speed = fl, fl
	}
	s.resolve = func(ctx context.Context, host string) ([]netip.Addr, error) {
		return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	}
	s.geo = newGeoData("", nil, geoURLs{}, now, log)
	return s
}

func (s *Service) Handler(opts ...connect.HandlerOption) (string, http.Handler) {
	return nodecheckv1connect.NewNodeCheckServiceHandler(s, append([]connect.HandlerOption{connect.WithReadMaxBytes(16 << 10)}, opts...)...)
}

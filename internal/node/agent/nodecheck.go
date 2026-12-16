package agent

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/node/nodecheck"
)

// The capabilities of the node checks this build runs (the Hello's list takes them from here, l3.go).
var (
	ipRegionCaps  = []string{agentcap.IPRegion}
	siteReachCaps = []string{agentcap.SiteReach}
)

// maxNodeCheckJSON is the most a check may answer (agent.proto "NODE CHECKS": 64 KB).
const maxNodeCheckJSON = 64 << 10

// nodeCheckState is the bookkeeping of NodeCheck: one run at a time for every check, and the test seam.
type nodeCheckState struct {
	running atomic.Bool
	// ipRegion and siteReach are nil in production (nodecheck.Run, nodecheck.RunSites).
	ipRegion  func(ctx context.Context, o nodecheck.Options) (nodecheck.Result, error)
	siteReach func(ctx context.Context, o nodecheck.SiteOptions) (nodecheck.SiteResult, error)
}

// runNodeCheck handles one NodeCheck command. The run lives in the session's context: a stream that ends ends it, with no answer
// and nothing left on the node. The log has counts and an error word, never the address the node goes out from or a body.
func (a *Agent) runNodeCheck(s *session, r *pb.NodeCheck) {
	reply := func(res *pb.CommandResult) {
		res.RequestId = r.RequestId
		s.send(cmdResult(res))
	}
	if r.Check != "ip_region" && r.Check != "site_reach" {
		reply(&pb.CommandResult{Error: "bad_params"})
		return
	}
	if r.Family != 4 && r.Family != 6 {
		reply(&pb.CommandResult{Error: "bad_params"})
		return
	}
	if a.measuring.Load() || !a.nodeCheck.running.CompareAndSwap(false, true) {
		reply(&pb.CommandResult{Error: "busy"})
		return
	}
	free := releaseOnce(&a.nodeCheck.running)
	defer free()

	var res any
	var err error
	var counts func() (answered, asked int) // what the log says of the run: counts only
	if r.Check == "site_reach" {
		run := a.nodeCheck.siteReach
		if run == nil {
			run = nodecheck.RunSites
		}
		sites := make([]nodecheck.Site, 0, len(r.Sites))
		for _, s := range r.Sites {
			sites = append(sites, nodecheck.Site{ID: s.Id, Host: s.Host, Path: s.Path, Control: s.Control, Markers: s.Markers})
		}
		var sr nodecheck.SiteResult
		sr, err = run(s.ctx, nodecheck.SiteOptions{Family: int(r.Family), Sites: sites})
		res = sr
		counts = func() (int, int) {
			n := 0
			for _, e := range sr.Sites {
				if e.HTTP > 0 {
					n++
				}
			}
			return n, len(sr.Sites)
		}
	} else {
		run := a.nodeCheck.ipRegion
		if run == nil {
			run = nodecheck.Run
		}
		var ir nodecheck.Result
		ir, err = run(s.ctx, nodecheck.Options{Family: int(r.Family), Sources: r.Sources})
		res = ir
		counts = func() (int, int) {
			ok := 0
			for _, e := range ir.Sources {
				if e.Reason == nodecheck.ReasonOK {
					ok++
				}
			}
			return ok, len(ir.Sources)
		}
	}
	free() // before the answer
	if s.ctx.Err() != nil {
		return
	}
	switch {
	case errors.Is(err, nodecheck.ErrNoNetwork):
		reply(&pb.CommandResult{Error: "no_network"})
	case errors.Is(err, nodecheck.ErrNoIPv6):
		reply(&pb.CommandResult{Error: "no_ipv6"})
	case errors.Is(err, nodecheck.ErrControlFailed):
		reply(&pb.CommandResult{Error: "control_failed"})
	case errors.Is(err, nodecheck.ErrBadParams):
		reply(&pb.CommandResult{Error: "bad_params"})
	case err != nil:
		reply(&pb.CommandResult{Error: "failed"})
	default:
		b, merr := json.Marshal(res)
		if merr != nil || len(b) > maxNodeCheckJSON {
			reply(&pb.CommandResult{Error: "failed"})
			return
		}
		answered, asked := counts()
		a.log.Info("node check done", "check", r.Check, "family", r.Family, "answered", answered, "asked", asked)
		reply(&pb.CommandResult{Ok: true, Params: map[string]string{"result": string(b)}})
	}
}

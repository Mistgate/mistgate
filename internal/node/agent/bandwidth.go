package agent

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/node/hostctl"
	"github.com/mistgate/mistgate/internal/node/speedtest"
)

// The bandwidth test (agent.proto "BANDWIDTH TEST"): the panel asks, the node downloads and uploads against the nearest
// public speed server (Ookla; Cloudflare and others as fallbacks) for about half a minute (three runs, the best counts) and
// answers with one CommandResult. Nothing is stored and no setting changes here.

// releaseOnce returns the function that clears a busy flag, once however often it is called. A run clears the flag before it
// answers (a panel that asks again as soon as it has the answer must not find the node busy) and a deferred call is the
// safety net if the run panics; the second call must not clear the flag of the run that came after the first one.
func releaseOnce(busy *atomic.Bool) func() {
	return sync.OnceFunc(func() { busy.Store(false) })
}

// measureBandwidth answers a MeasureBandwidth. One at a time: a second request while one runs is "busy". A stream that ends
// meanwhile ends the test too (its context), so a closed admin page does not leave the node pushing traffic.
func (a *Agent) measureBandwidth(s *session, r *pb.MeasureBandwidth) {
	if !a.measuring.CompareAndSwap(false, true) {
		s.send(cmdResult(&pb.CommandResult{RequestId: r.RequestId, Error: "busy"}))
		return
	}
	free := releaseOnce(&a.measuring)
	defer free()
	run := a.cfg.SpeedTest
	if run == nil {
		// the host's interface counters let the people already on the node count as part of the capacity
		run = func(ctx context.Context) (speedtest.Result, error) {
			return speedtest.Run(ctx, speedtest.Default(hostctl.NICCounters))
		}
	}
	res, err := run(s.ctx)
	free() // before the answer
	switch {
	case s.ctx.Err() != nil:
		return // nobody to tell
	case errors.Is(err, speedtest.ErrUnreachable):
		a.log.Warn("bandwidth test: no test server answered", "code", "bandwidth_no_server", "err", err)
		s.send(cmdResult(&pb.CommandResult{RequestId: r.RequestId, Error: "unreachable"}))
		return
	case err != nil:
		a.log.Warn("bandwidth test failed", "code", "bandwidth_test_failed", "err", err)
		s.send(cmdResult(&pb.CommandResult{RequestId: r.RequestId, Error: "failed: " + clipText(err.Error(), 100)}))
		return
	}
	whole := func(v float64) string { return strconv.FormatInt(int64(v+0.5), 10) }
	a.log.Info("bandwidth test", "server", res.Server, "detail", res.Detail, "down_mbps", whole(res.DownMbps), "up_mbps", whole(res.UpMbps),
		"seconds", whole(res.Seconds), "runs", res.Runs, "of", res.RunsTotal, "failures", res.Failures)
	s.send(cmdResult(&pb.CommandResult{RequestId: r.RequestId, Ok: true, Detail: res.Server, Params: map[string]string{
		"down_mbps":  whole(res.DownMbps),
		"up_mbps":    whole(res.UpMbps),
		"server":     res.Server,
		"streams":    strconv.Itoa(res.DownStreams),
		"down_bytes": strconv.FormatInt(res.DownBytes, 10),
		"up_bytes":   strconv.FormatInt(res.UpBytes, 10),
		"seconds":    whole(res.Seconds),
		"runs":       strconv.Itoa(res.Runs),
		// of how many runs, why the others did not work (one code per failed run, comma separated), and which server of the provider
		"runs_total":    strconv.Itoa(res.RunsTotal),
		"run_failures":  strings.Join(res.Failures, ","),
		"server_detail": clipText(res.Detail, 80),
		// what the interface carried beyond the test in the best run: the people already using the node
		"down_people_mbps": whole(res.PeopleDownMbps),
		"up_people_mbps":   whole(res.PeopleUpMbps),
	}}))
}

func clipText(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

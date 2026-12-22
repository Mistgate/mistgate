package doctor

import (
	"context"
	"errors"
	"strconv"
)

// checkNodeResolver says how the node's own DNS resolver is doing (Env.NodeResolver, the agent's last report: nothing is asked here).
// The order is the panel's (admin/v1 NodeResolverState), so that the doctor and the screens never disagree: no answer, then no way in
// from the tunnels, then switched off but standing by, then answering through the fallback servers.
func checkNodeResolver(_ context.Context, e *Env) Result {
	var h NodeResolver
	ok := false
	if e.NodeResolver != nil {
		h, ok = e.NodeResolver()
	}
	if !ok {
		return skip(CodeNodeResolverOff, "the node resolver is off")
	}
	ms := strconv.FormatInt(max(h.Latency.Milliseconds(), 1), 10) // an answer in less than a millisecond is still an answer
	params := p("mode", h.Mode)
	broken := func(code, reason string) Result {
		params["error_code"] = reason
		r := Result{Status: Fail, Code: code, Params: params, Detail: clip(h.Mode+", "+reason, 200)}
		if e.RestartNodeResolver != nil {
			r.FixID = FixRestartResolver
		}
		return r
	}
	switch {
	case h.Check == "failed":
		return broken(CodeNodeResolverDown, orStr(h.ErrorCode, "probe_failed"))
	case h.ErrorCode == "listen_failed" || h.ErrorCode == "firewall_failed":
		params["hint"] = "tunnels_down"
		return broken(CodeNodeResolverTunnels, h.ErrorCode)
	case h.Check != "ok" && h.Check != "fallback":
		return Result{Status: Skip, Code: CodeNodeResolverPending, Params: params, Detail: "no self check has finished yet"}
	}
	params["latency_ms"] = ms
	switch {
	case h.Mode == "standby": // forwarding is its normal way here
		return Result{Status: OK, Code: CodeNodeResolverStandby, Params: params, Detail: "off, forwards, " + ms + " ms"}
	case h.Check == "fallback":
		params["hint"] = "fallback"
		return Result{Status: Warn, Code: CodeNodeResolverFallback, Params: params, Detail: clip(h.Mode+", fallback, "+ms+" ms", 200)}
	case h.Mode == "servers":
		return Result{Status: OK, Code: CodeNodeResolverServers, Params: params, Detail: "servers, " + ms + " ms"}
	}
	return Result{Status: OK, Code: CodeNodeResolverOK, Params: params, Detail: clip(h.Mode+", "+ms+" ms", 200)}
}

// fixRestartResolver starts the resolver's core, its sockets and the tunnels' rules again. The VPN keeps running and the owner's
// switch is not touched.
func fixRestartResolver(ctx context.Context, e *Env, dry bool, params map[string]string) FixOutcome {
	if !noParams(params) {
		return FixOutcome{Err: ErrBadParams}
	}
	if e.RestartNodeResolver == nil {
		return FixOutcome{Err: ErrUnsupportedHost}
	}
	if r := checkNodeResolver(ctx, e); r.Status != Fail {
		return noop("nothing is wrong with the node resolver that a restart would mend")
	}
	if dry {
		return FixOutcome{OK: true, Affected: 1, Detail: "would restart the node resolver"}
	}
	if err := e.RestartNodeResolver(ctx); err != nil {
		return failed(err)
	}
	// what the owner is told is what the resolver does now, not that it was restarted
	if r := checkNodeResolver(ctx, e); r.Status != OK && r.Status != Warn {
		return failed(errors.New("restarted, but it still does not answer (" + r.Detail + ")"))
	}
	return FixOutcome{OK: true, Affected: 1, Detail: "the node resolver was restarted and answers"}
}

package doctor

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// from is the agent's side: nil is a node without a resolver to speak of.
func from(h *NodeResolver) func() (NodeResolver, bool) {
	return func() (NodeResolver, bool) {
		if h == nil {
			return NodeResolver{}, false
		}
		return *h, true
	}
}

func TestNodeResolver(t *testing.T) {
	restart := func(context.Context) error { return nil }
	for _, tt := range []struct {
		name   string
		h      *NodeResolver
		status Status
		code   string
		detail string
		params []string
	}{
		{"off", nil, Skip, CodeNodeResolverOff, "the node resolver is off", nil},
		{"by itself", &NodeResolver{Mode: "self", Check: "ok", Latency: 12 * time.Millisecond}, OK, CodeNodeResolverOK, "self, 12 ms", []string{"mode", "self", "latency_ms", "12", "hint", ""}},
		{"a cached answer takes no whole millisecond", &NodeResolver{Mode: "self", Check: "ok"}, OK, CodeNodeResolverOK, "self, 1 ms", []string{"latency_ms", "1"}},
		{"through the node's servers", &NodeResolver{Mode: "servers", Check: "ok", Latency: 9 * time.Millisecond}, OK, CodeNodeResolverServers, "servers, 9 ms", []string{"mode", "servers"}},
		{"fallback", &NodeResolver{Mode: "self", Check: "fallback", Latency: 48 * time.Millisecond}, Warn, CodeNodeResolverFallback, "self, fallback, 48 ms", []string{"hint", "fallback"}},
		{"no answer", &NodeResolver{Mode: "self", Check: "failed", ErrorCode: "probe_timeout"}, Fail, CodeNodeResolverDown, "self, probe_timeout", []string{"error_code", "probe_timeout", "hint", ""}},
		{"no answer while standing by", &NodeResolver{Mode: "standby", Check: "failed", ErrorCode: "probe_failed"}, Fail, CodeNodeResolverDown, "standby, probe_failed", nil},
		{"no answer, no reason", &NodeResolver{Mode: "self", Check: "failed"}, Fail, CodeNodeResolverDown, "self, probe_failed", nil},
		{"no way in from the tunnels", &NodeResolver{Mode: "self", Check: "ok", Latency: 5 * time.Millisecond, ErrorCode: "listen_failed"}, Fail, CodeNodeResolverTunnels, "self, listen_failed", []string{"hint", "tunnels_down"}},
		{"the same before the first check and while standing by", &NodeResolver{Mode: "standby", Check: "pending", ErrorCode: "firewall_failed"}, Fail, CodeNodeResolverTunnels, "standby, firewall_failed", nil},
		{"standing by, forwarding is no fallback", &NodeResolver{Mode: "standby", Check: "fallback", Latency: 14 * time.Millisecond}, OK, CodeNodeResolverStandby, "off, forwards, 14 ms", nil},
		{"not checked yet", &NodeResolver{Mode: "self", Check: "pending"}, Skip, CodeNodeResolverPending, "no self check has finished yet", nil},
		{"a check a newer agent knows", &NodeResolver{Mode: "self", Check: "asking"}, Skip, CodeNodeResolverPending, "no self check has finished yet", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := run(t, newFake(t).doctor(func(e *Env) {
				e.NodeResolver, e.RestartNodeResolver = from(tt.h), restart
			}), CheckNodeResolver)
			code(t, r, tt.code, tt.params...)
			if r.Status != tt.status || r.Detail != tt.detail {
				t.Errorf("%s %q, want %s %q", r.Status, r.Detail, tt.status, tt.detail)
			}
			if want := map[bool]string{true: FixRestartResolver}[tt.status == Fail]; r.FixID != want {
				t.Errorf("fix %q, want %q", r.FixID, want)
			}
		})
	}
	code(t, run(t, newFake(t).doctor(), CheckNodeResolver), CodeNodeResolverOff) // a build without it
	down := from(&NodeResolver{Mode: "self", Check: "failed"})
	if r := run(t, newFake(t).doctor(func(e *Env) { e.NodeResolver = down }), CheckNodeResolver); r.Status != Fail || r.FixID != "" {
		t.Errorf("a build that cannot restart it offers %q (%s)", r.FixID, r.Status)
	}
}

func TestRestartResolver(t *testing.T) {
	h, calls := &NodeResolver{Mode: "self", Check: "failed", ErrorCode: "probe_timeout"}, 0
	after := &NodeResolver{Mode: "self", Check: "ok", Latency: 12 * time.Millisecond}
	var fail error
	d := newFake(t).doctor(func(e *Env) {
		e.NodeResolver = func() (NodeResolver, bool) { return *h, true }
		e.RestartNodeResolver = func(context.Context) error { calls++; h = after; return fail }
	})
	ctx := context.Background()
	if o := d.Apply(ctx, FixRestartResolver, true, nil); !o.OK || o.Affected != 1 || calls != 0 {
		t.Errorf("dry run: %+v, restarted %d times", o, calls)
	}
	if o := d.Apply(ctx, FixRestartResolver, false, map[string]string{"mode": "self"}); o.Err != ErrBadParams || calls != 0 {
		t.Errorf("params: %+v", o)
	}
	if o := d.Apply(ctx, FixRestartResolver, false, nil); !o.OK || calls != 1 {
		t.Errorf("apply: %+v, restarted %d times", o, calls)
	}
	for _, still := range []*NodeResolver{
		{Mode: "self", Check: "failed", ErrorCode: "probe_timeout"},
		{Mode: "self", Check: "pending"}, // not checked: nobody knows that it helped
		{Mode: "self", Check: "ok", ErrorCode: "listen_failed"},
	} {
		h, after = &NodeResolver{Mode: "self", Check: "failed"}, still
		if o := d.Apply(ctx, FixRestartResolver, false, nil); o.OK || !strings.HasPrefix(o.Err, "failed: restarted, but") {
			t.Errorf("after the restart it is %+v, and the owner is told %+v", *still, o)
		}
	}
	h, after, calls = &NodeResolver{Mode: "self", Check: "failed"}, &NodeResolver{Mode: "self", Check: "fallback"}, 1
	if o := d.Apply(ctx, FixRestartResolver, false, nil); !o.OK {
		t.Errorf("it answers through the backup servers: %+v", o)
	}
	h, fail = &NodeResolver{Mode: "self", Check: "failed"}, errors.New("no socket")
	if o := d.Apply(ctx, FixRestartResolver, false, nil); o.OK || o.Err != "failed: no socket" {
		t.Errorf("a failed restart: %+v", o)
	}
	h, calls = &NodeResolver{Mode: "self", Check: "fallback"}, 0
	if o := d.Apply(ctx, FixRestartResolver, false, nil); !o.OK || o.Params["noop"] != "1" || calls != 0 {
		t.Errorf("it answers, through the backup servers: %+v, restarted %d times", o, calls)
	}
	if o := newFake(t).doctor().Apply(ctx, FixRestartResolver, false, nil); o.Err != ErrUnsupportedHost {
		t.Errorf("a build that cannot: %+v", o)
	}
}

package fleet

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
)

func nodeCheckRequest(check string) *agentv1.NodeCheck {
	req := &agentv1.NodeCheck{Check: check, Family: 4}
	if check == "site_reach" {
		req.Sites = []*agentv1.NodeCheckSite{{Id: "ctl", Host: "example.com", Path: "/", Control: true}, {Id: "spotify", Host: "www.example.com", Path: "/", Markers: []string{"not available"}}}
	} else {
		req.Sources = []string{"cloudflare", "ipinfo"}
	}
	return req
}

// The command reaches an agent that lists the capability with a request id of the fleet's making (the caller's own message is not
// touched), and the result comes back as the agent's CommandResult.
func TestNodeCheckSendsTheCommandAndReturnsTheResult(t *testing.T) {
	for check, cap := range map[string]string{"ip_region": agentcap.IPRegion, "site_reach": agentcap.SiteReach} {
		t.Run(check, func(t *testing.T) {
			e := newEnv(t)
			a := e.enroll("nc-" + check[:2])
			c, _, _ := connectCaps(a, "nc-1", cap)
			req := nodeCheckRequest(check)
			type answer struct {
				res *agentv1.CommandResult
				err error
			}
			done := make(chan answer, 1)
			go func() {
				res, err := e.f.NodeCheck(e.ctx, a.nodeID, req, 10*time.Second)
				done <- answer{res, err}
			}()
			cmd := c.wait(func(m *agentv1.ConnectResponse) bool { return m.GetNodeCheck() != nil }).GetNodeCheck()
			if cmd.RequestId == "" || cmd.Check != check || cmd.Family != 4 || len(cmd.Sources) != len(req.Sources) || len(cmd.Sites) != len(req.Sites) {
				t.Fatalf("command = %+v", cmd)
			}
			if req.RequestId != "" {
				t.Errorf("the caller's request got the id %q", req.RequestId)
			}
			replyPortCommand(c, cmd.RequestId, &agentv1.CommandResult{Ok: true, Params: map[string]string{"result": `{"sources":[]}`}})
			select {
			case got := <-done:
				if got.err != nil || !got.res.Ok || got.res.Params["result"] != `{"sources":[]}` {
					t.Fatalf("result = %+v, err %v", got.res, got.err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("NodeCheck did not return")
			}
		})
	}
}

// An agent that does not list the capability of the check is sent nothing; a node that is not connected is an error at once.
func TestNodeCheckNeedsAnAgentThatListsTheCapability(t *testing.T) {
	for check, want := range map[string]string{"ip_region": agentcap.IPRegion, "site_reach": agentcap.SiteReach} {
		frame := &agentv1.ConnectResponse{Message: &agentv1.ConnectResponse_NodeCheck{NodeCheck: &agentv1.NodeCheck{Check: check}}}
		if capability, message := requestCapability(frame, false); capability != want || message != "agent too old" {
			t.Errorf("NodeCheck %s needs %q (%q), want %q", check, capability, message, want)
		}
		if requestKind(frame) != PendingCommand {
			t.Errorf("NodeCheck %s is request kind %v, want a command", check, requestKind(frame))
		}
	}

	e := newEnv(t)
	a := e.enroll("nc-old")
	if _, err := e.f.NodeCheck(e.ctx, a.nodeID, nodeCheckRequest("ip_region"), time.Second); code(err) != connect.CodeFailedPrecondition || err.Error() != "failed_precondition: node_offline" {
		t.Fatalf("offline: %v", err)
	}
	c, _, _ := connectCaps(a, "old", agentcap.IPRegion) // has ip-region/1, not site-reach/1
	ctx, cancel := context.WithTimeout(e.ctx, 5*time.Second)
	defer cancel()
	if _, err := e.f.NodeCheck(ctx, a.nodeID, nodeCheckRequest("site_reach"), time.Second); code(err) != connect.CodeFailedPrecondition || err.Error() != "failed_precondition: agent too old" {
		t.Fatalf("site_reach to an agent without site-reach/1: %v", err)
	}
	deadline := time.After(150 * time.Millisecond)
	for {
		select {
		case m := <-c.in:
			if m.GetNodeCheck() != nil {
				t.Fatal("the agent without the capability was sent a NodeCheck")
			}
			continue
		case <-deadline:
		}
		break
	}
}

// A cancelled context ends the wait with an error and does not hang on an agent that never answers; so does the wait running out.
func TestNodeCheckEndsOnCancelAndOnTimeout(t *testing.T) {
	e := newEnv(t)
	a := e.enroll("nc-cancel")
	c, _, _ := connectCaps(a, "nc-1", agentcap.IPRegion)

	ctx, cancel := context.WithCancel(e.ctx)
	errc := make(chan error, 1)
	go func() {
		_, err := e.f.NodeCheck(ctx, a.nodeID, nodeCheckRequest("ip_region"), time.Minute)
		errc <- err
	}()
	c.wait(func(m *agentv1.ConnectResponse) bool { return m.GetNodeCheck() != nil })
	cancel()
	select {
	case err := <-errc:
		if err == nil {
			t.Fatal("a cancelled NodeCheck returned no error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("NodeCheck hangs after its context was cancelled")
	}

	start := time.Now()
	errc2 := make(chan error, 1)
	go func() {
		_, err := e.f.NodeCheck(e.ctx, a.nodeID, nodeCheckRequest("ip_region"), 300*time.Millisecond)
		errc2 <- err
	}()
	c.wait(func(m *agentv1.ConnectResponse) bool { return m.GetNodeCheck() != nil })
	select {
	case err := <-errc2:
		if err == nil || time.Since(start) > 5*time.Second {
			t.Fatalf("NodeCheck without an answer: %v after %v", err, time.Since(start))
		}
	case <-time.After(5 * time.Second):
		t.Fatal("NodeCheck outlived its wait")
	}
}

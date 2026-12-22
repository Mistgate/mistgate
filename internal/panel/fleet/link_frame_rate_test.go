package fleet

import (
	"testing"
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
)

// The edge has no session loop to count frames in: the budget lives in the session state, holds the rate of the VPS and
// survives a reconnect.
func TestLinkFrameRateIsKeptAcrossSessions(t *testing.T) {
	r := newLinkRig(t, "de1")
	r.helloed(1, "inst-a")
	seq := uint64(0)
	stats := func() LinkOut {
		seq++
		return r.frame(&agentv1.ConnectRequest{Seq: seq, Message: &agentv1.ConnectRequest_Stats{Stats: &agentv1.StatsBatch{
			IntervalStartUnix: r.now.Unix() - 1, IntervalEndUnix: r.now.Unix()}}})
	}
	for i := 2; i <= agentFrameBurst; i++ { // the Hello was the first of the burst
		if out := stats(); out.Close != nil {
			t.Fatalf("frame %d of a burst of %d closed the session: %s", i, agentFrameBurst, out.Close.Reason)
		}
	}
	if out := stats(); out.Close == nil || out.Close.Code != 1008 {
		t.Fatalf("a frame over the burst: %+v, want the session closed", out.Close)
	}
	r.call(LinkIn{Kind: LinkClosed})
	r.open(2)
	if out := r.frame(hello("inst-a", seq, "")); out.Close == nil {
		t.Fatal("a reconnect started a new budget")
	}
	r.call(LinkIn{Kind: LinkClosed})

	// An honest node is back within the refill: one frame each agentFrameRefillEvery.
	r.open(3)
	r.now = r.now.Add(2 * agentFrameRefillEvery)
	if out := r.frame(hello("inst-a", seq, "")); out.Close != nil {
		t.Fatalf("Hello after the refill: %s", out.Close.Reason)
	}
	if out := stats(); out.Close != nil {
		t.Fatalf("the second refilled frame: %s", out.Close.Reason)
	}
	if out := stats(); out.Close == nil {
		t.Fatal("more frames than were refilled were taken")
	}
	r.now = r.now.Add(time.Hour)
	r.call(LinkIn{Kind: LinkClosed})
	r.open(4)
	if out := r.frame(hello("inst-a", seq, "")); out.Close != nil || r.decoded().FrameTokens != agentFrameBurst-1 {
		t.Fatalf("after an hour: close %+v, %d tokens, want a full budget less the Hello", out.Close, r.decoded().FrameTokens)
	}
}

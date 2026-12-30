package agent

import (
	"context"
	"testing"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
)

// A desired state of a session that is over waits for the worker while the next session begins. The HelloAck of that one is newer: the
// panel compared what the node runs then and sends what is missing, so the old state is not applied. Until a new HelloAck comes it is
// the newest there is, and is.
func TestAStateOfThePreviousSessionIsNotApplied(t *testing.T) {
	for _, tc := range []struct {
		what string
		ack  bool
		want uint32
		rev  uint64
	}{{"the panel is still away", false, 1, 7}, {"a new session began", true, 2, 0}} {
		t.Run(tc.what, func(t *testing.T) {
			h := newHarness(t, harnessOpts{noStart: true})
			a := h.a
			a.sessionEpoch.Add(1)
			old := &session{a: a, ctx: context.Background(), epoch: a.sessionEpoch.Load(), wake: make(chan struct{}, 1), ctl: make(chan ctlMsg, 64)}
			a.dsOK.Store(true)
			a.dispatch(old, &pb.ConnectResponse{Message: &pb.ConnectResponse_DesiredState{DesiredState: &pb.DesiredState{
				Revision: 7, Settings: &pb.NodeSettings{StatsIntervalS: 1}}}})
			if tc.ack {
				a.sessionEpoch.Add(1)
				a.onHelloAck(&pb.HelloAck{Settings: &pb.NodeSettings{StatsIntervalS: 2}})
			}
			a.handle(context.Background(), <-a.jobs)
			if got := a.settings.Load().StatsIntervalS; got != tc.want {
				t.Errorf("the settings are number %d, want %d", got, tc.want)
			}
			if got := a.snapshotModel().revision; got != tc.rev {
				t.Errorf("revision %d is applied, want %d", got, tc.rev)
			}
			if a.dsIn.Load() != a.dsDone.Load() {
				t.Error("the message still counts as waiting")
			}
		})
	}
}

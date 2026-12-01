package agent

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/netip"
	"testing"
	"time"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/node/sniscan"
	"github.com/mistgate/mistgate/internal/node/speedtest"
	"github.com/mistgate/mistgate/internal/tspuprobe"
)

// A command that runs one at a time frees the node before its answer is sent: every command runs in its own goroutine, and a
// panel that has the answer asks the next one at once, which must not find the node busy. The session here has a control queue
// nobody reads, so the answer cannot go out; the flag must be clear while it waits.
func TestOneAtATimeCommandsFreeTheNodeBeforeTheyAnswer(t *testing.T) {
	boom := errors.New("boom")
	cases := []struct {
		name string
		set  func(a *Agent, entered func())
		run  func(a *Agent, s *session)
		busy func(a *Agent) bool
	}{
		{"bandwidth",
			func(a *Agent, entered func()) {
				a.cfg.SpeedTest = func(context.Context) (speedtest.Result, error) { entered(); return speedtest.Result{}, boom }
			},
			func(a *Agent, s *session) { a.measureBandwidth(s, &pb.MeasureBandwidth{RequestId: "r"}) },
			func(a *Agent) bool { return a.measuring.Load() }},
		{"path trace",
			func(a *Agent, entered func()) {
				a.pathTrace.supported = func() bool { return true }
				a.pathTrace.walk = func(context.Context, string, uint16, int) ([]tspuprobe.WalkHop, bool, error) {
					entered()
					return nil, false, boom
				}
			},
			func(a *Agent, s *session) {
				a.runPathTrace(s, &pb.PathTrace{RequestId: "r", Host: "203.0.113.5", Port: 443})
			},
			func(a *Agent) bool { return a.pathTrace.running.Load() }},
		{"sni scan",
			func(a *Agent, entered func()) {
				a.sniScan.scan = func(context.Context, netip.Addr) (*sniscan.Result, error) {
					entered()
					return nil, sniscan.ErrBadAddress
				}
			},
			func(a *Agent, s *session) { a.runSniScan(s, &pb.SniScan{RequestId: "r", Address: "203.0.113.5"}) },
			func(a *Agent) bool { return a.sniScan.running.Load() }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			a := &Agent{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
			entry := make(chan struct{}, 1)
			c.set(a, func() { entry <- struct{}{} })
			s := &session{a: a, ctx: ctx, ctl: make(chan ctlMsg)}
			done := make(chan struct{})
			go func() { defer close(done); c.run(a, s) }()
			<-entry // the command has taken the node and runs
			for deadline := time.Now().Add(10 * time.Second); c.busy(a); time.Sleep(5 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the node is still busy while the answer waits to be sent")
				}
			}
			select {
			case <-done:
				t.Fatal("the command ended without its answer being taken: this test does not hold the answer back")
			default:
			}
			if m := <-s.ctl; m.m == nil {
				t.Fatal("the command sent no answer")
			}
			<-done
		})
	}
}

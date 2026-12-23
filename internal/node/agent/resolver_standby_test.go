package agent

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/node/hostctl"
)

// A marked node (a subscription may carry its resolver's address) keeps the tunnels' sockets, redirect and open ports
// through every switch-off: they are not taken down for a moment, and no later message takes the standby back.
func TestResolverStandbyKeepsTunnelDNS(t *testing.T) {
	calls := make(chan int, 64)
	x := newL3Tuned(t, 3, false, func(a *Agent) {
		a.sweepEvery = time.Hour
		a.cfg.ResolverListen = servedListen(calls)
	})
	x.waitConnected()
	var rev uint64
	apply := func(st *pb.NodeSettings) {
		rev++
		ds := fullState(rev, awgInb("inb_a", 51842, "10.66.4", "direct", awgCred("c1")))
		ds.Settings = st
		mustApply(t, x.panel, ds)
	}
	apply(&pb.NodeSettings{NodeResolverEnabled: true})
	x.tun.tmu.Lock()
	since := len(x.tun.sets) - 1
	x.tun.tmu.Unlock()
	ports := len(x.host.udpPorts()) - 1
	// Switched off in the same message that marks the node, then by a panel that says nothing about it (an older
	// one, or a mistake: an absent field is false).
	apply(&pb.NodeSettings{NodeResolverStandby: true})
	apply(&pb.NodeSettings{})
	x.panel.settings.Store(&pb.NodeSettings{})
	x.panel.dropConn()
	x.waitConnected()
	apply(&pb.NodeSettings{NodeResolverEnabled: true})
	apply(&pb.NodeSettings{})

	x.tun.tmu.Lock()
	sets := slices.Clone(x.tun.sets[since:])
	x.tun.tmu.Unlock()
	for i, s := range sets {
		if len(s) != 1 || s[0].DNSPorts == [2]uint16{} {
			t.Errorf("tunnel table %d of %d is without DNS: %+v", i, len(sets), s)
		}
	}
	for i, u := range x.host.udpPorts()[ports:] {
		if !slices.Contains(u, hostctl.UDPInboundPort{Port: 15353}) || !slices.Contains(u, hostctl.UDPInboundPort{Port: 15354}) {
			t.Errorf("port rules %d closed a resolver port: %v", i, u)
		}
	}
	if len(calls) < 5 {
		t.Errorf("%d calls for the sockets", len(calls))
	}
	for len(calls) > 0 {
		if n := <-calls; n != 1 {
			t.Errorf("sockets asked for %d addresses", n)
		}
	}
	if !x.a.NodeResolverStandby() {
		t.Error("the standby was taken back")
	}
	if m, err := loadState(x.dir, func(string) bool { return true }); err != nil || !m.settings.GetNodeResolverStandby() {
		t.Errorf("the saved state lost the standby: %v", err)
	}
}

// The mark comes with a HelloAck alone, the tables follow at once, and a restart without the panel serves again, even after
// an older agent rewrote state.json without the field it does not know.
func TestResolverStandbyFromHelloAckSurvivesRestart(t *testing.T) {
	x := newL3Tuned(t, 3, false, func(a *Agent) {
		a.sweepEvery = time.Hour
		a.cfg.ResolverListen = servedListen(make(chan int, 64))
	})
	x.waitConnected()
	ds := fullState(1, awgInb("inb_a", 51842, "10.66.4", "direct", awgCred("c1")))
	ds.Settings = &pb.NodeSettings{StatsIntervalS: 7}
	mustApply(t, x.panel, ds)
	marker := filepath.Join(x.dir, fileResolverGiven)
	if _, err := os.Stat(marker); err == nil || x.a.NodeResolverStandby() {
		t.Fatal("standby on a node that was never marked")
	}
	x.panel.settings.Store(&pb.NodeSettings{NodeResolverStandby: true, StatsIntervalS: 7})
	x.panel.dropConn()
	x.waitConnected()
	eventually(t, func() bool { s := x.tun.lastSet(); return len(s) == 1 && s[0].DNSPorts != [2]uint16{} }, "the rules follow the HelloAck")
	saved := func() (*model, error) { return loadState(x.dir, func(string) bool { return true }) }
	eventually(t, func() bool { m, err := saved(); return err == nil && m.settings.GetNodeResolverStandby() }, "the saved state")

	if err := x.stop(); err != nil {
		t.Fatal(err)
	}
	m, err := saved()
	if err != nil {
		t.Fatal(err)
	}
	m.settings.NodeResolverStandby = false // what an older agent leaves
	if err := saveState(x.dir, m); err != nil {
		t.Fatal(err)
	}
	calls := make(chan int, 64)
	x.a = x.newAgent()
	x.a.sweepEvery = time.Hour
	x.a.cfg.ResolverListen = servedListen(calls)
	x.panel.srv.Close()
	x.start()
	select {
	case n := <-calls:
		if n != 1 {
			t.Fatalf("sockets asked for %d addresses", n)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("no sockets after a restart without the panel")
	}
	if !x.a.NodeResolverStandby() {
		t.Error("the standby is gone after a restart")
	}
}

// The saved state carries the mark and the file is gone (never written, or deleted): the start latches it and writes the
// file again.
func TestResolverStandbyFromTheSavedState(t *testing.T) {
	h := newHarness(t, harnessOpts{noStart: true})
	m := newModel()
	m.revision, m.settings = 1, &pb.NodeSettings{NodeResolverStandby: true}
	if err := saveState(h.dir, m); err != nil {
		t.Fatal(err)
	}
	h.panel.srv.Close()
	h.start()
	eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(h.dir, fileResolverGiven))
		return err == nil && h.a.NodeResolverStandby()
	}, "the mark from the saved state")
}

// A disk that refuses the file does not cost the mark: it holds in memory and is written with the next settings.
func TestResolverStandbyFileIsRetried(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	a := &Agent{log: slog.New(slog.DiscardHandler), cfg: Config{StateDir: dir}}
	st := &pb.NodeSettings{NodeResolverStandby: true}
	a.keepResolverGiven(st) // the directory is not there: the write fails
	if _, err := os.Stat(filepath.Join(dir, fileResolverGiven)); err == nil || !a.NodeResolverStandby() || !st.NodeResolverStandby {
		t.Fatalf("after a failed write: standby %v, file %v", a.NodeResolverStandby(), err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	next := &pb.NodeSettings{}
	a.keepResolverGiven(next)
	if _, err := os.Stat(filepath.Join(dir, fileResolverGiven)); err != nil || !next.NodeResolverStandby {
		t.Fatalf("the write was not tried again: %v", err)
	}
}

// enroll --force in the same state directory: another node does not inherit the mark, the same node keeps it.
func TestEnrollDropsTheResolverMarkOfAnotherNode(t *testing.T) {
	for name, tc := range map[string]struct {
		before string
		kept   bool
	}{"the same node": {"nod_test", true}, "another node": {"nod_other", false}} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			mark := filepath.Join(dir, fileResolverGiven)
			for path, data := range map[string]string{filepath.Join(dir, fileMeta): `{"node_id":"` + tc.before + `"}`, mark: ""} {
				if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			m := newModel()
			m.revision, m.settings = 3, &pb.NodeSettings{NodeResolverStandby: true, StatsIntervalS: 7}
			if err := saveState(dir, m); err != nil {
				t.Fatal(err)
			}
			panel := newFakePanel(t) // it names the node nod_test
			if _, err := Enroll(context.Background(), EnrollConfig{
				StateDir: dir, Panel: panel.addr(), SNI: testSNI, CASHA256: panel.fingerprint(), Token: panel.token, Force: true,
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(mark); (err == nil) != tc.kept {
				t.Errorf("mark kept %v, want %v", err == nil, tc.kept)
			}
			got, err := loadState(dir, func(string) bool { return true })
			if err != nil {
				t.Fatal(err)
			}
			if got.revision != 3 || got.settings.GetStatsIntervalS() != 7 || got.settings.GetNodeResolverStandby() != tc.kept {
				t.Errorf("state.json: revision %d, settings %v", got.revision, got.settings)
			}
		})
	}
}

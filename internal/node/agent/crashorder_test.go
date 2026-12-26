package agent

import (
	"context"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/plugin"
)

const oldPort, newPort = 443, 444 // the two specs of inb_a

// crashWorld is a node whose inb_a can crash the process on either spec, a panel that pushes what it wants after every start,
// and the rule the agent has to keep, counted apart from it.
type crashWorld struct {
	*reviveStand
	rev     uint64
	want    uint32          // the spec the panel wants; 0: no inb_a
	bad     map[uint32]bool // specs whose Apply takes the process down
	cut     bool            // the power goes off inside the next Apply
	losses  int
	version string
	crashes map[uint32]int // in a row, by spec
	started int64          // the last start of the process
	disk    map[string][]byte
	path    []string
}

var crashEvents = []struct {
	name string
	run  func(*crashWorld)
}{
	{"push old", func(w *crashWorld) { w.push(oldPort) }},
	{"push new", func(w *crashWorld) { w.push(newPort) }},
	{"remove", func(w *crashWorld) { w.push(0) }},
	{"old turns", func(w *crashWorld) { w.bad[oldPort] = !w.bad[oldPort] }},
	{"new turns", func(w *crashWorld) { w.bad[newPort] = !w.bad[newPort] }},
	{"power cut in the next apply", func(w *crashWorld) { w.cut = true }},
	{"restart of the agent", func(w *crashWorld) { w.boot() }},
	{"restart by an admin", func(w *crashWorld) { w.admin() }},
	{"count lost", func(w *crashWorld) {
		path := filepath.Join(w.dir, fileCrashes)
		_ = os.Remove(path)
		if w.losses++; w.losses%2 == 0 { // or cut in the middle
			w.write(path, []byte(`{"crashes":{`))
		}
		w.crashes = map[uint32]int{}
		w.boot()
	}},
	{"update of the agent", func(w *crashWorld) {
		if w.version == "1.0.0" { // or the way back
			w.version = "1.0.1"
		} else {
			w.version = "1.0.0"
		}
		w.crashes = map[uint32]int{}
		w.boot()
	}},
	{"five minutes", func(w *crashWorld) { w.wait() }},
}

func newCrashWorld(t *testing.T) *crashWorld {
	w := &crashWorld{reviveStand: newReviveStand(t), version: "1.0.0"}
	w.cfgMut = func(c *Config) { c.Version = w.version }
	w.inside = w.insideApply
	return w
}

func (w *crashWorld) fail(format string, args ...any) {
	w.t.Helper()
	w.t.Fatalf(strings.Join(w.path, ", ")+": "+format, args...)
}

func (w *crashWorld) write(path string, b []byte) {
	if err := os.WriteFile(path, b, 0o600); err != nil {
		w.t.Fatal(err)
	}
}

// insideApply: a crash keeps what is on the disk now. The rest of the pass still runs here, for nothing: settle ends the process.
func (w *crashWorld) insideApply(spec plugin.InboundSpec) {
	if spec.ID != "inb_a" || w.disk != nil {
		return
	}
	port := uint32(spec.Listen.Port)
	if n := w.crashes[port]; n >= crashLimit || n > 0 && w.now.Unix()-w.started < int64(crashHold.Seconds()) {
		w.fail("spec %d applied after %d crashes, %d s after the start", port, n, w.now.Unix()-w.started)
	}
	if !w.bad[port] && !w.cut {
		delete(w.crashes, port)
		return
	}
	w.cut = false
	w.crashes[port]++
	w.disk = map[string][]byte{}
	for _, name := range []string{fileState, fileApplyMark, fileCrashes} {
		b, err := os.ReadFile(filepath.Join(w.dir, name))
		if err != nil && name != fileCrashes { // there is no count before the first crash
			w.t.Fatal(err)
		}
		w.disk[name] = b
	}
}

// settle starts the process again until it stays up. The rule bounds the crashes, so more of them than it allows is a loop.
func (w *crashWorld) settle() {
	for n := 0; w.disk != nil; n++ {
		if n > 2*crashLimit+1 {
			w.fail("the node goes round in crashes")
		}
		for name, b := range w.disk {
			if path := filepath.Join(w.dir, name); b != nil {
				w.write(path, b)
			} else {
				_ = os.Remove(path)
			}
		}
		w.start()
	}
	if w.a.held["inb_b"].res.State != stRunning || !w.eng.has("inb_b") {
		w.fail("the neighbour does not run: %v", w.a.held["inb_b"].res)
	}
	if in := w.eng.in["inb_a"]; in != nil && uint32(in.spec.Listen.Port) != w.want {
		w.fail("spec %d runs, the panel wants %d", in.spec.Listen.Port, w.want)
	}
}

// start is one start of the process and its first session: the panel sends its full state when the node's is another one.
func (w *crashWorld) start() {
	w.disk, w.started = nil, w.now.Unix()
	w.process()
	if w.disk != nil {
		return
	}
	has := uint32(0)
	if in := w.a.snapshotModel().inbounds["inb_a"]; in != nil {
		has = uint32(in.spec.Listen.Port)
	}
	if has != w.want {
		w.rev++
		w.apply(fullState(w.rev, w.inbounds()...))
	}
}

func (w *crashWorld) boot() {
	w.start()
	w.settle()
}

func (w *crashWorld) inbounds() []*pb.InboundState {
	b := inb("inb_b", 0, 0)
	b.Spec.Listen.Port = 445
	if w.want == 0 {
		return []*pb.InboundState{b}
	}
	return []*pb.InboundState{w.inbA(), b}
}

func (w *crashWorld) inbA() *pb.InboundState {
	a := inb("inb_a", 0, 0)
	a.Spec.Listen.Port = w.want
	return a
}

// push is a change of the profile by an admin: a delta.
func (w *crashWorld) push(port uint32) {
	if port == 0 && w.want == 0 {
		return
	}
	w.want = port
	w.rev++
	ds := &pb.DesiredState{Revision: w.rev, BaseRevision: w.a.snapshotModel().revision}
	if port == 0 {
		ds.RemovedInboundIds = []string{"inb_a"}
		w.crashes = map[uint32]int{}
	} else {
		ds.Inbounds = []*pb.InboundState{w.inbA()}
	}
	w.apply(ds)
	w.settle()
}

func (w *crashWorld) admin() {
	if w.want != 0 {
		w.crashes = map[uint32]int{}
		w.a.restartInbound(context.Background(), &pb.RestartInbound{InboundId: "inb_a"})
		w.settle()
	}
}

// wait passes until five minutes went by with no crash.
func (w *crashWorld) wait() {
	for quiet := 0; quiet <= 10; quiet++ {
		w.sweep()
		if w.disk != nil {
			quiet = -1
		}
		w.settle()
		w.now = w.now.Add(30 * time.Second)
	}
}

func (w *crashWorld) running() bool {
	return w.eng.has("inb_a") && w.a.held["inb_a"].res.State == stRunning
}

// run plays the events and then takes every cause of a crash away: what has not crashed twice in a row has to run, and what has
// waits for an admin and says so.
func (w *crashWorld) run(events []int) {
	w.t.Helper()
	for _, name := range []string{fileState, fileApplyMark, fileCrashes} {
		_ = os.Remove(filepath.Join(w.dir, name))
	}
	w.disk, w.cut, w.path, w.losses = nil, false, nil, 0
	w.want, w.bad, w.crashes = oldPort, map[uint32]bool{newPort: true}, map[uint32]int{}
	w.boot()
	for _, i := range events {
		w.path = append(w.path, crashEvents[i].name)
		crashEvents[i].run(w)
	}
	w.path = append(w.path, "nothing crashes any more")
	w.bad, w.cut = map[uint32]bool{}, false
	w.wait()
	if w.want == 0 {
		return
	}
	if w.crashes[w.want] < crashLimit {
		if !w.running() {
			w.fail("a good inbound stays down: %v", w.a.held["inb_a"].res)
		}
		return
	}
	if res := w.a.held["inb_a"].res; w.running() || res.Error != crashStoppedText {
		w.fail("after two crashes: %v", res)
	}
	w.admin()
	if !w.running() {
		w.fail("a restart by an admin did not start it: %v", w.a.held["inb_a"].res)
	}
}

// Every order of four events, then longer ones at random (the same in every run).
func TestCrashCountHoldsInEveryOrder(t *testing.T) {
	for first := range crashEvents {
		t.Run(crashEvents[first].name, func(t *testing.T) {
			t.Parallel()
			w := newCrashWorld(t)
			n := len(crashEvents)
			for rest := range n * n * n {
				w.run([]int{first, rest / n / n, rest / n % n, rest % n})
			}
			rnd := rand.New(rand.NewPCG(uint64(first), 1))
			for range 40 {
				events := []int{first}
				for range 13 {
					events = append(events, rnd.IntN(n))
				}
				w.run(events)
			}
		})
	}
}

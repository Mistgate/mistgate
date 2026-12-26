package mist

import (
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/mistgate/mistgate/internal/plugin"
)

// The agent brings an inbound whose listener ended back with the same Apply; a session on another inbound goes on.
func TestSameApplyRevivesADeadListenerAndLeavesTheNeighbour(t *testing.T) {
	r := newRig(t)
	a, secret := r.issue(t, "a")
	r.apply(t, a)

	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	other := r.spec
	other.ID = "other"
	other.Listen.Port = uint16(free.Addr().(*net.TCPAddr).Port)
	_ = free.Close()
	if _, err := r.e.Apply(r.ctx, other, []plugin.UserCred{a}); err != nil {
		t.Fatal(err)
	}
	first := r.url
	r.url = strings.Replace(first, ":"+strconv.Itoa(int(r.spec.Listen.Port)), ":"+strconv.Itoa(int(other.Listen.Port)), 1)
	kept, err := r.connect(t, secret).DialContext(r.ctx, "tcp", "echo.example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	defer kept.Close()
	roundtrip(t, kept, "before")
	r.url = first

	state := func(id string) plugin.RunState {
		for _, h := range r.e.Health() {
			if h.InboundID == id {
				return h.State
			}
		}
		return plugin.RunStopped
	}
	in := r.e.inbounds[r.spec.ID]
	_ = in.ln.Close()
	<-in.done
	if got := state(r.spec.ID); got != plugin.RunFailed {
		t.Fatalf("a dead listener: %v", got)
	}
	if got := state(other.ID); got != plugin.RunRunning {
		t.Fatalf("the neighbour: %v", got)
	}

	r.apply(t, a)
	if got := state(r.spec.ID); got != plugin.RunRunning {
		t.Fatalf("after the same Apply: %v", got)
	}
	revived, err := r.connect(t, secret).DialContext(r.ctx, "tcp", "echo.example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	defer revived.Close()
	roundtrip(t, revived, "revived")
	roundtrip(t, kept, "still live")
}

package hysteria2

import (
	"context"
	"testing"

	"github.com/mistgate/mistgate/internal/plugin"
)

// The agent brings an inbound whose listener ended back with the same Apply; a session on another inbound goes on.
func TestSameApplyRevivesADeadListenerAndLeavesTheNeighbour(t *testing.T) {
	r := newRig(t, "")
	r.apply(cred("alice"))
	other := r.spec
	other.ID = "inb_2"
	other.Listen.Port = uint16(freeUDPPort(t))
	report, err := r.e.Apply(context.Background(), other, []plugin.UserCred{cred("alice")})
	// freeUDPPort lets its socket go before the engine binds (see rig.apply).
	for try := 0; err != nil && udpPortTaken(err) && try < 3; try++ {
		other.Listen.Port = uint16(freeUDPPort(t))
		report, err = r.e.Apply(context.Background(), other, []plugin.UserCred{cred("alice")})
	}
	if err != nil {
		t.Fatal(err)
	}
	port, pin := r.udpPort, r.pin
	r.udpPort, r.pin = int(other.Listen.Port), report.Cert.PinSHA256
	stream, err := r.mustDial("alice").TCP(r.echo)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	r.udpPort, r.pin = port, pin
	if err := exchange(stream, payload(100)); err != nil {
		t.Fatal(err)
	}

	state := func(id string) plugin.RunState {
		for _, h := range r.e.Health() {
			if h.InboundID == id {
				return h.State
			}
		}
		return plugin.RunStopped
	}
	e := r.e.(*eng)
	e.mu.Lock()
	server := e.inbounds[r.spec.ID].srv
	e.mu.Unlock()
	_ = server.Close() // not by the engine's stop: to it the listener ended by itself
	eventually(t, "the inbound to be failed", func() bool { return state(r.spec.ID) == plugin.RunFailed })
	if got := state(other.ID); got != plugin.RunRunning {
		t.Fatalf("the neighbour: %v", got)
	}

	r.apply(cred("alice"))
	if got := state(r.spec.ID); got != plugin.RunRunning {
		t.Fatalf("after the same Apply: %v", got)
	}
	if err := echoOnce(r.mustDial("alice"), r.echo, payload(100)); err != nil {
		t.Fatalf("the revived inbound: %v", err)
	}
	if err := exchange(stream, payload(100)); err != nil {
		t.Fatalf("the neighbour's stream: %v", err)
	}
}

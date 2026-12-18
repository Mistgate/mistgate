package agent

import (
	"context"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/mistgate/mistgate/internal/node/hostctl"
)

// The listener of a measure (speed/1, speed-channel/1, speed-meter/1) takes a free TCP port that nobody opened. With a closed UFW
// the other node could not reach it, so for the time of the test the port joins the inbound set the host keeps open: the same
// tagged UFW rule as for every listener of the node, so nothing new to clean up. It goes when the test is released, and a
// rule left by an agent that died is dropped by the first reconcile after the restart (the set it computes does not list it),
// as for any stale inbound rule.

// measurePorts is the bookkeeping of those ports and the last inbound set the reconcile computed (which a temporary sync extends).
type measurePorts struct {
	mu    sync.Mutex
	ports map[uint16]struct{}
	udp   []hostctl.UDPInboundPort
	tcp   []uint16
	known bool // a reconcile has run: before that the host has no inbound set to extend
}

// withMeasure is tcp plus the ports of the running measures, sorted and unique.
func (m *measurePorts) withMeasure(tcp []uint16) []uint16 {
	out := slices.Clone(tcp)
	for p := range m.ports {
		out = append(out, p)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// syncInbound is the reconcile's call to the host: the node's own inbound set plus the ports of the running measures.
func (a *Agent) syncInbound(ctx context.Context, udp []hostctl.UDPInboundPort, tcp []uint16) error {
	m := &a.measure
	m.mu.Lock()
	defer m.mu.Unlock()
	m.udp, m.tcp, m.known = udp, tcp, true
	return a.host.SyncInboundPorts(ctx, udp, m.withMeasure(tcp))
}

// listenMeasure listens for a measure on a free port and lets the host firewall pass it until the measure is released.
func (a *Agent) listenMeasure(ctx context.Context) (net.Listener, error) {
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		return nil, err
	}
	port := uint16(ln.Addr().(*net.TCPAddr).Port)
	m := &a.measure
	m.mu.Lock()
	if m.ports == nil {
		m.ports = map[uint16]struct{}{}
	}
	m.ports[port] = struct{}{}
	a.syncMeasureLocked(ctx)
	m.mu.Unlock()
	a.speed.mu.Lock()
	a.speed.fwClose = func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		delete(m.ports, port)
		cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		a.syncMeasureLocked(cctx)
	}
	a.speed.mu.Unlock()
	return ln, nil
}

// syncMeasureLocked pushes the inbound set with the current measure ports; a failure is only logged: the measure then fails by itself.
func (a *Agent) syncMeasureLocked(ctx context.Context) {
	m := &a.measure
	if !m.known {
		return // the first reconcile will include the ports
	}
	if err := a.host.SyncInboundPorts(ctx, m.udp, m.withMeasure(m.tcp)); err != nil {
		a.log.Warn("the host firewall did not take the port of a speed measure", "code", "measure_port_sync_failed", "err", err)
	}
}

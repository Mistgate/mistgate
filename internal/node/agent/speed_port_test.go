package agent

import (
	"context"
	"slices"
	"strconv"
	"testing"
	"time"
)

// the last TCP inbound set the host was asked to keep open
func lastTCPSet(h *harness) []uint16 {
	h.host.mu.Lock()
	defer h.host.mu.Unlock()
	if n := len(h.host.tcpCalls); n > 0 {
		return slices.Clone(h.host.tcpCalls[n-1])
	}
	return nil
}

func TestMeasureListenerPortIsOpenInTheHostFirewallOnlyWhileItServes(t *testing.T) {
	for step, mb := range map[uint32]uint32{1: 8, speedStepServeChannel: channelMinMB, speedStepServeMeter: meterMinMB} {
		h := newHarness(t, harnessOpts{})
		h.waitConnected()
		h.panel.push(fullState(1, inb("inb_1", 20000, 29999, cred("crd_a"))))
		h.panel.nextApply() // a reconcile has computed the node's own inbound set
		h.panel.send(channelMessage("serve", step, "", 0, mb, 20, speedToken, false))
		serve := h.panel.nextCmd()
		port, err := strconv.Atoi(serve.Params["port"])
		if !serve.Ok || err != nil || port == 0 {
			t.Fatalf("step %d: serve answered %+v", step, serve)
		}
		if got := lastTCPSet(h); !slices.Contains(got, uint16(port)) {
			t.Fatalf("step %d: the host was not asked to open %d: %v", step, port, got)
		}
		// a reconcile in the middle of the test must not close it
		if err := h.a.syncInbound(context.Background(), nil, nil); err != nil {
			t.Fatal(err)
		}
		if got := lastTCPSet(h); !slices.Contains(got, uint16(port)) {
			t.Fatalf("step %d: a reconcile closed the port of the running measure: %v", step, got)
		}
		h.panel.send(speedMessage("stop", 3, "", 0, 0, speedToken, false))
		if r := h.panel.nextCmd(); !r.Ok {
			t.Fatalf("stop answered %+v", r)
		}
		deadline := time.Now().Add(3 * time.Second)
		for slices.Contains(lastTCPSet(h), uint16(port)) {
			if time.Now().After(deadline) {
				t.Fatalf("step %d: the port stayed open after the measure: %v", step, lastTCPSet(h))
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}

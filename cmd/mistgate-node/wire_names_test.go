package main

import (
	"log/slog"
	"net"
	"sync/atomic"
	"testing"
)

// Our resolver answers .invalid by itself; the node's server is asked for it only while the resolver is off.
func TestWireDirectEgressAsksTheNodeResolverForNames(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	var asked atomic.Int64
	go func() {
		b := make([]byte, 1500)
		for {
			n, from, err := pc.ReadFrom(b)
			if err != nil {
				return
			}
			asked.Add(1)
			b[2], b[3] = b[2]|0x80, 3 // NXDOMAIN
			pc.WriteTo(b[:n], from)
		}
	}()
	var on atomic.Bool
	cfg, _, err := wire(t.TempDir(), slog.New(slog.DiscardHandler), &agentHooks{resolverOn: on.Load,
		dns: func() []string { return []string{pc.LocalAddr().String()} }})
	if err != nil {
		t.Fatal(err)
	}
	direct, err := cfg.Egress("direct")
	if err != nil {
		t.Fatal(err)
	}
	on.Store(true)
	if _, err := direct.TCP("name.invalid:443"); err == nil || asked.Load() != 0 {
		t.Fatalf("on: %v, the server was asked %d times", err, asked.Load())
	}
	on.Store(false)
	if _, err := direct.TCP("name.invalid:443"); err == nil || asked.Load() == 0 {
		t.Fatalf("off: %v, the server was asked %d times", err, asked.Load())
	}
}

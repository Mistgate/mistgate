package mtproto

import (
	"context"
	"net"
	"testing"

	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/plugin"
)

// A start that failed on a busy port is tried again by the agent with the same spec and credentials.
func TestSameApplyStartsAfterTheBusyPortIsFreed(t *testing.T) {
	certs := &fakeCerts{acme: testCert(t, ownDomain), self: testCert(t, ownDomain)}
	creds := []plugin.UserCred{credential("c1", key(1))}
	f := newFixture(t, engine.Env{Certs: certs}, `{"domains":["de1.example.com"]}`, creds...)
	if err := f.e.Remove(context.Background(), f.spec.ID); err != nil {
		t.Fatal(err)
	}
	taken, err := net.Listen("tcp", f.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	if _, err := f.e.Apply(context.Background(), f.spec, creds); err == nil {
		t.Fatal("applied on a busy port")
	}
	if h := f.e.Health(); len(h) != 1 || h[0].State != plugin.RunFailed {
		t.Fatalf("health %+v", h)
	}

	_ = taken.Close()
	if _, err := f.e.Apply(context.Background(), f.spec, creds); err != nil {
		t.Fatal(err)
	}
	if h := f.e.Health(); len(h) != 1 || h[0].State != plugin.RunRunning {
		t.Fatalf("health %+v", h)
	}
	f.client(key(1), ownDomain)
}

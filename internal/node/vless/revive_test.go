package vless

import (
	"context"
	"net"
	"strconv"
	"testing"

	"github.com/mistgate/mistgate/internal/plugin"
)

// A start that failed on a busy port is tried again by the agent with the same spec and credentials.
func TestSameApplyStartsAfterTheBusyPortIsFreed(t *testing.T) {
	f := newRuntimeFixture(t, false)
	spec := f.spec("node-a", "tcp")
	cred := testCredential("alice", "66ad4540-b58c-4ad2-9926-ea63445a9b57")
	taken, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(spec.Listen.Port))))
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	if _, err := f.engine.Apply(context.Background(), spec, []plugin.UserCred{cred}); err == nil {
		t.Fatal("applied on a busy port")
	}
	if h := f.engine.Health(); len(h) != 1 || h[0].State != plugin.RunFailed {
		t.Fatalf("health %+v", h)
	}

	_ = taken.Close()
	if _, err := f.engine.Apply(context.Background(), spec, []plugin.UserCred{cred}); err != nil {
		t.Fatal(err)
	}
	if h := f.engine.Health(); len(h) != 1 || h[0].State != plugin.RunRunning {
		t.Fatalf("health %+v", h)
	}
	conn := newXrayClient(t, spec.Listen.Port, "tcp", cred.CredID, stringID(cred)).dial(t, startEchoServer(t).Addr().String())
	defer conn.Close()
	if _, err := exchange(conn, []byte("after the port was freed")); err != nil {
		t.Fatal(err)
	}
}

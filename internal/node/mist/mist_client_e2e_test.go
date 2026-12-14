//go:build windows && mistv1 && mistinterop

package mist

import (
	"bufio"
	"encoding/json"
	"flag"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/protocols"
	panel "github.com/mistgate/mistgate/internal/panel/protocols/mist"
	"github.com/mistgate/mistgate/internal/plugin"
)

var clientCore = flag.String("mist-client-core", "", "absolute path to a trusted Mistgate Windows client core checkout")

// Keep the panel and client in their own Go workspaces. The test binaries
// share only the panel-rendered settings, a test certificate and stage signals.
func TestMistWindowsInterop(t *testing.T) {
	if !filepath.IsAbs(*clientCore) {
		t.Fatal("set -mist-client-core to the absolute client core directory")
	}
	dir := t.TempDir()
	build := exec.CommandContext(t.Context(), filepath.Join(runtime.GOROOT(), "bin", "go.exe"),
		"test", "-c", "-buildvcs=false", "-tags=mistv1,mistinterop", "-o", dir, "./internal/engine", "./internal/subs")
	build.Dir = *clientCore
	build.Env = append(os.Environ(), "GOWORK=auto", "GOPROXY=off", "GOTOOLCHAIN=local")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build Windows client test: %v\n%s", err, out)
	}

	r := newRig(t)
	a, secret := r.issue(t, "a")
	b, other := r.issue(t, "b")
	r.apply(t, a, b)
	relay, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()
	direct := protocols.InboundView{
		ID: r.spec.ID, Node: protocols.NodeView{ID: "test", Address: "127.0.0.1"},
		Port: r.spec.Listen.Port, TLSMode: r.spec.TLS.Mode, TLSServerName: r.spec.TLS.ServerName,
	}
	render := func(key string, viaRelay bool) json.RawMessage {
		in := protocols.RenderInput{Format: plugin.FormatMistgate, Capabilities: []string{"mist=1"}, Secret: key, Inbound: direct}
		if viaRelay {
			in.Inbound.Port = uint16(relay.Addr().(*net.TCPAddr).Port)
			in.MistAlternates = []protocols.InboundView{direct}
		}
		fragment, ok := panel.New().Render(in)
		if !ok {
			t.Fatal("render failed")
		}
		return fragment.Data
	}
	child := exec.CommandContext(r.ctx, filepath.Join(dir, "engine.test.exe"), "-test.run=^TestMistInteropClient$", "-test.timeout=15s")
	child.Env = append(os.Environ(), "MIST_INTEROP_CHILD=1")
	in, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		in.Close()
		if child.ProcessState == nil {
			child.Process.Kill()
			child.Wait()
		}
	}()
	s := bufio.NewScanner(out)
	expect := func(stage string) {
		t.Helper()
		if !s.Scan() || s.Text() != stage {
			t.Fatalf("client did not reach %s", stage)
		}
	}
	send := func(v any) {
		t.Helper()
		if json.NewEncoder(in).Encode(v) != nil {
			t.Fatal("client input closed")
		}
	}
	// No credentials in arguments, environment variables, files or test logs.
	send(struct {
		Root          []byte
		First, Second json.RawMessage
	}{r.cert.cert.Certificate[0], render(secret, true), render(other, false)})
	expect("parsed")

	// Relay exactly one connection, end to end TLS. Only this socket is cut.
	relay.SetDeadline(time.Now().Add(4 * time.Second))
	front, err := relay.AcceptTCP()
	if err != nil {
		t.Fatal("client never reached primary")
	}
	defer front.Close()
	relay.Close()
	back, err := net.DialTCP("tcp4", nil, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(direct.Port)})
	if err != nil {
		t.Fatal("loopback relay failed")
	}
	defer back.Close()
	go io.Copy(front, back)
	go io.Copy(back, front)
	expect("connected")
	front.Close()
	back.Close()
	send("cut")
	expect("resumed")
	stats, err := r.e.Collect(r.ctx)
	if err != nil || len(stats.Sessions) != 2 || r.out.tcpCalls.Load() != 2 || r.out.udpCalls.Load() != 1 {
		t.Fatal("resume changed origin or session count")
	}
	const firstBytes = 2 * (32768 + 1472)
	if len(stats.Traffic) != 2 ||
		stats.Traffic[0] != (plugin.UserTraffic{CredID: "a", InboundID: r.spec.ID, Up: firstBytes, Down: firstBytes}) ||
		stats.Traffic[1] != (plugin.UserTraffic{CredID: "b", InboundID: r.spec.ID, Up: 32 << 10, Down: 32 << 10}) {
		t.Fatal("wrong traffic attribution or duplicate delivery")
	}
	if r.apply(t, b).Restarted {
		t.Fatal("revocation restarted the listener")
	}
	send("revoked")
	expect("isolated")
	stats, err = r.e.Collect(r.ctx)
	if err != nil || len(stats.Sessions) != 1 || stats.Sessions[0].CredID != "b" || r.out.tcpCalls.Load() != 2 || r.out.udpCalls.Load() != 1 {
		t.Fatal("revocation failed to isolate the device")
	}
	if len(stats.Traffic) != 1 || stats.Traffic[0] != (plugin.UserTraffic{CredID: "b", InboundID: r.spec.ID, Up: 32 << 10, Down: 32 << 10}) {
		t.Fatal("unexpected traffic after revocation")
	}
	send("close")
	expect("closed")
	// Drain the Go testing footer before Wait.
	for s.Scan() {
	}
	if s.Err() != nil || child.Wait() != nil {
		t.Fatal("client test failed")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		stats, err = r.e.Collect(r.ctx)
		if err == nil && len(stats.Sessions) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("session retained after client close")
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Log("2 devices, 2 TCP origins, 1 UDP origin, A to B resume, active revocation, stale credential rejected, peer alive, zero sessions")
}

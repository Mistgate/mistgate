package provision

import (
	"context"
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// A server that lets the login in and never answers "open session" holds a command no longer than its timeout.
func TestSSHCommandTimesOutWhileTheSessionIsOpening(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	signer := testSigner(t)
	cfg := &ssh.ServerConfig{PasswordCallback: func(ssh.ConnMetadata, []byte) (*ssh.Permissions, error) { return nil, nil }}
	cfg.AddHostKey(signer)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
		if err != nil {
			return
		}
		defer sc.Close()
		go ssh.DiscardRequests(reqs)
		for range chans { // seen, never answered
		}
	}()
	client := &Client{timeout: 5 * time.Second, dialer: dialFunc(func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", ln.Addr().String())
	})}
	target, _ := NewTarget("8.8.8.8", 22)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	conn, err := client.DialAs(ctx, target, "root", "pw", ssh.FingerprintSHA256(signer.PublicKey()))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- runSSH(ctx, conn, "true", nil, time.Second) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the command succeeded")
		}
	case <-time.After(6 * time.Second):
		t.Fatal("a command with a 1 s timeout still waits after 6 s")
	}
}

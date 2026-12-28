package provision

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	sshTimeout     = 8 * time.Second
	maxTargetAddrs = 8
)

var (
	errHostKeySeen = errors.New("provision: host key captured")
	// ErrHostKey reports that the server key changed after the owner confirmed it.
	ErrHostKey = errors.New("provision: SSH host key does not match the confirmed fingerprint")
	// ErrAuthRejected reports that the server refused the offered SSH credential.
	ErrAuthRejected = errors.New("provision: SSH server rejected the login or password")
	// ErrNoPasswordAuth reports that the server offers neither password nor keyboard-interactive login (key-only
	// sshd): the password was never sent, so no password can fix it.
	ErrNoPasswordAuth = errors.New("provision: SSH server offers no password login")
	// ErrPlatformRefused reports that the network the panel connects from refused the connection or could not reach the
	// target. The edge edition's sockets cannot tell a refusing platform (Cloudflare addresses, private ranges) from a
	// closed port, so the word is "refused or unreachable"; the owner can still install the node by hand.
	ErrPlatformRefused = errors.New("provision: the connection to the SSH target was refused or the target is unreachable from the panel network")
)

type contextDialer interface {
	DialContext(context.Context, string, string) (net.Conn, error)
}

type dialFunc func(ctx context.Context, network, address string) (net.Conn, error)

func (f dialFunc) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return f(ctx, network, address)
}

type lookupFunc func(ctx context.Context, host string) ([]netip.Addr, error)

func (f lookupFunc) LookupNetIP(ctx context.Context, _, host string) ([]netip.Addr, error) {
	return f(ctx, host)
}

// Client performs password-free host-key discovery and pinned SSH connections.
// The production constructor uses the system resolver and a standard TCP dialer.
type Client struct {
	resolver resolver
	dialer   contextDialer
	timeout  time.Duration
}

// NewClient builds a production SSH client with bounded timeouts.
func NewClient() *Client {
	return &Client{resolver: net.DefaultResolver, dialer: &net.Dialer{Timeout: sshTimeout}, timeout: sshTimeout}
}

// NewClientWith builds a client over the caller's connection source and name lookup, for a runtime that has neither a
// system resolver nor a TCP dialer (the edge edition's sockets and DNS-over-HTTPS). Every address it is asked about
// still goes through the same public-unicast check as with NewClient.
func NewClientWith(dial func(ctx context.Context, network, address string) (net.Conn, error), lookup func(ctx context.Context, host string) ([]netip.Addr, error)) *Client {
	return &Client{resolver: lookupFunc(lookup), dialer: dialFunc(dial), timeout: sshTimeout}
}

// Fingerprint reads one reachable server key without authenticating and returns its SHA-256 fingerprint and key type.
// The SSH handshake is stopped as soon as the key is received, before an auth request.
func (c *Client) Fingerprint(ctx context.Context, target Target) (fingerprint, algorithm string, err error) {
	resolveCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	addrs, err := target.publicAddresses(resolveCtx, c.resolver)
	if err != nil {
		return "", "", err
	}
	if len(addrs) > maxTargetAddrs {
		return "", "", ErrUnsafeTarget
	}

	var lastErr error
	for _, addr := range addrs {
		fingerprint, algorithm, err := c.fingerprintAt(resolveCtx, target, addr)
		if err == nil {
			return fingerprint, algorithm, nil
		}
		if resolveCtx.Err() != nil {
			return "", "", resolveCtx.Err()
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = ErrNoAddress
	}
	return "", "", fmt.Errorf("provision: read SSH host key: %w", lastErr)
}

// Dial authenticates as root only after the host presents the fingerprint the
// owner confirmed in the UI. A changed or unexpected key never receives the
// password.
func (c *Client) Dial(ctx context.Context, target Target, password, confirmedFingerprint string) (*Connection, error) {
	return c.DialAs(ctx, target, "root", password, confirmedFingerprint)
}

// DialAs authenticates with the supplied account after the server presents the confirmed host key.
// Non-root accounts are accepted only when the remote preflight proves passwordless sudo works.
func (c *Client) DialAs(ctx context.Context, target Target, username, password, confirmedFingerprint string) (*Connection, error) {
	if !validSSHUsername(username) {
		return nil, errors.New("provision: invalid SSH username")
	}
	if password == "" || !validFingerprint(confirmedFingerprint) {
		return nil, errors.New("provision: password and confirmed SHA-256 fingerprint are required")
	}
	auth, asked := passwordAuth(password)
	return c.dial(ctx, target, username, auth, asked, confirmedFingerprint)
}

// DialKey authenticates with a panel SSH key only after the server presents the confirmed fingerprint.
func (c *Client) DialKey(ctx context.Context, target Target, username string, signer ssh.Signer, confirmedFingerprint string) (*Connection, error) {
	if !validSSHUsername(username) || signer == nil || signer.PublicKey() == nil {
		return nil, errors.New("provision: a valid SSH username and signer are required")
	}
	if !validFingerprint(confirmedFingerprint) {
		return nil, errors.New("provision: confirmed SHA-256 fingerprint is required")
	}
	// A key rejection is an authentication failure, whether or not sshd advertises publickey in its method list.
	used := new(atomic.Bool)
	used.Store(true)
	return c.dial(ctx, target, username, []ssh.AuthMethod{ssh.PublicKeys(signer)}, used, confirmedFingerprint)
}

func (c *Client) dial(ctx context.Context, target Target, username string, auth []ssh.AuthMethod, asked *atomic.Bool, confirmedFingerprint string) (*Connection, error) {
	resolveCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	addrs, err := target.publicAddresses(resolveCtx, c.resolver)
	if err != nil {
		return nil, err
	}
	if len(addrs) > maxTargetAddrs {
		return nil, ErrUnsafeTarget
	}

	var lastErr error
	for _, addr := range addrs {
		conn, err := c.dialPinned(resolveCtx, ctx, target, addr, username, auth, asked, confirmedFingerprint)
		if err == nil {
			if err := ctx.Err(); err != nil {
				_ = conn.Close()
				return nil, err
			}
			return conn, nil
		}
		if errors.Is(err, ErrHostKey) {
			lastErr = ErrHostKey
			continue // another public address may be the pinned member of a load-balanced host
		}
		if resolveCtx.Err() != nil {
			return nil, resolveCtx.Err()
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = ErrNoAddress
	}
	return nil, fmt.Errorf("provision: SSH connection failed: %w", lastErr)
}

// Connection is an authenticated SSH client whose lifetime follows the context
// passed to Dial. Close it when the provisioning phase ends.
type Connection struct {
	mu     sync.Mutex
	client *ssh.Client
	stop   func() bool
	user   string
}

// PrivilegedCommand runs a command with root privileges without prompting for a second password.
func (c *Connection) PrivilegedCommand(command string) string {
	if c == nil || c.user == "" || c.user == "root" {
		return command
	}
	return "sudo -n sh -c " + shellQuote(command)
}

// NewSession opens one SSH session on the verified connection.
func (c *Connection) NewSession() (*ssh.Session, error) {
	if c == nil {
		return nil, errors.New("provision: SSH connection is closed")
	}
	c.mu.Lock()
	client := c.client
	c.mu.Unlock()
	if client == nil {
		return nil, errors.New("provision: SSH connection is closed")
	}
	return client.NewSession()
}

// Close ends the SSH connection and stops its cancellation hook.
func (c *Connection) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	client, stop := c.client, c.stop
	c.client, c.stop = nil, nil
	c.mu.Unlock()
	if client == nil {
		return nil
	}
	if stop != nil {
		stop()
	}
	return client.Close()
}

func (c *Client) fingerprintAt(ctx context.Context, target Target, addr netip.Addr) (string, string, error) {
	conn, err := c.dialer.DialContext(ctx, "tcp", net.JoinHostPort(addr.String(), strconv.Itoa(int(target.port))))
	if err != nil {
		return "", "", err
	}
	defer conn.Close()
	stopHandshake, err := setHandshakeDeadline(ctx, conn, c.timeout)
	if err != nil {
		return "", "", err
	}
	defer stopHandshake()

	var fingerprint, algorithm string
	config := &ssh.ClientConfig{
		User:              "root",
		HostKeyAlgorithms: preferredHostKeyAlgorithms(),
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			fingerprint, algorithm = ssh.FingerprintSHA256(key), key.Type()
			return errHostKeySeen
		},
	}
	_, _, _, err = ssh.NewClientConn(conn, target.Address(), config)
	if errors.Is(err, errHostKeySeen) && fingerprint != "" {
		return fingerprint, algorithm, nil
	}
	if err == nil {
		return "", "", errors.New("provision: SSH handshake unexpectedly continued past host-key discovery")
	}
	return "", "", err
}

// preferredHostKeyAlgorithms moves Ed25519 to the front of the supported SSH
// host-key list while retaining the library's remaining order and fallbacks.
func preferredHostKeyAlgorithms() []string {
	algorithms := ssh.SupportedAlgorithms().HostKeys
	for i, algorithm := range algorithms {
		if algorithm == ssh.KeyAlgoED25519 {
			copy(algorithms[1:i+1], algorithms[:i])
			algorithms[0] = ssh.KeyAlgoED25519
			break
		}
	}
	return algorithms
}

func (c *Client) dialPinned(handshakeParent, lifetime context.Context, target Target, addr netip.Addr, username string, auth []ssh.AuthMethod, asked *atomic.Bool, expected string) (*Connection, error) {
	handshakeCtx, cancel := context.WithTimeout(handshakeParent, c.timeout)
	defer cancel()
	conn, err := c.dialer.DialContext(handshakeCtx, "tcp", net.JoinHostPort(addr.String(), strconv.Itoa(int(target.port))))
	if err != nil {
		return nil, err
	}
	stopHandshake, err := setHandshakeDeadline(handshakeCtx, conn, c.timeout)
	if err != nil {
		conn.Close()
		return nil, err
	}
	defer stopHandshake()

	config := &ssh.ClientConfig{
		User:              username,
		Auth:              auth,
		Config:            ssh.Config{Ciphers: sshCiphers()},
		HostKeyAlgorithms: preferredHostKeyAlgorithms(),
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if ssh.FingerprintSHA256(key) != expected {
				return ErrHostKey
			}
			return nil
		},
	}
	clientConn, chans, reqs, err := ssh.NewClientConn(conn, target.Address(), config)
	if err != nil {
		conn.Close()
		return nil, classifyAuthError(err, asked.Load())
	}
	stopHandshake()
	if err := conn.SetDeadline(time.Time{}); err != nil {
		clientConn.Close()
		return nil, err
	}
	client := ssh.NewClient(clientConn, chans, reqs)
	stop := context.AfterFunc(lifetime, func() { _ = client.Close() })
	return &Connection{client: client, stop: stop, user: username}, nil
}

// passwordAuth is the login the owner typed, offered the two ways sshd takes a password: as the password method and, when
// that is not offered (OpenSSH with PasswordAuthentication no and KbdInteractiveAuthentication yes, PAM-only images), as
// the answer to every keyboard-interactive prompt. asked turns true once the password has been handed to the server.
func passwordAuth(password string) (methods []ssh.AuthMethod, asked *atomic.Bool) {
	asked = new(atomic.Bool)
	return []ssh.AuthMethod{
		ssh.PasswordCallback(func() (string, error) {
			asked.Store(true)
			return password, nil
		}),
		ssh.KeyboardInteractive(func(_, _ string, questions []string, _ []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i := range answers {
				answers[i] = password
			}
			if len(questions) > 0 {
				asked.Store(true)
			}
			return answers, nil
		}),
	}, asked
}

// classifyAuthError tells a refused password from a server that never took one. x/crypto/ssh reports both as the same
// "unable to authenticate ... no supported methods remain" error; passwordAsked says whether the password left the panel.
// Any other failure (host key, network, timeout) passes through unchanged, also one that only quotes those words: a disconnect carries
// a text of the sender, and until the keys are in use anybody on the way can send one.
func classifyAuthError(err error, passwordAsked bool) error {
	if err == nil || !strings.HasPrefix(err.Error(), "ssh: handshake failed: ssh: unable to authenticate") {
		return err
	}
	if passwordAsked {
		return fmt.Errorf("%w: %w", ErrAuthRejected, err)
	}
	return fmt.Errorf("%w: %w", ErrNoPasswordAuth, err)
}

func validSSHUsername(username string) bool {
	if len(username) < 1 || len(username) > 32 {
		return false
	}
	for i, r := range username {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' || i > 0 && (r >= '0' && r <= '9' || r == '-' || r == '.') {
			continue
		}
		return false
	}
	return true
}

func setHandshakeDeadline(ctx context.Context, conn net.Conn, timeout time.Duration) (func() bool, error) {
	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	if ctx.Err() != nil {
		stop()
		return nil, ctx.Err()
	}
	return stop, nil
}

func validFingerprint(value string) bool {
	if !strings.HasPrefix(value, "SHA256:") {
		return false
	}
	fingerprint := strings.TrimPrefix(value, "SHA256:")
	decoded, err := base64.RawStdEncoding.DecodeString(fingerprint)
	if err != nil {
		return false
	}
	return len(decoded) == 32 && len(fingerprint) == 43
}

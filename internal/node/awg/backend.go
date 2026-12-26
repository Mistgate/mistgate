package awg

import (
	"context"
	"fmt"

	"github.com/mistgate/mistgate/internal/node/awg/awgcfg"
	"github.com/mistgate/mistgate/internal/plugin"
)

// deviceConfig is what a backend builds an interface from.
type deviceConfig struct {
	Port       uint16
	PrivateKey [32]byte
	Version    string
	Obf        awgcfg.Obfuscation
	Tunnel     plugin.Tunnel
}

// awgBackend is one way to run an AmneziaWG interface: the kernel module (own genetlink client) or amneziawg-go
// inside the agent process. One interface = one profile = one UDP port; peers are changed
// on the live interface and never by "remove + add" of an unchanged active peer (the client would freeze for 15 s).
// The engine serialises calls; a backend may assume that.
type awgBackend interface {
	Name() string    // "kernel" | "userspace"
	Version() string // EngineInfo text: "amneziawg-go v3.1.20260828" | "amneziawg kernel module, genl v3, maxattr 34"
	Is31() bool      // knows RandomTrailers, DisableCookies and the other 3.1 keys
	// Create builds the interface (key, port, obfuscation, address, MTU) and brings it up. Anything half-built is
	// removed on failure; an existing interface of the same name is replaced, never reused.
	Create(ctx context.Context, name string, d deviceConfig) error
	// SetPeers applies peer operations in order. replace drops all other peers first. The engine sends batches
	// of at most peerBatch with the removals first.
	SetPeers(ctx context.Context, name string, replace bool, peers []awgcfg.Peer) error
	// Stats dumps the peers with counters, last handshake, endpoint and allowed ips.
	Stats(ctx context.Context, name string) ([]awgcfg.PeerStat, error)
	SetMTU(ctx context.Context, name string, mtu int) error
	// LinkUp reports false only when the interface is known to be missing or down.
	LinkUp(name string) bool
	Destroy(ctx context.Context, name string) error
	Close() error
}

// unknownPeerSource reports handshake initiations from unknown keys since the last call (kernel multicast group
// "auth", or the pinned userspace log template).
type unknownPeerSource interface {
	TakeUnknownPeers(name string) uint32
}

// unknownPeerWatcher subscribes to kernel notifications for the lifetime of a debug capture.
type unknownPeerWatcher interface {
	WatchUnknownPeers(fn func(ifname string)) func()
}

const unknownInitiationLogFormat = "Received invalid initiation message from %s"

func isUnknownInitiationLog(format string) bool {
	return format == unknownInitiationLogFormat
}

// handshakeSource reports, per peer, the handshake initiations that reached the interface and the responses it sent since
// the last call (agent.proto LinkCounters, links/3). Only the userspace backend has one: the kernel module's netlink
// statistics carry the last handshake time and the byte counters of a peer, and its "auth" multicast group reports unknown
// keys only, so nothing there tells an initiation from a response (the engine then leaves the counters zero and the panel
// reads the backend from AwgHealth to say "not known").
type handshakeSource interface {
	TakeHandshakes(name string, keys [][32]byte) map[[32]byte]handshakeCounts
}

type handshakeCounts struct {
	initiations, responses uint32
}

// The pinned amneziawg-go templates (device/receive.go, device/noise-protocol.go and device/send.go), whose first argument
// is the *device.Peer: a valid initiation of a known key (and its replays and floods, refused before an answer), the
// response the device starts to send, and the two ways that response fails to leave.
const (
	initiationLogFormat       = "%v - Received handshake initiation"
	initiationReplayLogFormat = "%v - ConsumeMessageInitiation: handshake replay @ %v"
	initiationFloodLogFormat  = "%v - ConsumeMessageInitiation: handshake flood"
	responseLogFormat         = "%v - Sending handshake response"
	responseCreateFailFormat  = "%v - Failed to create response message: %v"
	responseSendFailFormat    = "%v - Failed to send handshake response: %v"
)

// handshakeLogKind is +1 for an initiation, +2 for a response sent and -2 for a response that did not leave, 0 otherwise.
func handshakeLogKind(format string) int {
	switch format {
	case initiationLogFormat, initiationReplayLogFormat, initiationFloodLogFormat:
		return 1
	case responseLogFormat:
		return 2
	case responseCreateFailFormat, responseSendFailFormat:
		return -2
	}
	return 0
}

// userspaceErrorLogMessage keeps the live log's formatted text and returns the template for the private journal.
func userspaceErrorLogMessage(format string, args ...any) (message, template string) {
	template = "amneziawg-go: " + format
	return fmt.Sprintf(template, args...), template
}

// peerBatch is the largest number of peers in one SetPeers call (one netlink attribute holds 64 KiB).
const peerBatch = 250

// BackendStatus says which backend the engine runs, or why there is none.
type BackendStatus struct {
	Mode      string // what was asked: auto | kernel | userspace
	Name      string // "kernel" | "userspace"; "" when unavailable
	Version   string
	Available bool
	// Fallback: the setting is "kernel", the module does not load and userspace serves instead. Reason then says why the
	// module is not used. The engine stays on userspace until it is built again (never by itself, choose.go).
	Fallback bool
	Reason   string // when unavailable (or Fallback): a short English fact, e.g. "no /dev/net/tun"
}

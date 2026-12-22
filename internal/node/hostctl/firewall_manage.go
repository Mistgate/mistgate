package hostctl

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Firewall management (issue #82, step 2): the owner asks Mistgate to close the server's incoming connections with UFW,
// leaving open SSH, everything the agent already keeps open in UFW (SyncInboundPorts), 80/tcp when ACME answers HTTP-01,
// and the owner's own exceptions. Only an installed UFW that is off or lets everything in can be taken over; firewalld and
// a UFW the owner already closes are never touched.
//
// Losing SSH must never be permanent: before UFW closes anything, a transient systemd timer is armed that puts the old
// policy and the old ENABLED back by itself, whatever happens to the agent (crash, restart, a lost link). Only a confirm
// (the panel reached SSH again, or the owner said so) stops it. Turning management off restores the same old state.

// FirewallManager is implemented by the Linux host. The agent type-asserts it (like ForwardExceptionFixer).
type FirewallManager interface {
	// PlanFirewall says what enabling would keep open and close, and whether this host can be managed at all.
	PlanFirewall(ctx context.Context, req FirewallRequest) (FirewallPlan, error)
	// EnableFirewall arms the rollback, adds the allow rules and closes incoming connections. Any failure undoes it.
	EnableFirewall(ctx context.Context, req FirewallRequest) (FirewallPlan, error)
	// ConfirmFirewall stops the rollback of the enable whose deadline is armedUntil (0 = whichever waits).
	// ErrFirewallRolledBack when it already ran, ErrFirewallStale when another enable waits now.
	ConfirmFirewall(ctx context.Context, armedUntil int64) error
	// SetFirewallExceptions replaces the owner's exceptions of a managed UFW.
	SetFirewallExceptions(ctx context.Context, exceptions []FirewallException) error
	// DisableFirewall puts back the policy and ENABLED UFW had before Mistgate took it over and removes our guard rules.
	DisableFirewall(ctx context.Context) error
	// SyncFirewallGuard keeps the guard rules of a managed UFW in step (a new SSH port, 80 for HTTP-01) and notices a
	// rollback that ran. Cheap when nothing changed: the agent calls it on every reconcile.
	SyncFirewallGuard(ctx context.Context, web80 bool) error
	// FirewallState is the stored state, for the doctor and the plan.
	FirewallState() FirewallState
}

// FirewallException is one port or port range the owner keeps open by hand, with an optional note.
type FirewallException struct {
	Protocol string `json:"protocol"` // tcp | udp
	From     uint16 `json:"from"`
	To       uint16 `json:"to"` // == From for one port
	Note     string `json:"note,omitempty"`
}

// FirewallRequest carries what the agent knows besides the host: the SSH port the panel itself uses, whether ACME needs
// 80/tcp, the exceptions and how long the rollback waits.
type FirewallRequest struct {
	KeepTCP    []uint16
	Web80      bool
	Exceptions []FirewallException
	Rollback   time.Duration
	// Forward names the traffic this node forwards for others ("awg", "relay", "warp"). A closed UFW drops forwarded packets
	// (DEFAULT_FORWARD_POLICY=DROP), so a non-empty list makes the enable add the narrow Mistgate-only FORWARD exceptions of
	// the doctor fix allow_forwarding (ApplyForwardExceptions); an empty one changes nothing there.
	Forward []string
}

// FirewallState is what <state>/firewall.json keeps between agent restarts.
type FirewallState struct {
	Managed     bool                `json:"managed"`
	PrevEnabled bool                `json:"prev_enabled"`
	PrevPolicy  string              `json:"prev_policy"` // allow | deny | reject: DEFAULT_INPUT_POLICY before
	Exceptions  []FirewallException `json:"exceptions,omitempty"`
	KeepTCP     []uint16            `json:"keep_tcp,omitempty"`
	SSH         []uint16            `json:"ssh,omitempty"` // the ports that got an SSH rule: one stays while anything listens on it
	// ForwardOwned: the enable switched the FORWARD exceptions on (they were not before), so turning management off or a
	// rollback takes them away again. Exceptions the owner approved by the doctor fix are never touched.
	ForwardOwned bool  `json:"forward_owned,omitempty"`
	ArmedUntil   int64 `json:"armed_until,omitempty"` // unix; the rollback runs then unless confirmed
	RolledBack   int64 `json:"rolled_back,omitempty"` // unix of the last rollback the timer ran
}

// FirewallPlan is what the plan and the enable report back (CommandResult params).
type FirewallPlan struct {
	// Refusal is "" when the host can be managed, else: no_ufw, firewalld, already_closed, managed, no_ssh_port.
	Refusal    string
	UFWEnabled bool
	Policy     string   // allow | deny | reject
	SSH        []uint16 // the SSH ports kept open
	TCP        []string // the agent's own TCP ports and ranges ("443", "20000:30000")
	UDP        []string
	Web80      bool
	Exceptions []FirewallException
	Forward    []string // the forwarded traffic of this node (FirewallRequest.Forward): Mistgate adds narrow FORWARD exceptions for it
	Foreign    []string // the owner's own rules ("deny 8443/udp"), left as they are
	Conflicts  []string // the ones among them that deny a port we keep open
	ArmedUntil int64
	Managed    bool  // Mistgate manages UFW now (Refusal is "managed")
	RolledBack int64 // unix of the last rollback, when it is not managed any more
}

var (
	ErrFirewallRefused    = errors.New("firewall cannot be managed here")
	ErrFirewallNotManaged = errors.New("firewall is not managed by Mistgate")
	ErrFirewallRolledBack = errors.New("the firewall rollback already ran")
	ErrFirewallStale      = errors.New("the confirm is for another enable")
)

const (
	MaxFirewallExceptions   = 32
	maxFirewallNote         = 60
	DefaultFirewallRollback = 3 * time.Minute
	minFirewallRollback     = time.Minute
	maxFirewallRollback     = 10 * time.Minute
)

// ValidateFirewallExceptions checks the owner's exceptions before anything runs: protocol, a real range, a short note
// without control characters, and not too many.
func ValidateFirewallExceptions(in []FirewallException) error {
	if len(in) > MaxFirewallExceptions {
		return fmt.Errorf("%d exceptions, at most %d", len(in), MaxFirewallExceptions)
	}
	for _, e := range in {
		if e.Protocol != "tcp" && e.Protocol != "udp" {
			return fmt.Errorf("exception protocol %q", e.Protocol)
		}
		if e.From == 0 || e.To < e.From {
			return fmt.Errorf("exception ports %d-%d", e.From, e.To)
		}
		if len(e.Note) > maxFirewallNote || strings.ContainsFunc(e.Note, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			return fmt.Errorf("exception note %q", e.Note)
		}
	}
	return nil
}

// FirewallRollbackOf bounds a requested rollback delay (0 = the default 3 minutes).
func FirewallRollbackOf(d time.Duration) time.Duration {
	switch {
	case d == 0:
		return DefaultFirewallRollback
	case d < minFirewallRollback:
		return minFirewallRollback
	case d > maxFirewallRollback:
		return maxFirewallRollback
	}
	return d
}

// expr is the exception as UFW writes a port or range: "8080" or "5000:5010".
func (e FirewallException) expr() string {
	if e.To == e.From {
		return strconv.Itoa(int(e.From))
	}
	return strconv.Itoa(int(e.From)) + ":" + strconv.Itoa(int(e.To))
}

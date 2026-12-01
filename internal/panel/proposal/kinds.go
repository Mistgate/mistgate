package proposal

import "time"

// The kinds of proposal, the values of proposal.kind.
const (
	KindPortMove      = "port_move"
	KindRealityTarget = "reality_target"
	KindRelayLeg      = "relay_leg"
)

// Limits bound how often the panel changes one object by itself: no more than Max applied changes within Window, and Pause
// between two of them. A zero Max or Pause is no limit of that kind.
type Limits struct {
	Pause, Window time.Duration
	Max           int
}

// KindInfo is what the panel knows about a kind of proposal before it has seen one.
type KindInfo struct {
	// AutoClosed maps a protocol to the reason mode auto is not offered for it ("amnezia_keys": the change would reach people
	// only by new keys). On such a server the mode is suggest at most.
	AutoClosed map[string]string
	// PublicValues: from and to may go to events and Telegram (ports: yes; the names of REALITY targets: no).
	PublicValues bool
	// Revertible: an applied proposal of the kind can be undone ("Вернуть как было").
	Revertible bool
	// Limits for the automaton of the kind (the window is the one the caller reads the applied changes over).
	Limits Limits
}

// Kinds holds the three kinds. reality_target and relay_leg have no limits and are not revertible until the step that adds their
// automaton says otherwise; each such step fills its own line.
var Kinds = map[string]KindInfo{
	KindPortMove: {
		AutoClosed: map[string]string{
			"awg":         "amnezia_keys",
			"mtproto":     "telegram_proxy",
			"trusttunnel": "trusttunnel",
		},
		PublicValues: true,
		Revertible:   true,
		Limits:       Limits{Pause: 6 * time.Hour, Window: 48 * time.Hour, Max: 3},
	},
	KindRealityTarget: {},
	KindRelayLeg:      {},
}

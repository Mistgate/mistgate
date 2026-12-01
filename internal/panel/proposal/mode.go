// Package proposal is the logic of the panel's proposals that has no I/O and no API: the modes of automation (off, suggest,
// auto), which mode is in force for an object (Resolve), and what the panel does about one problem at one moment (Decide). The
// rows live in package store, the API in proto/mistgate/proposal/v1; this package imports neither the generated code nor
// anything a Worker would pay for.
package proposal

import "github.com/mistgate/mistgate/internal/panel/store"

// Mode is how far the panel goes by itself for one kind of change.
type Mode string

const (
	// ModeOff: the panel proposes nothing and stales what waits.
	ModeOff Mode = "off"
	// ModeSuggest: the panel proposes, the owner decides.
	ModeSuggest Mode = "suggest"
	// ModeAuto: the panel makes the change itself, but only when a second source confirms the problem.
	ModeAuto Mode = "auto"
)

// DefaultMode is the mode of a panel that has none set. After an update it is what every installation is in: the migration
// writes no row, and nothing here may ever make it auto.
const DefaultMode = ModeSuggest

// Sources of a mode, the second result of Resolve.
const (
	SourceDefault = "default"
	SourcePanel   = store.AutomationScopePanel
	SourceNode    = store.AutomationScopeNode
	SourceProfile = store.AutomationScopeProfile
	SourceServer  = store.AutomationScopeServer
)

func (m Mode) valid() bool { return m == ModeOff || m == ModeSuggest || m == ModeAuto }

// care orders the modes from the most careful (0) to the least.
func (m Mode) care() int {
	switch m {
	case ModeOff:
		return 0
	case ModeSuggest:
		return 1
	}
	return 2
}

// Resolve is the mode of kind for one server: the most careful of the modes set at the server, its node and its profile
// (off, then suggest, then auto; on a tie the server, then the node, then the profile is named as the source). When none of
// them is set, the panel's own line; when there is none either, DefaultMode. The second result says where the mode comes from:
// "server", "node", "profile", "panel" or "default". A level is "set" when it has a line, and "inherited" when it has none.
// An id that is empty names no level.
func Resolve(rows []store.AutomationMode, kind, nodeID, profileID, inboundID string) (Mode, string) {
	var best Mode
	var source string
	for _, level := range [...]struct{ scope, id string }{
		{SourceServer, inboundID}, {SourceNode, nodeID}, {SourceProfile, profileID},
	} {
		if level.id == "" {
			continue
		}
		for _, r := range rows {
			if r.Kind != kind || r.Scope != level.scope || r.ScopeID != level.id || !Mode(r.Mode).valid() {
				continue
			}
			if m := Mode(r.Mode); best == "" || m.care() < best.care() {
				best, source = m, level.scope
			}
		}
	}
	if best != "" {
		return best, source
	}
	for _, r := range rows {
		if r.Kind == kind && r.Scope == SourcePanel && r.ScopeID == "" && Mode(r.Mode).valid() {
			return Mode(r.Mode), SourcePanel
		}
	}
	return DefaultMode, SourceDefault
}

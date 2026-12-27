package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/plugin"
)

// model is the desired state as the agent holds it: per inbound the spec and the COMPLETE credential
// set. Deltas from the panel are merged into it here; engines always receive the whole set.
type model struct {
	revision uint64
	inbounds map[string]*inbound
	partial  bool
	issues   []stateIssue
	settings *pb.NodeSettings
	// warp is the node-level WARP configuration; nil = this node has no WARP, Enabled=false = paused. It is replaced
	// as a whole and never mutated once stored (agent.proto "AWG AND WARP").
	warp *plugin.WarpSpec
	// relays are the forwarded ports of the node (agent.proto "RELAY FORWARDS"), sorted by id; nil = none. Replaced as a whole.
	relays []plugin.RelayForward
	// bridgeServe and bridgeDials are the persisted reverse-relay endpoints. Empty wrappers clear them in a delta.
	bridgeServe *plugin.BridgeServe
	bridgeDials []plugin.BridgeDial
}

type inbound struct {
	spec     plugin.InboundSpec
	creds    map[string]plugin.UserCred
	parseErr string
	credWarn []string // credentials of the last message that were skipped; the inbound runs with the rest
	applyErr string
}

type stateIssue struct {
	kind, id, reason string
}

type partialStateError struct{ issues []stateIssue }

func (e *partialStateError) Error() string {
	return fmt.Sprintf("desired state contains %d invalid item(s)", len(e.issues))
}

var (
	errBaseMismatch = errors.New("base revision does not match the applied revision")
	errRejected     = errors.New("rejected")
)

func rejectf(format string, a ...any) error {
	return fmt.Errorf("%w: %s", errRejected, fmt.Sprintf(format, a...))
}

func newModel() *model { return &model{inbounds: map[string]*inbound{}} }

func (m *model) clone() *model {
	c := &model{revision: m.revision, partial: m.partial, issues: append([]stateIssue(nil), m.issues...), settings: m.settings, warp: m.warp,
		relays: append([]plugin.RelayForward(nil), m.relays...), bridgeServe: cloneBridgeServe(m.bridgeServe), bridgeDials: cloneBridgeDials(m.bridgeDials),
		inbounds: make(map[string]*inbound, len(m.inbounds))}
	for id, in := range m.inbounds {
		ci := &inbound{spec: in.spec, creds: make(map[string]plugin.UserCred, len(in.creds)), parseErr: in.parseErr, applyErr: in.applyErr, credWarn: in.credWarn}
		for k, v := range in.creds {
			ci.creds[k] = v
		}
		c.inbounds[id] = ci
	}
	return c
}

// merge applies a DesiredState on top of cur and returns the new model; cur is never modified. Invalid
// items are recorded on the result so the caller can apply the valid remainder and report PARTIAL.
// known says whether a protocol has an engine on this node.
func merge(cur *model, ds *pb.DesiredState, known func(protocol string) bool) (*model, error) {
	var next *model
	switch {
	case ds.BaseRevision == 0: // full snapshot: anything not listed is removed
		next = newModel()
	case ds.BaseRevision != cur.revision:
		return nil, errBaseMismatch
	default:
		next = cur.clone()
	}
	var issues []stateIssue
	next.revision = ds.Revision
	if ds.Settings != nil {
		next.settings = ds.Settings
	} else if next.settings == nil {
		next.settings = cur.settings
	}
	full := ds.BaseRevision == 0
	if ds.Warp != nil {
		next.issues = filterStateIssues(next.issues, func(issue stateIssue) bool { return issue.kind != "warp" })
	}
	if ds.Relays != nil {
		next.issues = filterStateIssues(next.issues, func(issue stateIssue) bool { return issue.kind != "relay" })
	}
	if ds.BridgeServe != nil {
		next.issues = filterStateIssues(next.issues, func(issue stateIssue) bool { return issue.kind != "bridge_serve" })
	}
	if ds.BridgeDials != nil {
		next.issues = filterStateIssues(next.issues, func(issue stateIssue) bool { return issue.kind != "bridge_dial" })
	}
	for _, id := range ds.RemovedInboundIds {
		next.issues = filterStateIssues(next.issues, func(issue stateIssue) bool { return issue.id != id || issue.kind == "warp" || issue.kind == "relay" })
	}
	// WARP: presence replaces the whole configuration (a delta too), absence in a delta keeps it, absence in a full
	// state means this node has no WARP (next started empty above).
	if ds.Warp != nil {
		w, err := warpFromPB(ds.Warp)
		if err != nil {
			issues = append(issues, stateIssue{kind: "warp", reason: err.Error()})
		} else {
			next.warp = w
		}
	} else if full {
		next.warp = nil
	}
	// Relay forwards: the same rule. Presence (an empty list too) replaces the list, absence in a delta keeps it.
	if ds.Relays != nil {
		next.relays = nil
		rs, rejected := relaysFromPB(ds.Relays)
		next.relays = rs
		for _, err := range rejected {
			issues = append(issues, stateIssue{kind: "relay", reason: err.Error()})
		}
	} else if full {
		next.relays = nil
	}
	if ds.BridgeServe != nil {
		serve, err := bridgeServeFromPB(ds.BridgeServe)
		if err != nil {
			next.bridgeServe = nil
			issues = append(issues, stateIssue{kind: "bridge_serve", reason: err.Error()})
		} else {
			next.bridgeServe = serve
		}
	} else if full {
		next.bridgeServe = nil
	}
	if ds.BridgeDials != nil {
		dials, rejected := bridgeDialsFromPB(ds.BridgeDials)
		next.bridgeDials = dials
		for _, err := range rejected {
			issues = append(issues, stateIssue{kind: "bridge_dial", reason: err.Error()})
		}
	} else if full {
		next.bridgeDials = nil
	}
	for _, id := range ds.RemovedInboundIds {
		delete(next.inbounds, id)
	}
	seen := map[string]bool{}
	for _, is := range ds.Inbounds {
		if is == nil || is.InboundId == "" {
			issues = append(issues, stateIssue{kind: "inbound_item", reason: "inbound without id"})
			continue
		}
		next.issues = filterStateIssues(next.issues, func(issue stateIssue) bool {
			return issue.id != is.InboundId || (issue.kind != "inbound" && issue.kind != "inbound_item")
		})
		if seen[is.InboundId] {
			issues = append(issues, stateIssue{kind: "inbound_item", id: is.InboundId, reason: fmt.Sprintf("inbound %s listed twice", is.InboundId)})
			continue
		}
		seen[is.InboundId] = true
		in := next.inbounds[is.InboundId]
		if is.Spec == nil && in == nil {
			in = &inbound{spec: plugin.InboundSpec{ID: is.InboundId}, creds: map[string]plugin.UserCred{}, parseErr: fmt.Sprintf("inbound %s: new inbound without spec", is.InboundId)}
			next.inbounds[is.InboundId] = in
			issues = append(issues, stateIssue{kind: "inbound", id: is.InboundId, reason: in.parseErr})
			continue
		}
		if in == nil {
			in = &inbound{spec: plugin.InboundSpec{ID: is.InboundId}, creds: map[string]plugin.UserCred{}}
			next.inbounds[is.InboundId] = in
		}
		in.applyErr = ""
		if is.Spec != nil {
			in.parseErr = ""
			spec, err := specFromPB(is.InboundId, is.Spec)
			if err != nil {
				in.spec = plugin.InboundSpec{ID: is.InboundId}
				in.creds = map[string]plugin.UserCred{}
				in.parseErr = err.Error()
				issues = append(issues, stateIssue{kind: "inbound", id: is.InboundId, reason: in.parseErr})
				continue
			}
			if !known(spec.Protocol) {
				in.spec = plugin.InboundSpec{ID: is.InboundId}
				in.creds = map[string]plugin.UserCred{}
				in.parseErr = fmt.Sprintf("inbound %s: no engine for protocol %q", is.InboundId, spec.Protocol)
				issues = append(issues, stateIssue{kind: "inbound", id: is.InboundId, reason: in.parseErr})
				continue
			}
			in.spec = spec
		} else if in.parseErr != "" && in.spec.Protocol == "" {
			issues = append(issues, stateIssue{kind: "inbound", id: is.InboundId, reason: in.parseErr})
			continue
		} else {
			in.parseErr = ""
		}
		if is.CredsReplace || full {
			in.creds = make(map[string]plugin.UserCred, len(is.Creds))
		}
		for _, id := range is.RemovedCredIds {
			delete(in.creds, id)
		}
		credSeen := map[string]bool{}
		var credErrors []string
		for _, c := range is.Creds {
			if c != nil && c.CredId != "" && credSeen[c.CredId] {
				msg := fmt.Sprintf("inbound %s: duplicate credential id %s", is.InboundId, c.CredId)
				credErrors = append(credErrors, msg)
				issues = append(issues, stateIssue{kind: "inbound", id: is.InboundId, reason: msg})
				continue
			}
			uc, err := credFromPB(c)
			if err != nil {
				msg := fmt.Sprintf("inbound %s: %v", is.InboundId, err)
				credErrors = append(credErrors, msg)
				issues = append(issues, stateIssue{kind: "inbound", id: is.InboundId, reason: msg})
				continue
			}
			credSeen[uc.CredID] = true
			in.creds[uc.CredID] = uc
		}
		in.credWarn = credErrors
	}
	next.issues = append(next.issues, issues...)
	next.partial = len(next.issues) != 0
	for _, in := range next.inbounds {
		if in.parseErr != "" {
			next.partial = true
			break
		}
	}
	if len(issues) != 0 {
		return next, &partialStateError{issues: issues}
	}
	return next, nil
}

func filterStateIssues(issues []stateIssue, keep func(stateIssue) bool) []stateIssue {
	out := issues[:0]
	for _, issue := range issues {
		if keep(issue) {
			out = append(out, issue)
		}
	}
	return out
}

func specFromPB(id string, s *pb.InboundSpec) (plugin.InboundSpec, error) {
	if s.InboundId != "" && s.InboundId != id {
		return plugin.InboundSpec{}, rejectf("inbound %s: spec carries id %s", id, s.InboundId)
	}
	if s.Protocol == "" {
		return plugin.InboundSpec{}, rejectf("inbound %s: empty protocol", id)
	}
	l := s.Listen
	if l == nil {
		return plugin.InboundSpec{}, rejectf("inbound %s: no listen", id)
	}
	if l.Network != "udp" && l.Network != "tcp" {
		return plugin.InboundSpec{}, rejectf("inbound %s: network %q", id, l.Network)
	}
	if l.Port == 0 || l.Port > 65535 || l.HopFrom > 65535 || l.HopTo > 65535 {
		return plugin.InboundSpec{}, rejectf("inbound %s: port out of range", id)
	}
	if (l.HopFrom != 0 || l.HopTo != 0) && (l.HopFrom == 0 || l.HopTo < l.HopFrom) {
		return plugin.InboundSpec{}, rejectf("inbound %s: bad hop range %d-%d", id, l.HopFrom, l.HopTo)
	}
	sp := plugin.InboundSpec{
		ID: id, Protocol: s.Protocol, ProfileID: s.ProfileId, Version: s.SpecVersion, Enabled: s.Enabled,
		Listen: plugin.Listen{Network: l.Network, Port: uint16(l.Port), HopFrom: uint16(l.HopFrom), HopTo: uint16(l.HopTo)},
		Egress: s.Egress, Settings: json.RawMessage(s.SettingsJson),
	}
	if s.Tls != nil {
		if s.Tls.Mode < 0 || s.Tls.Mode > pb.TlsMode_TLS_MODE_SELF_SIGNED {
			return plugin.InboundSpec{}, rejectf("inbound %s: tls mode %d", id, s.Tls.Mode)
		}
		sp.TLS = plugin.TLS{Mode: plugin.TLSMode(s.Tls.Mode), ServerName: s.Tls.ServerName}
	}
	if s.Tunnel != nil {
		t, err := tunnelFromPB(s.Tunnel)
		if err != nil {
			return plugin.InboundSpec{}, rejectf("inbound %s: %v", id, err)
		}
		sp.Tunnel = t
	}
	return sp, nil
}

func credFromPB(c *pb.Credential) (plugin.UserCred, error) {
	if c == nil || c.CredId == "" {
		return plugin.UserCred{}, errors.New("credential without id")
	}
	uc := plugin.UserCred{
		CredID: c.CredId, UserID: c.UserId, DeviceID: c.DeviceId,
		Data: json.RawMessage(c.DataJson), RateLimitBps: c.RateLimitBps, UserRateLimitBps: c.UserRateLimitBps,
	}
	if c.ValidUntilUnix > 0 {
		uc.ValidUntil = time.Unix(c.ValidUntilUnix, 0)
	}
	return uc, nil
}

func specToPB(s plugin.InboundSpec) *pb.InboundSpec {
	ps := &pb.InboundSpec{
		InboundId: s.ID, Protocol: s.Protocol, ProfileId: s.ProfileID, SpecVersion: s.Version, Enabled: s.Enabled,
		Listen:       &pb.Listen{Network: s.Listen.Network, Port: uint32(s.Listen.Port), HopFrom: uint32(s.Listen.HopFrom), HopTo: uint32(s.Listen.HopTo)},
		Tls:          &pb.Tls{Mode: pb.TlsMode(s.TLS.Mode), ServerName: s.TLS.ServerName},
		Egress:       s.Egress,
		SettingsJson: string(s.Settings),
	}
	if !s.Tunnel.IsZero() {
		ps.Tunnel = tunnelToPB(s.Tunnel)
	}
	return ps
}

func credToPB(c plugin.UserCred) *pb.Credential {
	pc := &pb.Credential{CredId: c.CredID, UserId: c.UserID, DeviceId: c.DeviceID, DataJson: string(c.Data), RateLimitBps: c.RateLimitBps, UserRateLimitBps: c.UserRateLimitBps}
	if !c.ValidUntil.IsZero() {
		pc.ValidUntilUnix = c.ValidUntil.Unix()
	}
	return pc
}

// sortedCreds returns the credentials in a stable order (by id).
func (in *inbound) sortedCreds() []plugin.UserCred {
	out := make([]plugin.UserCred, 0, len(in.creds))
	for _, c := range in.creds {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CredID < out[j].CredID })
	return out
}

// active returns the credentials that are not expired at now (the agent drops a term itself when it ends).
func (in *inbound) active(now time.Time) []plugin.UserCred {
	all := in.sortedCreds()
	out := all[:0]
	for _, c := range all {
		if c.ValidUntil.IsZero() || c.ValidUntil.After(now) {
			out = append(out, c)
		}
	}
	return out
}

func (m *model) ids() []string {
	ids := make([]string, 0, len(m.inbounds))
	for id := range m.inbounds {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// snapshot turns the model into a full DesiredState (the persisted form).
func (m *model) snapshot() *pb.DesiredState {
	ds := &pb.DesiredState{Revision: m.revision, Settings: m.settings, StateHash: m.hash(), Warp: warpToPB(m.warp), Relays: relaysToPB(m.relays),
		BridgeServe: bridgeServeToPB(m.bridgeServe), BridgeDials: bridgeDialsToPB(m.bridgeDials)}
	for _, id := range m.ids() {
		in := m.inbounds[id]
		if in.parseErr != "" {
			continue
		}
		is := &pb.InboundState{InboundId: id, Spec: specToPB(in.spec), CredsReplace: true}
		for _, c := range in.sortedCreds() {
			is.Creds = append(is.Creds, credToPB(c))
		}
		ds.Inbounds = append(ds.Inbounds, is)
	}
	return ds
}

func saveState(dir string, m *model) error {
	b, err := protojson.Marshal(m.snapshot())
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dir, fileState), b, 0o600)
}

// dropResolverGiven forgets the resolver mark when the state directory goes to another node (enroll --force under another
// node id): it was the address of the node before that may be handed out. The same node keeps it. state.json loses the mark
// alone: a restore of the rest is what lets the first state of the new panel take down the old node's tables.
func dropResolverGiven(dir, nodeID string) error {
	if old, err := readMetaFileUnlocked(dir); err == nil && old.NodeID == nodeID {
		return nil
	}
	if err := os.Remove(filepath.Join(dir, fileResolverGiven)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	path := filepath.Join(dir, fileState)
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	var ds pb.DesiredState
	if (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(b, &ds) != nil || !ds.GetSettings().GetNodeResolverStandby() {
		return nil // nothing to forget; a state that cannot be read restores nothing
	}
	ds.Settings.NodeResolverStandby = false
	if b, err = protojson.Marshal(&ds); err != nil {
		return err
	}
	return writeFileAtomic(path, b, 0o600)
}

// loadState reads the persisted state; a missing or corrupt file yields an empty model (the panel will
// resend everything) and, for corruption, an error to log.
func loadState(dir string, known func(string) bool) (*model, error) {
	b, err := os.ReadFile(filepath.Join(dir, fileState))
	if errors.Is(err, os.ErrNotExist) {
		return newModel(), nil
	} else if err != nil {
		return newModel(), err
	}
	var ds pb.DesiredState
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(b, &ds); err != nil {
		return newModel(), fmt.Errorf("%s: %w", fileState, err)
	}
	ds.BaseRevision = 0
	// A protocol whose engine is gone is skipped, not fatal: the other inbounds must come back.
	kept := ds.Inbounds[:0]
	for _, is := range ds.Inbounds {
		if is.Spec != nil && known(is.Spec.Protocol) {
			kept = append(kept, is)
		}
	}
	ds.Inbounds = kept
	m, err := merge(newModel(), &ds, known)
	if err != nil {
		var partial *partialStateError
		if errors.As(err, &partial) {
			return m, fmt.Errorf("%s: %w", fileState, err)
		}
		return newModel(), fmt.Errorf("%s: %w", fileState, err)
	}
	return m, nil
}

// applyMarks is what the agent of Version keeps about Apply, in two files. fileApplyMark holds Inbounds: those inside Apply now,
// so one found at start took the process down. fileCrashes holds Crashes: how many times in a row, by inbound and spec hash.
// Two files, because a mark can be removed on a full disk, where a shared file could not be written without it. Try ties them:
// every mark has its own, and fileCrashes names the last one it took in, so a stop between the two writes counts nothing twice.
// An older agent knows the first file only, without a version.
// In Crashes a number below zero is no crash: killedOnce or killedAgain.
type applyMarks struct {
	Version  string                    `json:"version,omitempty"`
	Boot     string                    `json:"boot,omitempty"` // of fileApplyMark: the host's boot it was written in
	Try      uint64                    `json:"try,omitempty"`
	Inbounds map[string]string         `json:"inbounds,omitempty"`
	Crashes  map[string]map[string]int `json:"crashes,omitempty"`
}

func loadApplyMarks(dir, name string) (m applyMarks, err error) {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err == nil {
		err = json.Unmarshal(b, &m)
	}
	return m, err
}

// saveApplyMarks removes the file when there is nothing to keep.
func saveApplyMarks(dir, name string, m applyMarks) error {
	path := filepath.Join(dir, name)
	if len(m.Inbounds) == 0 && len(m.Crashes) == 0 && m.Try == 0 {
		if err := os.Remove(path); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	// Renamed, so that a crash in the middle does not lose the count. Not synced: this runs in every Apply, and what a power cut
	// can lose is one count.
	if err := os.WriteFile(path+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

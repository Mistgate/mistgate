package access

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/enginever"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/panel/protocols/awg"
	"github.com/mistgate/mistgate/internal/panel/protocols/dnstunnel"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/plugin"
	"github.com/mistgate/mistgate/internal/statehash"
)

func (s *Service) protocol(id string) (protocols.Protocol, error) {
	p, ok := s.reg.Get(id)
	if !ok {
		return nil, invalid("unknown protocol %q", id)
	}
	return p, nil
}

// isTelegram: the protocol is for Telegram clients (MTProto). Its credential is the person's own key, not a link device's,
// and what it renders is never a line of a subscription.
func isTelegram(p protocols.Protocol) bool {
	_, _, telegram, _, _ := clientApps(p)
	return telegram
}

func isTrustTunnel(p protocols.Protocol) bool {
	_, _, _, trustTunnel, _ := clientApps(p)
	return trustTunnel
}

func clientApps(p protocols.Protocol) (happ, amnezia, telegram, trustTunnel bool, apps []adminv1.App) {
	for _, c := range p.Clients() {
		switch c.Client {
		case plugin.ClientHapp:
			happ = true
		case plugin.ClientAmnezia:
			amnezia = true
		case plugin.ClientTelegram:
			telegram = true
		case plugin.ClientTrustTunnel:
			trustTunnel = true
		}
	}
	if happ {
		apps = append(apps, adminv1.App_APP_HAPP)
	}
	if amnezia {
		apps = append(apps, adminv1.App_APP_AMNEZIA)
	}
	if telegram {
		apps = append(apps, adminv1.App_APP_TELEGRAM)
	}
	if trustTunnel {
		apps = append(apps, adminv1.App_APP_TRUST_TUNNEL)
	}
	return
}

func (s *Service) ListProtocols(ctx context.Context, _ *connect.Request[adminv1.ListProtocolsRequest]) (*connect.Response[adminv1.ListProtocolsResponse], error) {
	resp := &adminv1.ListProtocolsResponse{}
	for _, p := range s.reg.List() {
		def, err := p.DefaultSettings()
		if err != nil {
			return nil, s.internal("default settings", err)
		}
		// Defaults are shown masked: the real secrets are generated again when a profile is created.
		masked, err := protocols.MaskSecrets(def, s.secretPtrs[p.ID()])
		if err != nil {
			return nil, s.internal("mask defaults", err)
		}
		_, _, _, _, apps := clientApps(p)
		info := &adminv1.ProtocolInfo{
			Id: p.ID(), DisplayName: p.DisplayName(), SettingsSchemaJson: string(p.SettingsSchema()),
			DefaultSettingsJson: string(masked), Apps: apps, Experimental: protocols.IsExperimental(p),
		}
		if v := enginever.Shipped(p.ID()); v.Version != "" {
			info.Engine = engineMsg(p.ID(), v)
		}
		resp.Protocols = append(resp.Protocols, info)
	}
	return connect.NewResponse(resp), nil
}

func (s *Service) profileSummary(ctx context.Context, p store.AccessProfile, inbounds []store.AccessInbound) (*adminv1.ProfileSummary, error) {
	proto, err := s.protocol(p.Protocol)
	if err != nil {
		return nil, s.internal("profile "+p.ID, err)
	}
	merged, err := s.mergedSettings(p)
	if err != nil {
		return nil, s.internal("open profile secrets", err)
	}
	return s.summaryOf(ctx, p, proto, merged, inbounds)
}

func (s *Service) summaryOf(ctx context.Context, p store.AccessProfile, proto protocols.Protocol, merged json.RawMessage, inbounds []store.AccessInbound) (*adminv1.ProfileSummary, error) {
	happ, amnezia, telegram, trustTunnel, _ := clientApps(proto)
	users, err := s.st.Access().ProfileUsers(ctx, p.ID, happ, amnezia, telegram, trustTunnel, s.mistgateConsumes(proto.ID()))
	if err != nil {
		return nil, s.internal("profile users", err)
	}
	out := &adminv1.ProfileSummary{
		Id: p.ID, Name: p.Name, Protocol: p.Protocol, Summary: proto.Summary(merged),
		NodeCount: uint32(len(inbounds)), UserCount: uint32(len(users)), Version: p.Version,
		Formats: s.profileFormats(proto, merged), AwgVersion: protocols.AWGVersion(p.Protocol, merged),
	}
	for _, i := range inbounds {
		if i.State == "failed" {
			params := map[string]string{"inbound": i.ID, "error": i.LastError}
			if n, err := s.st.Access().Node(ctx, i.NodeID); err == nil {
				params["node"] = n.Name // "did not start on de1"
			}
			out.Warnings = append(out.Warnings, &adminv1.StatusReason{Code: "inbound_failed", Params: params})
		}
	}
	if auth.HidesNodeAddresses(ctx) {
		auth.CutMessage(ctx, out) // the failed inbound's error text can quote the node's address
	}
	return out, nil
}

// stoppedInbound is why an inbound does not run and when its node said so (unix, panel time).
type stoppedInbound struct {
	why string
	at  int64
}

// stoppedInbounds is what the nodes' statistics say and the stored state (the last apply's) cannot: the inbounds that stopped while
// they ran, with the reason. The node's page reads the same (fleet.GetNode).
func (s *Service) stoppedInbounds(ctx context.Context) (map[string]stoppedInbound, error) {
	now := s.now()
	live, err := s.st.NodeLive(ctx, now, "", false)
	if err != nil {
		return nil, s.internal("node live", err)
	}
	stopped := map[string]stoppedInbound{}
	for _, n := range live {
		for _, x := range n.Failing {
			if n.Connected && x.Down(now) {
				stopped[x.ID] = stoppedInbound{x.Detail, n.SampleAt}
			}
		}
	}
	return stopped, nil
}

// showStopped goes by statistics newer than the inbound's last edit or apply only: until then they tell of the server as it was, and
// the wizard, which waits for the outcome of an edit, would take the old failure for it.
func showStopped(in *store.AccessInbound, stopped map[string]stoppedInbound) {
	if x, ok := stopped[in.ID]; ok && in.Enabled && in.State == "active" && x.at > in.UpdatedAt.Unix() {
		in.State, in.LastError = "failed", x.why
	}
}

func (s *Service) ListProfiles(ctx context.Context, _ *connect.Request[adminv1.ListProfilesRequest]) (*connect.Response[adminv1.ListProfilesResponse], error) {
	a := s.st.Access()
	ps, err := a.Profiles(ctx)
	if err != nil {
		return nil, s.internal("list profiles", err)
	}
	order, err := s.st.ProfileOrder(ctx)
	if err != nil {
		return nil, s.internal("read profile order", err)
	}
	engines, err := s.st.NodeEngines(ctx)
	if err != nil {
		return nil, s.internal("node engines", err)
	}
	stopped, err := s.stoppedInbounds(ctx)
	if err != nil {
		return nil, err
	}
	resp := &adminv1.ListProfilesResponse{SavedProfileOrder: order}
	for _, p := range ps {
		ins, err := a.InboundsOfProfile(ctx, p.ID)
		if err != nil {
			return nil, s.internal("profile inbounds", err)
		}
		for i := range ins {
			showStopped(&ins[i], stopped)
		}
		sum, err := s.profileSummary(ctx, p, ins)
		if err != nil {
			return nil, err
		}
		sum.Engines = nodeEngines(engines).ofProfile(p.Protocol, ins)
		resp.Profiles = append(resp.Profiles, sum)
	}
	return connect.NewResponse(resp), nil
}

func (s *Service) SetProfileOrder(ctx context.Context, req *connect.Request[adminv1.SetProfileOrderRequest]) (*connect.Response[adminv1.SetProfileOrderResponse], error) {
	previous, ordered := req.Msg.PreviousProfileIds, req.Msg.ProfileIds
	switch err := s.st.SetProfileOrder(ctx, previous, ordered); {
	case errors.Is(err, store.ErrInvalidProfileOrder):
		return nil, invalid("profile order must contain distinct, nonempty IDs")
	case errors.Is(err, store.ErrConflict):
		return nil, connect.NewError(connect.CodeAborted, errors.New("profile order or membership changed"))
	case err != nil:
		return nil, s.internal("set profile order", err)
	}
	if !slices.Equal(previous, ordered) {
		s.audit(ctx, actor(ctx), "profile.order", map[string]any{"profile_count": len(ordered)})
	}
	return connect.NewResponse(&adminv1.SetProfileOrderResponse{}), nil
}

func (s *Service) GetProfile(ctx context.Context, req *connect.Request[adminv1.GetProfileRequest]) (*connect.Response[adminv1.GetProfileResponse], error) {
	a := s.st.Access()
	p, err := a.Profile(ctx, req.Msg.ProfileId)
	if errors.Is(err, store.ErrNotFound) {
		return nil, notFound("profile")
	} else if err != nil {
		return nil, s.internal("get profile", err)
	}
	ins, err := a.InboundsOfProfile(ctx, p.ID)
	if err != nil {
		return nil, s.internal("profile inbounds", err)
	}
	stopped, err := s.stoppedInbounds(ctx)
	if err != nil {
		return nil, err
	}
	for i := range ins {
		showStopped(&ins[i], stopped)
	}
	sum, err := s.profileSummary(ctx, p, ins)
	if err != nil {
		return nil, err
	}
	merged, err := s.mergedSettings(p)
	if err != nil {
		return nil, s.internal("open profile secrets", err)
	}
	masked, err := protocols.MaskSecrets(merged, s.secretPtrs[p.Protocol])
	if err != nil {
		return nil, s.internal("mask settings", err)
	}
	engines, err := s.st.NodeEngines(ctx)
	if err != nil {
		return nil, s.internal("node engines", err)
	}
	sum.Engines = nodeEngines(engines).ofProfile(p.Protocol, ins)
	resp := &adminv1.GetProfileResponse{Profile: sum, SettingsJson: string(masked)}
	if p.Protocol == awg.ID {
		use, err := a.AWGProfileUse(ctx, p.ID, s.now())
		if err != nil {
			return nil, s.internal("profile keys", err)
		}
		resp.AwgAddressesUsed, resp.AwgKeys, resp.AwgKeyOwners = uint32(use.Addresses), uint32(use.Keys), uint32(use.Owners)
		if last, err := awg.MaxPeerIndex(merged); err == nil {
			resp.AwgAddressesTotal = uint32(last - 1) // the peers are 2..last
		}
	}
	full, err := a.InboundsFull(ctx, "")
	if err != nil {
		return nil, s.internal("inbounds", err)
	}
	for _, f := range full {
		if f.Profile.ID == p.ID {
			showStopped(&f.Inbound, stopped)
			in := s.inboundProto(ctx, f, merged)
			in.Engine = nodeEngines(engines).ofInbound(in)
			resp.Inbounds = append(resp.Inbounds, in)
		}
	}
	return connect.NewResponse(resp), nil
}

// resolveSettings lays a client's settings document over base (nil = a new profile, over the defaults), lets the
// plugin normalise the result (save: it will be stored, not only previewed) and validates it. It returns the
// merged document (secrets in place) or a FieldError-carrying RPC error.
func (s *Service) resolveSettings(proto protocols.Protocol, input string, base json.RawMessage, save bool) (json.RawMessage, []protocols.FieldError, error) {
	fresh, err := proto.DefaultSettings()
	if err != nil {
		return nil, nil, s.internal("default settings", err)
	}
	old := base
	if base == nil {
		base = fresh
	}
	if input == "" {
		input = "{}"
	}
	merged, err := protocols.ResolveInput(json.RawMessage(input), base, fresh, s.secretPtrs[proto.ID()])
	if err != nil {
		return nil, nil, invalid("settings_json: %v", err)
	}
	if n, ok := proto.(protocols.SettingsNormalizer); ok {
		if merged, err = n.NormalizeSettings(protocols.NormalizeInput{Input: json.RawMessage(input), Old: old, Merged: merged, Save: save}); err != nil {
			return nil, nil, s.internal("normalize settings", err)
		}
	}
	errs := proto.Validate(merged)
	if proto.ID() == protocols.DNSTunnelID && len(errs) == 0 {
		errs = s.dnsTunnelDomainErrors(merged)
	}
	return merged, errs, nil
}

// sealSettings splits secrets out of merged settings and encrypts them for the profile row.
func (s *Service) sealSettings(proto protocols.Protocol, id string, merged json.RawMessage) (public string, sealed []byte, err error) {
	pub, secrets, err := protocols.SplitSecrets(merged, s.secretPtrs[proto.ID()])
	if err != nil {
		return "", nil, err
	}
	if len(secrets) > 0 {
		pt, err := json.Marshal(secrets)
		if err != nil {
			return "", nil, err
		}
		sealed = s.vault.Seal(pt, id)
	}
	return string(pub), sealed, nil
}

func (s *Service) CreateProfile(ctx context.Context, req *connect.Request[adminv1.CreateProfileRequest]) (*connect.Response[adminv1.CreateProfileResponse], error) {
	proto, err := s.protocol(req.Msg.Protocol)
	if err != nil {
		return nil, err
	}
	name, err := cleanName("profile", req.Msg.Name)
	if err != nil {
		return nil, err
	}
	merged, errs, err := s.resolveSettings(proto, req.Msg.SettingsJson, nil, true)
	if err != nil {
		return nil, err
	}
	if len(errs) > 0 {
		return nil, fieldErrors(errs)
	}
	if proto.ID() == awg.ID {
		s.awgNets.Lock() // held through the INSERT below
		defer s.awgNets.Unlock()
		if merged, err = s.checkAWGNetworks(ctx, "", merged, req.Msg.SettingsJson, nil); err != nil {
			return nil, err
		}
	}
	id := store.NewID("prf_")
	pub, sealed, err := s.sealSettings(proto, id, merged)
	if err != nil {
		return nil, s.internal("seal settings", err)
	}
	p := store.AccessProfile{ID: id, Protocol: proto.ID(), Name: name, SettingsJSON: pub, SecretsEnc: sealed, CreatedAt: s.now()}
	switch err := s.st.Access().CreateProfile(ctx, p); {
	case errors.Is(err, store.ErrAccessExists):
		return nil, coded(connect.CodeAlreadyExists, "name_taken")
	case err != nil:
		return nil, s.internal("create profile", err)
	}
	p.Version = 1
	s.audit(ctx, actor(ctx), "profile_create", map[string]any{"profile": id, "name": name, "protocol": proto.ID()})
	sum, err := s.summaryOf(ctx, p, proto, merged, nil)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&adminv1.CreateProfileResponse{Profile: sum}), nil
}

// addAffectedUsers fills in the user impact for the same inbounds the edit will restart.
func (s *Service) addAffectedUsers(ctx context.Context, impact *adminv1.ProfileImpact, profileID string, proto protocols.Protocol, restartedNodes map[string]bool) error {
	if len(restartedNodes) == 0 {
		return nil
	}
	happ, amnezia, telegram, trustTunnel, _ := clientApps(proto)
	users, err := s.st.Access().ProfileUsers(ctx, profileID, happ, amnezia, telegram, trustTunnel, s.mistgateConsumes(proto.ID()))
	if err != nil {
		return s.internal("profile users", err)
	}
	// A critical change of a protocol the subscription carries breaks the server for everyone who has it, until their
	// app refreshes the subscription: all of them are named. Otherwise the people online there reconnect (a per-device
	// protocol adds its key owners in addReissue).
	everyone := len(impact.CriticalFields) > 0 && !protocols.IsPerDevice(proto)
	online := s.online.OnlineUsers()
	for _, u := range users {
		node, ok := online[u.ID]
		here := ok && restartedNodes[node]
		if here {
			impact.UsersOnline++
		}
		if (here || everyone) && len(impact.AffectedUserNames) < 50 {
			impact.AffectedUserNames = append(impact.AffectedUserNames, u.Name)
		}
	}
	return nil
}

// addReissue counts the devices whose issued config an x-critical change breaks and adds their owners to the
// names the confirmation window shows: every one of them, the admin has to give each a new file.
func (s *Service) addReissue(ctx context.Context, impact *adminv1.ProfileImpact, profileID string) error {
	n, users, err := s.st.Access().ProfileLiveAWG(ctx, profileID)
	if err != nil {
		return s.internal("profile devices", err)
	}
	impact.DevicesNeedReissue, impact.KeyOwnerNames = uint32(n), users
	for _, name := range users {
		if !slices.Contains(impact.AffectedUserNames, name) {
			impact.AffectedUserNames = append(impact.AffectedUserNames, name)
		}
	}
	return nil
}

func (s *Service) UpdateProfile(ctx context.Context, req *connect.Request[adminv1.UpdateProfileRequest]) (*connect.Response[adminv1.UpdateProfileResponse], error) {
	m := req.Msg
	a := s.st.Access()
	p, err := a.Profile(ctx, m.ProfileId)
	if errors.Is(err, store.ErrNotFound) {
		return nil, notFound("profile")
	} else if err != nil {
		return nil, s.internal("get profile", err)
	}
	if p.Version != m.ExpectedVersion {
		return nil, coded(connect.CodeAborted, "stale_version")
	}
	proto, err := s.protocol(p.Protocol)
	if err != nil {
		return nil, s.internal("profile protocol", err)
	}
	oldMerged, err := s.mergedSettings(p)
	if err != nil {
		return nil, s.internal("open profile secrets", err)
	}
	newMerged := oldMerged
	if m.SettingsJson != nil {
		if proto.ID() == awg.ID {
			s.awgNets.Lock() // held through the UPDATE below
			defer s.awgNets.Unlock()
		}
		var errs []protocols.FieldError
		if newMerged, errs, err = s.resolveSettings(proto, *m.SettingsJson, oldMerged, true); err != nil {
			return nil, err
		}
		// Plain WireGuard and AmneziaWG are never turned into each other: a key a person made for themself would become a
		// WireGuard key nobody gave them, and WireGuard keys with a neutral block would leave with the link. Before the
		// other field errors, so that this is what the owner reads.
		if proto.ID() == awg.ID && wireGuard(string(oldMerged)) != wireGuard(string(newMerged)) {
			return nil, fieldErrors([]protocols.FieldError{{Pointer: "/version", Code: "wg_convert",
				Message: "WireGuard and AmneziaWG cannot be turned into each other. Make a new profile"}})
		}
		if len(errs) > 0 {
			return nil, fieldErrors(errs)
		}
		if proto.ID() == awg.ID {
			if _, err = s.checkAWGNetworks(ctx, p.ID, newMerged, "", oldMerged); err != nil {
				return nil, err
			}
		}
	}
	next := p
	if m.Name != nil {
		if next.Name, err = cleanName("profile", *m.Name); err != nil {
			return nil, err
		}
	}
	settingsChanged := !bytes.Equal(oldMerged, newMerged)
	impact := &adminv1.ProfileImpact{CriticalFields: protocols.ChangedPointers(oldMerged, newMerged, s.criticalPtrs[p.Protocol])}
	inbounds, err := a.InboundsOfProfile(ctx, p.ID)
	if err != nil {
		return nil, s.internal("profile inbounds", err)
	}
	type changedInboundPort struct {
		wasSite443  bool
		publicPort  uint16
		node        store.AccessNode
		spec        plugin.InboundSpec
		others      []nodeListen
		portChanged bool
	}
	var changedPorts []changedInboundPort
	var changes *store.ProfileInboundChanges
	if settingsChanged {
		changes = &store.ProfileInboundChanges{Versions: make(map[string]uint64)}
	}
	var portWarnings []*adminv1.StatusReason
	var lossyOverrides []changedInboundPort
	restartedNodes := map[string]bool{}
	full, err := a.InboundsFull(ctx, "")
	if err != nil {
		return nil, s.internal("profile inbounds", err)
	}
	for _, f := range full {
		if f.Profile.ID != p.ID || !f.Inbound.Enabled {
			continue
		}
		newSpec, newErr := s.buildSpec(f, newMerged)
		if newErr != nil {
			return nil, nodeBuildRefusal(newErr, f.Node.Name)
		}
		if changes == nil {
			continue
		}
		changes.Versions[f.Inbound.ID] = f.Inbound.SpecVersion
		oldSpec, oldErr := s.buildSpec(f, oldMerged)
		if oldErr == nil && statehash.Spec(oldSpec) == statehash.Spec(newSpec) {
			continue
		}
		others, _, err := s.nodeInbounds(ctx, f.Node.ID, f.Inbound.ID)
		if err != nil {
			return nil, err
		}
		restartedNodes[f.Node.ID] = true
		changes.Changed = append(changes.Changed, f.Inbound.ID)
		changedPorts = append(changedPorts, changedInboundPort{
			wasSite443: oldErr == nil && vlessSite443(oldSpec, f.Inbound.PublicPort),
			publicPort: f.Inbound.PublicPort, node: f.Node, spec: newSpec, others: others,
			portChanged: oldErr != nil || oldSpec.Listen.Port != newSpec.Listen.Port,
		})
	}
	impact.InboundsRestarted = uint32(len(changedPorts))
	if err := s.addAffectedUsers(ctx, impact, p.ID, proto, restartedNodes); err != nil {
		return nil, err
	}
	// An x-critical change of a per-device profile breaks every config already issued: its devices become stale.
	reissue := protocols.IsPerDevice(proto) && settingsChanged && len(impact.CriticalFields) > 0
	if reissue {
		if err := s.addReissue(ctx, impact, p.ID); err != nil {
			return nil, err
		}
	}
	if len(changedPorts) > 0 {
		nodeIDs := make([]string, 0, len(changedPorts))
		seen := make(map[string]bool, len(changedPorts))
		for _, changed := range changedPorts {
			if specHasUDPListen(changed.spec) && !seen[changed.node.ID] {
				seen[changed.node.ID] = true
				nodeIDs = append(nodeIDs, changed.node.ID)
			}
		}
		portChecks := portCheckCache{}
		if len(nodeIDs) > 0 {
			portChecks, err = s.readPortChecks(ctx, nodeIDs...)
			if err != nil {
				return nil, s.internal("read UDP port checks", err)
			}
		}
		for _, changed := range changedPorts {
			warnings, override, err := s.admitInbound(ctx, inboundAdmission{node: changed.node, profile: p.Name, spec: changed.spec, publicPort: changed.publicPort, wasSite443: changed.wasSite443, others: changed.others,
				checks: portChecks[changed.node.ID], moved: changed.portChanged, check: m.DryRun, allowLossy: m.AllowLossyPort})
			if err != nil {
				return nil, err
			}
			if err := s.hostRefusalOf(ctx, changed.node.ID, changed.spec, true); err != nil {
				return nil, err
			}
			portWarnings = append(portWarnings, warnings...)
			if override {
				lossyOverrides = append(lossyOverrides, changed)
			}
		}
	}
	if !m.DryRun {
		pub, sealed, err := s.sealSettings(proto, p.ID, newMerged)
		if err != nil {
			return nil, s.internal("seal settings", err)
		}
		next.SettingsJSON, next.SecretsEnc = pub, sealed
		switch next, err = a.UpdateProfile(ctx, next, m.ExpectedVersion, changes, reissue, s.now()); {
		case errors.Is(err, store.ErrAccessVersion):
			return nil, coded(connect.CodeAborted, "stale_version")
		case errors.Is(err, store.ErrAccessExists):
			return nil, coded(connect.CodeAlreadyExists, "name_taken")
		case errors.Is(err, store.ErrNotFound):
			return nil, notFound("profile")
		case err != nil:
			return nil, s.internal("update profile", err)
		}
		if settingsChanged && len(inbounds) > 0 {
			s.notify.StateChanged()
		}
		s.audit(ctx, actor(ctx), "profile_update", map[string]any{"profile": p.ID, "name": next.Name, "settings_changed": settingsChanged, "reissue": reissue})
		for _, changed := range lossyOverrides {
			s.auditLossyPort(ctx, changed.node.Name, changed.spec.Listen.Port)
		}
	}
	sum, err := s.summaryOf(ctx, next, proto, newMerged, inbounds)
	if err != nil {
		return nil, err
	}
	sum.Warnings = append(sum.Warnings, portWarnings...)
	return connect.NewResponse(&adminv1.UpdateProfileResponse{Profile: sum, Impact: impact}), nil
}

func (s *Service) PreviewProfile(ctx context.Context, req *connect.Request[adminv1.PreviewProfileRequest]) (*connect.Response[adminv1.PreviewProfileResponse], error) {
	proto, err := s.protocol(req.Msg.Protocol)
	if err != nil {
		return nil, err
	}
	// Masked or empty secrets resolve to generated ones: the form is previewed, nothing is stored.
	merged, errs, err := s.resolveSettings(proto, req.Msg.SettingsJson, nil, false)
	if err != nil {
		return nil, err
	}
	resp := &adminv1.PreviewProfileResponse{ClientLabel: "Subscription link · URI list"}
	for _, e := range errs {
		resp.Errors = append(resp.Errors, &adminv1.FieldError{Pointer: e.Pointer, Code: e.Code, Message: e.Message})
	}
	if len(errs) > 0 {
		return connect.NewResponse(resp), nil
	}
	if proto.ID() == awg.ID && awgNetworkAllocationNeeded(req.Msg.SettingsJson) {
		// New AWG profiles leave their client networks unset so that the same free pair is used in the preview and on save.
		merged, err = s.checkAWGNetworks(ctx, "", merged, req.Msg.SettingsJson, nil)
		if err != nil {
			return nil, err
		}
	}
	resp.Summary = proto.Summary(merged)
	if proto.ID() == awg.ID {
		resp.Warnings, resp.ObfuscationScore = awgAdvice(merged)
	}
	node := store.AccessNode{Name: "node", Address: "example.com"}
	if id := req.Msg.NodeId; id != "" {
		if node, err = s.st.Access().Node(ctx, id); errors.Is(err, store.ErrNotFound) {
			return nil, notFound("node")
		} else if err != nil {
			return nil, s.internal("get node", err)
		}
		if auth.HidesNodeAddresses(ctx) { // the fragment names the node's address (and a host name stands in for the server name)
			node.Address, resp.AddressHidden = "example.com", true
		}
	}
	in, err := s.trialInbound(proto, merged, node)
	if err != nil {
		return nil, s.internal("preview key", err)
	}
	spec, err := proto.BuildInbound(in)
	if err != nil {
		resp.Errors = append(resp.Errors, &adminv1.FieldError{Pointer: "/sni", Code: "invalid", Message: err.Error()})
		return connect.NewResponse(resp), nil
	}
	format := plugin.FormatURIList
	switch {
	case protocols.IsPerDevice(proto): // an L3 protocol: Happ cannot carry it, the .conf is what Amnezia users import
		format, resp.ClientLabel = plugin.FormatAWGConf, "AmneziaVPN · .conf"
		if proto.ID() == awg.ID && wireGuard(string(merged)) {
			resp.ClientLabel = "WireGuard · .conf"
		}
	case isTelegram(proto): // no subscription carries it: the person gets the link from their own page
		format, resp.ClientLabel = plugin.FormatTelegramLink, "Telegram · tg://proxy link"
	case s.mistgateConsumes(proto.ID()): // only the Mistgate app takes it: its path settings, the credential masked
		format, resp.ClientLabel = plugin.FormatMistgate, "Mistgate app · path settings"
	}
	if frag, ok := trialRender(proto, merged, node, in, spec, format, ""); ok {
		resp.ClientPreview = string(frag.Data)
	}
	resp.Formats = trialFormats(proto, merged, node, in, spec)
	return connect.NewResponse(resp), nil
}

func inboundView(node protocols.NodeView, spec plugin.InboundSpec, pin string) protocols.InboundView {
	return protocols.InboundView{
		ID: spec.ID, Node: node, Port: spec.Listen.Port, HopFrom: spec.Listen.HopFrom, HopTo: spec.Listen.HopTo,
		TLSServerName: spec.TLS.ServerName, TLSMode: spec.TLS.Mode, CertPinSHA256: pin,
	}
}

func (s *Service) DeleteProfile(ctx context.Context, req *connect.Request[adminv1.DeleteProfileRequest]) (*connect.Response[adminv1.DeleteProfileResponse], error) {
	a := s.st.Access()
	gone, _ := a.Profile(ctx, req.Msg.ProfileId) // its name, for the audit row; a miss is answered by the delete itself
	switch err := a.DeleteProfile(ctx, req.Msg.ProfileId, s.now()); {
	case errors.Is(err, store.ErrNotFound):
		return nil, notFound("profile")
	case errors.Is(err, store.ErrAccessInUse):
		ins, err := a.InboundsOfProfile(ctx, req.Msg.ProfileId)
		if err != nil {
			return nil, s.internal("profile inbounds", err)
		}
		return nil, s.profileDeployed(ctx, ins)
	case err != nil:
		return nil, s.internal("delete profile", err)
	}
	s.audit(ctx, actor(ctx), "profile_delete", map[string]any{"profile": req.Msg.ProfileId, "name": gone.Name, "protocol": gone.Protocol})
	return connect.NewResponse(&adminv1.DeleteProfileResponse{}), nil
}

// profileDeployed is the refusal "the profile is still on these nodes": FAILED_PRECONDITION profile_deployed, naming them.
func (s *Service) profileDeployed(ctx context.Context, ins []store.AccessInbound) error {
	var nodes []string // only a node that can still apply the profile blocks it: a retired node's inbounds are cleaned by the store
	for _, in := range ins {
		if n, err := s.st.Access().Node(ctx, in.NodeID); err == nil && n.State != "retired" {
			nodes = append(nodes, n.Name)
		}
	}
	slices.Sort(nodes)
	if len(nodes) == 0 {
		return coded(connect.CodeFailedPrecondition, "profile_deployed")
	}
	return coded(connect.CodeFailedPrecondition, "profile_deployed", "nodes", strings.Join(nodes, ", "))
}

// RemoveProfileFromNodes takes the profile off the listed nodes in one transaction and, with delete_profile, deletes it in
// the same one. There is no per-node step to fail half way: the nodes learn the new desired state from the panel, so one that
// is offline drops the profile when it connects again (a retired node has nothing to tell).
func (s *Service) RemoveProfileFromNodes(ctx context.Context, req *connect.Request[adminv1.RemoveProfileFromNodesRequest]) (*connect.Response[adminv1.RemoveProfileFromNodesResponse], error) {
	m := req.Msg
	a := s.st.Access()
	if len(m.NodeIds) == 0 {
		return nil, invalid("node_ids is empty")
	}
	prof, err := a.Profile(ctx, m.ProfileId)
	if errors.Is(err, store.ErrNotFound) {
		return nil, notFound("profile")
	} else if err != nil {
		return nil, s.internal("get profile", err)
	}
	if m.DeleteProfile && m.ConfirmName != prof.Name {
		return nil, invalid("confirm_name does not match the profile name")
	}
	ins, err := a.InboundsOfProfile(ctx, prof.ID) // for the vault AAD of the kept keys, the relays, the events and the audit row
	if err != nil {
		return nil, s.internal("profile inbounds", err)
	}
	inboundOf := map[string]string{} // node id -> inbound id
	var relays []store.RelayLink     // they go with the inbounds (foreign key)
	for _, in := range ins {
		if !slices.Contains(m.NodeIds, in.NodeID) {
			continue
		}
		if err := s.hostRefusalOfDelete(ctx, in.NodeID, in.ID); err != nil {
			return nil, err
		}
		inboundOf[in.NodeID] = in.ID
		links, err := s.st.RelayLinks(ctx, store.RelayFilter{InboundID: in.ID})
		if err != nil {
			return nil, s.internal("list relays", err)
		}
		relays = append(relays, links...)
	}
	retain := func(enc []byte, profileID, nodeID string) ([]byte, error) {
		return s.retainKey(enc, inboundOf[nodeID], profileID, nodeID)
	}
	removed, err := a.RemoveProfileInbounds(ctx, prof.ID, m.NodeIds, m.DeleteProfile, s.now(), retain)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, notFound("profile")
	case errors.Is(err, store.ErrAccessInUse):
		var left []store.AccessInbound
		for _, in := range ins {
			if !slices.Contains(m.NodeIds, in.NodeID) {
				left = append(left, in)
			}
		}
		if len(left) == 0 { // the profile got a new node after the list was read
			if left, err = a.InboundsOfProfile(ctx, prof.ID); err != nil {
				return nil, s.internal("profile inbounds", err)
			}
		}
		return nil, s.profileDeployed(ctx, left)
	case errors.Is(err, store.ErrConflict):
		return nil, coded(connect.CodeAborted, "stale_version") // its nodes kept changing: the page is out of date
	case err != nil:
		return nil, s.internal("remove profile from nodes", err)
	}
	resp := &adminv1.RemoveProfileFromNodesResponse{Removed: uint32(len(removed)), ProfileDeleted: m.DeleteProfile}
	var names []string
	for _, in := range removed {
		node, _ := a.Node(ctx, in.NodeID) // a retired node keeps its row and its name
		names = append(names, node.Name)
		s.nodeEvent(ctx, "profile_removed", in.NodeID, in.ID, prof)
	}
	slices.Sort(names)
	gone := relays[:0]
	for _, l := range relays {
		if slices.ContainsFunc(removed, func(in store.AccessInbound) bool { return in.ID == l.InboundID }) {
			gone = append(gone, l)
		}
	}
	resp.RelaysRemoved = uint32(len(gone))
	s.auditRelaysGone(ctx, gone, "inbound_removed")
	if len(removed) > 0 {
		s.audit(ctx, actor(ctx), "inbounds_remove", map[string]any{"profile": prof.Name, "count": len(removed), "nodes": nameList(names)})
	}
	if m.DeleteProfile {
		s.audit(ctx, actor(ctx), "profile_delete", map[string]any{"profile": prof.ID, "name": prof.Name, "protocol": prof.Protocol, "nodes": len(removed)})
	}
	s.notify.StateChanged()
	return connect.NewResponse(resp), nil
}

// ---- inbounds ----

var inboundStates = map[string]adminv1.InboundState{
	"pending":  adminv1.InboundState_INBOUND_STATE_PENDING,
	"active":   adminv1.InboundState_INBOUND_STATE_ACTIVE,
	"failed":   adminv1.InboundState_INBOUND_STATE_FAILED,
	"disabled": adminv1.InboundState_INBOUND_STATE_DISABLED,
}

// inboundProto describes an inbound with its effective port and server name (from the same BuildInbound
// that feeds the nodes).
func (s *Service) inboundProto(ctx context.Context, f store.AccessInboundFull, settings json.RawMessage) *adminv1.Inbound {
	out := &adminv1.Inbound{
		Id: f.Inbound.ID, ProfileId: f.Profile.ID, ProfileName: f.Profile.Name, Protocol: f.Profile.Protocol,
		NodeId: f.Node.ID, NodeName: f.Node.Name, State: inboundStates[f.Inbound.State], LastError: f.Inbound.LastError,
		CertPinSha256: f.Inbound.CertPinSHA256, Port: uint32(f.Inbound.PortOverride), TlsServerName: f.Inbound.TLSServerNameOverride,
		PortOverride: uint32(f.Inbound.PortOverride), TlsServerNameOverride: f.Inbound.TLSServerNameOverride, Enabled: f.Inbound.Enabled,
		DirectInSubscriptions: f.Inbound.DirectInSubscriptions, RealityTargetOverride: f.Inbound.RealityTargetOverride,
		AwgVersion: protocols.AWGVersion(f.Profile.Protocol, settings),
	}
	if !f.Inbound.CertNotAfter.IsZero() {
		out.CertNotAfterUnix = f.Inbound.CertNotAfter.Unix()
	}
	out.PublicPort = uint32(f.Inbound.PublicPort)
	if f.Profile.Protocol == protocols.DNSTunnelID {
		var dnsSettings dnstunnel.Settings
		pub, err := dnstunnel.ParsePublic(json.RawMessage(f.Inbound.PluginPublicJSON))
		if json.Unmarshal(settings, &dnsSettings) == nil && err == nil {
			out.DnsZone = dnstunnel.Zone(dnsSettings.BaseDomain, pub.Label)
		}
	}
	if spec, err := s.buildSpec(f, settings); err == nil {
		out.Port, out.TlsServerName, out.Egress = uint32(spec.Listen.Port), spec.TLS.ServerName, spec.Egress
		out.Cdn = plugin.ServerCDN(spec)

		out.RealityTarget = plugin.RealityTargetShown(spec)
	}
	out.Awg = awgStatus(f.Inbound)
	if auth.HidesInboundAddresses(ctx) {
		auth.HideInbound(ctx, out, f.Node.Address)
	}
	return out
}

// awgStatus is the last AwgHealth the node reported for the inbound (stored as protojson by the fleet module), or
// nil when there is none: a hysteria2 inbound, a node that has not reported yet, an agent without "awg/1".
func awgStatus(in store.AccessInbound) *adminv1.AwgInboundStatus {
	if in.AwgHealthJSON == "" {
		return nil
	}
	var h agentv1.AwgHealth
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(in.AwgHealthJSON), &h); err != nil {
		return nil
	}
	return &adminv1.AwgInboundStatus{
		Backend: h.Backend, BackendVersion: h.BackendVersion, IfaceUp: h.IfaceUp, Peers: h.Peers,
		PeersHandshaken: h.PeersHandshaken, PeersOnline: h.PeersOnline, NewestHandshakeUnix: h.NewestHandshakeUnix,
		UdpRxPackets: h.UdpRxPackets, UnknownPeerEvents: h.UnknownPeerEvents, ReportedUnix: unixOrZero(in.AwgHealthAt),
	}
}

func (s *Service) loadFull(ctx context.Context, inboundID string) (store.AccessInboundFull, json.RawMessage, error) {
	a := s.st.Access()
	var f store.AccessInboundFull
	var err error
	if f.Inbound, err = a.Inbound(ctx, inboundID); err != nil {
		return f, nil, err
	}
	if f.Profile, err = a.Profile(ctx, f.Inbound.ProfileID); err != nil {
		return f, nil, err
	}
	if f.Node, err = a.Node(ctx, f.Inbound.NodeID); err != nil {
		return f, nil, err
	}
	merged, err := s.mergedSettings(f.Profile)
	return f, merged, err
}

// nodeListen is another inbound of a node as the port check sees it: its profile, protocol and listener ports.
type nodeListen struct {
	publicPort uint16
	profile    string
	protocol   string
	enabled    bool
	l          plugin.Listen
	listens    []plugin.Listen
	spec       plugin.InboundSpec
}

func inboundListens(spec plugin.InboundSpec) []plugin.Listen {
	listens := []plugin.Listen{spec.Listen}
	return append(listens, plugin.SideListens(spec)...)
}

func specHasUDPListen(spec plugin.InboundSpec) bool {
	return len(specUDPListens(spec)) > 0
}

func specUDPListens(spec plugin.InboundSpec) []plugin.Listen {
	if spec.Protocol == protocols.DNSTunnelID {
		return nil // no UDP delivery check for the DNS tunnel: port 53 is not the path (the resolvers are), and the zone's check proves the way
	}
	var out []plugin.Listen
	for _, listen := range inboundListens(spec) {
		if listen.Network == "udp" {
			out = append(out, listen)
		}
	}
	return out
}

func (n nodeListen) allListens() []plugin.Listen {
	if len(n.listens) > 0 {
		return n.listens
	}
	return []plugin.Listen{n.l}
}

// nodeInbounds is what the checks need of a node's inbounds other than skip (the one being changed; a relay's id also
// works): the listener ports each one takes, and which profiles are there. A neighbour whose spec does not build has no
// ports here: it is reported on its own. The ports the node forwards for its relays (relay_rpc.go) are neighbours too,
// switched on or off, so that a new profile cannot take a forwarded port and a relay cannot take a profile's.
func (s *Service) nodeInbounds(ctx context.Context, nodeID, skip string) (listens []nodeListen, profiles map[string]bool, err error) {
	others, err := s.st.Access().InboundsFull(ctx, nodeID)
	if err != nil {
		return nil, nil, s.internal("inbounds", err)
	}
	profiles = map[string]bool{}
	for _, o := range others {
		if o.Inbound.ID == skip {
			continue
		}
		profiles[o.Profile.ID] = true
		merged, err := s.mergedSettings(o.Profile)
		if err != nil {
			return nil, nil, s.internal("open profile secrets", err)
		}
		if os, err := s.buildSpec(o, merged); err == nil {
			listens = append(listens, nodeListen{profile: o.Profile.Name, protocol: os.Protocol, enabled: o.Inbound.Enabled, l: os.Listen, listens: inboundListens(os), spec: os, publicPort: o.Inbound.PublicPort})
		}
	}
	forwards, err := s.st.RelayLinks(ctx, store.RelayFilter{ViaNodeID: nodeID})
	if err != nil {
		return nil, nil, s.internal("relays", err)
	}
	for _, r := range forwards {
		if r.ID != skip {
			listens = append(listens, nodeListen{profile: relayLabel(r), protocol: relayProtocol, enabled: r.Enabled,
				l: plugin.Listen{Network: r.Network, Port: r.Port}})
		}
	}
	if n, err := s.st.Node(ctx, nodeID); err == nil && n.BridgePort != 0 {
		listens = append(listens, nodeListen{profile: "reverse relay bridge", protocol: "bridge", enabled: true,
			l: plugin.Listen{Network: "tcp", Port: n.BridgePort}})
	}
	return listens, profiles, nil
}

// clashOf is the first neighbour that fights l over a listener port (listenOverlap), or nil.
func clashOf(l plugin.Listen, others []nodeListen) *nodeListen {
	return clashOfExcept(l, others, nil)
}

// clashOfExcept is clashOf that does not count the listener ol of a neighbour o when skip(o, ol) says so.
func clashOfExcept(l plugin.Listen, others []nodeListen, skip func(o nodeListen, ol plugin.Listen) bool) *nodeListen {
	for i := range others {
		for _, other := range others[i].allListens() {
			if listenOverlap(l, other) && (skip == nil || !skip(others[i], other)) {
				return &others[i]
			}
		}
	}
	return nil
}

// A Hysteria2 site normally yields its TCP port. Mist has no site fallback,
// so reserve a dedicated port in either deployment order.
func mistSiteCollision(a, b plugin.InboundSpec) uint16 {
	if a.Protocol == protocols.MistID && plugin.Hy2SitePort(b) == a.Listen.Port {
		return a.Listen.Port
	}
	if b.Protocol == protocols.MistID && plugin.Hy2SitePort(a) == b.Listen.Port {
		return b.Listen.Port
	}
	return 0
}

// A forward takes its whole public TCP port. Identical forwards to a shared local
// listener are one route; UDP on the same number is independent of that route.
func forwardCollision(a, b nodeListen) uint16 {
	for _, pair := range [2][2]nodeListen{{a, b}, {b, a}} {
		src, other := pair[0], pair[1]
		p := src.publicPort
		if p == 0 || p == src.l.Port {
			continue
		}
		if (p == other.publicPort && other.l.Port != src.l.Port) || plugin.Hy2SitePort(other.spec) == p || listenOverlap(plugin.Listen{Network: "tcp", Port: p}, other.l) {
			return p
		}
	}
	return 0
}

// freePortFor is a port an inbound listening as l could take instead of l.Port, with its own hop range and, for UDP,
// stored bad checks excluded; 0 when none is free.
func freePortFor(spec plugin.InboundSpec, others []nodeListen, checks map[uint16]store.PortCheck, now time.Time) uint16 {
	ports := freePortCandidates(spec, 1, others, checks, now)
	if len(ports) == 0 {
		return 0
	}
	return ports[0]
}

// portRefusal is the coded refusal of a listen that another profile of the node fights over, or nil: "hop_taken" when
// the inbound's own hop range is what overlaps (no port fixes that), else "port_taken" with a free port to take instead.
//
// A TCP inbound that stands on the port of another TCP inbound of the node does not fight over it when the two can share it
// (shareRefusal): the agent puts a front on the port and tells them apart by the name in the ClientHello.
func portRefusal(spec plugin.InboundSpec, node string, others []nodeListen, checks map[uint16]store.PortCheck, now time.Time, who portSubject) error {
	l := spec.Listen
	candidate := nodeListen{spec: spec, l: l, publicPort: who.PublicPort}
	for _, peer := range others {
		if !peer.enabled && peer.protocol != relayProtocol {
			continue
		}
		if port := forwardCollision(candidate, peer); port != 0 {
			return coded(connect.CodeAlreadyExists, "public_port_taken", "node", node, "port", strconv.Itoa(int(port)), "profile", peer.profile)
		}
		if port := mistSiteCollision(spec, peer.spec); port != 0 {
			return coded(connect.CodeAlreadyExists, "public_port_taken", "node", node, "port", strconv.Itoa(int(port)), "profile", peer.profile)
		}
	}
	if l.HopFrom != 0 {
		// the range alone: its start stands in for the port, so that only the range is compared
		if c := clashOf(plugin.Listen{Network: l.Network, Port: l.HopFrom, HopFrom: l.HopFrom, HopTo: l.HopTo}, others); c != nil {
			return coded(connect.CodeAlreadyExists, "hop_taken", "from", strconv.Itoa(int(l.HopFrom)), "to", strconv.Itoa(int(l.HopTo)),
				"profile", c.profile, "node", node)
		}
	}
	var c *nodeListen
	for i, candidate := range inboundListens(spec) {
		if c = clashOfExcept(candidate, others, func(o nodeListen, ol plugin.Listen) bool {
			return i == 0 && ol == o.l && isSharePeer(spec, o) // the two TCP listeners that may stand on one port
		}); c != nil {
			break
		}
	}
	if c == nil {
		return shareRefusal(spec, node, others, who, func() uint16 { return freePortFor(spec, others, checks, now) })
	}
	kv := []string{"port", strconv.Itoa(int(l.Port)), "profile", c.profile, "node", node,
		"free", strconv.Itoa(int(freePortFor(spec, others, checks, now)))}
	if c.l.Port != l.Port {
		kv = append(kv, "hop", fmt.Sprintf("%d-%d", c.l.HopFrom, c.l.HopTo)) // the port lies in that profile's hop range
	}
	return coded(connect.CodeAlreadyExists, "port_taken", kv...)
}

// buildRefusal is a BuildInbound refusal on a node as the code the admin UI words itself (protocols/errors.go); any
// other error keeps the plugin's sentence.
func buildRefusal(err error, node string) error {
	var domain *protocols.NeedsDomainError
	var hop *protocols.PortInHopError
	var name *protocols.ServerNameError
	var target *protocols.RealityTargetError
	switch {
	case errors.As(err, &target) && target.Reason == "unsupported":
		return coded(connect.CodeInvalidArgument, "reality_target_unsupported", "target", target.Target, "node", node)
	case errors.As(err, &target) && target.Reason == "same_node":
		return coded(connect.CodeInvalidArgument, "reality_target_same_node", "target", target.Target, "node", node)
	case errors.As(err, &target):
		return coded(connect.CodeInvalidArgument, "reality_target_invalid", "target", target.Target, "node", node)
	case errors.As(err, &domain) && domain.MTProto:
		return coded(connect.CodeInvalidArgument, "mtproto_needs_domain", "address", domain.Address, "node", node)
	case errors.As(err, &domain) && domain.Reality:
		return coded(connect.CodeInvalidArgument, "reality_needs_domain", "address", domain.Address, "node", node)
	case errors.As(err, &domain):
		return coded(connect.CodeInvalidArgument, "acme_needs_domain", "address", domain.Address, "node", node)
	case errors.As(err, &hop):
		return coded(connect.CodeInvalidArgument, "port_in_hop", "from", strconv.Itoa(hop.From), "to", strconv.Itoa(hop.To))
	case errors.As(err, &name) && name.DomainOnly:
		return coded(connect.CodeInvalidArgument, "sni_needs_domain", "name", name.Name)
	case errors.As(err, &name):
		return coded(connect.CodeInvalidArgument, "sni_invalid", "name", name.Name)
	}
	return invalid("%v", err)
}

// nodeBuildRefusal is buildRefusal for a change of a profile that is already on nodes: a refusal the UI words keeps its
// code (the editor names the node and the address), any other keeps the plugin's sentence with the node in front.
func nodeBuildRefusal(err error, node string) error {
	var domain *protocols.NeedsDomainError
	var name *protocols.ServerNameError
	var target *protocols.RealityTargetError
	if errors.As(err, &domain) || errors.As(err, &name) || errors.As(err, &target) {
		return buildRefusal(err, node)
	}
	return invalid("node %s: %v", node, err)
}

// inboundAdmission is an inbound that is being put on a node, as CreateInbound, UpdateInbound and UpdateProfile see it.
type inboundAdmission struct {
	wasSite443 bool
	publicPort uint16
	node       store.AccessNode
	profile    string // the profile's name, for what is said about it
	spec       plugin.InboundSpec
	others     []nodeListen
	checks     map[uint16]store.PortCheck // the node's stored UDP port checks
	extra      []*adminv1.StatusReason    // warnings of the call itself, told after the inbound's and before the port's
	// moved: the port is new to the node (a new inbound, a new port, an inbound switched on), so a lossy one is refused
	// and, in a real run, probed. Otherwise a lossy port the node already has only warns.
	moved bool
	// check: validate_only / dry_run. Nothing is probed: only the stored results speak.
	check      bool
	allowLossy bool
}

// admitInbound is what the three calls ask before an inbound goes on a node: the refusal for its ports, the warnings, and the loss of
// a UDP port. lossyOverride is set when the admin chose to save a port that was found lossy, for the audit.
func (s *Service) admitInbound(ctx context.Context, a inboundAdmission) (warnings []*adminv1.StatusReason, lossyOverride bool, err error) {
	if err = portRefusal(a.spec, a.node.Name, a.others, a.checks, s.now(), portSubject{PublicPort: a.publicPort, Profile: a.profile, Agent: a.node.AgentCaps, Address: a.node.Address}); err != nil {
		return nil, false, err
	}
	if warnings, err = s.inboundWarnings(ctx, a.node.ID, a.node.Name, a.profile, a.spec, a.others); err != nil {
		return nil, false, err
	}
	if w, err := s.bridgeSiteWarning(ctx, a); err != nil {
		return nil, false, err
	} else if w != nil {
		warnings = append(warnings, w)
	}
	warnings = append(warnings, a.extra...)
	bad, cachedBad := cachedSpecPortLossy(a.spec, a.checks, s.now())
	switch {
	case a.check:
		if cachedBad {
			if a.moved && !a.allowLossy {
				return nil, false, portLossyRefusal(ctx, s, a.node.Name, bad, freePortFor(a.spec, a.others, a.checks, s.now()))
			}
			warnings = append(warnings, s.portLossyWarning(ctx, a.node.Name, bad))
		}
	case a.moved:
		var warning *adminv1.StatusReason
		if warning, lossyOverride, err = s.checkPort(ctx, a.node, a.spec, a.others, a.checks, a.allowLossy); err != nil {
			return nil, false, err
		}
		if warning != nil {
			warnings = append(warnings, warning)
		}
	case cachedBad:
		warnings = append(warnings, s.portLossyWarning(ctx, a.node.Name, bad))
	}
	return warnings, lossyOverride, nil
}

// normalizeTargetOverride is a REALITY target set on one node as the node gets it, so that the same site written another way
// (Shop.Example.com.:443) compares equal to the stored one later: no new spec version, no restart.
func normalizeTargetOverride(target string, spec plugin.InboundSpec) string {
	if target == "" {
		return ""
	}
	if clean := plugin.RealityTargetShown(spec); clean != "" && clean != "self" {
		return clean
	}
	return target
}

// retainKey is the retain step of a removal that parks the server key of an inbound for its (profile, node) pair: opened under
// the inbound's own AAD, sealed again under the pair's. A key that does not open is not kept: a new one is made when the
// profile comes back.
func (s *Service) retainKey(enc []byte, inboundID, profileID, nodeID string) ([]byte, error) {
	state, err := s.vault.Open(enc, inboundID)
	if err != nil {
		s.log.Warn("access: server key of the removed inbound is unreadable, not kept", "code", "awg_server_key_unreadable", "inbound", inboundID, "err", err)
		return nil, nil
	}
	return s.vault.Seal(state, store.RetainedKeyAAD(profileID, nodeID)), nil
}

// inboundWarnings is what the admin should know before adding or switching on an inbound although it does not stop it:
// a VLESS listener that pauses a Hysteria2 site, a TCP port that services share by SNI (tcp_port_shared, share_two_faces), or a
// WARP exit whose account is missing, paused, or down.
func (s *Service) inboundWarnings(ctx context.Context, nodeID, nodeName, profileName string, spec plugin.InboundSpec, others []nodeListen) ([]*adminv1.StatusReason, error) {
	var warnings []*adminv1.StatusReason
	var port80Err error
	appendDecoyWarning := func(port int, hy2, vless string, vlessSpec, hy2Spec plugin.InboundSpec) {
		// via self: REALITY shows the node's own site, so the Hysteria2 site stays and nothing is borrowed; via site: another
		// site is shown, which is named by target
		view, _ := plugin.VLESSOf(vlessSpec)
		via := "site"
		if view.TargetSelf() {
			via = "self"
		}
		params := map[string]string{"node": nodeName, "port": strconv.Itoa(port), "hy2": hy2, "vless": vless, "via": via, "target": view.TargetHost()}
		// only an ACME certificate renews through the site port, so only then does TCP 80 become its sole way (§7.1)
		if m := hy2Spec.TLS.Mode; m == plugin.TLSAcmeDomain || m == plugin.TLSAcmeIP {
			params["port80"], port80Err = s.port80State(ctx, nodeID)
		}
		warnings = append(warnings, &adminv1.StatusReason{Code: "hy2_decoy_paused", Params: params})
	}
	// TrustTunnel serves the node's own site on its TCP port, so a Hysteria2 site there is closed and nothing else changes: the
	// same pause as under VLESS, told apart by its code because the admin's sentence for hy2_decoy_paused names VLESS. An MTProto
	// inbound closes the site the same way (the agent gives the port up to any TCP inbound) and shows its own fallback instead;
	// its code is hy2_site_taken_mtproto, since the sentence of hy2_site_taken names TrustTunnel.
	appendTakenWarning := func(port int, hy2, taker, protocol string) {
		code := "hy2_site_taken"
		if protocol == "mtproto" {
			code += "_mtproto"
		}
		warnings = append(warnings, &adminv1.StatusReason{Code: code, Params: map[string]string{
			"node": nodeName, "port": strconv.Itoa(port), "hy2": hy2, protocol: taker}})
	}
	if (spec.Protocol == "trusttunnel" || spec.Protocol == "mtproto") && spec.Listen.Network == "tcp" {
		for _, other := range others {
			if other.enabled && other.protocol == "hysteria2" && plugin.Hy2SitePort(other.spec) == spec.Listen.Port {
				appendTakenWarning(int(spec.Listen.Port), other.profile, profileName, spec.Protocol)
				break
			}
		}
	}
	if spec.Protocol == "vless" && spec.Listen.Network == "tcp" {
		for _, other := range others {
			if !other.enabled || other.protocol != "hysteria2" || plugin.Hy2SitePort(other.spec) != spec.Listen.Port {
				continue
			}
			appendDecoyWarning(int(spec.Listen.Port), other.profile, profileName, spec, other.spec)
			break
		}
	} else if spec.Protocol == "hysteria2" {
		port := int(plugin.Hy2SitePort(spec))
		if port > 0 {
			for _, other := range others {
				if !other.enabled || other.l.Network != "tcp" || int(other.l.Port) != port {
					continue
				}
				if other.protocol == "vless" {
					appendDecoyWarning(port, profileName, other.profile, other.spec, spec)
					break
				}
				if other.protocol == "trusttunnel" || other.protocol == "mtproto" {
					appendTakenWarning(port, profileName, other.profile, other.protocol)
					break
				}
			}
		}
	}
	if port80Err != nil {
		return nil, port80Err
	}
	warnings = append(warnings, shareWarnings(nodeName, spec, profileName, others)...)
	if spec.Egress != "warp" {
		return warnings, nil
	}
	state := ""
	switch a, err := s.st.WarpAccount(ctx, nodeID); {
	case errors.Is(err, store.ErrNotFound):
		state = "none"
	case err != nil:
		return nil, s.internal("warp account", err)
	case !a.Enabled:
		state = "paused"
	case warpDown(a.HealthJSON):
		state = "down"
	default:
		return warnings, nil
	}
	warnings = append(warnings, &adminv1.StatusReason{Code: "warp_missing", Params: map[string]string{"state": state}})
	return warnings, nil
}

// port80State reads the node's stored TCP check of port 80 (design/vless.md §7.4) for the decoy warning: open when a
// connection reaches Mistgate; busy when another program on the node holds it; closed when another server answers, or it
// is closed or filtered; unchecked when there is no row, or the row has no verdict.
func (s *Service) port80State(ctx context.Context, nodeID string) (string, error) {
	rows, err := s.st.TCPChecks(ctx, nodeID)
	if err != nil {
		return "", s.internal("tcp checks", err)
	}
	for _, r := range rows {
		if r.Port != 80 {
			continue
		}
		switch r.Verdict {
		case "ours":
			return "open", nil
		case "busy":
			return "busy", nil
		case "other", "refused", "timeout":
			return "closed", nil
		}
	}
	return "unchecked", nil
}

// warpDown: the node's last WARP report says the tunnel does not work (down, or no backend to run it on).
func warpDown(healthJSON string) bool {
	var h agentv1.WarpHealth
	if healthJSON == "" || (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(healthJSON), &h) != nil {
		return false
	}
	return h.State == agentv1.WarpState_WARP_STATE_DOWN || h.State == agentv1.WarpState_WARP_STATE_UNAVAILABLE
}

// listenOverlap reports whether two inbounds fight over a port on the same network: the same listen port, one listen
// port inside the other's hop range (the node's redirect would steal its packets), or overlapping hop ranges. The gap between
// a listen port and its own hop range is free: port 443 with hop 20000-40000 leaves 8443 alone.
func listenOverlap(a, b plugin.Listen) bool {
	if a.Network != b.Network {
		return false
	}
	span := func(l plugin.Listen) [][2]uint16 {
		s := [][2]uint16{{l.Port, l.Port}}
		if l.HopFrom != 0 {
			s = append(s, [2]uint16{l.HopFrom, l.HopTo})
		}
		return s
	}
	for _, x := range span(a) {
		for _, y := range span(b) {
			if x[0] <= y[1] && y[0] <= x[1] {
				return true
			}
		}
	}
	return false
}

func checkPublicPort(port uint32) error {
	if port == 80 || port > 65535 {
		return invalid("public port must be 0-65535 and cannot be 80")
	}
	return nil
}

func checkOverrides(port uint32, sni string) (uint16, string, error) {
	if port > 65535 {
		return 0, "", invalid("port override must be 1-65535")
	}
	if len(sni) > 253 {
		return 0, "", invalid("tls server name is too long")
	}
	return uint16(port), sni, nil
}

func (s *Service) CreateInbound(ctx context.Context, req *connect.Request[adminv1.CreateInboundRequest]) (*connect.Response[adminv1.CreateInboundResponse], error) {
	m := req.Msg
	a := s.st.Access()
	if err := checkPublicPort(m.PublicPort); err != nil {
		return nil, err
	}
	port, sni, err := checkOverrides(m.PortOverride, m.TlsServerNameOverride)
	if err != nil {
		return nil, err
	}
	f := store.AccessInboundFull{Inbound: store.AccessInbound{
		ID: store.NewID("inb_"), ProfileID: m.ProfileId, NodeID: m.NodeId, PublicPort: uint16(m.PublicPort), PortOverride: port, TLSServerNameOverride: sni,
		RealityTargetOverride: strings.TrimSpace(m.RealityTargetOverride), Enabled: true, DirectInSubscriptions: true, SpecVersion: 1, State: "pending", CreatedAt: s.now(),
	}}
	var proto protocols.Protocol
	var merged json.RawMessage
	if m.ProfileId == "" {
		if !m.ValidateOnly || m.Protocol == "" {
			return nil, invalid("profile_id is required unless validating a new profile")
		}
		proto, err = s.protocol(m.Protocol)
		if err != nil {
			return nil, err
		}
		var fieldErrs []protocols.FieldError
		if merged, fieldErrs, err = s.resolveSettings(proto, m.SettingsJson, nil, false); err != nil {
			return nil, err
		}
		if len(fieldErrs) > 0 {
			return nil, fieldErrors(fieldErrs)
		}
		if proto.ID() == awg.ID && awgNetworkAllocationNeeded(m.SettingsJson) {
			merged, err = s.checkAWGNetworks(ctx, "", merged, m.SettingsJson, nil)
			if err != nil {
				return nil, err
			}
		}
		f.Profile = store.AccessProfile{ID: store.NewID("prf_preview_"), Name: "new profile", Protocol: proto.ID(), Version: 1}
		f.Inbound.ProfileID = f.Profile.ID
	} else {
		if m.Protocol != "" || m.SettingsJson != "" {
			return nil, invalid("protocol and settings_json are only allowed when validating a new profile")
		}
		if f.Profile, err = a.Profile(ctx, m.ProfileId); errors.Is(err, store.ErrNotFound) {
			return nil, notFound("profile")
		} else if err != nil {
			return nil, s.internal("get profile", err)
		}
		if merged, err = s.mergedSettings(f.Profile); err != nil {
			return nil, s.internal("open profile secrets", err)
		}
		proto, err = s.protocol(f.Profile.Protocol)
		if err != nil {
			return nil, s.internal("profile protocol", err)
		}
	}
	if f.Node, err = a.Node(ctx, m.NodeId); errors.Is(err, store.ErrNotFound) {
		return nil, notFound("node")
	} else if err != nil {
		return nil, s.internal("get node", err)
	}
	if f.Node.State != "pending" && f.Node.State != "active" {
		return nil, coded(connect.CodeFailedPrecondition, "node_retired")
	}
	if err := realityTargetAgentRefusal(f.Node.AgentCaps, f.Inbound.RealityTargetOverride); err != nil {
		return nil, err
	}
	if err := mistAgentRefusal(f.Node.AgentCaps, proto.ID()); err != nil {
		return nil, err
	}
	others, here, err := s.nodeInbounds(ctx, f.Node.ID, "")
	if err != nil {
		return nil, err
	}
	if here[f.Profile.ID] {
		return nil, coded(connect.CodeAlreadyExists, "already_on_node")
	}
	if ini, ok := proto.(protocols.InboundInitializer); ok {
		// Key material of this (profile, node) only (AWG: the server key pair): a hacked node must not give away the
		// others. A key parked by DeleteInbound is taken back, so that a remove + re-add does not break the configs
		// users already imported; otherwise a new one is made. A check (validate_only) builds with a new key that is
		// never stored, and leaves a parked key where it is.
		if !m.ValidateOnly {
			if k, err := a.RetainedKey(ctx, f.Profile.ID, f.Node.ID); err == nil {
				state, oerr := s.vault.Open(k.StateEnc, store.RetainedKeyAAD(f.Profile.ID, f.Node.ID))
				if oerr == nil {
					f.Inbound.PluginStateEnc = s.vault.Seal(state, f.Inbound.ID)
					f.Inbound.PluginPublicJSON = k.PublicJSON
				} else {
					s.log.Warn("access: retained server key unreadable, making a new one", "profile", f.Profile.ID, "node", f.Node.ID, "err", oerr)
				}
			} else if !errors.Is(err, store.ErrNotFound) {
				return nil, s.internal("get retained key", err)
			}
		}
		if f.Inbound.PluginStateEnc == nil {
			made, err := ini.InitInbound(protocols.InboundInitInput{
				InboundID: f.Inbound.ID, Profile: protocols.ProfileView{ID: f.Profile.ID, Version: f.Profile.Version, Settings: merged}, Node: nodeView(f.Node),
			})
			if err != nil {
				return nil, s.internal("init inbound", err)
			}
			f.Inbound.PluginStateEnc = s.vault.Seal(made.State, f.Inbound.ID)
			f.Inbound.PluginPublicJSON = string(made.Public)
		}
	}
	spec, err := s.buildSpec(f, merged)
	if err != nil {
		return nil, buildRefusal(err, f.Node.Name)
	}
	f.Inbound.RealityTargetOverride = normalizeTargetOverride(f.Inbound.RealityTargetOverride, spec)
	if err := s.realityTargetOwnRefusal(ctx, f, spec); err != nil {
		return nil, err
	}
	var portChecks portCheckCache
	if specHasUDPListen(spec) {
		portChecks, err = s.readPortChecks(ctx, f.Node.ID)
		if err != nil {
			return nil, s.internal("read UDP port checks", err)
		}
	}
	if err := s.hostRefusalOf(ctx, f.Node.ID, spec, true); err != nil {
		return nil, err
	}
	warnings, lossyOverride, err := s.admitInbound(ctx, inboundAdmission{node: f.Node, profile: f.Profile.Name, spec: spec, publicPort: f.Inbound.PublicPort, others: others,
		checks: portChecks[f.Node.ID], moved: true, check: m.ValidateOnly, allowLossy: m.AllowLossyPort})
	if err != nil {
		return nil, err
	}
	if m.ValidateOnly {
		return connect.NewResponse(&adminv1.CreateInboundResponse{Inbound: s.inboundProto(ctx, f, merged), Warnings: warnings,
			FreePort: uint32(freePortFor(spec, others, portChecks[f.Node.ID], s.now()))}), nil
	}
	switch err := a.CreateInbound(ctx, f.Inbound); {
	case errors.Is(err, store.ErrAccessExists):
		return nil, coded(connect.CodeAlreadyExists, "already_on_node")
	case errors.Is(err, store.ErrNodeRetired):
		return nil, coded(connect.CodeFailedPrecondition, "node_retired")
	case errors.Is(err, store.ErrNotFound):
		return nil, notFound("profile or node")
	case err != nil:
		return nil, s.internal("create inbound", err)
	}
	s.nodeEvent(ctx, "profile_added", f.Inbound.NodeID, f.Inbound.ID, f.Profile)
	s.audit(ctx, actor(ctx), "inbound_add", map[string]any{"inbound": f.Inbound.ID, "profile": f.Profile.Name, "node": f.Node.Name, "port": spec.Listen.Port})
	if lossyOverride {
		s.auditLossyPort(ctx, f.Node.Name, spec.Listen.Port)
	}
	s.notify.StateChanged()
	return connect.NewResponse(&adminv1.CreateInboundResponse{Inbound: s.inboundProto(ctx, f, merged), Warnings: warnings}), nil
}

func (s *Service) UpdateInbound(ctx context.Context, req *connect.Request[adminv1.UpdateInboundRequest]) (*connect.Response[adminv1.UpdateInboundResponse], error) {
	m := req.Msg
	f, merged, err := s.loadFull(ctx, m.InboundId)
	if errors.Is(err, store.ErrNotFound) {
		return nil, notFound("inbound")
	} else if err != nil {
		return nil, s.internal("load inbound", err)
	}
	in := f.Inbound
	was := in // what the write below is checked against: another edit of the row in between is refused, not overwritten
	oldEnabled := in.Enabled
	oldDirectInSubscriptions := in.DirectInSubscriptions
	// The spec before the change only tells whether the port moves: an inbound that does not build now (a disabled one whose profile
	// went to TLS while it kept a target of the node) must still be editable, or its target could never be reset.
	oldSpec, oldErr := s.buildSpec(f, merged)
	storedTarget := in.RealityTargetOverride
	specChangedByAdmin := false
	if m.PublicPort != nil {
		if err := checkPublicPort(*m.PublicPort); err != nil {
			return nil, err
		}
		in.PublicPort = uint16(*m.PublicPort)
	}
	if m.PortOverride != nil {
		port, _, err := checkOverrides(*m.PortOverride, "")
		if err != nil {
			return nil, err
		}
		specChangedByAdmin = specChangedByAdmin || port != in.PortOverride
		in.PortOverride = port
	}
	if m.TlsServerNameOverride != nil {
		_, sni, err := checkOverrides(0, *m.TlsServerNameOverride)
		if err != nil {
			return nil, err
		}
		specChangedByAdmin = specChangedByAdmin || sni != in.TLSServerNameOverride
		in.TLSServerNameOverride = sni
	}
	if m.RealityTargetOverride != nil {
		target := strings.TrimSpace(*m.RealityTargetOverride)
		if len(target) > 300 {
			return nil, invalid("reality target override is too long")
		}
		if target != in.RealityTargetOverride {
			if err := realityTargetAgentRefusal(f.Node.AgentCaps, target); err != nil {
				return nil, err
			}
		}
		in.RealityTargetOverride = target
	}
	enabledChanged := false
	if m.Enabled != nil {
		enabledChanged = *m.Enabled != in.Enabled
		in.Enabled = *m.Enabled
	}
	directInSubscriptionsChanged := false
	if m.DirectInSubscriptions != nil {
		directInSubscriptionsChanged = *m.DirectInSubscriptions != in.DirectInSubscriptions
		in.DirectInSubscriptions = *m.DirectInSubscriptions
	}
	f.Inbound = in
	spec, err := s.buildSpec(f, merged)
	if err != nil {
		return nil, buildRefusal(err, f.Node.Name)
	}
	if m.RealityTargetOverride != nil {
		in.RealityTargetOverride = normalizeTargetOverride(in.RealityTargetOverride, spec)
		f.Inbound = in
	}
	if in.RealityTargetOverride != storedTarget {
		specChangedByAdmin = true
	}
	if in.RealityTargetOverride != "" && in.RealityTargetOverride != storedTarget { // a target of the node's own is being set: not one of the fleet's own names
		if err := s.realityTargetOwnRefusal(ctx, f, spec); err != nil {
			return nil, err
		}
	}
	others, _, err := s.nodeInbounds(ctx, f.Node.ID, f.Inbound.ID)
	if err != nil {
		return nil, err
	}
	var warnings []*adminv1.StatusReason
	var lossyOverride bool
	var portChecks portCheckCache
	if specHasUDPListen(spec) && (m.ValidateOnly || in.Enabled) {
		portChecks, err = s.readPortChecks(ctx, f.Node.ID)
		if err != nil {
			return nil, s.internal("read UDP port checks", err)
		}
	}
	if err := s.hostRefusalOf(ctx, f.Node.ID, spec, in.Enabled); err != nil {
		return nil, err
	}
	wasSite443 := oldEnabled && oldErr == nil && vlessSite443(oldSpec, was.PublicPort)
	if in.Enabled {
		adm := inboundAdmission{wasSite443: wasSite443, node: f.Node, profile: f.Profile.Name, spec: spec, publicPort: f.Inbound.PublicPort, others: others, checks: portChecks[f.Node.ID],
			moved: oldErr != nil || oldSpec.Listen.Port != spec.Listen.Port || !oldEnabled, check: m.ValidateOnly, allowLossy: m.AllowLossyPort}
		if directInSubscriptionsChanged && oldDirectInSubscriptions && !in.DirectInSubscriptions {
			warning, err := s.inboundNoWayInWarning(ctx, f, spec)
			if err != nil {
				return nil, s.internal("check inbound subscription routes", err)
			}
			if warning != nil {
				adm.extra = append(adm.extra, warning)
			}
		}
		if warnings, lossyOverride, err = s.admitInbound(ctx, adm); err != nil {
			return nil, err
		}
	} else if wasSite443 {
		if w, err := s.bridgeSiteWarning(ctx, inboundAdmission{node: f.Node, others: others, wasSite443: true}); err != nil {
			return nil, err
		} else if w != nil {
			warnings = append(warnings, w)
		}
	}
	if oldEnabled && oldErr == nil && (!in.Enabled || oldSpec.Listen.Port != spec.Listen.Port) {
		n, err := s.st.Node(ctx, f.Node.ID)
		if err != nil {
			return nil, s.internal("get node", err)
		}
		if w := shareLeft(f.Node.Name, oldSpec, others, s.nodeRoutes(n)); w != nil {
			warnings = append(warnings, w)
		}
	}
	if m.ValidateOnly {
		return connect.NewResponse(&adminv1.UpdateInboundResponse{Inbound: s.inboundProto(ctx, f, merged), Warnings: warnings,
			FreePort: uint32(freePortFor(spec, others, portChecks[f.Node.ID], s.now()))}), nil
	}
	if specChangedByAdmin {
		in.SpecVersion++
		f.Inbound = in
	}
	desiredChanged := specChangedByAdmin || enabledChanged
	if desiredChanged || directInSubscriptionsChanged || in.PublicPort != was.PublicPort {
		if err := s.st.Access().UpdateInbound(ctx, in, was, desiredChanged, s.now()); errors.Is(err, store.ErrAccessVersion) {
			return nil, coded(connect.CodeAborted, "stale_inbound")
		} else if errors.Is(err, store.ErrNotFound) {
			return nil, notFound("inbound")
		} else if err != nil {
			return nil, s.internal("update inbound", err)
		}
		if p, ok := s.reg.Get(f.Profile.Protocol); ok && specChangedByAdmin && protocols.IsPerDevice(p) {
			// The endpoint port of every issued config of this profile changed.
			if err := s.st.Access().BumpProfileEpoch(ctx, f.Profile.ID, s.now()); err != nil {
				return nil, s.internal("mark devices stale", err)
			}
		}
		if desiredChanged {
			f.Inbound.State = "pending"
			if !in.Enabled {
				f.Inbound.State = "disabled"
			}
		}
		s.audit(ctx, actor(ctx), "inbound_update", map[string]any{"inbound": in.ID, "profile": f.Profile.Name, "node": f.Node.Name,
			"port": spec.Listen.Port, "enabled": in.Enabled, "direct_in_subscriptions": in.DirectInSubscriptions,
			"public_port": in.PublicPort, "reality_target": in.RealityTargetOverride})
		if lossyOverride {
			s.auditLossyPort(ctx, f.Node.Name, spec.Listen.Port)
		}
		if desiredChanged || was.PublicPort != in.PublicPort {
			s.notify.StateChanged()
		}
	} else { // nothing was written: the wizard, asked to try again, restarts a server that is down, also one the apply knows nothing of
		stopped, err := s.stoppedInbounds(ctx)
		if err != nil {
			return nil, err
		}
		showStopped(&f.Inbound, stopped)
	}
	return connect.NewResponse(&adminv1.UpdateInboundResponse{Inbound: s.inboundProto(ctx, f, merged), Warnings: warnings}), nil
}

// inboundNoWayInWarning warns when hiding the node's address would leave no address, CDN, or operational relay through which a
// possible subscriber could reach this inbound. The synthetic audience permits every supported app and node; relayUsable keeps
// this check aligned with subscription relay enablement, checks, entry state, and the live inbound rules.
func (s *Service) inboundNoWayInWarning(ctx context.Context, f store.AccessInboundFull, spec plugin.InboundSpec) (*adminv1.StatusReason, error) {
	if !f.Inbound.Enabled || f.Inbound.DirectInSubscriptions || plugin.ServerCDN(spec) ||
		(ipv6EntryAddr(f.Node) != "" && protocols.IPv6Unsupported(spec) == "") {
		return nil, nil
	}

	unsupported := protocols.IPv6Unsupported(spec)
	if unsupported == "" {
		links, err := s.st.RelayLinks(ctx, store.RelayFilter{InboundID: f.Inbound.ID})
		if err != nil {
			return nil, err
		}
		groups := store.AccessGroups{{ProfileIDs: []string{f.Profile.ID}}}
		user := store.AccessUser{AllNodes: true, AppHapp: true, AppAmnezia: true, AppTelegram: true}
		for _, link := range links {
			if link.ViaNodeAddress != "" && s.relayUsableFor(link, f, groups, user, plugin.FormatMistgate) {
				return nil, nil
			}
		}
	}

	// a code the admin words: "acme_ip" (a certificate for the node's IP), "cdn", or no usable relay
	reason := unsupported
	if reason == "" {
		reason = "no_usable_relay"
	}
	return &adminv1.StatusReason{Code: "inbound_no_way_in", Params: map[string]string{
		"profile": f.Profile.Name, "node": f.Node.Name, "reason": reason,
	}}, nil
}

// nodeEvent puts "an admin changed the profiles of this node" on the node's event list. The profile name and protocol go
// into the params as well: once the inbound is gone the list cannot join them any more.
func (s *Service) nodeEvent(ctx context.Context, code, nodeID, inboundID string, p store.AccessProfile) {
	e := store.EventRow{Time: s.now(), Severity: 1, Code: code, Source: "admin", NodeID: nodeID, InboundID: inboundID,
		Params: map[string]string{"actor": auth.ActorLabel(ctx), "profile": p.Name, "protocol": p.Protocol}}
	if err := s.st.InsertEvent(ctx, e); err != nil {
		s.log.Warn("access: node event", "code", code, "err", err)
	}
}

func (s *Service) DeleteInbound(ctx context.Context, req *connect.Request[adminv1.DeleteInboundRequest]) (*connect.Response[adminv1.DeleteInboundResponse], error) {
	a := s.st.Access()
	in, ierr := a.Inbound(ctx, req.Msg.InboundId) // for the event; a miss is answered by the delete itself
	var prof store.AccessProfile
	if ierr == nil {
		prof, ierr = a.Profile(ctx, in.ProfileID)
	}
	// The server key of a per-device (AWG) inbound is parked for the pair, so that adding the profile back to the
	// node keeps it (see CreateInbound); re-sealed here under the pair's AAD, in the delete's own transaction.
	retain := func(enc []byte, profileID, nodeID string) ([]byte, error) {
		return s.retainKey(enc, req.Msg.InboundId, profileID, nodeID)
	}
	if ierr == nil {
		if err := s.hostRefusalOfDelete(ctx, in.NodeID, in.ID); err != nil {
			return nil, err
		}
	}
	relays, err := s.st.RelayLinks(ctx, store.RelayFilter{InboundID: req.Msg.InboundId}) // they go with the server (foreign key)
	if err != nil {
		return nil, s.internal("list relays", err)
	}
	switch err := a.DeleteInbound(ctx, req.Msg.InboundId, s.now(), retain); {
	case errors.Is(err, store.ErrNotFound):
		return nil, notFound("inbound")
	case err != nil:
		return nil, s.internal("delete inbound", err)
	}
	s.auditRelaysGone(ctx, relays, "inbound_removed")
	if ierr == nil {
		s.nodeEvent(ctx, "profile_removed", in.NodeID, in.ID, prof)
		node, _ := a.Node(ctx, in.NodeID) // a retired node keeps its row and its name
		s.audit(ctx, actor(ctx), "inbound_remove", map[string]any{"inbound": in.ID, "profile": prof.Name, "node": node.Name})
	}
	s.notify.StateChanged()
	return connect.NewResponse(&adminv1.DeleteInboundResponse{}), nil
}

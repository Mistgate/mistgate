// Package access is the panel's access module: profiles and their inbounds, groups, users, devices and
// credentials, the user status rules (disabled > expired > limited > active), the effective-access rule
// that turns all of it into desired state for a node, and the data of the public subscription.
//
// The admin Profile/User/Group/Device/Awg services are methods of Service; ProfileHandler, UserHandler,
// GroupHandler, DeviceHandler and AwgHandler wrap it for Connect. Every change that can alter what a node should run ends in
// StateNotifier.StateChanged().
package access

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	"github.com/mistgate/mistgate/internal/panel/cause"
	"github.com/mistgate/mistgate/internal/panel/dns"
	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/panel/securitylimit"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/vault"
	"github.com/mistgate/mistgate/internal/plugin"
)

// StateNotifier is implemented by the fleet module: desired state of the nodes must be recomputed and
// pushed. It must be cheap and non-blocking (the fleet debounces).
type StateNotifier interface{ StateChanged() }

// OnlineSource tells which users and devices have an open session right now. The fleet module implements it.
type OnlineSource interface {
	// OnlineUsers maps user id to the id of the node of the user's newest open session.
	OnlineUsers() map[string]string
	// OnlineDevices maps device id to the ids of the connected nodes that have a session of it, in node order.
	OnlineDevices() map[string][]string
}

// AfterResponseRunner starts work that must not delay a request response. A nil runner uses a goroutine.
type AfterResponseRunner func(func())

// Config of the access module.
type Config struct {
	// SubscriptionBaseURL is the public subscription address up to and including the secret prefix, e.g.
	// "https://sub.example.com/k3xq8"; the user's token is appended after a slash.
	SubscriptionBaseURL string
	// SubscriptionBase, when set, is SubscriptionBaseURL of the moment and wins over it (a panel whose public address changes
	// while it runs).
	SubscriptionBase func() string
	// StepUp is auth.Service.RequireStepUp. A nil callback denies destructive user deletion.
	StepUp        func(context.Context) error
	Log           *slog.Logger
	AfterResponse AfterResponseRunner
	// CheckPorts runs the fleet UDP delivery check; nil disables save-time checks.
	CheckPorts func(context.Context, string, []uint16) ([]store.PortCheck, string, string)
	// CheckRelay runs the fleet's check of a relay (fleet.CheckRelay): the stages it names (store.RelayStageLeg, RelayStagePath,
	// RelayStageReverseReach, RelayStageReverseSpeed; none = leg and path), the result stored in the relay and returned. nil: relays cannot be checked, so none is switched on.
	CheckRelay func(ctx context.Context, relayID string, stages ...string) (store.RelayCheck, error)
	// Limiter is the shared backend for token user-change budgets and their refusal-event gate.
	Limiter securitylimit.Limiter
	// OwnHosts are the hosts and URLs of the panel itself (its site, admin and agent addresses): a REALITY target set on a node is never one
	// of them (reality_own.go).
	OwnHosts []string
	// GiveResolver is fleet.GiveResolver: it marks nodes before an answer carries the address of their resolver (the DNS preset
	// with the node's resolver). nil: nothing is marked, so only nodes that are marked already give their address.
	GiveResolver func(ctx context.Context, nodeIDs []string) error
}

// Service implements ProfileService, UserService, GroupService, DeviceService, RouterService, AwgService and RelayService (adminv1connect
// handler interfaces).
type Service struct {
	hostRoles     atomic.Pointer[subHostRoles] // host_guard.go
	st            *store.Store
	vault         *vault.Vault
	reg           *protocols.Registry
	notify        StateNotifier
	online        OnlineSource
	dns           *dns.Service
	cfg           Config
	log           *slog.Logger
	limiter       securitylimit.Limiter
	now           func() time.Time
	afterResponse AfterResponseRunner
	tokens        tokenIndex // the subscription tokens known to exist (token_index.go)

	touching                  sync.Map // device id and subscription format -> struct{}: a last_seen_at write is in flight (sub.go)
	limited                   sync.Map // "lim:<user id>" -> time.Time: when the limit event of the user was last queued (sub.go)
	touchHookForTest          func(started bool)
	snapshotHookForTest       func()
	portChecksReadHookForTest func()

	// awgNets serialises "check the client networks of an AWG profile against the others" with the write that stores
	// them (CreateProfile, UpdateProfile), so two requests cannot both pick or accept the same network.
	// Process-wide mutex, correct for one panel process; several panels on one database need the check
	// and the write in one BEGIN IMMEDIATE transaction (or a unique index on the networks).
	awgNets sync.Mutex

	// relayMu makes "check the entry's ports, then write the relay" one step in this process (relay_rpc.go); the unique keys
	// of the relay table keep several panels apart. relayGate decides whether a relay may be switched on.
	relayMu sync.Mutex
	// controlling holds the relays the mode controller is deciding now: a second call for the same relay (the next report, the next
	// round) is dropped, not queued, because it would decide from the same state, and the proof it may run takes a minute.
	controlling sync.Map
	// bridgeWanted is, per relay, whether the last decision of the controller wanted the exit to hold the bridge
	// (RelayLink.BridgeWanted). The exit's dials are part of its desired state and a stored check stage does not rebuild it, so a
	// change is told to the nodes.
	bridgeWanted sync.Map
	relayGate    func(context.Context, store.RelayLink) error
	// relaySettleFn follows the switch on (relaySettle); relayWait and relayPoll are how long it waits for the entry's report
	// and how often it looks; relayHints is the source of the candidates' hints (SetRelayHints).
	relaySettleFn func(context.Context, store.RelayLink) error
	relayWait     time.Duration
	relayPoll     time.Duration
	relayHints    func(ctx context.Context, entryID string, nodeIDs []string) (map[string]*adminv1.RelayCountryHint, map[string]*adminv1.RelayReachHint)

	secretPtrs   map[string][]string // protocol id -> x-secret pointers
	criticalPtrs map[string][]string // protocol id -> x-critical pointers

	causeSources cause.Sources // the other sources of GetUserCause (SetCauseSources)

	dnsTunnelState // the DNS tunnel's records check (dnstunnel_state.go); empty in the Cloudflare edition
}

type noNotify struct{}

func (noNotify) StateChanged() {}

type noOnline struct{}

func (noOnline) OnlineUsers() map[string]string { return nil }

func (noOnline) OnlineDevices() map[string][]string { return nil }

// New builds the service. notify and online may be nil (nothing to notify, nobody online).
func New(st *store.Store, v *vault.Vault, reg *protocols.Registry, notify StateNotifier, online OnlineSource, cfg Config) (*Service, error) {
	s := &Service{
		st: st, vault: v, reg: reg, notify: notify, online: online, cfg: cfg, log: cfg.Log, limiter: cfg.Limiter, now: time.Now,
		afterResponse: cfg.AfterResponse,
		dns:           dns.New(st),
		secretPtrs:    map[string][]string{}, criticalPtrs: map[string][]string{},
		relayWait: relayApplyWait, relayPoll: 250 * time.Millisecond,
	}
	s.relayGate, s.relaySettleFn = s.relayCheckGate, s.relaySettle
	if s.afterResponse == nil {
		s.afterResponse = func(work func()) { go work() }
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.notify == nil {
		s.notify = noNotify{}
	}
	if s.online == nil {
		s.online = noOnline{}
	}
	for _, p := range reg.List() {
		var err error
		if s.secretPtrs[p.ID()], err = protocols.FlaggedPointers(p.SettingsSchema(), "x-secret"); err != nil {
			return nil, fmt.Errorf("protocol %s: %w", p.ID(), err)
		}
		if s.criticalPtrs[p.ID()], err = protocols.FlaggedPointers(p.SettingsSchema(), "x-critical"); err != nil {
			return nil, fmt.Errorf("protocol %s: %w", p.ID(), err)
		}
	}
	return s, nil
}

var handlerOpts = []connect.HandlerOption{connect.WithReadMaxBytes(1 << 20)}

// ProfileHandler returns the Connect path and handler of ProfileService (session checks are added by the
// HTTP server).
func (s *Service) ProfileHandler() (string, http.Handler) {
	return adminv1connect.NewProfileServiceHandler(s, handlerOpts...)
}

// UserHandler returns the Connect path and handler of UserService.
func (s *Service) UserHandler() (string, http.Handler) {
	return adminv1connect.NewUserServiceHandler(s, handlerOpts...)
}

// GroupHandler returns the Connect path and handler of GroupService.
func (s *Service) GroupHandler() (string, http.Handler) {
	return adminv1connect.NewGroupServiceHandler(s, handlerOpts...)
}

// DeviceHandler returns the Connect path and handler of DeviceService.
func (s *Service) DeviceHandler() (string, http.Handler) {
	return adminv1connect.NewDeviceServiceHandler(s, handlerOpts...)
}

// RouterHandler returns the Connect path and handler of RouterService.
func (s *Service) RouterHandler() (string, http.Handler) {
	return adminv1connect.NewRouterServiceHandler(s, handlerOpts...)
}

// AwgHandler returns the Connect path and handler of AwgService.
func (s *Service) AwgHandler() (string, http.Handler) {
	return adminv1connect.NewAwgServiceHandler(s, handlerOpts...)
}

// Run maintains user statuses until ctx ends: a sweep at start and then every minute (expiry and quota
// period resets happen by the clock, not by an event).
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		if _, err := s.Sweep(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("access: status sweep failed", "err", err)
		}
		// A device falls silent, or a node is believed again, with no change that would tell the nodes. On Cloudflare the
		// StateChanged of every tenth minute does this (app.EdgeTick).
		if parked, err := s.st.Access().ParkIdleDevices(ctx, s.now()); parked > 0 {
			s.notify.StateChanged()
		} else if err != nil && ctx.Err() == nil {
			s.log.Warn("access: cannot park idle devices", "code", "device_park_failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Sweep recomputes the status of every user and returns how many changed. A full scan of the
// user table once a minute (a few thousand rows); an expiry-ordered index walk if it ever shows in a profile.
func (s *Service) Sweep(ctx context.Context) (int, error) {
	states, err := s.st.Access().UserStates(ctx, nil)
	if err != nil {
		return 0, err
	}
	changed, err := s.refresh(ctx, states)
	if changed > 0 || err != nil {
		s.notify.StateChanged()
	}
	return changed, err
}

// Recompute refreshes the status of the given users; the fleet calls it after it added their usage, so a
// quota overrun takes effect within one stats interval. Changed statuses notify the nodes.
func (s *Service) Recompute(ctx context.Context, userIDs []string) error {
	changed, refreshed, err := s.recompute(ctx, userIDs)
	if refreshed && (changed > 0 || err != nil) {
		s.notify.StateChanged()
	}
	return err
}

func (s *Service) recompute(ctx context.Context, userIDs []string) (int, bool, error) {
	if len(userIDs) == 0 {
		return 0, false, nil
	}
	states, err := s.st.Access().UserStates(ctx, userIDs)
	if err != nil {
		return 0, false, err
	}
	changed, err := s.refresh(ctx, states)
	return changed, true, err
}

// refresh writes the periods and statuses that are due and returns how many statuses it changed. states only say whom to
// write: the new status comes from the row at the moment of the write.
func (s *Service) refresh(ctx context.Context, states []store.AccessUserState) (int, error) {
	a := s.st.Access()
	changed := 0
	for _, u := range states {
		now := s.now() // of this write: a term may end while a long sweep is still on its way to the person
		ps, reset := AdvancePeriod(u.QuotaReset, u.PeriodStart, now)
		used := u.UsedBytes
		if reset {
			used = 0
		}
		status := ComputeStatus(u.Disabled, u.ExpiresAt, u.QuotaBytes, used, now)
		var wrote bool
		var err error
		switch {
		case reset:
			wrote, err = a.ResetUserPeriod(ctx, u.ID, u.PeriodStart, ps, now)
		case status != u.Status:
			wrote, err = a.SetUserStatus(ctx, u.ID, now)
		default:
			continue
		}
		if err != nil {
			return changed, err
		}
		if wrote {
			changed++
		}
	}
	return changed, nil
}

// ---- errors ----

func invalid(format string, a ...any) error {
	return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf(format, a...))
}

func notFound(what string) error {
	return connect.NewError(connect.CodeNotFound, fmt.Errorf("%s not found", what))
}

func failed(format string, a ...any) error {
	return connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(format, a...))
}

// coded is a refusal the admin UI words itself ("err.<code>", web/src/lib/errors.ts): the message is the code, then its
// values (key, value pairs) as a query string, "group_not_empty: users=3". API and MCP clients read the same message.
func coded(c connect.Code, code string, kv ...string) error {
	q := url.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		q.Set(kv[i], kv[i+1])
	}
	if len(q) > 0 {
		code += ": " + q.Encode()
	}
	return connect.NewError(c, errors.New(code))
}

func (s *Service) internal(op string, err error) error {
	s.log.Error("access: "+op, "err", err)
	return connect.NewError(connect.CodeInternal, fmt.Errorf("internal error"))
}

func fieldErrors(errs []protocols.FieldError) error {
	e := connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("%s: %s", errs[0].Pointer, errs[0].Message))
	for _, fe := range errs {
		if d, err := connect.NewErrorDetail(&adminv1.FieldError{Pointer: fe.Pointer, Code: fe.Code, Message: fe.Message}); err == nil {
			e.AddDetail(d)
		}
	}
	return e
}

// ---- tokens and secrets ----

func newToken() (token string, hash []byte) {
	b := make([]byte, 32)
	rand.Read(b) // never fails on supported platforms
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, hashToken(token)
}

func hashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

func cleanName(kind, name string) (string, error) {
	name = strings.TrimSpace(name)
	// characters, not bytes: "Алексей" is 7 of the 64, as the admin's form counts it
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 64 || strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return "", invalid("%s name must be 1-64 characters without control characters", kind)
	}
	return name, nil
}

// cleanSubscriptionName validates the optional human-readable name shown on a user's public subscription page.
// Empty means the page should use the user's internal account name.
func cleanSubscriptionName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", nil
	}
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > 64 || strings.ContainsFunc(name, unicode.IsControl) {
		return "", invalid("subscription name must be at most 64 characters without control characters")
	}
	return name, nil
}

// mergedSettings returns a profile's settings with its decrypted secrets in place.
func (s *Service) mergedSettings(p store.AccessProfile) (json.RawMessage, error) {
	secrets := map[string]string{}
	if len(p.SecretsEnc) > 0 {
		pt, err := s.vault.Open(p.SecretsEnc, p.ID)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(pt, &secrets); err != nil {
			return nil, err
		}
	}
	return protocols.MergeSecrets(json.RawMessage(p.SettingsJSON), secrets)
}

// appsOf lists the client apps a user has switched on.
func appsOf(happ, amnezia, telegram, trustTunnel bool) []plugin.ClientID {
	var apps []plugin.ClientID
	if happ {
		apps = append(apps, plugin.ClientHapp)
	}
	if amnezia {
		apps = append(apps, plugin.ClientAmnezia)
	}
	if telegram {
		apps = append(apps, plugin.ClientTelegram)
	}
	if trustTunnel {
		apps = append(apps, plugin.ClientTrustTunnel)
	}
	return apps
}

// allowed reports whether one of the user's enabled apps consumes the protocol.
func (s *Service) allowed(protocol string, happ, amnezia, telegram, trustTunnel bool) bool {
	p, ok := s.reg.Get(protocol)
	return ok && protocols.AllowedForApps(p, appsOf(happ, amnezia, telegram, trustTunnel)...)
}

func nodeView(n store.AccessNode) protocols.NodeView {
	return protocols.NodeView{ID: n.ID, Name: n.Name, Address: n.Address, CountryCode: n.CountryCode}
}

// buildSpec turns a stored inbound (with its profile and node) into the node-side spec.
func (s *Service) buildSpec(f store.AccessInboundFull, settings json.RawMessage) (plugin.InboundSpec, error) {
	if f.Inbound.PublicPort != 0 && f.Profile.Protocol != "vless" {
		return plugin.InboundSpec{}, errors.New("public port requires VLESS")
	}
	proto, ok := s.reg.Get(f.Profile.Protocol)
	if !ok {
		return plugin.InboundSpec{}, fmt.Errorf("unknown protocol %q", f.Profile.Protocol)
	}
	var state []byte
	if len(f.Inbound.PluginStateEnc) > 0 {
		var err error
		if state, err = s.vault.Open(f.Inbound.PluginStateEnc, f.Inbound.ID); err != nil {
			return plugin.InboundSpec{}, fmt.Errorf("cannot open the inbound's key material: %w", err)
		}
	}
	if f.Inbound.RealityTargetOverride != "" && f.Profile.Protocol != "vless" {
		return plugin.InboundSpec{}, &protocols.RealityTargetError{Reason: "unsupported", Target: f.Inbound.RealityTargetOverride}
	}
	spec, err := proto.BuildInbound(protocols.InboundInput{
		Profile:    protocols.ProfileView{ID: f.Profile.ID, Version: f.Profile.Version, Settings: settings},
		Node:       nodeView(f.Node),
		PublicPort: f.Inbound.PublicPort, PortOverride: f.Inbound.PortOverride,
		TLSServerNameOverride: f.Inbound.TLSServerNameOverride,
		RealityTargetOverride: f.Inbound.RealityTargetOverride,
		SpecVersion:           f.Inbound.SpecVersion,
		Enabled:               f.Inbound.Enabled,
		InboundID:             f.Inbound.ID,
		PluginState:           state,
		PluginPublic:          json.RawMessage(f.Inbound.PluginPublicJSON),
	})
	// The framework owns the identity fields; the plugin does not know them.
	spec.ID, spec.Protocol, spec.ProfileID, spec.Version, spec.Enabled =
		f.Inbound.ID, f.Profile.Protocol, f.Profile.ID, f.Inbound.SpecVersion, f.Inbound.Enabled
	return spec, err
}

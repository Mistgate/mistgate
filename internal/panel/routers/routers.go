// Package routers is the panel's half of the talk with routers that run Mistgate (client-api.md, "router"): it binds a router's
// key to its device, takes what the router says of itself, and hands it the owner's commands, signed.
package routers

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"time"

	"github.com/mistgate/mistgate/internal/panel/routergate"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/routerlink"
)

// KeyLabel is the vault.Derive label of the seed of the panel's key. Routers remember the key: another label is another panel to them.
const KeyLabel = "mistgate router sign/1"

// Pace is how often a router asks, in seconds.
type Pace struct {
	Idle    int // nothing to do
	Watched int // the owner looks at the router's page, or a person at home is asked
	Moving  int // a command is on its way
}

// The Cloudflare edition pays for every request.
var (
	PaceVPS  = Pace{Idle: 180, Watched: 30, Moving: 5}
	PaceEdge = Pace{Idle: 180, Watched: 120, Moving: 15}
)

const distrusted = 600 // seconds between two polls of a router that does not trust the panel's key and gets no commands

const staleAgain = 5 // seconds until the poll that brings the right number

// The pace of a sign-in that does not move: a person is asked at home, or it is in use.
const (
	consentPace = 15
	activePace  = 30
)

// Refusal is an answer without a signature: the HTTP status and the code of the contract.
type Refusal struct {
	Status int
	Code   string
}

func (r *Refusal) Error() string { return "routers: " + r.Code }

var (
	errForm   = &Refusal{http.StatusBadRequest, "bad_request"}
	errSign   = &Refusal{http.StatusForbidden, "bad_signature"}
	errHello  = &Refusal{http.StatusConflict, "hello_needed"}
	errBound  = &Refusal{http.StatusConflict, "key_bound"}
	errNoLink = &Refusal{http.StatusServiceUnavailable, "retry"} // the device changed under the request: its next one is told why
)

type Service struct {
	st   *store.Store
	key  ed25519.PrivateKey
	pub  string
	pace Pace
	now  func() time.Time
	// Gate makes what login.open carries; nil = no sign-in is handed out.
	Gate *routergate.Keys
	// Changed tells the nodes that their settings changed: the gate's role follows the routers and their sign-ins.
	Changed func()
}

// New makes the service from the 32-byte seed that vault.Derive gives for KeyLabel.
func New(st *store.Store, seed []byte, pace Pace, now func() time.Time) *Service {
	key := ed25519.NewKeyFromSeed(seed)
	return &Service{st: st, key: key, pub: routerlink.Text(key.Public().(ed25519.PublicKey)), pace: pace, now: now}
}

func refusal(err error) error {
	if errors.Is(err, routerlink.ErrSignature) {
		return errSign
	}
	return errForm
}

// Hello binds the router's key to the device whose key authorised the request, and answers with the panel's.
func (s *Service) Hello(ctx context.Context, dev store.AccessDevice, body []byte) ([]byte, error) {
	h, err := routerlink.OpenHello(body)
	if err != nil {
		return nil, refusal(err)
	}
	if h.DeviceID != dev.ID {
		return nil, errForm
	}
	// The same hello again changes nothing: a person could make the panel look at every node with it.
	before, err := s.st.Router(ctx, dev.ID)
	known := err == nil && bytes.Equal(before.DeviceKeyHash, dev.KeyHash) && bytes.Equal(before.PublicKey, h.Key)
	switch err := s.st.BindRouter(ctx, dev.ID, dev.KeyHash, h.Key, s.now()); {
	case errors.Is(err, store.ErrRouterBound):
		return nil, errBound
	case errors.Is(err, store.ErrNotFound):
		return nil, errNoLink
	case err != nil:
		return nil, err
	}
	if !known {
		s.changed() // a new key ends the sign-in of the router
	}
	return routerlink.Seal(s.key, routerlink.LabelHelloAnswer,
		routerlink.HelloAnswer{V: routerlink.Version, To: h.KeyText, N: h.N, PanelKey: s.pub, EveryS: s.pace.Moving})
}

// Poll takes a router's report and answers with the next command, if there is one.
func (s *Service) Poll(ctx context.Context, dev store.AccessDevice, body []byte) ([]byte, error) {
	r, err := s.st.Router(ctx, dev.ID)
	if errors.Is(err, store.ErrNotFound) || err == nil && string(r.DeviceKeyHash) != string(dev.KeyHash) {
		return nil, errHello
	}
	if err != nil {
		return nil, err
	}
	p, err := routerlink.OpenPoll(r.PublicKey, body)
	if err != nil {
		return nil, refusal(err)
	}
	if p.DeviceID != dev.ID {
		return nil, errForm
	}
	in := store.RouterReport{DeviceID: dev.ID, PublicKey: r.PublicKey, Last: p.Last, Trusted: p.PanelKey == s.pub, Level: p.Level,
		RemoteLogin: p.RemoteLogin, ACMEAccount: p.ACMEAccount, Results: p.Results, Login: p.Login}
	if p.State != nil {
		state, err := json.Marshal(p.State)
		if err != nil {
			return nil, err
		}
		if len(state) > routerlink.MaxState {
			return nil, errForm
		}
		in.State = string(state)
	}
	now := s.now()
	next := make([]byte, 16)
	rand.Read(next) // never fails
	in.Turn, in.NextTurn = p.Turn, routerlink.Text(next)
	turn, err := s.st.TakeRouterPoll(ctx, in, now)
	if errors.Is(err, store.ErrRouterStale) {
		return s.stale(ctx, in, p.N)
	}
	if errors.Is(err, store.ErrNotFound) {
		return nil, errHello
	}
	if err != nil {
		return nil, err
	}
	if turn.GateMoved {
		s.changed()
	}
	a := routerlink.Answer{V: routerlink.Version, To: routerlink.Text(r.PublicKey), N: p.N, EveryS: s.pace.Idle, Watch: turn.NoState}
	if in.Turn != nil {
		a.Turn = in.NextTurn
	}
	if now.Before(turn.WatchUntil) {
		a.EveryS, a.Watch = s.pace.Watched, true
	}
	// The router forgets every result up to ack, so ack stays below a command that is still going on.
	open := int64(math.MaxInt64)
	for _, res := range p.Results {
		if !res.Final() {
			a.EveryS, open = s.pace.Watched, min(open, res.Seq)
		}
	}
	for _, res := range p.Results {
		if res.Final() && res.Seq < open {
			a.Ack = max(a.Ack, res.Seq)
		}
	}
	if turn.Moving {
		a.EveryS = s.pace.Moving
	}
	switch turn.Login {
	case "":
	case "waiting_consent":
		a.EveryS = min(a.EveryS, consentPace)
	case "active":
		a.EveryS = min(a.EveryS, activePace)
	default:
		a.EveryS = s.pace.Moving
	}
	if !in.Trusted {
		a.EveryS = distrusted
	}
	if c := turn.Command; c != nil {
		args := json.RawMessage(c.Args)
		if c.Act == routerlink.ActLoginOpen {
			if args, err = s.openArgs(ctx, args, now); err != nil {
				return nil, err
			}
		}
		if args != nil {
			a.Cmd = &routerlink.Command{Seq: c.Seq, Act: c.Act, Args: args}
		}
	}
	return routerlink.Seal(s.key, routerlink.LabelAnswer, a)
}

// stale answers a poll that did not bring the number of the last answer: an answer was lost, the router or the panel started anew, or
// somebody sends an old poll again. Nothing was taken from it. The router polls again with the number it gets here; one whose version
// does not know the number any more would only repeat itself, so it is told to come rarely.
func (s *Service) stale(ctx context.Context, in store.RouterReport, n string) ([]byte, error) {
	first, every := in.NextTurn, staleAgain
	if in.Turn == nil {
		first, every = "", distrusted
	}
	turn, err := s.st.RenewRouterTurn(ctx, in.DeviceID, in.PublicKey, first)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errHello
	}
	if err != nil {
		return nil, err
	}
	if turn == "" {
		return nil, errNoLink // bound anew under this request
	}
	return routerlink.Seal(s.key, routerlink.LabelAnswer,
		routerlink.Answer{V: routerlink.Version, To: routerlink.Text(in.PublicKey), N: n, EveryS: every, Turn: turn, Stale: true})
}

func (s *Service) changed() {
	if s.Changed != nil {
		s.Changed()
	}
}

// openArgs makes the args of a login.open from the sign-in its stored args name; nil when there is nothing to hand out any more.
func (s *Service) openArgs(ctx context.Context, stored json.RawMessage, now time.Time) (json.RawMessage, error) {
	var ref struct {
		ID string `json:"id"`
	}
	if s.Gate == nil {
		return nil, nil
	}
	if err := json.Unmarshal(stored, &ref); err != nil {
		return nil, err
	}
	g, err := s.st.RouterGate(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	l, err := s.st.RouterLoginByID(ctx, ref.ID, now)
	if errors.Is(err, store.ErrNotFound) || err == nil && g.Pin == "" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.Gate.OpenArgs(g, l)
}

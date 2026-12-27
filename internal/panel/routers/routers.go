// Package routers is the panel's half of the talk with routers that run Mistgate (client-api.md, "router"): it binds a router's
// key to its device, takes what the router says of itself, and hands it the owner's commands, signed.
package routers

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/routerlink"
)

// KeyLabel is the vault.Derive label of the seed of the panel's key. Routers remember the key: another label is another panel to them.
const KeyLabel = "mistgate router sign/1"

// ActSubsRefresh asks the router to fetch its subscription now.
const ActSubsRefresh = "subs.refresh"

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
	switch err := s.st.BindRouter(ctx, dev.ID, dev.KeyHash, h.Key, s.now()); {
	case errors.Is(err, store.ErrRouterBound):
		return nil, errBound
	case errors.Is(err, store.ErrNotFound):
		return nil, errNoLink
	case err != nil:
		return nil, err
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
		RemoteLogin: p.RemoteLogin, ACMEAccount: p.ACMEAccount, Results: p.Results}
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
	turn, err := s.st.TakeRouterPoll(ctx, in, now)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errHello
	}
	if err != nil {
		return nil, err
	}
	a := routerlink.Answer{V: routerlink.Version, To: routerlink.Text(r.PublicKey), N: p.N, EveryS: s.pace.Idle, Watch: turn.NoState}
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
	if !in.Trusted {
		a.EveryS = distrusted
	}
	if c := turn.Command; c != nil {
		a.Cmd = &routerlink.Command{Seq: c.Seq, Act: c.Act, Args: json.RawMessage(c.Args)}
	}
	return routerlink.Seal(s.key, routerlink.LabelAnswer, a)
}

// Refresh queues ActSubsRefresh and returns the command's id.
func (s *Service) Refresh(ctx context.Context, deviceID, actor string) (string, error) {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return "", err
	}
	c := store.RouterCommand{ID: "rcm_" + base64.RawURLEncoding.EncodeToString(id), DeviceID: deviceID, Act: ActSubsRefresh, Args: "{}", Actor: actor}
	return c.ID, s.st.AddRouterCommand(ctx, c, s.now())
}

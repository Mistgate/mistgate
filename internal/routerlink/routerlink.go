// Package routerlink is the signed talk between the panel and a router with Mistgate (client-api.md, "router"): what the two POST
// bodies and their answers are made of, and how they are signed. A body is an Ed25519 signature followed by the JSON it signs.
package routerlink

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
)

const (
	Version = 1

	// The labels keep a signature made for one kind of message from passing as another.
	LabelHello       = "mistgate-router-hello/1"
	LabelHelloAnswer = "mistgate-router-hello-answer/1"
	LabelPoll        = "mistgate-router-poll/1"
	LabelAnswer      = "mistgate-router-answer/1"

	MaxHello  = 1 << 10
	MaxPoll   = 8 << 10
	MaxAnswer = 8 << 10
	MaxState  = 4 << 10

	// MaxSeq is the greatest command number a router may report.
	MaxSeq = 1 << 52

	// MaxResults is how many results a poll holds: one that holds as many may have left out the rest.
	MaxResults = 8
	maxActs    = 32
	nonceSize  = 16
)

var (
	ErrForm      = errors.New("routerlink: malformed message")
	ErrSignature = errors.New("routerlink: the signature does not match")
)

// ActSubsRefresh asks the router to take its subscription now. It is allowed at the levels full and consent.
const ActSubsRefresh = "subs.refresh"

// ActLoginOpen starts a remote sign-in of the router's page, ActLoginClose ends it (the latter is taken at every level).
const (
	ActLoginOpen  = "login.open"
	ActLoginClose = "login.close"
)

// LoginClosed is the state of a sign-in that is over.
const LoginClosed = "closed"

// LiveLoginState says whether a state is one the router reports of a sign-in that goes on.
func LiveLoginState(state string) bool {
	switch state {
	case "waiting_consent", "connecting", "certificate", "ready", "active":
		return true
	}
	return false
}

// PollLogin is what the router says of its sign-in: in every poll from taking login.open, and for ten minutes after it closed. A
// state this panel does not know changes nothing.
type PollLogin struct {
	ID    string `json:"id"`
	State string `json:"state"`
	Code  string `json:"code,omitempty"`
}

// Hello gives the panel the router's key.
type Hello struct {
	V        int    `json:"v"`
	DeviceID string `json:"device_id"`
	Key      []byte `json:"-"`
	KeyText  string `json:"key"`
	N        string `json:"n"`
}

// HelloAnswer gives the router the panel's key.
type HelloAnswer struct {
	V        int    `json:"v"`
	To       string `json:"to"`
	N        string `json:"n"`
	PanelKey string `json:"panel_key"`
	EveryS   int    `json:"every_s"`
}

// Poll is what the router says of itself each time it asks for a command.
type Poll struct {
	V           int        `json:"v"`
	DeviceID    string     `json:"device_id"`
	PanelKey    string     `json:"panel_key"` // the one the router trusts
	N           string     `json:"n"`
	Turn        *string    `json:"turn,omitempty"` // Answer.Turn of the last answer, "" = has none; nil = the router does not know it
	Last        int64      `json:"last"`
	Level       string     `json:"level"`
	RemoteLogin bool       `json:"remote_login"`
	ACMEAccount string     `json:"acme_account"`
	Results     []Result   `json:"results"`
	Login       *PollLogin `json:"login,omitempty"`
	State       *State     `json:"state"`
}

// Result is how far a command has come.
type Result struct {
	Seq   int64  `json:"seq"`
	Act   string `json:"act"`
	State string `json:"state"`
	Code  string `json:"code"`
}

const (
	ResultWaiting = "waiting"
	ResultStarted = "started"
	ResultDone    = "done"
	ResultFailed  = "failed"
)

// Final says that no other result follows.
func (r Result) Final() bool { return r.State == ResultDone || r.State == ResultFailed }

// State is the last known state of the router. A field that is not here is not kept, whatever the router sends.
type State struct {
	Model      string   `json:"model,omitempty"`
	OS         string   `json:"os,omitempty"`
	App        string   `json:"app,omitempty"`
	Acts       []string `json:"acts,omitempty"`
	BootID     string   `json:"boot_id,omitempty"`
	UpS        int64    `json:"up_s,omitempty"`
	CPU        *int     `json:"cpu,omitempty"`
	MemMB      int      `json:"mem_mb,omitempty"`
	MemFreeMB  int      `json:"mem_free_mb,omitempty"`
	VPN        string   `json:"vpn,omitempty"`
	ServerID   string   `json:"server_id,omitempty"`
	Protocol   string   `json:"protocol,omitempty"`
	KillSwitch *bool    `json:"kill_switch,omitempty"` // the setting
	NetClosed  *bool    `json:"net_closed,omitempty"`  // what is in force; nil = the router is not certain
	Via        string   `json:"via,omitempty"`
	RefreshedS *int64   `json:"refreshed_s,omitempty"`
	Check      *Check   `json:"check,omitempty"`
}

// Check is the last check of the connection.
type Check struct {
	OK   bool   `json:"ok"`
	Code string `json:"code,omitempty"`
	AgoS int64  `json:"ago_s"`
}

// Answer is the panel's answer to a poll.
type Answer struct {
	V      int      `json:"v"`
	To     string   `json:"to"`
	N      string   `json:"n"`
	EveryS int      `json:"every_s"`
	Ack    int64    `json:"ack"`
	Watch  bool     `json:"watch"`
	Cmd    *Command `json:"cmd,omitempty"`
	// Turn is what the next poll has to bring. A poll with another one is Stale: nothing it says was taken, the router sends it again.
	Turn  string `json:"turn,omitempty"`
	Stale bool   `json:"stale,omitempty"`
}

type Command struct {
	Seq  int64           `json:"seq"`
	Act  string          `json:"act"`
	Args json.RawMessage `json:"args"`
}

// Text is how keys and signatures are written in the JSON.
func Text(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func signed(label string, msg []byte) []byte {
	return append(append([]byte(label), '\n'), msg...)
}

// Seal writes v as JSON and signs it.
func Seal(key ed25519.PrivateKey, label string, v any) ([]byte, error) {
	msg, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return append(ed25519.Sign(key, signed(label, msg)), msg...), nil
}

// open reads the JSON of a body whose signature key made.
func open(key ed25519.PublicKey, label string, body []byte, v any) error {
	if len(body) <= ed25519.SignatureSize || len(key) != ed25519.PublicKeySize {
		return ErrForm
	}
	sig, msg := body[:ed25519.SignatureSize], body[ed25519.SignatureSize:]
	if !ed25519.Verify(key, signed(label, msg), sig) {
		return ErrSignature
	}
	if json.Unmarshal(msg, v) != nil {
		return ErrForm
	}
	return nil
}

// OpenHello reads a hello. It is signed with the key it brings, so the panel knows that the router has the secret half.
func OpenHello(body []byte) (Hello, error) {
	var h Hello
	if len(body) <= ed25519.SignatureSize || json.Unmarshal(body[ed25519.SignatureSize:], &h) != nil {
		return Hello{}, ErrForm
	}
	key, err := base64.RawURLEncoding.Strict().DecodeString(h.KeyText)
	if err != nil || len(key) != ed25519.PublicKeySize || h.V != Version || !nonce(h.N) {
		return Hello{}, ErrForm
	}
	if err := open(key, LabelHello, body, &h); err != nil {
		return Hello{}, err
	}
	h.Key = key
	return h, nil
}

var (
	word    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	action  = regexp.MustCompile(`^[a-z][a-z0-9_.]{0,63}$`)
	account = regexp.MustCompile(`^https://acme-v02\.api\.letsencrypt\.org/acme/acct/[0-9]{1,20}$`)
	loginID = regexp.MustCompile(`^lgn_[a-z0-9]{1,60}$`)
)

// OpenPoll reads a poll of the router with this key. An ACME account that is not one of Let's Encrypt is left out: the owner is
// asked to put this text into their DNS.
func OpenPoll(key ed25519.PublicKey, body []byte) (Poll, error) {
	var p Poll
	if err := open(key, LabelPoll, body, &p); err != nil {
		return Poll{}, err
	}
	ok := p.V == Version && nonce(p.N) && count(p.Last, MaxSeq) && len(p.Results) <= MaxResults
	switch p.Level {
	case "full", "consent", "subscription", "unset":
	default:
		ok = false
	}
	for _, r := range p.Results {
		switch r.State {
		case ResultWaiting, ResultStarted, ResultDone, ResultFailed:
		default:
			ok = false
		}
		ok = ok && r.Seq > 0 && r.Seq <= p.Last && action.MatchString(r.Act) && (r.Code == "" || word.MatchString(r.Code))
	}
	if l := p.Login; l != nil {
		ok = ok && loginID.MatchString(l.ID) && word.MatchString(l.State) && (l.Code == "" || word.MatchString(l.Code))
	}
	if !ok || p.State != nil && !p.State.valid() {
		return Poll{}, ErrForm
	}
	if !account.MatchString(p.ACMEAccount) {
		p.ACMEAccount = ""
	}
	return p, nil
}

func (s *State) valid() bool {
	for _, t := range []string{s.Model, s.OS, s.App, s.BootID, s.ServerID, s.Protocol} {
		if len(t) > 128 || !printable(t) {
			return false
		}
	}
	for _, t := range s.Acts {
		if !action.MatchString(t) {
			return false
		}
	}
	for _, t := range []string{s.VPN, s.Via} {
		if t != "" && !word.MatchString(t) {
			return false
		}
	}
	if c := s.Check; c != nil && (!count(c.AgoS, MaxSeq) || c.Code != "" && !word.MatchString(c.Code)) {
		return false
	}
	return len(s.Acts) <= maxActs && count(s.UpS, MaxSeq) && (s.RefreshedS == nil || count(*s.RefreshedS, MaxSeq)) &&
		(s.CPU == nil || *s.CPU >= 0 && *s.CPU <= 100) && s.MemMB >= 0 && s.MemMB < 1<<20 && s.MemFreeMB >= 0 && s.MemFreeMB < 1<<20
}

func count(n, most int64) bool { return n >= 0 && n <= most }

func printable(s string) bool {
	return !bytes.ContainsFunc([]byte(s), func(r rune) bool { return r < ' ' || r == 0x7f || r == 0xfffd })
}

func nonce(s string) bool {
	b, err := base64.RawURLEncoding.Strict().DecodeString(s)
	return err == nil && len(b) == nonceSize
}

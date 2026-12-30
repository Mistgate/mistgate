package auth

import "time"

// Event kinds passed to the hook installed with SetEventHook. The panel installs one (internal/panel/telegram) that tells the
// owner of a lockout, a sign-in from a new address and a change to a sign-in method; the audit log stays the record (a
// lockout is its "lockout" row).
const (
	EventSetup          = "setup"           // the first admin was created
	EventSignIn         = "sign_in"         // a session was opened (Method says how)
	EventSignInFailed   = "sign_in_failed"  // a wrong password or code
	EventLockout        = "lockout"         // a login was locked after too many failures
	EventPasskeyAdded   = "passkey_added"   // Settings -> Security
	EventPasskeyRemoved = "passkey_removed" // Settings -> Security
	// Settings -> Security -> "Password and code": a new password, a re-bound authenticator app, a new password login.
	EventPasswordChanged = "password_changed"
	EventTOTPRebound     = "totp_rebound"
	EventPasswordAdded   = "password_added"
)

// Event is what a hook gets to react to. It carries no secrets.
type Event struct {
	Kind    string
	Time    time.Time
	AdminID string    // "" when the login matched no admin
	Login   string    // password sign-ins: the login, only when it names a real admin
	Method  string    // "passkey" or "password" where it applies
	IP      string    // client address, "" if unknown
	Until   time.Time // EventLockout: when the lock ends
}

// SetEdge tells the service it serves the edge edition: Me reports it with the features the edge lacks, and
// CreateApiToken refuses (MCP is not served there). The app sets it once while building.
func (s *Service) SetEdge(edge bool) { s.edge.Store(edge) }

// SetSourceStars installs the source repository's cached star count for Me. nil removes it.
func (s *Service) SetSourceStars(fn func() (int, bool)) {
	if fn == nil {
		s.sourceStars.Store(nil)
		return
	}
	s.sourceStars.Store(&fn)
}

// SourceURL returns the source code URL configured for this panel.
func (s *Service) SourceURL() string { return s.sourceURL }

// RecoveryEnabled is true on the Cloudflare edition, where the one-time recovery token is offered by the Worker.
func (s *Service) RecoveryEnabled() bool { return s.edge.Load() }

// SetEventHook installs fn, called once per event on its own goroutine, so it may block
// without slowing a sign-in down (and must be safe for concurrent use). nil removes it.
// Events are fire-and-forget: the audit log is the record.
func (s *Service) SetEventHook(fn func(Event)) {
	if fn == nil {
		s.hook.Store(nil)
		return
	}
	s.hook.Store(&fn)
}

// SetEventRunner makes emit run the hook through run instead of a bare goroutine (on the edge, an after-response task the
// Worker waits for). nil, the VPS, keeps the goroutine. Set it once while building.
func (s *Service) SetEventRunner(run func(func())) { s.eventRunner = run }

// SetRouterLoginsEnded installs fn, called when the end of sessions or a reset of the login ended remote sign-ins to routers: the gate's node has to cut them. It must
// return at once. Set it once while building.
func (s *Service) SetRouterLoginsEnded(fn func()) { s.routerLoginsEnded = fn }

func (s *Service) emit(e Event) {
	if h := s.hook.Load(); h != nil {
		e.Time = s.now()
		s.runEvent(func() { (*h)(e) })
	}
}

// runEvent runs f beside the request: on its own goroutine, on the edge as an after-response task (SetEventRunner).
func (s *Service) runEvent(f func()) {
	if run := s.eventRunner; run != nil {
		run(f)
		return
	}
	go f()
}

//go:build !js

package subhost

import (
	"context"
	"crypto/rand"
	"encoding/base64"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// The state lives in the setting table (no migration). state.PublicURL is the panel's effective public address: the one it had
// until the host is ready, https://<domain> once it is, the address the owner returns to while it is leaving. While a host is
// set it is kept apart (sub_host_public_url): public_url stays the panel's own address, which the CLI reads at the next start
// (the agents' mTLS address, the admin URL a restore prints), so neither ever names the subdomain, where the admin is
// refused. A host turned off writes the address it leaves the panel on to public_url. The bridge path is a secret of the
// panel and the host. Agent control paths are derived separately; neither is shown, logged or audited.
const (
	keyState           = "sub_host_state" // "" (off) | on | moving | leaving
	keyDomain          = "sub_host_domain"
	keyPrevURL         = "sub_host_prev_public_url"
	keyPath            = "sub_host_path"
	keySiteName        = "sub_host_site_name"
	keyNextSiteName    = "sub_host_next_site_name"
	keyNextPath        = "sub_host_next_path"
	keyBootstrapPin    = "sub_host_bootstrap_pin"
	keyReadyAt         = "sub_host_ready_at"
	keyChangeID        = "sub_host_change_id"
	keyRecoveryID      = "sub_host_recovery_id"
	keyRecoveryCleanup = "sub_host_recovery_cleanup"
	keyCAAWaived       = "sub_host_caa_waived" // the ACME account URI the owner waived the CAA step for (this domain only)
	keyPublicURL       = "public_url"          // the panel's own address (state off)
	keyHostURL         = "sub_host_public_url" // the effective address while a host is set
)

const (
	stateOff     = ""
	stateOn      = "on"
	stateMoving  = "moving"
	stateLeaving = "leaving"
)

// state is the stored state of the subscription host.
type state struct {
	State, Domain, Node, Next, PrevURL string
	Path, SiteName, NextSiteName       string
	NextPath                           string // the next node's own bridge path during a move: a host never learns another's
	BootstrapPin                       string // the host site's pin from the SSH install, until its agent reports one
	ReadyAt                            string // unix seconds: when the host was first ready ("" = not yet)
	CAAWaived                          string // the ACME account URI the owner proceeded without CAA for ("" = not waived)
	ChangeID                           string // public identifier of the exact state approved by an operator
	RecoveryID                         string // exact move authorized for SSH recovery
	RecoveryCleanup                    string // change ID while cancellation must finish cleaning up the successor
	PublicURL                          string
}

func loadState(ctx context.Context, st *store.Store) (state, error) {
	var s state
	fields := (&s).ptrs()
	var hostURL string
	fields[keyHostURL] = &hostURL
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	values, err := st.SettingValues(ctx, keys)
	if err != nil {
		return state{}, err
	}
	for k, dst := range fields {
		*dst = values[k]
	}
	if s.State != stateOff {
		s.PublicURL = hostURL
	}
	return s, nil
}

// ptrs are the fields of s by their setting key.
func (s *state) ptrs() map[string]*string {
	return map[string]*string{
		keyState: &s.State, keyDomain: &s.Domain, store.SubHostNodeSetting: &s.Node, store.SubHostNextSetting: &s.Next, keyPrevURL: &s.PrevURL,
		keyPath: &s.Path, keySiteName: &s.SiteName, keyNextSiteName: &s.NextSiteName, keyNextPath: &s.NextPath, keyBootstrapPin: &s.BootstrapPin,
		keyReadyAt: &s.ReadyAt, keyPublicURL: &s.PublicURL, keyCAAWaived: &s.CAAWaived,
		keyChangeID: &s.ChangeID, keyRecoveryID: &s.RecoveryID, keyRecoveryCleanup: &s.RecoveryCleanup,
	}
}

// saveState writes the whole state in one batch: the keys of an empty field are deleted. The effective address goes to
// sub_host_public_url while a host is set; turned off, the address the panel is left on goes to public_url.
func saveState(ctx context.Context, st *store.Store, s state) error {
	set := map[string]string{}
	var del []string
	for k, v := range (&s).ptrs() {
		if k == keyPublicURL {
			continue
		}
		if *v == "" {
			del = append(del, k)
		} else {
			set[k] = *v
		}
	}
	if s.State == stateOff {
		set[keyPublicURL] = s.PublicURL
		del = append(del, keyHostURL)
	} else {
		set[keyHostURL] = s.PublicURL
	}
	return st.SetSubscriptionHostSettings(ctx, set, del...)
}

func (s state) changeID() string {
	if s.ChangeID == "" && s.State != stateOff {
		return "legacy"
	}
	return s.ChangeID
}

func (s state) recovery() bool {
	return s.State == stateMoving && s.RecoveryID != "" && s.RecoveryID == s.ChangeID
}

func (s state) recoveryCleanupPending() bool {
	return s.recovery() && s.RecoveryCleanup == s.RecoveryID
}

func (s state) routingToNext() bool {
	return s.State == stateMoving && !s.recoveryCleanupPending()
}
func newChangeID() string { return rand.Text() }

// newPath is a fresh bridge path: 24 random URL-safe characters.
func newPath() string {
	var b [18]byte
	_, _ = rand.Read(b[:])
	return "/" + base64.RawURLEncoding.EncodeToString(b[:])
}

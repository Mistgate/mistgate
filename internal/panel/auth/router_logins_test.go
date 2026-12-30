package auth

import (
	"context"
	"encoding/hex"
	"testing"
	"time"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// Whatever ends other sessions of an admin ends the remote sign-ins to routers that they have open, also those opened from the session
// that stays: the nodes are told once and the journal says so. A refusal ends none, and those of another admin stay.
func TestEndingSessionsEndsRouterSignIns(t *testing.T) {
	s, st, clock := newTestService(t)
	ctx := context.Background()
	adminID, secret := passwordAdmin(t, s, st, "ada")
	if err := st.AddPasskey(ctx, store.Passkey{ID: "pk_1", AdminID: adminID, CredentialID: []byte("c1"), PublicKey: []byte("k")}, *clock); err != nil {
		t.Fatal(err)
	}
	told := 0
	s.SetRouterLoginsEnded(func() { told++ })
	for id, actor := range map[string]string{"1": adminID, "2": adminID, "3": "adm_other"} {
		if _, err := st.W.ExecContext(ctx, `INSERT INTO router_login (id, device_id, public_key, command_id, addrs_json, actor, created_at)
			VALUES ('lgn_' || ?1, 'dev_' || ?1, zeroblob(32), 'rcm_' || ?1, '[]', ?2, 1)`, id, actor); err != nil {
			t.Fatal(err)
		}
	}
	open := func() (mine, others int) {
		t.Helper()
		if err := st.R.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE actor = ?1), count(*) FILTER (WHERE actor <> ?1) FROM router_login WHERE closed_at = 0`,
			adminID).Scan(&mine, &others); err != nil {
			t.Fatal(err)
		}
		return mine, others
	}

	cookie := signedInPassword(t, s, clock, "ada", testPassword, secret)
	other := ""
	var ceremony string
	var newSecret []byte
	begin := func() {
		t.Helper()
		b, err := beginTOTP(s, cookie, "", "")
		if err != nil {
			t.Fatal(err)
		}
		ceremony, newSecret = b.Msg.CeremonyId, secretOf(t, b.Msg.TotpSecret)
	}
	const next = "a whole new passphrase here"
	stale := func(call func() error) func() error { // the same without a fresh step-up
		return func() error {
			*clock = clock.Add(StepUpWindow + time.Second)
			defer func() { *clock = clock.Add(-StepUpWindow - time.Second) }()
			return call()
		}
	}
	end := func(id string) error {
		return errOf(s.EndSession(authed(t, s, cookie), cookieReq(&adminv1.EndSessionRequest{Id: id}, cookie)))
	}
	others := func() error {
		return errOf(s.EndOtherSessions(authed(t, s, cookie), cookieReq(&adminv1.EndOtherSessionsRequest{}, cookie)))
	}
	remove := func(id string) error {
		return errOf(s.RemovePasskey(authed(t, s, cookie), cookieReq(&adminv1.RemovePasskeyRequest{Id: id}, cookie)))
	}
	for _, tc := range []struct {
		what    string
		prepare func()
		refused []func() error
		do      func() error
	}{
		{"one other session", nil, []func() error{func() error { return end(hex.EncodeToString(make([]byte, 32))) }, stale(func() error { return end(other) })},
			func() error { return end(other) }},
		{"the other sessions", nil, []func() error{stale(others)}, others},
		{"a removed passkey", nil, []func() error{func() error { return remove("pk_none") }, stale(func() error { return remove("pk_1") })},
			func() error { return remove("pk_1") }},
		{"a new password", nil, []func() error{
			func() error { return errOf(changePassword(s, cookie, "not the password at all", next)) },
			func() error { return errOf(changePassword(s, cookie, testPassword, "short")) },
			stale(func() error { return errOf(changePassword(s, cookie, testPassword, next)) }),
		}, func() error { return errOf(changePassword(s, cookie, testPassword, next)) }},
		{"a new authenticator", begin, []func() error{func() error { return errOf(finishTOTP(s, cookie, ceremony, "000000")) }},
			func() error { return errOf(finishTOTP(s, cookie, ceremony, totpCode(newSecret, totpStep(*clock)))) }},
	} {
		if _, err := st.W.ExecContext(ctx, `UPDATE router_login SET state = 'preparing', code = '', closed_at = 0, created_at = ?`, clock.Unix()); err != nil {
			t.Fatal(err)
		}
		o, err := s.newSession(ctx, adminID, "198.51.100.9", "other browser")
		if err != nil {
			t.Fatal(err)
		}
		other = hex.EncodeToString(hashToken(o.Value))
		if tc.prepare != nil {
			tc.prepare()
		}
		told = 0
		journal := countAuditResult(t, st, "router_login_closed", "ok")
		for i, refused := range tc.refused {
			if err := refused(); err == nil {
				t.Fatalf("%s: refusal %d went through", tc.what, i)
			}
			if mine, others := open(); mine != 2 || others != 1 || told != 0 {
				t.Errorf("%s, refusal %d: %d and %d sign-ins are open, want 2 and 1; the nodes were told %d times", tc.what, i, mine, others, told)
			}
			if _, err := s.resolve(ctx, o.Value); err != nil {
				t.Errorf("%s, refusal %d ended the other session", tc.what, i)
			}
		}
		if err := tc.do(); err != nil {
			t.Fatalf("%s: %v", tc.what, err)
		}
		if mine, others := open(); mine != 0 || others != 1 || told != 1 {
			t.Errorf("%s: %d and %d sign-ins are open, want 0 and 1; the nodes were told %d times, want 1", tc.what, mine, others, told)
		}
		if n := countAuditResult(t, st, "router_login_closed", "ok") - journal; n != 2 {
			t.Errorf("%s: %d sign-ins in the journal, want 2", tc.what, n)
		}
		if _, err := s.resolve(ctx, o.Value); err == nil {
			t.Errorf("%s left the other session", tc.what)
		}
		if _, err := s.resolve(ctx, cookie); err != nil {
			t.Errorf("%s ended the current session: %v", tc.what, err)
		}
	}
}

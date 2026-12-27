//go:build !js

package store

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestRouterGateStore(t *testing.T) { routerGateStoreProof(t, openTemp(t)) }

// The role names the routers with an open sign-in first, then the live ones with the switch on, never more than it holds.
func TestRouterGateMembers(t *testing.T) {
	ctx, st, now := t.Context(), openTemp(t), time.Unix(1_800_000_000, 0)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := st.W.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO user_group (id, name, created_at) VALUES ('grp_g', 'g', 1)`)
	exec(`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES ('usr_g', 'alice', 'grp_g', 1, x'01', x'02', 1)`)
	for i := range MaxRouterGateMembers + 6 {
		id, hash := fmt.Sprintf("dev_%03d", i), []byte(fmt.Sprintf("%032d", i))
		exec(`INSERT INTO device (id, user_id, kind, hwid_hash, key_hash, enrol_token_hash, first_seen_at, last_seen_at, created_at)
			VALUES (?, 'usr_g', 'link', ?, ?, ?, 1, 1, 1)`, id, hash, hash, hash)
		if err := st.BindRouter(ctx, id, hash, hash, now); err != nil {
			t.Fatal(err)
		}
		exec(`UPDATE router SET remote_login = 1 WHERE device_id = ?`, id)
	}
	// The last one, the switch off, has a sign-in that goes on; one that is over does not count.
	last := fmt.Sprintf("dev_%03d", MaxRouterGateMembers+5)
	exec(`UPDATE router SET remote_login = 0 WHERE device_id IN (?, 'dev_000')`, last)
	exec(`INSERT INTO router_login (id, device_id, public_key, command_id, addrs_json, actor, state, created_at)
		SELECT 'lgn_a', device_id, public_key, 'rcm_a', '[]', 'adm', 'preparing', ? FROM router WHERE device_id = ?`, now.Unix(), last)
	got, err := st.RouterGateMembers(ctx, now)
	if err != nil || len(got) != MaxRouterGateMembers || got[0].DeviceID != last || got[0].LoginID != "lgn_a" || got[1].DeviceID != "dev_001" || got[1].LoginID != "" {
		t.Fatalf("members = %d %+v, %v", len(got), got[:min(len(got), 2)], err)
	}
	got, err = st.RouterGateMembers(ctx, now.Add(RouterLoginPreparingTTL))
	if err != nil || got[0].DeviceID != "dev_001" || got[0].LoginID != "" {
		t.Fatalf("a sign-in that is over = %+v, %v", got[:min(len(got), 1)], err)
	}
}

// Every router asks every few minutes: a poll, and what follows a sign-in, must not be a new text each time (see
// TestStatementTextsDoNotChangeWithTheClock).
func TestRouterStatementTextsDoNotChangeWithTheClock(t *testing.T) {
	ctx, st, now := t.Context(), openTemp(t), time.Unix(1_800_000_000, 0)
	key := bytes.Repeat([]byte{1}, 32)
	for _, q := range []string{
		`INSERT INTO user_group (id, name, created_at) VALUES ('grp_g', 'g', 1)`,
		`INSERT INTO user (id, name, group_id, period_start, sub_token_hash, sub_token_enc, created_at) VALUES ('usr_g', 'alice', 'grp_g', 1, x'01', x'02', 1)`,
		`INSERT INTO device (id, user_id, kind, hwid_hash, key_hash, enrol_token_hash, first_seen_at, last_seen_at, created_at)
			VALUES ('dev_g', 'usr_g', 'link', x'` + strings.Repeat("07", 32) + `', x'` + strings.Repeat("01", 32) + `', x'` + strings.Repeat("08", 32) + `', 1, 1, 1)`,
		`INSERT INTO router_gate (one, node_id, domain, caa_required, set_at) VALUES (1, 'nod_g', 'r.example.com', 1, 1)`,
	} {
		if _, err := st.W.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.BindRouter(ctx, "dev_g", key, key, now); err != nil {
		t.Fatal(err)
	}
	cached := map[string]bool{}
	for n := range 2 {
		now := now.Add(time.Duration(n) * time.Minute)
		_, err := st.TakeRouterPoll(ctx, RouterReport{DeviceID: "dev_g", PublicKey: key, Trusted: true, Level: "full", RemoteLogin: true}, now)
		errs := []error{err}
		l := RouterLogin{ID: fmt.Sprint("lgn_t", n), DeviceID: "dev_g", PublicKey: key, CommandID: fmt.Sprint("rcm_t", n), Addrs: []string{"192.0.2.10"}}
		errs = append(errs, st.OpenRouterLogin(ctx, l, RouterGate{NodeID: "nod_g", Domain: "r.example.com"}, now), st.ConfirmRouterLogins(ctx, "nod_g", []string{l.ID}, now))
		_, err = st.RouterGateMembers(ctx, now)
		errs = append(errs, err)
		_, err = st.RouterLoginByID(ctx, l.ID, now)
		errs = append(errs, err)
		_, err = st.CloseRouterLogin(ctx, "dev_g", "", now)
		errs = append(errs, err)
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
		for _, text := range st.cachedTexts() {
			if n == 1 && !cached[text] {
				t.Errorf("a minute later is a new text: %.200s", text)
			}
			cached[text] = true
		}
	}
}

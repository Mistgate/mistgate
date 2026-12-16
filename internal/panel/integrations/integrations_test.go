package integrations

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time                   { return c.t }
func (c *clock) add(d time.Duration)              { c.t = c.t.Add(d) }
func fixed(s Status) func(context.Context) Status { return func(context.Context) Status { return s } }

// A registry with every row set to one answer.
func full(c *clock, s Status) *Service {
	svc := New(c.now)
	for _, id := range IDs() {
		svc.Set(id, fixed(s))
	}
	return svc
}

func TestRegistryIsConsistent(t *testing.T) {
	ids := IDs()
	if len(ids) != 24 {
		t.Fatalf("the registry has %d rows, the plan names 24", len(ids))
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			t.Errorf("row %s is listed twice", id)
		}
		seen[id] = true
	}
	groups := map[string]bool{"notify": true, "ai": true, "cloudflare": true, "addresses": true, "reach": true, "clients": true, "updates": true, "ops": true}
	for _, sp := range specs {
		if !groups[sp.group] {
			t.Errorf("%s: group %q is not one of the plan's", sp.id, sp.group)
		}
		for _, other := range append(slices.Clone(sp.dependsOn), sp.affects...) {
			if !seen[other] {
				t.Errorf("%s points to %s, which is not a row", sp.id, other)
			}
			if other == sp.id {
				t.Errorf("%s depends on itself", sp.id)
			}
		}
	}
}

func TestSetRefusesAnUnknownRow(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("Set of an unknown row must panic at start-up")
		}
	}()
	New(nil).Set("not_a_row", fixed(Status{State: OK}))
}

func TestOwnerOnlyRowsAreHiddenFromOthers(t *testing.T) {
	c := &clock{t: t0}
	svc := full(c, Status{State: Broken, Reason: "limited", Count: 7, LastOK: t0.Add(-time.Hour)})
	ownerOnly := map[string]bool{"assistant": true, "mcp_tokens": true, "approvals": true, "turnstile": true, "backups": true, "domains": true, "decoy_photos": true, "metrics": true}

	owner := svc.Rows(context.Background(), true, false)
	if len(owner) != 24 {
		t.Fatalf("the owner sees %d rows", len(owner))
	}
	for _, r := range owner {
		if r.State != Broken || r.Reason != "limited" || r.Count != 7 || r.LastOK == 0 {
			t.Errorf("owner, %s: %+v", r.ID, r)
		}
	}
	for _, r := range svc.Rows(context.Background(), false, false) {
		if ownerOnly[r.ID] {
			if r.State != NeedsOwner || r.Reason != "" || r.Count != 0 || r.LastOK != 0 {
				t.Errorf("%s must be a bare needs_owner for a helper, a viewer and their tokens: %+v", r.ID, r)
			}
			continue
		}
		if r.State != Broken || r.Reason != "limited" {
			t.Errorf("%s is visible to every admin: %+v", r.ID, r)
		}
	}
	for id := range ownerOnly {
		if !slices.ContainsFunc(specs, func(sp spec) bool { return sp.id == id && sp.ownerOnly }) {
			t.Errorf("%s should be owner-only", id)
		}
	}
	for _, sp := range specs {
		if sp.ownerOnly && !ownerOnly[sp.id] {
			t.Errorf("%s is owner-only in the registry but not in the plan", sp.id)
		}
	}
}

func TestProblemsOnlyKeepsWhatNeedsAttention(t *testing.T) {
	c := &clock{t: t0}
	svc := New(c.now)
	answers := map[string]string{"telegram_admin_bot": Broken, "telegram_people_bot": Degraded, "panel_watcher": NeedsAction, "warp": OK,
		"backups": Off, "updates": NotConfigured, "assistant": EditionUnavailable, "domains": NeedsOwner}
	for id, state := range answers {
		svc.Set(id, fixed(Status{State: state}))
	}
	var got []string
	for _, r := range svc.Rows(context.Background(), true, true) {
		got = append(got, r.ID)
	}
	want := []string{"telegram_admin_bot", "telegram_people_bot", "panel_watcher"}
	if !slices.Equal(got, want) {
		t.Errorf("problems only: %v, want %v", got, want)
	}
	// a row that is hidden from the caller is not a problem of the caller's
	for _, r := range svc.Rows(context.Background(), false, true) {
		if r.State == NeedsOwner {
			t.Errorf("needs_owner is not a problem: %+v", r)
		}
	}
}

func TestRowsOnlyForWhatIsSet(t *testing.T) {
	svc := New(nil)
	svc.Set("warp", fixed(Status{State: OK}))
	rows := svc.Rows(context.Background(), true, false)
	if len(rows) != 1 || rows[0].ID != "warp" || rows[0].Group != "cloudflare" || rows[0].Page != "/nodes" || rows[0].Checked == 0 {
		t.Errorf("rows: %+v", rows)
	}
	if !slices.Equal(rows[0].DependsOn, []string{"updates"}) {
		t.Errorf("warp depends on updates, got %v", rows[0].DependsOn)
	}
	rows[0].DependsOn[0] = "changed"
	if specs[slices.IndexFunc(specs, func(sp spec) bool { return sp.id == "warp" })].dependsOn[0] != "updates" {
		t.Error("a caller must not be able to change the registry through a row")
	}
}

func TestEditionUnavailableRow(t *testing.T) {
	svc := New(nil)
	svc.Set("backups", Unavailable)
	svc.Set("subscription_host", Unavailable)
	for _, owner := range []bool{true, false} {
		for _, r := range svc.Rows(context.Background(), owner, false) {
			want := EditionUnavailable
			if r.ID == "backups" && !owner {
				want = NeedsOwner // the role check comes first: nothing about a feature leaks to a role that may not see it
			}
			if r.State != want || r.Reason != "" || r.Count != 0 {
				t.Errorf("owner=%v %s: %+v, want %s", owner, r.ID, r, want)
			}
		}
	}
	if rows := svc.Rows(context.Background(), true, true); len(rows) != 0 {
		t.Errorf("an unavailable feature is not a problem: %+v", rows)
	}
}

// Only a code of the dictionary gets out: nothing a module or the outside world wrote into a message can.
func TestReasonIsOnlyFromTheDictionary(t *testing.T) {
	for in, want := range map[string]string{
		"limited": "limited", "no_answer": "no_answer", "a1_b2": "a1_b2", "": "",
		"https://t.me/bot123456:SECRETTOKEN": "", "123456:ABC-def": "", "Token": "", "with space": "", "198.51.100.7": "", "a.b": "",
		"имя": "", strings.Repeat("a", 41): "", strings.Repeat("a", 40): strings.Repeat("a", 40),
	} {
		if got := cleanReason(in); got != want {
			t.Errorf("cleanReason(%q) = %q, want %q", in, got, want)
		}
	}
	svc := New(nil)
	svc.Set("telegram_admin_bot", fixed(Status{State: Broken, Reason: "bot123456:SECRETTOKEN unreachable at 198.51.100.7"}))
	r := svc.Rows(context.Background(), true, false)
	if len(r) != 1 || r[0].Reason != "" || r[0].State != Broken {
		t.Errorf("a reason outside the dictionary must be dropped, not passed on: %+v", r)
	}
}

// ---- the alerts ----

func cond(bad bool, after time.Duration) func(context.Context) Cond {
	return func(context.Context) Cond {
		return Cond{Bad: bad, After: after, Params: map[string]string{"reason": "unreachable"}}
	}
}

func TestAlertOpensAfterTheDebounceAndCloses(t *testing.T) {
	c := &clock{t: t0}
	svc := New(c.now)
	bad := true
	svc.Alert("admin_bot_down", "admin_bot", 2, func(context.Context) Cond {
		return Cond{Bad: bad, After: 15 * time.Minute, Params: map[string]string{"reason": "unreachable"}}
	})
	ctx := context.Background()
	if got := svc.Conditions(ctx); len(got) != 0 {
		t.Fatalf("an alert opened at once: %+v", got)
	}
	c.add(14 * time.Minute)
	if got := svc.Conditions(ctx); len(got) != 0 {
		t.Fatalf("an alert opened after 14 of 15 minutes: %+v", got)
	}
	c.add(time.Minute)
	got := svc.Conditions(ctx)
	if len(got) != 1 {
		t.Fatalf("no alert after 15 minutes: %+v", got)
	}
	a := got[0]
	if a.Kind != "admin_bot_down" || a.Subject != "admin_bot" || a.NodeID != "" || a.Severity != 2 || a.Why != "health.alert.admin_bot_down.why" || a.Params["reason"] != "unreachable" {
		t.Errorf("the alert: %+v", a)
	}
	c.add(24 * time.Hour)
	if len(svc.Conditions(ctx)) != 1 {
		t.Error("the alert must stay open while the bot is down")
	}
	bad = false
	if got := svc.Conditions(ctx); len(got) != 0 {
		t.Errorf("the alert must close the first time the bot works: %+v", got)
	}
	// it fails again: the count starts from zero, a blip does not reopen the alert at once
	bad = true
	c.add(time.Minute)
	if got := svc.Conditions(ctx); len(got) != 0 {
		t.Errorf("a new failure must wait the debounce again: %+v", got)
	}
	c.add(15 * time.Minute)
	if got := svc.Conditions(ctx); len(got) != 1 {
		t.Errorf("a new failure must open the alert after the debounce: %+v", got)
	}
}

func TestAlertCountsFromTheModulesOwnSinceAndRestartResetsIt(t *testing.T) {
	c := &clock{t: t0}
	since := t0.Add(-20 * time.Minute) // the bot has been down for 20 minutes already when this process looks
	mk := func() *Service {
		svc := New(c.now)
		svc.Alert("admin_bot_down", "admin_bot", 2, func(context.Context) Cond {
			return Cond{Bad: true, After: 15 * time.Minute, Since: since, Params: map[string]string{"reason": "revoked"}}
		})
		return svc
	}
	if got := mk().Conditions(context.Background()); len(got) != 1 {
		t.Errorf("a module that knows its since opens the alert at once when it is old enough: %+v", got)
	}
	// a module without a since: a process that has just started knows nothing, the count restarts
	svc := New(c.now)
	svc.Alert("people_bot_down", "people_bot", 2, cond(true, 15*time.Minute))
	c.add(time.Hour)
	_ = svc.Conditions(context.Background())
	c.add(10 * time.Minute)
	if got := svc.Conditions(context.Background()); len(got) != 0 {
		t.Fatalf("the process has seen the failure for 10 minutes only: %+v", got)
	}
	restarted := New(c.now) // restart: the memory is gone
	restarted.Alert("people_bot_down", "people_bot", 2, cond(true, 15*time.Minute))
	c.add(10 * time.Minute)
	if got := restarted.Conditions(context.Background()); len(got) != 0 {
		t.Errorf("after a restart the count starts again: %+v", got)
	}
	c.add(15 * time.Minute)
	if got := restarted.Conditions(context.Background()); len(got) != 1 {
		t.Errorf("and the alert opens 15 minutes after the restart: %+v", got)
	}
}

func TestAlertsAreIndependentAndKeyedBySubject(t *testing.T) {
	c := &clock{t: t0}
	svc := New(c.now)
	svc.Alert("reach_source_down", "cheburcheck", 1, cond(true, 2*time.Hour))
	svc.Alert("reach_source_down", "bsbord", 1, cond(false, 2*time.Hour))
	svc.Alert("backup_failed", "backup", 2, cond(true, 0))
	got := svc.Conditions(context.Background())
	if len(got) != 1 || got[0].Kind != "backup_failed" {
		t.Fatalf("only the backup alert is due now: %+v", got)
	}
	c.add(2 * time.Hour)
	got = svc.Conditions(context.Background())
	var kinds []string
	for _, a := range got {
		kinds = append(kinds, a.Kind+"/"+a.Subject)
	}
	slices.Sort(kinds)
	if !slices.Equal(kinds, []string{"backup_failed/backup", "reach_source_down/cheburcheck"}) {
		t.Errorf("after two hours: %v", kinds)
	}
}

// The five kinds, end to end through the service: backup_failed opens at once and closes with the first success.
func TestBackupAlertOpensAndCloses(t *testing.T) {
	c := &clock{t: t0}
	svc := New(c.now)
	code, enabled := "upload_failed", true
	svc.Alert("backup_failed", "backup", 2, func(context.Context) Cond {
		return BackupCond(Backups(true, enabled, code, t0.Add(-24*time.Hour)), code)
	})
	got := svc.Conditions(context.Background())
	if len(got) != 1 || got[0].Params["error_code"] != "upload_failed" {
		t.Fatalf("a failed backup must open the alert at once: %+v", got)
	}
	code = "" // the next run succeeded
	if got := svc.Conditions(context.Background()); len(got) != 0 {
		t.Errorf("the first success must close it: %+v", got)
	}
	code, enabled = "upload_failed", false
	if got := svc.Conditions(context.Background()); len(got) != 0 {
		t.Errorf("backups switched off: no alert: %+v", got)
	}
}

func TestEveryAlertKindIsOneHealthKnows(t *testing.T) {
	for _, kind := range []string{"backup_failed", "admin_bot_down", "people_bot_down", "sub_host_down", "reach_source_down"} {
		svc := New(nil)
		svc.Alert(kind, "x", 2, cond(true, 0))
		got := svc.Conditions(context.Background())
		if len(got) != 1 || got[0].Why != "health.alert."+kind+".why" {
			t.Errorf("%s: %+v", kind, got)
		}
	}
}

// ---- the watcher ----

func TestWatcherIsKeptInMemory(t *testing.T) {
	c := &clock{t: t0}
	svc := New(c.now)
	if !svc.LastWatcher().IsZero() {
		t.Error("nothing was seen yet")
	}
	svc.NoteWatcher()
	if !svc.LastWatcher().Equal(t0) {
		t.Errorf("last watcher = %v, want %v", svc.LastWatcher(), t0)
	}
	c.add(WatcherSeen - time.Second)
	if st := Watcher(svc.LastWatcher(), c.now()); st.State != OK {
		t.Errorf("seen within five minutes: %+v", st)
	}
	c.add(2 * time.Second)
	if st := Watcher(svc.LastWatcher(), c.now()); st.State != NotConfigured || st.Reason != "not_seen" {
		t.Errorf("not seen for five minutes: %+v", st)
	}
	if got := svc.Eval(context.Background(), "panel_watcher"); got.State != "" {
		t.Errorf("a row that is not set evaluates to nothing: %+v", got)
	}
}

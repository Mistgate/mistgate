package integrations

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)

// Every row function on made-up states of its module: the state, the reason and what it counts.
func TestRowFunctions(t *testing.T) {
	recent, old := t0.Add(-time.Minute), t0.Add(-3*time.Hour)
	for _, tc := range []struct {
		name   string
		got    Status
		state  string
		reason string
		count  int
	}{
		{"switch on", Switch(true), OK, "", 0},
		{"switch off", Switch(false), Off, "", 0},

		{"admin bot: no bot", AdminBot(false, "", 0, 0), NotConfigured, "", 0},
		{"admin bot: no chat", AdminBot(true, "", 0, 0), NeedsAction, "no_chat", 0},
		{"admin bot: alerts off everywhere", AdminBot(true, "", 2, 0), Off, "alerts_off", 0},
		{"admin bot: fine", AdminBot(true, "", 2, 1), OK, "", 1},
		{"admin bot: token revoked", AdminBot(true, "unauthorized", 2, 1), Broken, "revoked", 0},
		{"admin bot: another poller", AdminBot(true, "conflict", 2, 1), Broken, "conflict", 0},
		{"admin bot: Telegram does not answer", AdminBot(true, "unreachable", 2, 1), Broken, "unreachable", 0},
		{"admin bot: unknown code", AdminBot(true, "blocked", 2, 1), Broken, "unreachable", 0},
		{"admin bot: broken beats no chat", AdminBot(true, "conflict", 0, 0), Broken, "conflict", 0},

		{"people bot: none", PeopleBot(false, "", time.Time{}), NotConfigured, "", 0},
		{"people bot: ok", PeopleBot(true, "ok", recent), OK, "", 0},
		{"people bot: same as the owner's", PeopleBot(true, "same_as_owner", recent), NeedsAction, "same_as_owner", 0},
		{"people bot: revoked", PeopleBot(true, "unauthorized", recent), Broken, "revoked", 0},
		{"people bot: conflict", PeopleBot(true, "conflict", recent), Broken, "conflict", 0},
		{"people bot: unreachable", PeopleBot(true, "unreachable", recent), Broken, "unreachable", 0},
		{"people bot: a state nobody knows", PeopleBot(true, "weird", recent), Degraded, "unknown_state", 0},

		{"watcher: never seen", Watcher(time.Time{}, t0), NotConfigured, "not_seen", 0},
		{"watcher: seen a minute ago", Watcher(recent, t0), OK, "", 0},
		{"watcher: seen long ago is never broken", Watcher(old, t0), NotConfigured, "not_seen", 0},

		{"backups: no storage", Backups(false, false, "", time.Time{}), NotConfigured, "", 0},
		{"backups: off", Backups(true, false, "", old), Off, "", 0},
		{"backups: fine", Backups(true, true, "", recent), OK, "", 0},
		{"backups: failed", Backups(true, true, "upload_failed", old), Broken, "last_backup_failed", 0},
		{"backups: failed while off is just off", Backups(true, false, "upload_failed", old), Off, "", 0},
		{"backups: a success that could not prune", Backups(true, true, "retention_failed", recent), Degraded, "retention_failed", 0},

		{"assistant: nothing", Assistant(false, 0), NotConfigured, "", 0},
		{"assistant: off with a key", Assistant(false, 1), Off, "", 0},
		{"assistant: on without a key", Assistant(true, 0), NeedsAction, "no_key", 0},
		{"assistant: on", Assistant(true, 2), OK, "", 2},
		{"mcp tokens: none", MCPTokens(0), NotConfigured, "", 0},
		{"mcp tokens: three", MCPTokens(3), OK, "", 3},
		{"approvals: none waiting", Approvals(0), OK, "", 0},
		{"approvals: two waiting", Approvals(2), NeedsAction, "waiting", 2},
		{"tasks: none", Tasks(0, 0), NotConfigured, "", 0},
		{"tasks: fine", Tasks(4, 0), OK, "", 0},
		{"tasks: one failing", Tasks(4, 1), Degraded, "failing", 1},

		{"turnstile: nothing", Turnstile(false, false), NotConfigured, "", 0},
		{"turnstile: keys but off", Turnstile(false, true), Off, "", 0},
		{"turnstile: on without the secret", Turnstile(true, false), NeedsAction, "no_secret", 0},
		{"turnstile: on", Turnstile(true, true), OK, "", 0},

		{"warp: no account", WARP(0, 0, 0, 0), NotConfigured, "", 0},
		{"warp: all off", WARP(2, 0, 0, 0), Off, "", 0},
		{"warp: one needs the owner", WARP(3, 3, 1, 1), NeedsAction, "attention", 1},
		{"warp: two down", WARP(3, 3, 0, 2), Degraded, "node_down", 2},
		{"warp: up", WARP(3, 2, 0, 0), OK, "", 2},

		{"domains: known", Domains(true), OK, "", 0},
		{"domains: no admin address", Domains(false), NeedsAction, "no_admin_url", 0},

		{"sub host: none", SubHost(SubHostState{State: "off"}), NotConfigured, "", 0},
		{"sub host: zero value", SubHost(SubHostState{}), NotConfigured, "", 0},
		{"sub host: not ready", SubHost(SubHostState{State: "on"}), NeedsAction, "not_ready", 0},
		{"sub host: ready", SubHost(SubHostState{State: "on", Ready: true}), OK, "", 0},
		{"sub host: bridge down", SubHost(SubHostState{State: "on", Ready: true, BridgeDownSince: old}), Broken, "bridge_down", 0},
		{"sub host: no certificate", SubHost(SubHostState{State: "on", Ready: true, CertMissing: true}), Broken, "cert", 0},
		{"sub host: CAA lost", SubHost(SubHostState{State: "on", Ready: true, CAALost: true}), Degraded, "caa_lost", 0},
		{"sub host: bridge before certificate before CAA", SubHost(SubHostState{State: "on", Ready: true, BridgeDownSince: old, CertMissing: true, CAALost: true}), Broken, "bridge_down", 0},
		{"sub host: moving but not ready", SubHost(SubHostState{State: "moving", BridgeDownSince: old}), NeedsAction, "not_ready", 0},

		{"updates: fine", Updates("", recent), OK, "", 0},
		{"updates: this host cannot update", Updates("unsupported", time.Time{}), Off, "unsupported", 0},
		{"updates: the check failed", Updates("github_unreachable", old), Degraded, "check_failed", 0},

		{"cheburcheck: off", Cheburcheck(CheburState{}), Off, "", 0},
		{"cheburcheck: other country", Cheburcheck(CheburState{On: true, Unavailable: true}), Off, "unsupported", 0},
		{"cheburcheck: fine", Cheburcheck(CheburState{On: true, LastRun: recent}), OK, "", 0},
		{"cheburcheck: limited", Cheburcheck(CheburState{On: true, Status: "rate_limited"}), Broken, "limited", 0},
		{"cheburcheck: no answer", Cheburcheck(CheburState{On: true, Status: "unreachable"}), Broken, "no_answer", 0},
		{"cheburcheck: unknown token", Cheburcheck(CheburState{On: true, TokenUnknown: true}), NeedsAction, "needs_key", 0},
		{"cheburcheck: token unknown with the public source off", Cheburcheck(CheburState{TokenUnknown: true, Status: "token_unknown"}), NeedsAction, "needs_key", 0},
		{"cheburcheck: IP probes off", Cheburcheck(CheburState{On: true, Status: "ip_probes_off"}), Degraded, "skipped", 0},

		{"bsbord: off", Bsbord(BsbordState{}), Off, "", 0},
		{"bsbord: on without a key", Bsbord(BsbordState{On: true}), NeedsAction, "needs_key", 0},
		{"bsbord: fine", Bsbord(BsbordState{On: true, HasKey: true, Last: "ok", LastRun: recent}), OK, "", 0},
		{"bsbord: never ran", Bsbord(BsbordState{On: true, HasKey: true}), OK, "", 0},
		{"bsbord: key refused", Bsbord(BsbordState{On: true, HasKey: true, Last: "unauthorized"}), Broken, "needs_key", 0},
		{"bsbord: limited", Bsbord(BsbordState{On: true, HasKey: true, Last: "rate_limited"}), Broken, "limited", 0},
		{"bsbord: no answer", Bsbord(BsbordState{On: true, HasKey: true, Last: "unavailable"}), Broken, "no_answer", 0},
		{"bsbord: no balance", Bsbord(BsbordState{On: true, HasKey: true, Last: "no_balance"}), NeedsAction, "no_balance", 0},
		{"bsbord: tier too low", Bsbord(BsbordState{On: true, HasKey: true, Last: "tier_too_low"}), NeedsAction, "tier_too_low", 0},
		{"bsbord: nothing to do", Bsbord(BsbordState{On: true, HasKey: true, Last: "no_targets"}), Degraded, "skipped", 0},

		{"tspu: off", TspuProbe(TspuState{}), Off, "", 0},
		{"tspu: before the first run", TspuProbe(TspuState{On: true}), OK, "", 0},
		{"tspu: fine", TspuProbe(TspuState{On: true, Status: "ok", At: recent}), OK, "", 0},
		{"tspu: busy is not a problem", TspuProbe(TspuState{On: true, Status: "busy", At: recent}), OK, "", 0},
		{"tspu: failed", TspuProbe(TspuState{On: true, Status: "failed", At: recent}), Broken, "no_answer", 0},
		{"tspu: control address blocked", TspuProbe(TspuState{On: true, Status: "control_failed"}), Degraded, "control_failed", 0},
		{"tspu: no DPI hop", TspuProbe(TspuState{On: true, Status: "no_dpi_hop"}), Degraded, "skipped", 0},

		{"own probes: off", OwnProbes(OwnProbeState{}), Off, "", 0},
		{"own probes: none made", OwnProbes(OwnProbeState{On: true}), NeedsAction, "no_probes", 0},
		{"own probes: silent", OwnProbes(OwnProbeState{On: true, Probes: 2, Newest: old}), Degraded, "no_answer", 0},
		{"own probes: one fresh", OwnProbes(OwnProbeState{On: true, Probes: 2, Fresh: 1, Newest: recent}), OK, "", 1},

		{"edge edition on the edge", EdgeEdition(true, 14), OK, "edge", 14},
		{"edge edition on the VPS", EdgeEdition(false, 14), Off, "", 0},
	} {
		if tc.got.State != tc.state || tc.got.Reason != tc.reason || tc.got.Count != tc.count {
			t.Errorf("%s: got %q/%q/%d, want %q/%q/%d", tc.name, tc.got.State, tc.got.Reason, tc.got.Count, tc.state, tc.reason, tc.count)
		}
		if cleanReason(tc.got.Reason) != tc.got.Reason {
			t.Errorf("%s: the reason %q is not in the dictionary", tc.name, tc.got.Reason)
		}
	}
}

func TestLastOKIsCarried(t *testing.T) {
	recent := t0.Add(-time.Minute)
	for name, got := range map[string]time.Time{
		"backups":     Backups(true, true, "", recent).LastOK,
		"backups bad": Backups(true, true, "upload_failed", recent).LastOK,
		"people bot":  PeopleBot(true, "ok", recent).LastOK,
		"cheburcheck": Cheburcheck(CheburState{On: true, LastRun: recent}).LastOK,
		"watcher":     Watcher(recent, t0).LastOK,
	} {
		if !got.Equal(recent) {
			t.Errorf("%s: last ok = %v, want %v", name, got, recent)
		}
	}
}

// The alert rules: when each of the five kinds is due and with which params.
func TestAlertConditions(t *testing.T) {
	old := t0.Add(-time.Hour)
	if c := BackupCond(Backups(true, true, "upload_failed", old), "upload_failed"); !c.Bad || c.After != 0 || c.Params["error_code"] != "upload_failed" {
		t.Errorf("a failed backup is due at once with its code: %+v", c)
	}
	if c := BackupCond(Backups(true, true, "retention_failed", old), "retention_failed"); c.Bad {
		t.Errorf("a pruning warning is not a failed backup: %+v", c)
	}
	if c := BackupCond(Backups(true, false, "upload_failed", old), "upload_failed"); c.Bad {
		t.Errorf("a failure of backups that are off is no alert: %+v", c)
	}
	if c := BackupCond(Backups(true, true, "", old), ""); c.Bad {
		t.Errorf("a good backup closes the alert: %+v", c)
	}
	if c := BackupCond(Status{State: Broken, Reason: "last_backup_failed"}, "https://secret.example/bucket"); c.Params["error_code"] != "" {
		t.Errorf("an error code outside the dictionary must not reach the alert: %+v", c)
	}

	if c := BotCond(AdminBot(true, "unauthorized", 1, 1), old); !c.Bad || c.After != 15*time.Minute || c.Params["reason"] != "revoked" || !c.Since.Equal(old) {
		t.Errorf("admin bot: %+v", c)
	}
	if c := BotCond(AdminBot(true, "", 1, 1), time.Time{}); c.Bad {
		t.Errorf("a working bot is no alert: %+v", c)
	}
	if c := BotCond(AdminBot(false, "", 0, 0), time.Time{}); c.Bad {
		t.Errorf("no bot is no alert: %+v", c)
	}
	if c := BotCond(PeopleBot(true, "same_as_owner", old), time.Time{}); c.Bad {
		t.Errorf("a bot the owner has to change is a row, not an alert: %+v", c)
	}

	if c := SubHostCond(SubHostState{State: "on", Ready: true, BridgeDownSince: old}); !c.Bad || c.After != 10*time.Minute || c.Params["reason"] != "bridge_down" || !c.Since.Equal(old) {
		t.Errorf("bridge: %+v", c)
	}
	if c := SubHostCond(SubHostState{State: "on", Ready: true, CAALost: true}); !c.Bad || c.After != 0 || c.Params["reason"] != "caa_lost" {
		t.Errorf("CAA: %+v", c)
	}
	if c := SubHostCond(SubHostState{State: "on", Ready: true, CertMissing: true}); !c.Bad || c.After != 10*time.Minute || c.Params["reason"] != "cert" {
		t.Errorf("certificate: %+v", c)
	}
	if c := SubHostCond(SubHostState{State: "on", Ready: true}); c.Bad {
		t.Errorf("a healthy host is no alert: %+v", c)
	}
	if c := SubHostCond(SubHostState{State: "off"}); c.Bad {
		t.Errorf("no host is no alert: %+v", c)
	}

	for _, tc := range []struct {
		st     Status
		reason string
	}{
		{Cheburcheck(CheburState{On: true, Status: "rate_limited"}), "limited"},
		{Cheburcheck(CheburState{On: true, Status: "unreachable"}), "no_answer"},
		{Cheburcheck(CheburState{On: true, TokenUnknown: true}), "needs_key"},
		{Bsbord(BsbordState{On: true, HasKey: true, Last: "unauthorized"}), "needs_key"},
		{TspuProbe(TspuState{On: true, Status: "failed"}), "no_answer"},
		{OwnProbes(OwnProbeState{On: true, Probes: 1, Newest: old}), "no_answer"},
	} {
		c := ReachCond("src", tc.st)
		if !c.Bad || c.After != 2*time.Hour || c.Params["source"] != "src" || c.Params["reason"] != tc.reason {
			t.Errorf("%+v: %+v", tc.st, c)
		}
	}
	for _, st := range []Status{
		Cheburcheck(CheburState{}),                                          // off
		Cheburcheck(CheburState{On: true, Status: "ip_probes_off"}),         // degraded, but nothing is down
		Bsbord(BsbordState{On: true, HasKey: true, Last: "no_balance"}),     // the owner has to act, no alert reason
		TspuProbe(TspuState{On: true, Status: "no_dpi_hop"}),                // a method that does not apply
		OwnProbes(OwnProbeState{On: true, Probes: 1, Fresh: 1, Newest: t0}), // fine
		{State: EditionUnavailable},
	} {
		if c := ReachCond("src", st); c.Bad {
			t.Errorf("%+v must not raise reach_source_down: %+v", st, c)
		}
	}
}

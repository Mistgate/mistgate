package integrations

import "time"

// The functions of this file turn what a module already knows into the Status of its row. They take plain values, so they run on
// both editions and on made-up states in the tests; the wiring in internal/panel/app reads the modules and calls them. A reason is
// a code of the dictionary: the codes below and the reasons of the alerts (revoked, unreachable, conflict, bridge_down, caa_lost,
// cert, parser_broken, no_answer, limited, needs_key).

// ReadFailed is the reason of a row whose module could not be read.
const readFailed = "read_failed"

// WatcherSeen is how long a request of the watcher counts as "the watcher is there".
const WatcherSeen = 5 * time.Minute

// Switch is the row of a feature that is only on or off.
func Switch(on bool) Status {
	if on {
		return Status{State: OK}
	}
	return Status{State: Off}
}

// AdminBot is the Telegram bot of the admins. code is what the bot's poll says ("" when it works; unauthorized, unreachable or
// conflict), links the chats bound to it and linksOn those that take alerts.
func AdminBot(configured bool, code string, links, linksOn int) Status {
	switch {
	case !configured:
		return Status{State: NotConfigured}
	case code != "":
		return Status{State: Broken, Reason: botReason(code)}
	case links == 0:
		return Status{State: NeedsAction, Reason: "no_chat"}
	case linksOn == 0:
		return Status{State: Off, Reason: "alerts_off"}
	}
	return Status{State: OK, Count: linksOn}
}

// botReason is the reason of a bot that does not work: the token was revoked, Telegram does not answer, or another process polls
// the same bot.
func botReason(code string) string {
	switch code {
	case "unauthorized", "revoked":
		return "revoked"
	case "conflict":
		return "conflict"
	}
	return "unreachable"
}

// PeopleBot is the Telegram bot of the users; state is one of ok, unauthorized, unreachable, conflict and same_as_owner.
func PeopleBot(configured bool, state string, lastOK time.Time) Status {
	switch {
	case !configured:
		return Status{State: NotConfigured}
	case state == "ok":
		return Status{State: OK, LastOK: lastOK}
	case state == "same_as_owner":
		return Status{State: NeedsAction, Reason: "same_as_owner", LastOK: lastOK}
	case state == "unauthorized" || state == "unreachable" || state == "conflict":
		return Status{State: Broken, Reason: botReason(state), LastOK: lastOK}
	}
	return Status{State: Degraded, Reason: "unknown_state", LastOK: lastOK}
}

// Watcher is the row of the external watcher: it was there when its request came in the last WatcherSeen. The panel cannot tell
// "there is no watcher" from "the watcher is down", so it is never broken.
func Watcher(lastSeen, now time.Time) Status {
	if !lastSeen.IsZero() && now.Sub(lastSeen) <= WatcherSeen {
		return Status{State: OK, LastOK: lastSeen}
	}
	return Status{State: NotConfigured, Reason: "not_seen", LastOK: lastSeen}
}

// Backups is the row of the backups to R2. errCode is the code of the last run's error ("" after a success); a success that could
// not prune old copies stores retention_failed, which is a warning and not a failed backup.
func Backups(configured, enabled bool, errCode string, lastSuccess time.Time) Status {
	switch {
	case !configured:
		return Status{State: NotConfigured}
	case !enabled:
		return Status{State: Off, LastOK: lastSuccess}
	case BackupFailed(errCode):
		return Status{State: Broken, Reason: "last_backup_failed", LastOK: lastSuccess}
	case errCode != "":
		return Status{State: Degraded, Reason: "retention_failed", LastOK: lastSuccess}
	}
	return Status{State: OK, LastOK: lastSuccess}
}

// BackupFailed says whether the code of the last run is a failed backup.
func BackupFailed(errCode string) bool { return errCode != "" && errCode != "retention_failed" }

// Assistant is the AI assistant: on, and how many providers have a key. There is no live check of a key.
func Assistant(enabled bool, keys int) Status {
	switch {
	case !enabled && keys == 0:
		return Status{State: NotConfigured}
	case !enabled:
		return Status{State: Off}
	case keys == 0:
		return Status{State: NeedsAction, Reason: "no_key"}
	}
	return Status{State: OK, Count: keys}
}

// MCPTokens counts the tokens that work now.
func MCPTokens(active int) Status {
	if active == 0 {
		return Status{State: NotConfigured}
	}
	return Status{State: OK, Count: active}
}

// Approvals counts the plans that wait for the owner.
func Approvals(waiting int) Status {
	if waiting > 0 {
		return Status{State: NeedsAction, Reason: "waiting", Count: waiting}
	}
	return Status{State: OK}
}

// Tasks is the scheduled tasks: how many there are and how many fail again and again.
func Tasks(total, failing int) Status {
	switch {
	case total == 0:
		return Status{State: NotConfigured}
	case failing > 0:
		return Status{State: Degraded, Reason: "failing", Count: failing}
	}
	return Status{State: OK}
}

// Turnstile is the captcha of the login: on, and whether the site key and the secret are stored.
func Turnstile(on, keysSet bool) Status {
	switch {
	case on && keysSet:
		return Status{State: OK}
	case on:
		return Status{State: NeedsAction, Reason: "no_secret"}
	case keysSet:
		return Status{State: Off}
	}
	return Status{State: NotConfigured}
}

// WARP is the row of the WARP accounts: how many there are, how many are on, how many of those need the owner and how many are
// down now.
func WARP(accounts, enabled, attention, down int) Status {
	switch {
	case accounts == 0:
		return Status{State: NotConfigured}
	case enabled == 0:
		return Status{State: Off}
	case attention > 0:
		return Status{State: NeedsAction, Reason: "attention", Count: attention}
	case down > 0:
		return Status{State: Degraded, Reason: "node_down", Count: down}
	}
	return Status{State: OK, Count: enabled}
}

// Domains is the admin address.
func Domains(adminURLKnown bool) Status {
	if adminURLKnown {
		return Status{State: OK}
	}
	return Status{State: NeedsAction, Reason: "no_admin_url"}
}

// SubHostState is what the readiness pass of the subscription host saw (subhost.Health).
type SubHostState struct {
	State           string // "off", "on", "moving" or "leaving"
	Ready           bool
	BridgeDownSince time.Time
	CAALost         bool
	CertMissing     bool
}

// SubHost is the subscription host. The bridge is the panel's link to the host's node; CAA and the certificate are what the host's
// TLS stands on.
func SubHost(h SubHostState) Status {
	switch {
	case h.State == "" || h.State == "off":
		return Status{State: NotConfigured}
	case !h.Ready:
		return Status{State: NeedsAction, Reason: "not_ready"}
	case !h.BridgeDownSince.IsZero():
		return Status{State: Broken, Reason: "bridge_down"}
	case h.CertMissing:
		return Status{State: Broken, Reason: "cert"}
	case h.CAALost:
		return Status{State: Degraded, Reason: "caa_lost"}
	}
	return Status{State: OK}
}

// Updates is the check for a new panel release: the code of its last error ("" when it worked).
func Updates(errKey string, checked time.Time) Status {
	switch errKey {
	case "":
		return Status{State: OK, LastOK: checked}
	case "unsupported":
		return Status{State: Off, Reason: "unsupported"}
	}
	return Status{State: Degraded, Reason: "check_failed"}
}

// CheburState is what the cheburcheck source says of itself.
type CheburState struct {
	On, TokenUnknown bool
	Unavailable      bool   // the panel's country is not the one the source covers
	Status           string // rate_limited, unreachable, token_unknown or ip_probes_off; "" when the last run was fine
	LastRun          time.Time
}

// Cheburcheck is the source of cheburcheck.
func Cheburcheck(s CheburState) Status {
	switch {
	case s.Unavailable:
		return Status{State: Off, Reason: "unsupported"}
	case s.TokenUnknown || s.Status == "token_unknown":
		return Status{State: NeedsAction, Reason: "needs_key", LastOK: s.LastRun}
	case !s.On:
		return Status{State: Off}
	}
	switch s.Status {
	case "rate_limited":
		return Status{State: Broken, Reason: "limited", LastOK: s.LastRun}
	case "unreachable":
		return Status{State: Broken, Reason: "no_answer", LastOK: s.LastRun}
	case "ip_probes_off":
		return Status{State: Degraded, Reason: "skipped", LastOK: s.LastRun}
	}
	return Status{State: OK, LastOK: s.LastRun}
}

// BsbordState is what the bsbord source says of itself: its last status is one of the codes of bsbord (ok, rate_limited,
// unauthorized, unavailable, no_balance, tier_too_low, cap_reached ...).
type BsbordState struct {
	On, HasKey bool
	Last       string
	LastRun    time.Time
}

// Bsbord is the source of bsbord.
func Bsbord(s BsbordState) Status {
	switch {
	case !s.On:
		return Status{State: Off}
	case !s.HasKey:
		return Status{State: NeedsAction, Reason: "needs_key"}
	}
	switch s.Last {
	case "unauthorized":
		return Status{State: Broken, Reason: "needs_key", LastOK: s.LastRun}
	case "rate_limited":
		return Status{State: Broken, Reason: "limited", LastOK: s.LastRun}
	case "unavailable":
		return Status{State: Broken, Reason: "no_answer", LastOK: s.LastRun}
	case "lost":
		return Status{State: Degraded, Reason: "no_answer", LastOK: s.LastRun}
	case "no_balance", "tier_too_low", "cap_reached":
		return Status{State: NeedsAction, Reason: s.Last, LastOK: s.LastRun}
	case "no_dpi_on", "no_targets", "no_units", "rejected", "cancelled":
		return Status{State: Degraded, Reason: "skipped", LastOK: s.LastRun}
	}
	return Status{State: OK, LastOK: s.LastRun}
}

// TspuState is the last run of the TSPU probe.
type TspuState struct {
	On     bool
	Status string // ok, control_failed, no_dpi_hop, busy or failed; "" before the first run
	At     time.Time
}

// TspuProbe is the TSPU probe.
func TspuProbe(s TspuState) Status {
	switch {
	case !s.On:
		return Status{State: Off}
	}
	switch s.Status {
	case "failed":
		return Status{State: Broken, Reason: "no_answer", LastOK: s.At}
	case "control_failed":
		return Status{State: Degraded, Reason: "control_failed", LastOK: s.At}
	case "no_dpi_hop":
		return Status{State: Degraded, Reason: "skipped", LastOK: s.At}
	}
	return Status{State: OK, LastOK: s.At}
}

// OwnProbeState is the owner's own probes: how many there are, how many reported within the age a point may have, and when the
// newest report came.
type OwnProbeState struct {
	On            bool
	Probes, Fresh int
	Newest        time.Time
}

// OwnProbes is the source of the owner's probes.
func OwnProbes(s OwnProbeState) Status {
	switch {
	case !s.On:
		return Status{State: Off}
	case s.Probes == 0:
		return Status{State: NeedsAction, Reason: "no_probes"}
	case s.Fresh == 0:
		return Status{State: Degraded, Reason: "no_answer", LastOK: s.Newest}
	}
	return Status{State: OK, Count: s.Fresh, LastOK: s.Newest}
}

// EdgeEdition is the row that says which edition the panel is: on the Cloudflare edition it counts the features the edition lacks.
func EdgeEdition(edge bool, unavailable int) Status {
	if edge {
		return Status{State: OK, Reason: "edge", Count: unavailable}
	}
	return Status{State: Off}
}

// The five alerts. Each takes the Status of its row and says whether the alert is due, with the debounce of the plan.

const (
	botAfter    = 15 * time.Minute
	subAfter    = 10 * time.Minute
	reachAfter  = 2 * time.Hour
	immediately = time.Duration(0)
)

// BackupCond is backup_failed: at once, from the stored result of the last run.
func BackupCond(st Status, errCode string) Cond {
	if st.Reason == readFailed {
		return Cond{Unknown: true}
	}
	if st.State != Broken || st.Reason != "last_backup_failed" {
		return Cond{}
	}
	return Cond{Bad: true, After: immediately, Params: map[string]string{"error_code": cleanReason(errCode)}}
}

// BotCond is admin_bot_down and people_bot_down: the bot stays broken for 15 minutes.
func BotCond(st Status, since time.Time) Cond {
	if st.Reason == readFailed {
		return Cond{Unknown: true}
	}
	if st.State != Broken {
		return Cond{}
	}
	return Cond{Bad: true, After: botAfter, Since: since, Params: map[string]string{"reason": st.Reason}}
}

// SubHostCond is sub_host_down: the bridge is down for 10 minutes, or the CAA record is lost (at once), or the certificate is
// missing for 10 minutes.
func SubHostCond(h SubHostState) Cond {
	st := SubHost(h)
	switch st.Reason {
	case "bridge_down":
		return Cond{Bad: true, After: subAfter, Since: h.BridgeDownSince, Params: map[string]string{"reason": "bridge_down"}}
	case "cert":
		return Cond{Bad: true, After: subAfter, Params: map[string]string{"reason": "cert"}}
	case "caa_lost":
		return Cond{Bad: true, After: immediately, Params: map[string]string{"reason": "caa_lost"}}
	}
	return Cond{}
}

// ReachCond is reach_source_down: a source that is on stays in a bad state for 2 hours. Only the reasons the alert knows count.
func ReachCond(source string, st Status) Cond {
	if st.Reason == readFailed {
		return Cond{Unknown: true}
	}
	switch st.State {
	case Broken, Degraded, NeedsAction:
	default:
		return Cond{}
	}
	switch st.Reason {
	case "parser_broken", "no_answer", "limited", "needs_key":
		return Cond{Bad: true, After: reachAfter, Params: map[string]string{"source": source, "reason": st.Reason}}
	}
	return Cond{}
}

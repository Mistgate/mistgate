// Package integrations answers one question: which of the panel's outside links work (notes/integrations-inventory.md, 5.4).
// Each row is a function the wiring in internal/panel/app gives it; the function reads what its own module already knows and
// checks nothing on the spot. The package builds on both editions: on the Cloudflare edition the rows of the features the
// edition lacks say so. Alerts (Conditions) are raised on the VPS only, where the state in memory lasts.
//
// Nothing here carries a secret: a row is a state, a short code from the dictionary below and a few numbers.
package integrations

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mistgate/mistgate/internal/panel/health"
)

// The states of a row (IntegrationRow.state).
const (
	NotConfigured      = "not_configured"
	Off                = "off"
	NeedsAction        = "needs_action"
	OK                 = "ok"
	Degraded           = "degraded"
	Broken             = "broken"
	EditionUnavailable = "edition_unavailable"
	NeedsOwner         = "needs_owner"
)

// Status is what the function of a row says. Reason is a code of the dictionary (a code outside [a-z0-9_] and 40 characters is
// dropped, so free text from outside cannot get into an answer). LastOK is the last time the integration worked, zero when the
// panel does not know. Count is the thing the row counts (approvals waiting, tasks failing, nodes with WARP down), 0 = none.
type Status struct {
	State, Reason string
	LastOK        time.Time
	Count         int
}

// Row is one row of the answer.
type Row struct {
	ID, Group, State, Reason string
	Checked, LastOK          int64
	Count                    uint32
	Page                     string
	DependsOn, Affects       []string
}

// spec is what a row is apart from its state: constants of the graph of the inventory (3.1).
type spec struct {
	id, group, page string
	ownerOnly       bool // what only the owner may see: any other role gets NeedsOwner
	dependsOn       []string
	affects         []string
}

func reachPage(source string) string { return "/reachability?tab=sources&source=" + source }

// specs is the registry, in the order the answer lists the rows.
var specs = []spec{
	{id: "telegram_admin_bot", group: "notify", page: "/integrations", dependsOn: []string{"domains"}, affects: []string{"telegram_people_bot", "panel_watcher", "backups", "updates", "approvals"}},
	{id: "telegram_people_bot", group: "notify", page: "/settings/notify", dependsOn: []string{"telegram_admin_bot"}},
	{id: "panel_watcher", group: "notify", page: "/integrations", dependsOn: []string{"telegram_admin_bot", "domains"}},
	{id: "assistant", group: "ai", page: "/ai", ownerOnly: true, affects: []string{"approvals", "scheduled_tasks"}},
	{id: "mcp_tokens", group: "ai", page: "/ai?tab=mcp", ownerOnly: true, affects: []string{"approvals"}},
	{id: "approvals", group: "ai", page: "/ai?tab=approvals", ownerOnly: true, dependsOn: []string{"telegram_admin_bot"}},
	{id: "scheduled_tasks", group: "ai", page: "/ai?tab=tasks", affects: []string{"telegram_admin_bot"}},
	{id: "turnstile", group: "cloudflare", page: "/settings/security", ownerOnly: true, dependsOn: []string{"domains"}},
	{id: "backups", group: "cloudflare", page: "/settings/backups", ownerOnly: true, dependsOn: []string{"telegram_admin_bot"}, affects: []string{"updates"}},
	{id: "warp", group: "cloudflare", page: "/nodes", dependsOn: []string{"updates"}},
	{id: "domains", group: "addresses", page: "/settings/domains", ownerOnly: true, affects: []string{"telegram_admin_bot", "turnstile", "subscription_host", "reach_ownprobe", "panel_watcher"}},
	{id: "subscription_host", group: "addresses", page: "/settings/domains", dependsOn: []string{"domains", "updates"}},
	{id: "client_api", group: "clients", page: "/subscriptions?tab=rules", dependsOn: []string{"domains"}},
	{id: "decoy_photos", group: "clients", page: "/decoys", ownerOnly: true},
	{id: "updates", group: "updates", page: "/updates", affects: []string{"subscription_host", "warp"}},
	{id: "metrics", group: "ops", page: "/settings/system", ownerOnly: true},
	{id: "reach_globalping", group: "reach", page: reachPage("globalping")},
	{id: "reach_blocklists", group: "reach", page: reachPage("lists")},
	{id: "reach_tspuprobe", group: "reach", page: reachPage("tspu")},
	{id: "reach_cheburcheck", group: "reach", page: reachPage("cheburcheck")},
	{id: "reach_bsbord", group: "reach", page: reachPage("bsbord")},
	{id: "reach_klick", group: "reach", page: reachPage("klick")},
	{id: "reach_ownprobe", group: "reach", page: reachPage("probes"), dependsOn: []string{"domains"}},
	{id: "edge_edition", group: "cloudflare"},
}

// IDs lists the rows in the order of the answer.
func IDs() []string {
	out := make([]string, len(specs))
	for i, s := range specs {
		out[i] = s.id
	}
	return out
}

// Service is the registry of the rows and the alerts that follow some of them.
type Service struct {
	now func() time.Time

	mu     sync.Mutex
	rows   map[string]func(ctx context.Context) Status
	alerts []alert
	bad    map[string]time.Time // alert -> when it was first seen bad, in this process

	watcher atomic.Int64 // unix nanoseconds of the last request of the watcher
}

// New builds the service; now may be nil.
func New(now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{now: now, rows: map[string]func(context.Context) Status{}, bad: map[string]time.Time{}}
}

// Set gives the row id its function. An id outside the registry is a programming error and panics at start-up.
func (s *Service) Set(id string, f func(ctx context.Context) Status) {
	if !slices.ContainsFunc(specs, func(sp spec) bool { return sp.id == id }) {
		panic(fmt.Sprintf("integrations: unknown row %q", id))
	}
	s.mu.Lock()
	s.rows[id] = f
	s.mu.Unlock()
}

// NoteWatcher records a request of the external watcher (the header of the public listener). It is the only thing the panel knows of
// the watcher, and only in memory.
func (s *Service) NoteWatcher() { s.watcher.Store(s.now().UnixNano()) }

// LastWatcher is the time of the last request of the watcher; zero when none came since the start.
func (s *Service) LastWatcher() time.Time {
	n := s.watcher.Load()
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(0, n)
}

// Eval is the Status of one row, as its function says it now; an unknown or unset row is an empty Status.
func (s *Service) Eval(ctx context.Context, id string) Status {
	s.mu.Lock()
	f := s.rows[id]
	s.mu.Unlock()
	if f == nil {
		return Status{}
	}
	return f(ctx)
}

// Unavailable is the function of a row of a feature the edition lacks.
func Unavailable(context.Context) Status { return Status{State: EditionUnavailable} }

// Rows evaluates the rows. owner says whether the caller may see the rows only the owner sees; problemsOnly drops every row that
// is not needs_action, degraded or broken.
func (s *Service) Rows(ctx context.Context, owner, problemsOnly bool) []Row {
	s.mu.Lock()
	fns := make(map[string]func(context.Context) Status, len(s.rows))
	for id, f := range s.rows {
		fns[id] = f
	}
	s.mu.Unlock()
	now := s.now().Unix()
	var out []Row
	for _, sp := range specs {
		f, ok := fns[sp.id]
		if !ok {
			continue
		}
		r := Row{ID: sp.id, Group: sp.group, Page: sp.page, Checked: now, DependsOn: slices.Clone(sp.dependsOn), Affects: slices.Clone(sp.affects)}
		if sp.ownerOnly && !owner {
			r.State = NeedsOwner
		} else {
			st := f(ctx)
			r.State, r.Reason = st.State, cleanReason(st.Reason)
			if !st.LastOK.IsZero() {
				r.LastOK = st.LastOK.Unix()
			}
			if st.Count > 0 {
				r.Count = uint32(st.Count)
			}
		}
		if problemsOnly && r.State != NeedsAction && r.State != Degraded && r.State != Broken {
			continue
		}
		out = append(out, r)
	}
	return out
}

// cleanReason keeps a code of the dictionary and drops anything else: lower-case letters, digits and "_", at most 40 characters.
func cleanReason(v string) string {
	if v == "" || len(v) > 40 || strings.Trim(v, "abcdefghijklmnopqrstuvwxyz0123456789_") != "" {
		return ""
	}
	return v
}

// Cond is what the check of an alert says: whether the thing is bad now, the params of the alert, since when when the module
// knows (zero: the service counts from the first time it saw it bad) and how long it has to stay bad before the alert opens.
type Cond struct {
	Bad    bool
	Params map[string]string
	Since  time.Time
	After  time.Duration
	// Unknown: the module could not be read. An open alert stays and the count of the bad time goes on.
	Unknown bool
}

// alert is a condition the evaluator turns into an alert of Health once check has said bad for as long as it asks.
type alert struct {
	kind, subject string
	severity      int
	check         func(ctx context.Context) Cond
}

// Alert registers a condition. kind is one of the five kinds of Health this package raises.
func (s *Service) Alert(kind, subject string, severity int, check func(ctx context.Context) Cond) {
	s.mu.Lock()
	s.alerts = append(s.alerts, alert{kind: kind, subject: subject, severity: severity, check: check})
	s.mu.Unlock()
}

// Conditions is the source of the alerts (health.Service.AddConditionSource). The condition has to hold for the time the alert
// asks before it opens; the time is counted from the module's own "since" when it has one, else from the first look of this
// process, so a restart starts the count again. An alert closes the first time the condition does not hold.
func (s *Service) Conditions(ctx context.Context) []health.ExtCond {
	s.mu.Lock()
	alerts := slices.Clone(s.alerts)
	s.mu.Unlock()
	now := s.now()
	var out []health.ExtCond
	for _, a := range alerts {
		c := a.check(ctx)
		key := a.kind + "/" + a.subject
		if c.Unknown {
			out = append(out, health.ExtCond{Kind: a.kind, Subject: a.subject, Hold: true})
			continue
		}
		s.mu.Lock()
		if !c.Bad {
			delete(s.bad, key)
			s.mu.Unlock()
			continue
		}
		first, seen := s.bad[key]
		if !seen {
			first = now
			s.bad[key] = now
		}
		s.mu.Unlock()
		if !c.Since.IsZero() && c.Since.Before(first) {
			first = c.Since
		}
		if now.Sub(first) < c.After {
			continue
		}
		out = append(out, health.ExtCond{Kind: a.kind, Subject: a.subject, Severity: a.severity, Params: c.Params, Why: "health.alert." + a.kind + ".why"})
	}
	return out
}

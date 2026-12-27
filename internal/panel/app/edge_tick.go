package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/mistgate/mistgate/internal/panel/edition"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/telegram"
)

const (
	edgeTickJobTimeout = 20 * time.Second
	// A country round creates a measurement per node and port and waits for them together, up to a minute (the round's own
	// deadline, health.Config.CountryRoundTimeout). The invocation's deadline is shorter, so the round runs late in the tick.
	edgeCountryTimeout = 55 * time.Second
	// The block lists download about a megabyte when a check is due (every six hours, or for a node without a result).
	edgeBlocklistTimeout = 30 * time.Second
)

var edgeTickJobs = map[string]string{
	"access":      "user status sweep every tick",
	"mirrors":     "revokes the subscription mirror snapshots of people and devices that are gone, every 10 minutes",
	"fleet":       "node-down sweep every tick and desired-state safety net every 10 minutes",
	"health":      "alert evaluation every tick, health retention at minute 17, and the country check when a round is due",
	"blocklist":   "the block-list check of the country check, when one is due (one setting read while it is off)",
	"cheburcheck": "one due cheburcheck source and node per tick; off means no site request",
	"bsbord":      "one previewed, capped mobile reachability request when a round is due; off means no site request",
	"provision":   "wakes the Provisioner every tick while an install is queued, running or being cancelled",
	"telegram":    "checks the release and agent watcher every fifth tick and delivers queued owner messages; the admin Worker's people tick makes and sends people notices, handles drafts, polls both bots and, at minute 23, removes what the journal keeps past its retention",
	"updates":     "advances the edge node rollout and scheduled update state machines",
	"proposals":   "carries out the panel's accepted proposals (one read while none applies; the round lease is taken only when one does)",
}

// edgeDeferred describes background-job functions that stay VPS-only; a job can also have an edge phase above.
var edgeDeferred = map[string]string{
	"fleet":               "event-driven Run, local sessions, closeAll and recomputeAll remain VPS-only",
	"health":              "client-eye checker, periodic UDP port rechecks and the WARP reach check (a run asks every node, up to a minute each)",
	"updates":             "installing a panel binary remains an edge deploy operation",
	"backups":             "R2",
	"mcp-plan-sweep":      "MCP is not served on the edge",
	"assistant-retention": "assistant data is not written on the edge; assistant is VPS-only",
	"assistant-memory":    "assistant data is not written on the edge; assistant is VPS-only",
	"scheduled-tasks":     "scheduled tasks run MCP tools and the assistant in process, which the edge does not serve",
	"subscription-host":   "a panel behind NAT; the edge has a public address of its own and keeps no connection to a node open",
	"tspu-probe":          "the TSPU probe of the country check: a run takes minutes (a batch of commands to a node in the country), the cron has 15 minutes of wall time and 30 seconds of CPU; Get says it is unavailable and nothing runs",
}

// edgeDeferredFeatures maps every deferred function above to the admin features it takes away: the ids Me reports in
// "unavailable" (internal/panel/edition). A test keeps the two lists in step, so a job cannot be deferred without the
// admin saying so, nor a feature be listed with nothing behind it.
var edgeDeferredFeatures = map[string][]string{
	"fleet":               {edition.AgentLogs},
	"health":              {edition.HealthChecks},
	"updates":             {edition.PanelUpdate, edition.OSUpdates},
	"backups":             {edition.Backups},
	"mcp-plan-sweep":      {edition.MCP},
	"assistant-retention": {edition.Assistant},
	"assistant-memory":    {edition.Assistant},
	"scheduled-tasks":     {edition.Assistant},
	"tspu-probe":          {edition.TSPUProbe},
	"subscription-host":   {edition.SubscriptionHost},
}

// EdgeTick runs the scheduled work shared by the edge edition. Each pass gets a fresh timeout so one slow job does not
// consume another job's budget; all passes still inherit the invocation deadline.
func (p *Panel) EdgeTick(ctx context.Context, now time.Time) error {
	var errs []error
	runFor := func(name string, timeout time.Duration, work func(context.Context) error) {
		jobCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		if err := work(jobCtx); err != nil {
			errs = append(errs, fmt.Errorf("edge tick %s: %w", name, err))
		}
	}
	run := func(name string, work func(context.Context) error) { runFor(name, edgeTickJobTimeout, work) }

	run("user status sweep", func(ctx context.Context) error {
		_, err := p.Access.Sweep(ctx)
		return err
	})
	run("node-down sweep", func(ctx context.Context) error {
		p.Fleet.Sweep(ctx)
		return nil
	})
	if p.provisionKick != nil {
		// The installs run in the Provisioner Worker; this is the net under its alarm (an evicted object, a redeploy).
		run("provision wake", func(ctx context.Context) error {
			pending, err := p.Store.NodeProvisionJobsPending(ctx)
			if err != nil || !pending {
				return err
			}
			return p.provisionKick(ctx)
		})
	}
	// The node updates go before the health evaluator: a step that fails its gate or a rollout that pauses shows as the
	// update_failed alert, which only the evaluator derives, so it is raised in this tick and not in the next.
	if p.Update != nil {
		run("updates", func(ctx context.Context) error {
			p.Update.EdgeTick(ctx, now)
			return nil
		})
	}
	if p.Health != nil {
		run("health evaluator", func(ctx context.Context) error {
			p.Health.EvaluateOnce(ctx)
			return nil
		})
	}
	if now.UTC().Minute() == 17 {
		run("health retention", func(ctx context.Context) error {
			p.Health.Retention(ctx)
			return nil
		})
	}
	if now.UTC().Minute()%10 == 5 && p.mirror != nil {
		run("mirrors", p.mirror.Sweep)
	}
	if now.UTC().Minute()%10 == 0 {
		// StateChanged schedules its fan-out; that work owns its own 20-second context.
		p.Fleet.StateChanged()
	}
	if p.proposals != nil {
		// After the evaluator, which in mode auto makes a proposal that applies at once, and before the Telegram delivery that
		// carries the message about it. With nothing applying it is one read.
		run("proposals", func(ctx context.Context) error { return p.proposals.edgeTick(ctx, now) })
	}
	if p.Telegram != nil {
		run("telegram watcher", func(ctx context.Context) error {
			p.Telegram.WatchTick(ctx, now)
			return nil
		})
		run("telegram delivery", func(ctx context.Context) error {
			p.Telegram.FlushNow(ctx)
			return nil
		})
	}
	if p.Health != nil {
		// The country check comes after the alerts and their delivery: a round waits for answers up to a minute, longer than
		// the whole invocation allows, so what stands behind it could be left without time. The next tick's evaluator
		// derives the COUNTRY_BLOCKED alerts from what the round stored.
		// Nothing happens (no request, no data sent) while the Globalping integration is off, which is its default; the one read
		// is its setting. Switching it off or disconnecting it reconciles the alerts at once (globalping.Config.OnChange).
		cctx, cancel := context.WithTimeout(ctx, edgeCountryTimeout)
		p.Health.CountryTick(cctx)
		cancel()
		// The block lists, the second source: off by default, then it costs one read (its setting) and sends nothing. When it is
		// on, a check is due for a node without a result and every six hours; the lists are then downloaded and kept for the
		// life of this isolate only.
		if p.Blocklist != nil {
			bctx, bcancel := context.WithTimeout(ctx, edgeBlocklistTimeout)
			p.Blocklist.Tick(bctx)
			bcancel()
		}
	}
	if p.Cheburcheck != nil {
		runFor("cheburcheck", 40*time.Second, func(ctx context.Context) error {
			return p.Cheburcheck.Tick(ctx)
		})
	}
	if p.Bsbord != nil {
		runFor("bsbord reach", 45*time.Second, func(ctx context.Context) error {
			p.Bsbord.Tick(ctx)
			return nil
		})
	}
	return errors.Join(errs...)
}

// PeopleTick runs the bounded people and Telegram polling work on the edge admin Worker.
func (p *Panel) PeopleTick(ctx context.Context, now time.Time) error {
	var errs []error
	runFor := func(name string, timeout time.Duration, work func(context.Context) error) {
		jobCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		if err := work(jobCtx); err != nil {
			errs = append(errs, fmt.Errorf("people tick %s: %w", name, err))
		}
	}
	run := func(name string, work func(context.Context) error) { runFor(name, edgeTickJobTimeout, work) }
	if p.Telegram != nil {
		if now.UTC().Minute() == telegram.UserJournalMinute {
			run("telegram user journal", func(ctx context.Context) error {
				_, err := p.Telegram.PurgeUserJournal(ctx)
				return err
			})
		}
		// The status notices (term, quota) are made first, then a bounded pass sends what is due. With no chat of a person
		// the first is one read; with none due the second is one read.
		run("telegram user status", func(ctx context.Context) error {
			return p.Telegram.ProduceUserStatus(ctx)
		})
		run("telegram user incidents", func(ctx context.Context) error { return p.Telegram.ProduceUserIncidents(ctx) })
		// The drafts of ask mode: what waited too long burns (or goes out), new ones are shown to the owner, decided cards are closed.
		// With no draft waiting and no card open it is one read. It goes before the pass that sends, so what it approves leaves now.
		run("telegram user drafts", func(ctx context.Context) error {
			return p.Telegram.UserDrafts(ctx)
		})
		// The text of what the app shows (broadcasts, incidents) is made here, not in sync, which runs in the public Worker. After the
		// drafts, so that what the owner approved is rendered at once; one read when there is nothing to render.
		run("telegram user app texts", func(ctx context.Context) error {
			return p.Telegram.RenderUserAppNotices(ctx)
		})
		run("telegram user notices", func(ctx context.Context) error {
			return p.Telegram.SendUserNotices(ctx)
		})
	}
	if p.Telegram != nil {
		// The link polls are last: each may long-poll for up to 25 s, and they must not delay what is already queued. One read says
		// whether the owner's bot (an admin's code or open draft card) or the bot of the people (a person's code) has anything to hear; with nothing
		// waiting neither calls Telegram.
		runFor("telegram link poll", 90*time.Second, func(ctx context.Context) error {
			return p.Telegram.PollPendingLinkCodes(ctx)
		})
	}
	return errors.Join(errs...)
}

// EdgeRoundLease is health.Config.RoundLease on the Cloudflare edition: a D1 lease with a holder of its own per round, so
// that of two isolates whose cron ticks overlap only one runs it. A failed read counts as taken by someone else.
func EdgeRoundLease(st *store.Store, log *slog.Logger) func(ctx context.Context, name string, ttl time.Duration) bool {
	return func(ctx context.Context, name string, ttl time.Duration) bool {
		taken, err := st.TakeLease(ctx, name, store.NewID("lease_"), ttl, time.Now())
		if err != nil {
			log.Warn("edge: taking a round lease", "lease", name, "err", err)
		}
		return taken
	}
}

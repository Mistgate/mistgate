package app

import (
	"context"
	"errors"
	"time"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/edition"
	"github.com/mistgate/mistgate/internal/panel/integrations"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/warp"
)

// readFailed is the row whose module could not read its own settings: it says so and nothing else.
var readFailed = integrations.Status{State: integrations.Degraded, Reason: "read_failed"}

// editionLacking is the rows the Cloudflare edition cannot have, each with the feature of internal/panel/edition it stands for. The
// edition says "unavailable in this edition" for them (integrations_wiring_js.go). A row with no feature of its own is a function the
// edge does not run either: the scheduled tasks and the assistant's runtime (VPS), the /metrics endpoint, and the watcher, whose
// requests the VPS public listener counts.
var editionLacking = map[string]string{
	"assistant":         edition.Assistant,
	"mcp_tokens":        edition.MCP,
	"backups":           edition.Backups,
	"decoy_photos":      edition.DecoyOwn,
	"subscription_host": edition.SubscriptionHost,
	"reach_tspuprobe":   edition.TSPUProbe,
	"reach_ownprobe":    edition.OwnProbes,
	"scheduled_tasks":   "",
	"metrics":           "",
	"panel_watcher":     "",
}

// newIntegrations builds the status of the integrations and gives it the rows both editions have. Each function reads what its
// module already knows (settings, the state the module keeps in memory); none of them asks the outside world. The rows of the
// features one edition lacks are set by integrations_wiring.go and its _js twin.
func (k *core) newIntegrations() {
	svc := integrations.New(k.c.Clock)
	k.integ = svc
	st := k.st

	svc.Set("telegram_admin_bot", func(ctx context.Context) integrations.Status {
		s, _ := k.adminBot(ctx)
		return s
	})
	svc.Set("telegram_people_bot", k.peopleBot)
	svc.Set("approvals", func(ctx context.Context) integrations.Status {
		_, awaiting, err := st.ListApprovals(ctx, k.c.Clock(), true, 0)
		if err != nil {
			return readFailed
		}
		return integrations.Approvals(awaiting)
	})
	svc.Set("turnstile", func(ctx context.Context) integrations.Status {
		on, keys, err := k.authSvc.TurnstileState(ctx)
		if err != nil {
			return readFailed
		}
		return integrations.Turnstile(on, keys)
	})
	svc.Set("warp", k.warpRow)
	svc.Set("domains", func(context.Context) integrations.Status { return integrations.Domains(k.in.AdminURL() != "") })
	svc.Set("client_api", func(ctx context.Context) integrations.Status { return k.switchRow(ctx, store.SettingClientAPI) })
	svc.Set("updates", func(context.Context) integrations.Status {
		if k.panelStatus == nil {
			return integrations.Status{}
		}
		s := k.panelStatus()
		var checked time.Time
		if s.CheckedUnix > 0 {
			checked = time.Unix(s.CheckedUnix, 0)
		}
		return integrations.Updates(s.ErrorKey, checked)
	})
	svc.Set("reach_globalping", func(ctx context.Context) integrations.Status {
		cfg, _ := k.gp.Country(ctx)
		if cfg.Unknown {
			return readFailed
		}
		return integrations.Switch(cfg.Enabled)
	})
	svc.Set("reach_blocklists", func(ctx context.Context) integrations.Status { return integrations.Switch(k.bl.Active(ctx)) })
	svc.Set("reach_cheburcheck", func(ctx context.Context) integrations.Status {
		s := k.cc.State(ctx)
		if s.Unknown {
			return readFailed
		}
		return integrations.Cheburcheck(integrations.CheburState{On: s.On, TokenUnknown: s.TokenUnknown, Unavailable: s.Unavailable != "",
			Status: s.Status, LastRun: s.LastRun})
	})
	svc.Set("reach_bsbord", func(ctx context.Context) integrations.Status {
		s, err := k.bs.Status(ctx)
		if err != nil {
			return readFailed
		}
		return integrations.Bsbord(integrations.BsbordState{On: s.On, HasKey: s.HasKey, Last: s.Last, LastRun: s.LastRun})
	})
	svc.Set("reach_klick", func(ctx context.Context) integrations.Status { return k.switchRow(ctx, store.SettingClientProbe) })
	svc.Set("edge_edition", func(context.Context) integrations.Status {
		return integrations.EdgeEdition(k.edge, len(edition.Unavailable(true)))
	})
}

// switchRow is the row of a feature that is a setting set to "1".
func (k *core) switchRow(ctx context.Context, key string) integrations.Status {
	v, err := k.st.Setting(ctx, key)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return readFailed
	}
	return integrations.Switch(v == "1")
}

// adminBot is the row of the admins' bot and, while it does not work, since when.
func (k *core) adminBot(ctx context.Context) (integrations.Status, time.Time) {
	_, err := k.st.TelegramBot(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return integrations.AdminBot(false, "", 0, 0), time.Time{}
	}
	if err != nil {
		return readFailed, time.Time{}
	}
	links, err := k.st.TelegramLinks(ctx)
	if err != nil {
		return readFailed, time.Time{}
	}
	on := 0
	for _, l := range links {
		if l.Enabled {
			on++
		}
	}
	code, since := k.tg.BotState()
	return integrations.AdminBot(true, code, len(links), on), since
}

// peopleBot is the row of the users' bot.
func (k *core) peopleBot(ctx context.Context) integrations.Status {
	configured, state, lastOK, err := k.tg.UserBotState(ctx)
	if err != nil {
		return readFailed
	}
	return integrations.PeopleBot(configured, state, lastOK)
}

// warpRow counts the WARP accounts that are on, need the owner or are down now. An account whose node has no agent connected
// counts as unknown, not down.
func (k *core) warpRow(ctx context.Context) integrations.Status {
	accounts, err := k.st.WarpAccounts(ctx)
	if err != nil {
		return readFailed
	}
	now := k.c.Clock()
	enabled, attention, down := 0, 0, 0
	for _, a := range accounts {
		if !a.Enabled {
			continue
		}
		enabled++
		if a.Attention != "" {
			attention++
		}
		if warp.ViewState(&a, k.fl.HasSession(a.NodeID), now) == adminv1.WarpState_WARP_STATE_DOWN {
			down++
		}
	}
	return integrations.WARP(len(accounts), enabled, attention, down)
}

package store

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// The modes of automation of the panel's proposals (table automation_mode, migration 00163). A row is a mode set at one level
// for one kind; no row means "inherited" below the panel and "suggest" at the panel, so the migration writes none and the
// panel never acts on its own after an update. Which mode is in force for an object (the most careful of the levels that
// are set) is proposal.Resolve; this file only keeps the rows.

// Modes, the values of automation_mode.mode.
const (
	AutomationOff     = "off"
	AutomationSuggest = "suggest"
	AutomationAuto    = "auto"
)

// Levels, the values of automation_mode.scope.
const (
	AutomationScopePanel   = "panel"
	AutomationScopeNode    = "node"
	AutomationScopeProfile = "profile"
	AutomationScopeServer  = "server"
)

// AutomationMode is one row of automation_mode with the name of whoever set it.
type AutomationMode struct {
	Kind, Scope, ScopeID, Mode string
	SetBy, SetByName           string
	SetAt                      time.Time
}

func modeUpsert(kind, scope, scopeID, mode, adminID string, now time.Time) Stmt {
	return Stmt{Query: `INSERT INTO automation_mode (kind, scope, scope_id, mode, set_by, set_at) VALUES (?, ?, ?, ?, ?, CAST(? AS INTEGER))
		ON CONFLICT (kind, scope, scope_id) DO UPDATE SET mode = excluded.mode, set_by = excluded.set_by, set_at = excluded.set_at`,
		Args: []any{kind, scope, scopeID, mode, adminID, unix(now)}}
}

// SetAutomationMode sets the mode of kind at one level (AutomationScopePanel with scopeID "", the others with the id of the node,
// the profile or the server). mode "" removes the line, so the level inherits again. Whether the owner may choose auto here
// (the step-up, the protocols where it is closed) is the caller's to check.
func (s *Store) SetAutomationMode(ctx context.Context, kind, scope, scopeID, mode, adminID string, now time.Time) error {
	if kind == "" {
		return errors.New("store: an automation mode needs a kind")
	}
	switch scope {
	case AutomationScopePanel:
		if scopeID != "" {
			return errors.New("store: the panel level has no id")
		}
	case AutomationScopeNode, AutomationScopeProfile, AutomationScopeServer:
		if scopeID == "" {
			return fmt.Errorf("store: the %s level needs an id", scope)
		}
	default:
		return fmt.Errorf("store: unknown automation level %q", scope)
	}
	switch mode {
	case "":
		_, err := s.W.ExecContext(ctx, `DELETE FROM automation_mode WHERE kind = ? AND scope = ? AND scope_id = ?`, kind, scope, scopeID)
		return err
	case AutomationOff, AutomationSuggest, AutomationAuto:
	default:
		return fmt.Errorf("store: unknown automation mode %q", mode)
	}
	up := modeUpsert(kind, scope, scopeID, mode, adminID, now)
	_, err := s.W.ExecContext(ctx, up.Query, up.Args...)
	return err
}

// ListAutomationModes returns the lines set for kind ("" = every kind), in a stable order.
func (s *Store) ListAutomationModes(ctx context.Context, kind string) ([]AutomationMode, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT m.kind, m.scope, m.scope_id, m.mode, m.set_by, COALESCE(a.display_name, ''), m.set_at
		FROM automation_mode m LEFT JOIN admin a ON a.id = m.set_by WHERE (? = '' OR m.kind = ?)
		ORDER BY m.kind, m.scope, m.scope_id`, kind, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AutomationMode
	for rows.Next() {
		var m AutomationMode
		var at int64
		if err := rows.Scan(&m.Kind, &m.Scope, &m.ScopeID, &m.Mode, &m.SetBy, &m.SetByName, &at); err != nil {
			return nil, err
		}
		m.SetAt = fromUnix(at)
		out = append(out, m)
	}
	return out, rows.Err()
}

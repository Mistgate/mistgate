// Package userapp is the app channel of the notices to people (spec 6a): what sync tells an app that announced "events=1" in
// X-Mistgate-Caps, and the record of its "notify" switch. It is apart from internal/panel/telegram on purpose: the public Worker
// serves sync, and a symbol of the Telegram package in it brings that package's initialisers (about 50 KB of the Worker's
// limit). The incident words are here once; the Telegram sender reads them from here.
package userapp

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// maxRunes is the longest text of an event (spec 6a).
const maxRunes = 1000

const kindIncident = "incident_all_down"

// Sync is what sync does for the notifications of one device. It records the device's switch (n.Notify: "on" or "off"), written only
// when it differs from what the device holds. For a device that asked for events (n.Events) it returns the person's events of the
// last seven days, 20 at most, newest first, rendered in the client's language (else the panel's), and marks the ones the device had
// not taken yet as taken in one write, none when there is nothing new. The text of an event is the owner's own (approval_text) or,
// for an incident, the words of the settings; one with no text is skipped and not taken. The errors of the halves are joined, and
// the events that could be made come with them.
func Sync(ctx context.Context, st *store.Store, now time.Time, dev store.AccessDevice, n access.ClientNotify) ([]access.ClientEvent, error) {
	var errs []error
	if n.Notify != "" && n.Notify != dev.AppNotify {
		errs = append(errs, st.SetDeviceAppNotify(ctx, dev.UserID, dev.ID, n.Notify))
	}
	if !n.Events {
		return nil, errors.Join(errs...)
	}
	notices, err := st.UserAppNotices(ctx, dev.UserID, now)
	if err != nil || len(notices) == 0 {
		return nil, errors.Join(append(errs, err)...)
	}
	var incidents []string
	for _, x := range notices {
		if x.IncidentID != "" {
			incidents = append(incidents, x.IncidentID)
		}
	}
	resolved, err := st.UserIncidentsResolved(ctx, incidents)
	if err != nil {
		return nil, errors.Join(append(errs, err)...)
	}
	lang := Lang(n.Lang, n.PanelLang)
	var inc store.UserIncidentSettings
	var incRead bool
	var out []access.ClientEvent
	var ids []string
	for _, x := range notices {
		var params map[string]any
		_ = json.Unmarshal([]byte(x.ParamsJSON), &params)
		soft := x.Kind == kindIncident && params["soft"] != nil
		text := x.ApprovalText
		if soft {
			text = "" // the owner's words are for the people hit
		}
		if text == "" && x.Kind == kindIncident {
			if !soft && !incRead { // the owner's own words and the template, as the sender reads them
				global, err := st.UserNotifySettings(ctx)
				if err != nil {
					errs = append(errs, err)
					continue
				}
				inc, incRead = store.ResolveUserIncidentSettings(global), true
			}
			text = IncidentAlert(lang, soft, inc.Own, int64(inc.Template))
		}
		if text == "" {
			continue
		}
		if r := []rune(text); len(r) > maxRunes {
			text = string(r[:maxRunes])
		}
		out = append(out, access.ClientEvent{ID: x.ID, Kind: x.Kind, At: x.CreatedAt.Unix(), Loud: x.Loud && !soft, Text: text, ResolvedAt: resolved[x.IncidentID]})
		ids = append(ids, x.ID)
	}
	return out, errors.Join(append(errs, st.MarkUserNoticesTaken(ctx, dev.UserID, dev.ID, ids))...)
}

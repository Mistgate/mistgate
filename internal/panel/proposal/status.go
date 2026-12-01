package proposal

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/mistgate/mistgate/internal/panel/store"
)

// StatusKey is the setting that holds why the panel holds back for the objects of one kind (auto.status.<kind>). The automaton
// writes it in the jobs role and the admin reads it, the way health.silent_ports travels: the admin carries none of the
// automaton's code.
func StatusKey(kind string) string { return "auto.status." + kind }

// MaxStatusEntries bounds the setting: more objects than this with a problem or a hold are not listed.
const MaxStatusEntries = 2000

// Status is what the panel did about one object at the last pass; Run writes a map of them by subject for the objects that have
// a problem or a hold.
type Status struct {
	Node       string            `json:"node,omitempty"`
	Hold       string            `json:"hold,omitempty"` // one of the Hold constants, or "": nothing holds the panel back
	Since      int64             `json:"since,omitempty"`
	Until      int64             `json:"until,omitempty"` // for cooldown and snoozed
	ProposalID string            `json:"proposal_id,omitempty"`
	Params     map[string]string `json:"params,omitempty"`
}

// ReadStatus is the stored statuses of kind by subject; none stored is an empty map.
func ReadStatus(ctx context.Context, st *store.Store, kind string) (map[string]Status, error) {
	_, m, err := readStatus(ctx, st, kind)
	return m, err
}

// readStatus is the stored text and the statuses in it.
func readStatus(ctx context.Context, st *store.Store, kind string) (string, map[string]Status, error) {
	raw, err := st.Setting(ctx, StatusKey(kind))
	if errors.Is(err, store.ErrNotFound) {
		return "", map[string]Status{}, nil
	}
	if err != nil {
		return "", nil, err
	}
	out := map[string]Status{}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return raw, map[string]Status{}, nil // a value this code did not write: start again
	}
	return raw, out, nil
}

// writeStatus stores the map when it differs from what was read (raw "" = nothing stored). Past MaxStatusEntries the subjects
// that sort last are left out.
func writeStatus(ctx context.Context, st *store.Store, kind string, was string, now map[string]Status) error {
	if len(now) > MaxStatusEntries {
		keys := make([]string, 0, len(now))
		for k := range now {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys[MaxStatusEntries:] {
			delete(now, k)
		}
	}
	if len(now) == 0 && (was == "" || was == "{}") {
		return nil
	}
	b, err := json.Marshal(now)
	if err != nil {
		return err
	}
	if string(b) == was {
		return nil
	}
	return st.SetSettingIfChanged(ctx, StatusKey(kind), string(b))
}

func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

package bsbord

import (
	"encoding/base64"
	"strconv"
	"testing"
)

// Status is what the status of the integrations reads: settings only, never the key, and only a word the panel knows.
func TestStatusReadsSettingsOnly(t *testing.T) {
	e := newTestEnv(t)
	st, err := e.svc.Status(e.ctx)
	if err != nil || st.On || st.HasKey || st.Last != "" || !st.LastRun.IsZero() {
		t.Fatalf("a panel that never set it up: %+v %v", st, err)
	}
	calls := len(e.fake.snapshot())
	if err := e.st.SetSettings(e.ctx, map[string]string{
		settingEnabled: "1",
		settingKey:     base64.StdEncoding.EncodeToString([]byte("sealed-key-bytes")),
		settingStatus:  "rate_limited",
		settingLastRun: strconv.FormatInt(e.now.Unix(), 10),
	}); err != nil {
		t.Fatal(err)
	}
	st, err = e.svc.Status(e.ctx)
	if err != nil || !st.On || !st.HasKey || st.Last != "rate_limited" || st.LastRun.Unix() != e.now.Unix() {
		t.Fatalf("a configured source: %+v %v", st, err)
	}
	if len(e.fake.snapshot()) != calls {
		t.Error("Status asked the service")
	}
	// a word nobody knows (a corrupted or a hand-written setting) is not passed on
	if err := e.st.SetSettings(e.ctx, map[string]string{settingStatus: "https://x.example/?k=SECRET"}); err != nil {
		t.Fatal(err)
	}
	if st, _ = e.svc.Status(e.ctx); st.Last != "unavailable" { // the module's own rule: a word it does not know reads as unavailable
		t.Errorf("an unknown status must not be passed on, got %q", st.Last)
	}
}

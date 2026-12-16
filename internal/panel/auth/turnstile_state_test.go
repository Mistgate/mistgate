package auth

import (
	"context"
	"encoding/base64"
	"testing"
)

// TurnstileState reads the switch and whether both keys are stored, for the status of the integrations; no key comes out.
func TestTurnstileStateForTheIntegrationsRow(t *testing.T) {
	svc, st, _ := newTestService(t)
	ctx := context.Background()
	check := func(name string, wantOn, wantKeys bool) {
		t.Helper()
		on, keys, err := svc.TurnstileState(ctx)
		if err != nil || on != wantOn || keys != wantKeys {
			t.Errorf("%s: on=%v keys=%v err=%v, want on=%v keys=%v", name, on, keys, err, wantOn, wantKeys)
		}
	}
	check("nothing stored", false, false)
	set := func(kv map[string]string) {
		t.Helper()
		if err := st.SetSettings(ctx, kv); err != nil {
			t.Fatal(err)
		}
	}
	set(map[string]string{settingTurnstileEnabled: "1"})
	check("on without keys", true, false)
	set(map[string]string{settingTurnstileSiteKey: "0x4AAAAAAA-site_key"})
	check("on with a site key only", true, false)
	set(map[string]string{settingTurnstileSecret: base64.StdEncoding.EncodeToString([]byte("sealed"))})
	check("on with both keys", true, true)
	set(map[string]string{settingTurnstileEnabled: "0"})
	check("off with both keys", false, true)
}

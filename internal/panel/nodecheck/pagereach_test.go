//go:build !js

package nodecheck

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/pagereach"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// putSites stores a finished site check (family 4) with a verdict per site id.
func (e *env) putSites(nodeID string, at time.Time, state string, control bool, verdicts map[string]string) {
	e.t.Helper()
	rec := siteRecord{V: 1, ControlOK: control}
	for id, v := range verdicts {
		rec.Sites = append(rec.Sites, siteRec{ID: id, Group: "geo_restricted", Verdict: v, Layer: "http"})
	}
	b, _ := json.Marshal(rec)
	if err := e.st.PutNodeCheck(context.Background(), store.NodeCheckRow{NodeID: nodeID, Kind: kindSiteReach, Family: 4, AtUnix: at.Unix(), Trigger: "schedule", State: state, ResultJSON: string(b)}); err != nil {
		e.t.Fatal(err)
	}
}

// putRegion stores a finished IP region check (family 4): the countries of the geo_db sources and the flags.
func (e *env) putRegion(nodeID string, at time.Time, country string, flags map[string]string) {
	e.t.Helper()
	rec := record{V: 1}
	for _, id := range []string{"a", "b", "c"} {
		rec.Sources = append(rec.Sources, srcRec{ID: id, Group: "geo_db", Kind: "online", Country: country, Reason: "ok"})
	}
	for id, v := range flags {
		rec.Flags = append(rec.Flags, flagRec{ID: id, Value: v, Reason: "ok"})
	}
	b, _ := json.Marshal(rec)
	if err := e.st.PutNodeCheck(context.Background(), store.NodeCheckRow{NodeID: nodeID, Kind: kindIPRegion, Family: 4, AtUnix: at.Unix(), Trigger: "schedule", State: "done", ResultJSON: string(b)}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) putSpeed(nodeID string, at time.Time, state string, downKbit int64) {
	e.t.Helper()
	if err := e.st.AddNodeSpeed(context.Background(), store.NodeSpeedRow{NodeID: nodeID, AtUnix: at.Unix(), StartedUnix: at.Unix() - 20, Trigger: "schedule", State: state, TargetID: "nod_msk", TargetName: "msk1", DownKbit: downKbit}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) reach(ids ...string) map[string]pagereach.Node {
	e.t.Helper()
	out, err := e.svc.PageReach(context.Background(), ids)
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

// The checks as the user page may tell them: each service from its site and its flag, the country the sites see, "from Russia" from the
// TSPU matrix, the speed to Moscow; and nothing of the node's address or name in what comes out.
func TestPageReachJudgesEveryService(t *testing.T) {
	e := newEnv(t)
	de := e.node("de1", "DE", true)
	e.node("msk1", "RU", true)
	e.set(map[string]string{"globalping.enabled": "1"})
	fresh := e.now.Add(-time.Hour)
	e.putSites(de, fresh, "done", true, map[string]string{
		"youtube": verdictAvailable, "discord": verdictBlockedNetwork, "telegram_web": verdictAvailable, "chatgpt": verdictAvailable,
		"netflix": verdictAvailable, "instagram": verdictChallenge, "spotify": verdictGeoBlocked,
	})
	e.putRegion(de, fresh, "NL", map[string]string{"search_captcha": "yes", "chatgpt": "no", "netflix": "originals_only", "youtube_premium": "yes"})
	e.putSpeed(de, e.now.Add(-48*time.Hour), "done", 412_300)
	at := e.now.Add(-5 * time.Minute)
	e.globalping(de, 4, at, gpProbeJSON("Rostelecom", "Moscow", true, true, true, 40), gpProbeJSON("MTS", "Kazan", true, true, true, 50), gpProbeJSON("Beeline", "Omsk", true, true, true, 60))

	n := e.reach(de)[de]
	want := map[string]pagereach.Service{
		pagereach.YouTube:   {State: pagereach.Open},
		pagereach.Discord:   {State: pagereach.Closed},
		pagereach.Telegram:  {State: pagereach.Open},
		pagereach.ChatGPT:   {State: pagereach.Closed},                                         // the site opens, the flag says no: no
		pagereach.Netflix:   {State: pagereach.Partial, Detail: pagereach.DetailOriginalsOnly}, // the site opens, only its own series
		pagereach.Instagram: {State: pagereach.Unknown},                                        // a challenge page says nothing
		pagereach.Spotify:   {State: pagereach.Closed},
		pagereach.Google:    {State: pagereach.Closed, Detail: pagereach.DetailCaptcha},
	}
	for id, w := range want {
		if n.Services[id] != w {
			t.Errorf("%s = %+v, want %+v", id, n.Services[id], w)
		}
	}
	if n.SeenCountry != "NL" || n.SitesAtUnix != fresh.Unix() {
		t.Errorf("seen country %q at %d, want NL at %d", n.SeenCountry, n.SitesAtUnix, fresh.Unix())
	}
	if n.SpeedMbit != 412 || n.SpeedAtUnix != e.now.Add(-48*time.Hour).Unix() {
		t.Errorf("speed = %d Mbit/s at %d", n.SpeedMbit, n.SpeedAtUnix)
	}
	if n.Ru != pagereach.RuOK {
		t.Errorf("from Russia = %q, want ok (three of three eyeball probes reach it)", n.Ru)
	}

	// the flag "yes" settles a site that says nothing; "no" for Google (no captcha) opens it
	e.putSites(de, fresh, "partial", true, map[string]string{"chatgpt": verdictUnknown})
	e.putRegion(de, fresh, "NL", map[string]string{"search_captcha": "no", "chatgpt": "yes"})
	n = e.reach(de)[de]
	if n.Services[pagereach.ChatGPT].State != pagereach.Open || n.Services[pagereach.Google].State != pagereach.Open || n.Services[pagereach.YouTube].State != pagereach.Unknown {
		t.Errorf("chatgpt = %+v, google = %+v, youtube = %+v", n.Services[pagereach.ChatGPT], n.Services[pagereach.Google], n.Services[pagereach.YouTube])
	}

	// no address, no name of the node, nothing of the speed target, no id of another node: the only id is the one asked for
	b, _ := json.Marshal(e.reach(de))
	for _, leak := range []string{canary, "203.0.113", "msk1", "nod_msk", "City"} {
		if strings.Contains(string(b), leak) {
			t.Errorf("the answer holds %q: %s", leak, b)
		}
	}
	if strings.Contains(e.logs.String(), "203.0.113.") {
		t.Errorf("the log holds an address: %s", e.logs.String())
	}
}

// Nothing fresh, nothing told: a node with no check, one whose results are old, whose runs failed, or whose control sites failed.
func TestPageReachStaleAndMissingDataSayNothing(t *testing.T) {
	e := newEnv(t)
	none := e.node("none", "DE", true)
	old := e.node("old", "DE", true)
	broken := e.node("broken", "DE", true)
	ctl := e.node("ctl", "DE", true)
	e.set(map[string]string{"globalping.enabled": "1"})

	allOpen := map[string]string{"youtube": verdictAvailable, "discord": verdictAvailable}
	stale := e.now.Add(-100 * time.Hour)
	e.putSites(old, stale, "done", true, allOpen)
	e.putRegion(old, stale, "DE", map[string]string{"search_captcha": "no"})
	e.putSpeed(old, e.now.Add(-11*24*time.Hour), "done", 500_000)
	e.putSites(broken, e.now.Add(-time.Hour), "error", true, allOpen) // a failed run keeps the old data under it
	e.putSpeed(broken, e.now.Add(-time.Hour), "error", 0)
	e.putSites(ctl, e.now.Add(-time.Hour), "done", false, allOpen)

	got := e.reach(none, old, broken, ctl)
	for _, id := range []string{none, old, broken, ctl} {
		n := got[id]
		if n.Checked() {
			t.Errorf("%s: %+v claims something", id, n)
		}
		for sid, s := range n.Services {
			if s.State != pagereach.Unknown {
				t.Errorf("%s: %s = %+v, want unknown", id, sid, s)
			}
		}
		if n.Ru != pagereach.RuUnknown || n.SpeedMbit != 0 || n.SeenCountry != "" {
			t.Errorf("%s: %+v", id, n)
		}
	}
	if len(got) != 4 {
		t.Errorf("the answer has %d nodes, want 4 (every node asked for is there, empty)", len(got))
	}
}

// "From Russia": part when some eyeball probes fail; a node that is offline now but was measured lately is still told, an old one is not.
func TestPageReachFromRussia(t *testing.T) {
	e := newEnv(t)
	de := e.node("de1", "DE", true)
	off := e.node("off", "DE", false)
	e.set(map[string]string{"globalping.enabled": "1"})
	at := e.now.Add(-10 * time.Minute)
	e.globalping(de, 4, at, gpProbeJSON("Rostelecom", "Moscow", true, true, true, 40), gpProbeJSON("MTS", "Kazan", true, true, false, 0), gpProbeJSON("Beeline", "Omsk", true, true, true, 60))
	e.globalping(off, 4, e.now.Add(-24*time.Hour), gpProbeJSON("Rostelecom", "Moscow", true, true, true, 40), gpProbeJSON("MTS", "Kazan", true, true, true, 50), gpProbeJSON("Beeline", "Omsk", true, true, true, 60))
	got := e.reach(de, off)
	if got[de].Ru != pagereach.RuPart && got[de].Ru != pagereach.RuBad {
		t.Errorf("one of three eyeball probes is cut: from Russia = %q, want part or bad", got[de].Ru)
	}
	if got[off].Ru != pagereach.RuOK {
		t.Errorf("an offline node measured a day ago: from Russia = %q, want ok", got[off].Ru)
	}
	e.now = e.now.Add(5 * 24 * time.Hour)
	if got := e.reach(off)[off]; got.Ru != pagereach.RuUnknown {
		t.Errorf("offline and measured five days ago: from Russia = %q, want unknown", got.Ru)
	}
}

// The owner's switches count on the user page as in the admin's view: a site or a flag that is off says nothing, and a check that
// is off (the canary, or every control) says nothing at all, however fresh its old rows are.
func TestPageReachFollowsTheSwitches(t *testing.T) {
	e := newEnv(t)
	de := e.node("de1", "DE", true)
	fresh := e.now.Add(-time.Hour)
	e.putSites(de, fresh, "done", true, map[string]string{"spotify": verdictGeoBlocked, "youtube": verdictAvailable, "control_one": verdictAvailable})
	e.putRegion(de, fresh, "NL", map[string]string{"search_captcha": "yes", "chatgpt": "no"})
	state := func(svc string) string { return e.reach(de)[de].Services[svc].State }

	if state(pagereach.Spotify) != pagereach.Closed || state(pagereach.ChatGPT) != pagereach.Closed || state(pagereach.Google) != pagereach.Closed {
		t.Fatalf("setup: spotify %q, chatgpt %q, google %q", state(pagereach.Spotify), state(pagereach.ChatGPT), state(pagereach.Google))
	}
	e.set(map[string]string{"nodecheck.site.spotify": "0", "nodecheck.source.chatgpt": "0", "nodecheck.source.search_captcha": "0"})
	if state(pagereach.Spotify) != pagereach.Unknown {
		t.Errorf("a site that is off is told as %q", state(pagereach.Spotify))
	}
	if state(pagereach.ChatGPT) != pagereach.Unknown || state(pagereach.Google) != pagereach.Unknown {
		t.Errorf("a flag that is off is told: chatgpt %q, google %q", state(pagereach.ChatGPT), state(pagereach.Google))
	}
	if state(pagereach.YouTube) != pagereach.Open {
		t.Errorf("a site that is on is told as %q", state(pagereach.YouTube))
	}

	// the canary off: the IP region check is off, and so is what it said of the country and the flags
	e.set(map[string]string{"nodecheck.source.chatgpt": "1", "nodecheck.source.search_captcha": "1", "nodecheck.source.cloudflare": "0"})
	if n := e.reach(de)[de]; n.SeenCountry != "" || n.Services[pagereach.ChatGPT].State != pagereach.Unknown || n.Services[pagereach.Google].State != pagereach.Unknown {
		t.Errorf("the canary is off and the page still tells: country %q, chatgpt %q, google %q", n.SeenCountry, n.Services[pagereach.ChatGPT].State, n.Services[pagereach.Google].State)
	}
	if state(pagereach.YouTube) != pagereach.Open {
		t.Error("the sites of the other check went with the canary")
	}
	// every control off: the site check is off
	e.set(map[string]string{"nodecheck.source.cloudflare": "1"})
	for _, it := range switchItems() {
		if it.check == kindSiteReach && it.control {
			e.set(map[string]string{it.key(): "0"})
		}
	}
	if state(pagereach.YouTube) != pagereach.Unknown || state(pagereach.Spotify) != pagereach.Unknown {
		t.Errorf("the site check is off and the page tells youtube %q", state(pagereach.YouTube))
	}
}

// A settings read that fails does not drop the node from the page: the checks the switches decide say nothing (what is not known to
// be on is not told), and the speed, which they do not touch, is still there.
func TestPageReachKeepsTheNodeWhenTheSwitchesCannotBeRead(t *testing.T) {
	e := newEnv(t)
	de := e.node("de1", "DE", true)
	fresh := e.now.Add(-time.Hour)
	e.putSites(de, fresh, "done", true, map[string]string{"spotify": verdictGeoBlocked, "youtube": verdictAvailable})
	e.putRegion(de, fresh, "NL", map[string]string{"chatgpt": "no"})
	e.putSpeed(de, fresh, "done", 412_300)
	if n := e.reach(de)[de]; n.Services[pagereach.YouTube].State != pagereach.Open || n.SeenCountry != "NL" {
		t.Fatalf("setup: %+v", n)
	}
	if _, err := e.st.W.ExecContext(context.Background(), `ALTER TABLE setting RENAME TO setting_hidden`); err != nil {
		t.Fatal(err)
	}
	out, err := e.svc.PageReach(context.Background(), []string{de})
	if err != nil {
		t.Fatal(err)
	}
	n, ok := out[de]
	if !ok {
		t.Fatal("the node is gone from the page because the switches could not be read")
	}
	if n.SeenCountry != "" || n.Services[pagereach.YouTube].State != pagereach.Unknown || n.Services[pagereach.ChatGPT].State != pagereach.Unknown || n.Services[pagereach.Spotify].State != pagereach.Unknown {
		t.Errorf("what the switches decide is told with the switches unknown: %+v", n)
	}
	if n.SpeedMbit == 0 {
		t.Errorf("the speed does not depend on the switches and is gone: %+v", n)
	}
}

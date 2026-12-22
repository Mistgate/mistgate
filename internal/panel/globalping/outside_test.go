package globalping

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/health"
	"github.com/mistgate/mistgate/internal/panel/protocols/builtin"
	panelvless "github.com/mistgate/mistgate/internal/panel/protocols/vless"
)

// countryHealth is a live node de1 with VLESS on 443 behind the real health module and the fake Globalping.
func countryHealth(t *testing.T, e *testEnv, clock *time.Time, roundTimeout time.Duration) *health.Service {
	t.Helper()
	ctx := ownerCtx()
	if _, err := e.st.W.ExecContext(ctx, `INSERT INTO node (id, name, address, provider, state, created_at, last_seen_at, last_connected_at)
		VALUES ('de1', 'de1', 'de1.example.com', 'hoster', 'active', 1, ?, ?)`, clock.Unix(), clock.Unix()); err != nil {
		t.Fatal(err)
	}
	reg := builtin.Registry()
	acc, err := access.New(e.st, e.v, reg, nil, nil, access.Config{SubscriptionBaseURL: "https://sub.example.com/k3xq/"})
	if err != nil {
		t.Fatal(err)
	}
	settings, _ := panelvless.New().DefaultSettings()
	p, err := acc.CreateProfile(ctx, connect.NewRequest(&adminv1.CreateProfileRequest{Protocol: "vless", Name: "v", SettingsJson: string(settings)}))
	if err != nil {
		t.Fatal(err)
	}
	in, err := acc.CreateInbound(ctx, connect.NewRequest(&adminv1.CreateInboundRequest{ProfileId: p.Msg.Profile.Id, NodeId: "de1", PortOverride: 443}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.W.ExecContext(ctx, `UPDATE inbound SET state='active' WHERE id=?`, in.Msg.Inbound.Id); err != nil {
		t.Fatal(err)
	}
	return health.New(e.st, e.v, reg, liveFleet{}, health.Config{
		Country: e.svc.Country, Now: func() time.Time { return *clock }, Log: slog.New(slog.NewTextHandler(e.logs, nil)),
		SnapshotTTL: time.Nanosecond, StartGrace: time.Nanosecond, CountryRoundTimeout: roundTimeout,
		Resolve: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("203.0.113.10")}, nil
		},
	})
}

// countryRounds runs two country rounds of a node whose ping answers as icmp says and whose port connects as tcp says, and
// returns the stored verdicts and the open country alerts.
func countryRounds(t *testing.T, e *testEnv, roundTimeout time.Duration) (verdicts, alerts string) {
	t.Helper()
	clock := e.now
	hs := countryHealth(t, e, &clock, roundTimeout)
	e.enable("")
	for range 2 {
		if !hs.CountryTick(context.Background()) {
			t.Fatal("no round")
		}
		hs.ReconcileCountry(context.Background())
		clock = clock.Add(16 * time.Minute)
	}
	rows, err := e.st.RecentCountryChecks(context.Background(), 4, 5, "de1")
	if err != nil {
		t.Fatal(err)
	}
	var v, a []string
	for _, r := range rows {
		v = append(v, r.Verdict)
	}
	list, err := e.st.ActiveAlerts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, al := range list {
		if al.Kind == "country_blocked" {
			a = append(a, al.Params["verdict"])
		}
	}
	return strings.Join(v, ","), strings.Join(a, ",")
}

// Trouble of Globalping never reads as a block of a healthy node, and a real block is still seen in two rounds.
func TestCountryVerdictsUnderGlobalpingTrouble(t *testing.T) {
	// reads breaks the GETs of the TCP measurements (m3 of the first round, m6 of the second): the first n of each, -1 all
	badReads := func(e *testEnv, n int) {
		inner := e.fake.client()
		reads := map[string]int{}
		e.svc.cfg.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if id := strings.TrimPrefix(r.URL.Path, "/v1/measurements/"); r.Method == http.MethodGet && (id == "m3" || id == "m6") {
				if reads[id]++; n < 0 || reads[id] <= n {
					return &http.Response{StatusCode: 502, Header: http.Header{}, Body: http.NoBody, Request: r}, nil
				}
			}
			return inner.Transport.RoundTrip(r)
		})}
	}
	for _, tc := range []struct {
		name             string
		icmp, tcp        bool
		timeout          time.Duration
		trouble          func(e *testEnv)
		verdicts, alerts string
	}{
		{name: "healthy", icmp: true, tcp: true, verdicts: "ok,ok"},
		{name: "a real TCP block", icmp: true, verdicts: "tcp_blocked,tcp_blocked", alerts: "tcp_blocked"},
		{name: "a real block", verdicts: "blocked,blocked", alerts: "blocked"},
		{name: "the round ends before TCP", icmp: true, tcp: true, timeout: 700 * time.Millisecond,
			trouble: func(e *testEnv) { e.fake.keepNodeTCP = true }, verdicts: "unknown,unknown"},
		{name: "the round ends before TCP of a node that ignores ping", tcp: true, timeout: 700 * time.Millisecond,
			trouble: func(e *testEnv) { e.fake.keepNodeTCP = true }, verdicts: "unknown,unknown"},
		{name: "one failed read", icmp: true, tcp: true, trouble: func(e *testEnv) { badReads(e, 1) }, verdicts: "ok,ok"},
		{name: "one failed read of a blocked node", icmp: true, trouble: func(e *testEnv) { badReads(e, 1) },
			verdicts: "tcp_blocked,tcp_blocked", alerts: "tcp_blocked"},
		{name: "the reads keep failing", icmp: true, tcp: true, trouble: func(e *testEnv) { badReads(e, -1) }, verdicts: "unknown,unknown"},
		{name: "the TCP test breaks inside the probes", icmp: true, tcp: true,
			trouble: func(e *testEnv) { e.fake.failTCP = map[int]bool{0: true, 1: true, 2: true, 3: true} }, verdicts: "unknown,unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.fake.icmp["203.0.113.10"], e.fake.tcp["203.0.113.10:443"] = tc.icmp, tc.tcp
			if tc.trouble != nil {
				tc.trouble(e)
			}
			timeout := tc.timeout
			if timeout == 0 {
				timeout = 5 * time.Second
			}
			v, a := countryRounds(t, e, timeout)
			if v != tc.verdicts || a != tc.alerts {
				t.Errorf("verdicts %q alerts %q, want %q %q", v, a, tc.verdicts, tc.alerts)
			}
		})
	}
}

// A wait Globalping names is cut at a day, and switching the integration off forgets it.
func TestCountryHoldEndsWithTheSwitch(t *testing.T) {
	for name, off := range map[string]func(*testEnv) error{
		"disconnect": func(e *testEnv) error {
			_, err := (rpc{e.svc}).DisconnectGlobalping(ownerCtx(), connect.NewRequest(&adminv1.DisconnectGlobalpingRequest{}))
			return err
		},
		"switched off": func(e *testEnv) error {
			_, err := e.update(&adminv1.UpdateGlobalpingRequest{Enabled: ptr(false)})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.fake.rateLimited = true
			clock := e.now
			hs := countryHealth(t, e, &clock, 5*time.Second)
			e.enable("")
			hs.CountryTick(context.Background())
			if v, err := e.st.Setting(context.Background(), health.CountryHoldSetting); err != nil || v == "" {
				t.Fatalf("no hold: %q %v", v, err)
			}
			if err := off(e); err != nil {
				t.Fatal(err)
			}
			if v, _ := e.st.Setting(context.Background(), health.CountryHoldSetting); v != "" {
				t.Errorf("the hold stays: %q", v)
			}
		})
	}
}

func TestRetryResetIsCapped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-RateLimit-Reset", "99999999999")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	_, err := (&client{hc: srv.Client(), base: srv.URL}).get(context.Background(), "m1")
	var ae *apiError
	if !errors.As(err, &ae) || ae.Reset != 24*time.Hour {
		t.Fatalf("err = %v, reset = %v", err, ae)
	}
}

// refusing answers 400 to a measurement of the address, as Globalping does for a private or a listed one.
func refusing(e *testEnv, addresses ...string) {
	inner := e.fake.client()
	e.svc.cfg.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost && r.GetBody != nil {
			b, _ := r.GetBody()
			raw, _ := io.ReadAll(b)
			for _, a := range addresses {
				if strings.Contains(string(raw), `"target":"`+a+`"`) {
					return &http.Response{StatusCode: 400, Header: http.Header{}, Request: r,
						Body: io.NopCloser(strings.NewReader(`{"error":{"type":"validation_error"}}`))}, nil
				}
			}
		}
		return inner.Transport.RoundTrip(r)
	})}
}

func TestOneRefusedTargetDoesNotEndTheRound(t *testing.T) {
	targets := []health.CountryTarget{{Key: "nl1", IP: "203.0.113.66", Ports: []uint16{443}}, {Key: "de1", IP: "203.0.113.10", Ports: []uint16{443}}}
	e := newEnv(t)
	e.enable("")
	e.fake.icmp["203.0.113.10"], e.fake.tcp["203.0.113.10:443"] = true, true
	refusing(e, "203.0.113.66")
	obs, err := e.source().Measure(context.Background(), round(targets...))
	if err != nil || !slices.Equal(obs.Refused, []string{"nl1"}) {
		t.Fatalf("refused %v err %v", obs.Refused, err)
	}
	if len(obs.Probes) == 0 || !obs.Probes[0].Nodes["de1"].Complete || !obs.Probes[0].Nodes["de1"].ICMPOK {
		t.Fatalf("de1 was not measured: %+v", obs)
	}
	// every one of several refused is trouble of the source, not of the addresses
	refusing(e, "203.0.113.66", "203.0.113.10")
	if _, err := e.source().Measure(context.Background(), round(targets...)); err == nil {
		t.Error("a round in which every target is refused reports no error")
	}
}

// A measurement that cannot be read costs its own node the round, however slow the others are.
func TestOneUnreadableMeasurementDoesNotEndTheRound(t *testing.T) {
	e := newEnv(t)
	e.enable("")
	e.fake.icmp["203.0.113.10"], e.fake.tcp["203.0.113.10:443"] = true, true
	inner := e.fake.client()
	broken, reads := map[string]bool{}, 0
	e.svc.cfg.HTTPClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		answer := func(status int, body string) (*http.Response, error) {
			return &http.Response{StatusCode: status, Header: http.Header{}, Request: r, Body: io.NopCloser(strings.NewReader(body))}, nil
		}
		id := path.Base(r.URL.Path)
		if r.Method == http.MethodGet && broken[id] {
			reads++
			return answer(502, "{}")
		}
		if r.Method == http.MethodGet && len(broken) > 0 && reads <= maxBadReads { // the others finish after the last bad read
			return answer(200, `{"id":"`+id+`","status":"in-progress"}`)
		}
		toBroken := false
		if r.Method == http.MethodPost && r.GetBody != nil {
			b, _ := r.GetBody()
			raw, _ := io.ReadAll(b)
			toBroken = strings.Contains(string(raw), `"target":"203.0.113.66"`)
		}
		resp, err := inner.Transport.RoundTrip(r)
		if err != nil || !toBroken {
			return resp, err
		}
		raw, _ := io.ReadAll(resp.Body)
		var c created
		if err := json.Unmarshal(raw, &c); err != nil {
			return nil, err
		}
		broken[c.ID] = true
		return answer(resp.StatusCode, string(raw))
	})}
	obs, err := e.source().Measure(context.Background(), round(health.CountryTarget{Key: "nl1", IP: "203.0.113.66"},
		health.CountryTarget{Key: "de1", IP: "203.0.113.10", Ports: []uint16{443}}))
	if err != nil || len(broken) != 1 || len(obs.Probes) == 0 {
		t.Fatalf("err %v, broken %v, %d probes", err, broken, len(obs.Probes))
	}
	if n := obs.Probes[0].Nodes; !n["de1"].Complete || n["nl1"].Complete {
		t.Fatalf("nodes = %+v", n)
	}
}

func TestProbeNamesAreClipped(t *testing.T) {
	e := newEnv(t)
	e.enable("")
	e.fake.probes[0].Network, e.fake.probes[0].City = strings.Repeat("n", 500), strings.Repeat("c", 500)
	obs, err := e.source().Measure(context.Background(), round(health.CountryTarget{Key: "de1", IP: "203.0.113.10"}))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range obs.Probes {
		if len(p.Network) > 64 || len(p.City) > 64 {
			t.Fatalf("network %d city %d bytes", len(p.Network), len(p.City))
		}
	}
}

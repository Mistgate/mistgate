package agent

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/node/doctor"
	"github.com/mistgate/mistgate/internal/node/engine"
	"github.com/mistgate/mistgate/internal/node/unit"
	"github.com/mistgate/mistgate/internal/plugin"
)

// testDoctorEnv points the doctor at an empty fake root with no commands and canned answers, so agent tests
// never read the machine they run on and behave the same on Windows and Linux.
func testDoctorEnv(t *testing.T) func(doctor.Env) doctor.Env {
	root := t.TempDir()
	no := errors.New("not in tests")
	return func(e doctor.Env) doctor.Env {
		e.Root, e.Unsupported = root, ""
		e.Run = func(context.Context, string, ...string) ([]byte, error) { return nil, no }
		e.LookPath = func(string) (string, error) { return "", no }
		e.Statfs = func(string) (doctor.FSStat, error) {
			return doctor.FSStat{BlockSize: 1 << 20, Blocks: 100000, Bfree: 50000, Bavail: 50000, Files: 1000, Ffree: 900}, nil
		}
		e.Dial = func(context.Context, string, string) error { return no }
		e.Lookup = func(context.Context, string) error { return nil }
		e.LookupVia = func(context.Context, string, string) error { return nil }
		e.ServedCert = func(context.Context, string, string) (*x509.Certificate, error) { return nil, no }
		e.Docker = func(context.Context) ([]doctor.Container, error) { return nil, no }
		e.Readlink = func(string) (string, error) { return "", no }
		return e
	}
}

func nextDoctor(t *testing.T, h *harness) *pb.DoctorReport {
	t.Helper()
	select {
	case r := <-h.panel.doctors:
		return r
	case <-time.After(8 * time.Second):
		t.Fatal("no DoctorReport")
		return nil
	}
}

func resultIDs(r *pb.DoctorReport) string {
	var ids []string
	for _, x := range r.Results {
		ids = append(ids, x.Id)
	}
	return strings.Join(ids, ",")
}

func TestDoctorEnvUsesConfiguredSecurityUpdatesLauncher(t *testing.T) {
	launches := 0
	h := newHarness(t, harnessOpts{noStart: true, cfg: func(c *Config) {
		c.SecurityUpdatesLauncher = func(context.Context) error { launches++; return nil }
	}})
	env := h.a.doctorEnv()
	if env.LaunchSecurityUpdates == nil {
		t.Fatal("doctor env has no security updates launcher")
	}
	if err := env.LaunchSecurityUpdates(context.Background()); err != nil || launches != 1 {
		t.Fatalf("launcher call: err=%v launches=%d", err, launches)
	}
}

func TestHelloAdvertisesTheDoctor(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	hello := <-h.panel.hellos
	found := false
	for _, c := range hello.Capabilities {
		found = found || c == "doctor/1"
	}
	if !found {
		t.Fatalf("Hello.capabilities = %v", hello.Capabilities)
	}
}

func TestHelloAdvertisesUnitRefreshOnlyWithLauncher(t *testing.T) {
	for _, tc := range []struct {
		name     string
		launcher bool
	}{
		{"without launcher", false},
		{"with launcher", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, harnessOpts{cfg: func(c *Config) {
				if tc.launcher {
					c.UnitRefreshLauncher = func(context.Context, func()) error { return nil }
				}
			}})
			hello := <-h.panel.hellos
			found := false
			for _, c := range hello.Capabilities {
				found = found || c == agentcap.UnitRefresh
			}
			if found != tc.launcher {
				t.Fatalf("unit-refresh capability present=%v, want %v; capabilities=%v", found, tc.launcher, hello.Capabilities)
			}
		})
	}
}

func TestRefreshUnitCommandResultFollowsQueueAndPrecedesRestart(t *testing.T) {
	var h *harness
	queued := make(chan struct{})
	restarted := make(chan struct{})
	release := make(chan struct{})
	h = newHarness(t, harnessOpts{cfg: func(c *Config) {
		c.UnitGen = 2
		c.UnitUnderSystemd = true
		c.UnitRefreshLauncher = func(ctx context.Context, afterQueue func()) error {
			close(queued)
			afterQueue()
			select {
			case <-release:
				close(restarted)
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}})
	h.waitConnected()
	h.panel.send(&pb.ConnectResponse{Message: &pb.ConnectResponse_ApplyFix{ApplyFix: &pb.ApplyFix{
		RequestId: "req_refresh", FixId: doctor.FixRefreshUnit,
	}}})
	result := h.panel.nextCmd()
	if result.RequestId != "req_refresh" || !result.Ok || result.Params["unit_gen"] != "2" || result.Params["target"] != strconv.Itoa(unit.Generation) ||
		!strings.Contains(result.Detail, "started") || strings.Contains(result.Detail, "would start") {
		t.Fatalf("refresh result after queue: %+v", result)
	}
	select {
	case <-queued:
	default:
		t.Fatal("systemd-run had not queued the helper before the CommandResult")
	}
	select {
	case <-restarted:
		t.Fatal("the helper restarted the service before the CommandResult was released")
	default:
	}
	close(release)
	select {
	case <-restarted:
	case <-time.After(time.Second):
		t.Fatal("the queued helper did not restart after the ack gate opened")
	}
}

func TestRefreshUnitPreflightErrorIsCodedBeforeAck(t *testing.T) {
	h := newHarness(t, harnessOpts{cfg: func(c *Config) {
		c.UnitGen = 2
		c.UnitUnderSystemd = true
		c.UnitRefreshLauncher = func(context.Context, func()) error { return unit.ErrPreflight }
	}})
	h.waitConnected()
	h.panel.send(&pb.ConnectResponse{Message: &pb.ConnectResponse_ApplyFix{ApplyFix: &pb.ApplyFix{
		RequestId: "req_refresh_preflight", FixId: doctor.FixRefreshUnit,
	}}})
	result := h.panel.nextCmd()
	if result.RequestId != "req_refresh_preflight" || result.Ok || result.Error != doctor.ErrUnitRefreshInvalid {
		t.Fatalf("preflight result = %+v", result)
	}
}

func TestPeriodicDoctorReportIsUnsolicitedAndUnreliable(t *testing.T) {
	h := newHarness(t, harnessOpts{doctorFirst: 30 * time.Millisecond, doctorEvery: 60 * time.Millisecond})
	for i := 0; i < 2; i++ {
		r := nextDoctor(t, h)
		if r.RequestId != "" || r.Partial || r.Error != "" {
			t.Fatalf("report %d: %+v", i, r)
		}
		if got := resultIDs(r); got != strings.Join(doctor.CheckIDs(), ",") {
			t.Fatalf("a full report lists every check in order, got %s", got)
		}
		for _, x := range r.Results {
			if x.TitleKey != "doctor."+x.Id+".title" || x.MeasuredUnix == 0 || x.Status == pb.DoctorStatus_DOCTOR_STATUS_UNSPECIFIED {
				t.Errorf("bad result %+v", x)
			}
		}
	}
	if n := h.panel.badSeq.Load(); n != 0 {
		t.Errorf("%d DoctorReports carried a seq: they must not go through the reliable outbox", n)
	}
}

func TestNoReportBeforeTheFirstDelay(t *testing.T) {
	h := newHarness(t, harnessOpts{}) // default: 30 s after connect
	h.waitConnected()
	select {
	case r := <-h.panel.doctors:
		t.Fatalf("unsolicited report right after connect: %+v", r)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestStatusValuesMatchTheProto(t *testing.T) {
	for want, got := range map[pb.DoctorStatus]doctor.Status{
		pb.DoctorStatus_DOCTOR_STATUS_OK: doctor.OK, pb.DoctorStatus_DOCTOR_STATUS_WARN: doctor.Warn,
		pb.DoctorStatus_DOCTOR_STATUS_FAIL: doctor.Fail, pb.DoctorStatus_DOCTOR_STATUS_SKIP: doctor.Skip,
	} {
		if pb.DoctorStatus(got) != want {
			t.Errorf("doctor.%s = %d, proto %s = %d", got, got, want, want)
		}
	}
}

func TestRunDoctorEchoesTheRequest(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.waitConnected()
	h.panel.send(&pb.ConnectResponse{Message: &pb.ConnectResponse_RunDoctor{RunDoctor: &pb.RunDoctor{RequestId: "req_d1"}}})
	r := nextDoctor(t, h)
	if r.RequestId != "req_d1" || r.Partial || len(r.Results) != len(doctor.CheckIDs()) {
		t.Fatalf("%+v", r)
	}
	h.panel.send(&pb.ConnectResponse{Message: &pb.ConnectResponse_RunDoctor{RunDoctor: &pb.RunDoctor{RequestId: "req_d2", Checks: []string{"disk_space", "nope"}}}})
	r = nextDoctor(t, h)
	if r.RequestId != "req_d2" || !r.Partial || resultIDs(r) != "disk_space,nope" {
		t.Fatalf("%+v", r)
	}
	if u := r.Results[1]; u.Status != pb.DoctorStatus_DOCTOR_STATUS_SKIP || u.Detail != "unknown check" {
		t.Errorf("unknown id: %+v", u)
	}
	if r.Results[0].Status != pb.DoctorStatus_DOCTOR_STATUS_OK { // 50% used in the canned statfs
		t.Errorf("disk_space: %+v", r.Results[0])
	}
}

func TestClientIPv6SettingsChangeRerunsOnlyIPv6DoctorCheck(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "proc", "net"), 0o755); err != nil {
		t.Fatal(err)
	}
	global := "2a010db800000000000000000000abcd 02 40 00 80 eth0\n"
	if err := os.WriteFile(filepath.Join(root, "proc", "net", "if_inet6"), []byte(global), 0o644); err != nil {
		t.Fatal(err)
	}
	base := testDoctorEnv(t)
	h := newHarness(t, harnessOpts{doctorEnv: func(e doctor.Env) doctor.Env {
		e = base(e)
		e.Root = root
		return e
	}})
	h.waitConnected()

	if r := mustApply(t, h.panel, &pb.DesiredState{Revision: 1, Settings: &pb.NodeSettings{}}); r.Status != pb.ApplyStatus_APPLY_STATUS_APPLIED {
		t.Fatalf("initial settings apply: %+v", r)
	}
	if r := mustApply(t, h.panel, &pb.DesiredState{Revision: 2, BaseRevision: 1, Settings: &pb.NodeSettings{ClientIpv6Disabled: true}}); r.Status != pb.ApplyStatus_APPLY_STATUS_APPLIED {
		t.Fatalf("client IPv6 settings apply: %+v", r)
	}

	r := nextDoctor(t, h)
	if !r.Partial || resultIDs(r) != doctor.CheckIPv6 {
		t.Fatalf("settings change report should contain only ipv6: %+v", r)
	}
	if got := r.Results[0]; got.Status != pb.DoctorStatus_DOCTOR_STATUS_OK || got.Detail != "outbound IPv6 fails, IPv6 for clients is off: clients use IPv4" ||
		got.Params["connect"] != "failed" || got.Params["client_ipv6"] != "off" {
		t.Fatalf("IPv6 result after settings change: %+v", got)
	}

	// The panel can also change this setting while the agent is offline. HelloAck applies it before the first check.
	conns := h.panel.connCount()
	h.panel.settings.Store(&pb.NodeSettings{})
	h.panel.dropConn()
	eventually(t, func() bool { return h.panel.connCount() > conns }, "the agent reconnects")
	r = nextDoctor(t, h)
	if !r.Partial || resultIDs(r) != doctor.CheckIPv6 || r.Results[0].Status != pb.DoctorStatus_DOCTOR_STATUS_WARN ||
		r.Results[0].Params["suggest"] != "client_ipv6_off" {
		t.Fatalf("IPv6 result after offline setting change: %+v", r)
	}
}

// A RunDoctor while a run is on gets DoctorReport{error: busy}; the stream keeps working meanwhile.
func TestRunDoctorWhileBusy(t *testing.T) {
	in, release := make(chan struct{}), make(chan struct{})
	base := testDoctorEnv(t)
	opened := false
	h := newHarness(t, harnessOpts{doctorEnv: func(e doctor.Env) doctor.Env {
		e = base(e)
		e.Statfs = func(string) (doctor.FSStat, error) {
			if !opened {
				opened = true
				close(in)
			}
			<-release
			return doctor.FSStat{BlockSize: 1 << 20, Blocks: 100, Bfree: 50, Bavail: 50}, nil
		}
		return e
	}})
	h.waitConnected()
	h.panel.send(&pb.ConnectResponse{Message: &pb.ConnectResponse_RunDoctor{RunDoctor: &pb.RunDoctor{RequestId: "req_a", Checks: []string{"disk_space"}}}})
	<-in
	h.panel.send(&pb.ConnectResponse{Message: &pb.ConnectResponse_RunDoctor{RunDoctor: &pb.RunDoctor{RequestId: "req_b"}}})
	r := nextDoctor(t, h)
	if r.RequestId != "req_b" || r.Error != "busy" || len(r.Results) != 0 {
		t.Fatalf("second run: %+v", r)
	}
	// The stream is not blocked by the run that is still going: a Ping is answered.
	h.panel.send(&pb.ConnectResponse{Message: &pb.ConnectResponse_Ping{Ping: &pb.Ping{Nonce: 7}}})
	close(release)
	if r := nextDoctor(t, h); r.RequestId != "req_a" || len(r.Results) != 1 {
		t.Fatalf("first run: %+v", r)
	}
}

func TestApplyFixUnknownAndBadParams(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.waitConnected()
	for _, tc := range []struct {
		fix    string
		params map[string]string
		want   string
	}{
		{"rm -rf /", nil, "unknown_fix"},
		{"enable_ntp", nil, "unknown_fix"},
		{"restart_inbound", map[string]string{"inbound_id": "inb_none"}, "bad_params"},
		{"journald_vacuum", map[string]string{"x": "y"}, "bad_params"},
		{"journald_vacuum", nil, "unsupported_host"}, // the fake host has no Fixer
	} {
		h.panel.send(&pb.ConnectResponse{Message: &pb.ConnectResponse_ApplyFix{ApplyFix: &pb.ApplyFix{RequestId: "req_f", FixId: tc.fix, Params: tc.params}}})
		r := h.panel.nextCmd()
		if r.RequestId != "req_f" || r.Ok || r.Error != tc.want {
			t.Errorf("%s %v: %+v", tc.fix, tc.params, r)
		}
	}
}

// restart_inbound is the one fix that goes through the agent's worker; dry run first, then the real thing,
// then the partial re-check report.
func TestApplyFixRestartInbound(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.waitConnected()
	h.panel.push(fullState(1, inb("inb_1", 0, 0, cred("c1"))))
	h.panel.nextApply()
	applies := h.eng.applyCount("inb_1")

	fix := func(dry bool) *pb.CommandResult {
		h.panel.send(&pb.ConnectResponse{Message: &pb.ConnectResponse_ApplyFix{ApplyFix: &pb.ApplyFix{
			RequestId: "req_fix", FixId: "restart_inbound", DryRun: dry, Params: map[string]string{"inbound_id": "inb_1"},
		}}})
		return h.panel.nextCmd()
	}
	r := fix(true)
	if !r.Ok || r.RequestId != "req_fix" || r.Params["inbounds"] != "inb_1" || r.Params["disruptive"] != "1" || r.Detail == "" {
		t.Fatalf("dry run: %+v", r)
	}
	if h.eng.applyCount("inb_1") != applies {
		t.Fatal("a dry run restarted the inbound")
	}
	select {
	case rep := <-h.panel.doctors:
		t.Fatalf("a dry run sent a report: %+v", rep)
	case <-time.After(200 * time.Millisecond):
	}

	r = fix(false)
	if !r.Ok || r.Affected != 1 || r.Error != "" {
		t.Fatalf("real run: %+v", r)
	}
	eventually(t, func() bool { return h.eng.applyCount("inb_1") == applies+1 }, "inbound re-applied by the worker")
	rep := nextDoctor(t, h)
	if rep.RequestId != "" || !rep.Partial || resultIDs(rep) != "port_conflicts,cert_expiry" {
		t.Fatalf("re-check report: %+v", rep)
	}
}

func TestSamplesFeedTheRing(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.waitConnected()
	eventually(t, func() bool { return len(h.a.hostRing.Since(h.a.now(), time.Hour)) >= 3 }, "host samples in the ring")
	s := h.a.hostRing.Since(h.a.now(), time.Hour)
	if s[0].CPU != 12.5 || s[0].Softirq != 3 || s[0].Load1 != 0.5 { // fakeHost.Metrics
		t.Errorf("sample = %+v", s[0])
	}
}

func TestDoctorInboundsDescribeTheAppliedState(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.waitConnected()
	h.panel.push(fullState(1, inb("inb_1", 20000, 20100, cred("c1"))))
	h.panel.nextApply()
	got := h.a.doctorInbounds()
	if len(got) != 1 {
		t.Fatalf("%+v", got)
	}
	in := got[0]
	if in.ID != "inb_1" || in.Network != "udp" || in.Port != 443 || in.HopFrom != 20000 || in.HopTo != 20100 || !in.Enabled ||
		in.State != "running" || in.TLSMode != "self_signed" || in.ServerName != "example.com" || in.Egress != "direct" {
		t.Errorf("%+v", in)
	}
	if in.CertNotAfter.Unix() != 2000000000 { // what the fake engine reported at apply time
		t.Errorf("CertNotAfter = %v", in.CertNotAfter)
	}
	if in.TLSPort != 0 { // only hysteria2 has a readable TLS listener
		t.Errorf("TLSPort = %d for a fake protocol", in.TLSPort)
	}
}

// A REALITY inbound that shows a site chosen on its node has a name in its TLS block and no certificate mode: the doctor has no
// certificate to read (no TLS mode, no TLS port) and checks the target by that name.
func TestDoctorInboundsOfATargetSetOnTheNodeHaveNoCertificate(t *testing.T) {
	h := newHarness(t, harnessOpts{extra: map[string]engine.Factory{"vless": newFakeEngine("vless").factory()}})
	h.waitConnected()
	state := inb("v1", 0, 0, cred("c1"))
	state.Spec.Protocol = "vless"
	state.Spec.Listen = &pb.Listen{Network: "tcp", Port: 443}
	state.Spec.Tls = &pb.Tls{ServerName: "shop.example.com"}
	state.Spec.SettingsJson = `{"transport":"tcp","security":"reality","reality":{"target":"shop.example.com:443","server_names":["shop.example.com"]}}`
	h.panel.push(fullState(1, state))
	h.panel.nextApply()
	got := h.a.doctorInbounds()
	if len(got) != 1 || got[0].TLSMode != "" || got[0].TLSPort != 0 || got[0].RealityTarget != "shop.example.com:443" || got[0].RealityName != "shop.example.com" {
		t.Fatalf("doctor inbound = %+v, want no TLS mode or port and the target by its name", got)
	}
}

// The doctor is told about the UDP socket that TrustTunnel's HTTP/3 adds to the TCP listener, and only while h3 is on.
func TestDoctorInboundsCarryTheSideListenOfTrustTunnelHTTP3(t *testing.T) {
	h := newHarness(t, harnessOpts{extra: map[string]engine.Factory{"trusttunnel": newFakeEngine("trusttunnel").factory()}})
	h.waitConnected()
	state := inb("tt1", 0, 0, cred("c1"))
	state.Spec.Protocol = "trusttunnel"
	state.Spec.Listen = &pb.Listen{Network: "tcp", Port: 8443}
	state.Spec.Tls = &pb.Tls{Mode: pb.TlsMode_TLS_MODE_ACME_DOMAIN, ServerName: "example.com"}
	state.Spec.SettingsJson = `{"h3":true}`
	h.panel.push(fullState(1, state))
	h.panel.nextApply()
	got := h.a.doctorInbounds()
	if len(got) != 1 || got[0].Network != "tcp" || got[0].Port != 8443 || got[0].TLSPort != 8443 ||
		!reflect.DeepEqual(got[0].SideListens, []doctor.InboundListen{{Network: "udp", Port: 8443}}) {
		t.Fatalf("doctor inbound with h3 = %+v, want the UDP side listen and the certificate port", got)
	}

	off := inb("tt1", 0, 0, cred("c1"))
	off.Spec.Protocol = "trusttunnel"
	off.Spec.Listen = &pb.Listen{Network: "tcp", Port: 8443}
	off.Spec.Tls = state.Spec.Tls
	off.Spec.SettingsJson = `{"h3":false}`
	off.Spec.SpecVersion = 2
	h.panel.push(fullState(2, off))
	h.panel.nextApply()
	if got := h.a.doctorInbounds(); len(got) != 1 || len(got[0].SideListens) != 0 {
		t.Fatalf("doctor inbound without h3 = %+v, want no side listen", got)
	}
}

// An ACME certificate that arrives (or renews) after the last apply is judged by the live value the engine reports, for the
// inbounds whose certificate the doctor cannot read itself (design/vless.md section 7.3).
func TestDoctorInboundsTakeTheLiveCertificateExpiry(t *testing.T) {
	h := newHarness(t, harnessOpts{})
	h.eng.lateCert = true
	h.waitConnected()
	h.panel.push(fullState(1, inb("inb_1", 0, 0, cred("crd_a"))))
	h.panel.nextApply()
	if got := h.a.doctorInbounds()[0].CertNotAfter; !got.IsZero() {
		t.Fatalf("no certificate yet, the doctor sees %v", got)
	}
	h.eng.mu.Lock()
	h.eng.leaf = engine.CertInfo{PinSHA256: "bb", NotAfter: time.Unix(2100000000, 0)}
	h.eng.mu.Unlock()
	if got := h.a.doctorInbounds()[0].CertNotAfter; got.Unix() != 2100000000 {
		t.Fatalf("live expiry = %v, want 2100000000", got)
	}
}

func TestTLSPortOf(t *testing.T) {
	mk := func(proto, settings string, tls plugin.TLSMode) plugin.InboundSpec {
		return plugin.InboundSpec{Protocol: proto, Settings: json.RawMessage(settings), TLS: plugin.TLS{Mode: tls}}
	}
	for _, tc := range []struct {
		spec plugin.InboundSpec
		want int
	}{
		{mk("hysteria2", `{}`, plugin.TLSSelfSigned), 443}, // absent = 443
		{mk("hysteria2", ``, plugin.TLSSelfSigned), 443},   // no settings at all
		{mk("hysteria2", `{"masquerade":{"tcp_port":8443}}`, plugin.TLSAcmeDomain), 8443},
		{mk("hysteria2", `{"masquerade":{"tcp_port":0}}`, plugin.TLSSelfSigned), 0}, // 0 = no HTTPS listener
		{mk("hysteria2", `{"masquerade":{"tcp_port":-1}}`, plugin.TLSSelfSigned), 0},
		{mk("hysteria2", `not json`, plugin.TLSSelfSigned), 0},
		{mk("awg", `{}`, plugin.TLSSelfSigned), 0},
		{mk("hysteria2", `{}`, 0), 0},
		// VLESS: its own port with TLS; nothing readable behind REALITY, with the node's own site or another
		{func() plugin.InboundSpec {
			sp := mk("vless", `{"security":"tls"}`, plugin.TLSAcmeDomain)
			sp.Listen.Port = 8443
			return sp
		}(), 8443},
		{mk("vless", `{"security":"reality","reality":{"target":"self"}}`, plugin.TLSAcmeDomain), 0},
		{mk("vless", `{"security":"reality","reality":{"target":"www.example.org:443"}}`, 0), 0},
		{mk("vless", `not json`, plugin.TLSAcmeDomain), 0},
		// TrustTunnel: its TCP port serves the certificate, with or without HTTP/3 beside it
		{func() plugin.InboundSpec {
			sp := mk("trusttunnel", `{"h3":true}`, plugin.TLSAcmeDomain)
			sp.Listen = plugin.Listen{Network: "tcp", Port: 8443}
			return sp
		}(), 8443},
		{func() plugin.InboundSpec {
			sp := mk("trusttunnel", `{}`, plugin.TLSSelfSigned)
			sp.Listen = plugin.Listen{Network: "tcp", Port: 443}
			return sp
		}(), 443},
		{mk("trusttunnel", `{}`, 0), 0},
	} {
		if got := tlsPortOf(tc.spec); got != tc.want {
			t.Errorf("%s %s mode %d: %d, want %d", tc.spec.Protocol, tc.spec.Settings, tc.spec.TLS.Mode, got, tc.want)
		}
	}
}

func TestDoctorReconnectWarpRunsOnWorker(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	w := newFakeWarp(&order{})
	a := &Agent{cfg: Config{Warp: w}, jobs: make(chan job)}
	done := make(chan struct{})
	go func() {
		a.worker(ctx)
		close(done)
	}()

	reconnected, err := a.doctorReconnectWarp(ctx)
	if err != nil || !reconnected || w.reconnectCount() != 1 {
		t.Fatalf("reconnected=%v calls=%d err=%v", reconnected, w.reconnectCount(), err)
	}
	cancel()
	<-done
}

// acmeErrors is a certificate source that says why a name has no certificate.
type acmeErrors struct{ engine.CertSource }

func (acmeErrors) LastError(string) string { return "no such host" }

// The doctor learns from the certificate source why an ACME name has no certificate.
func TestDoctorInboundCarriesTheACMEError(t *testing.T) {
	h := newHarness(t, harnessOpts{cfg: func(c *Config) { c.Certs = acmeErrors{} }})
	h.waitConnected()
	h.panel.push(fullState(1, inb("inb_1", 0, 0, cred("crd_a"))))
	h.panel.nextApply()
	if in := h.a.doctorInbounds(); len(in) != 1 || in[0].CertError != "no such host" {
		t.Fatalf("doctor inbounds: %+v", in)
	}
}

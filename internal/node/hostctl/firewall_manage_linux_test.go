//go:build linux

package hostctl

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeFirewallHost is a host with UFW (off or on, its policy and rules in files and a list, as ufw keeps them), sshd,
// firewalld and the rollback timer, all answered here: nothing on the machine running the tests is touched.
type fakeFirewallHost struct {
	t          *testing.T
	h          *linuxHost
	dir        string
	enabled    bool
	policy     string // ACCEPT | DROP | REJECT
	rules      []string
	sshdT      string // `sshd -T` output; "" = sshd cannot run
	firewalld  bool
	timer      bool   // the rollback timer is loaded
	script     string // what it would run
	failOn     string // a ufw command that fails
	failToo    string // and another one (an undo that fails as well)
	loseTimer  string // a ufw command after which the timer is gone (it ran out while enable worked)
	fireOnStop bool   // the timer fires just as it is stopped: its script runs
	log        []string
	fwd        *forwardFirewallFake // the host's nft and iptables (FORWARD): enabling UFW turns the FORWARD policy to DROP; nil = no such tools
}

func newFirewallHost(t *testing.T, enabled bool, policy string, rules ...string) *fakeFirewallHost {
	t.Helper()
	f := &fakeFirewallHost{t: t, dir: t.TempDir(), enabled: enabled, policy: policy, rules: rules, sshdT: "port 2222\n"}
	f.h = &linuxHost{
		log:         slog.New(slog.DiscardHandler),
		run:         f.run,
		ufwConf:     filepath.Join(f.dir, "ufw.conf"),
		ufwDefaults: filepath.Join(f.dir, "default-ufw"),
		sshdConfDir: filepath.Join(f.dir, "ssh"),
		inboundUDP:  []string{"8443", "20000:30000"},
		inboundTCP:  []string{"443"},
	}
	f.h.SetStateDir(filepath.Join(f.dir, "state"))
	if err := os.MkdirAll(filepath.Join(f.dir, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.writeFiles()
	return f
}

func (f *fakeFirewallHost) writeFiles() {
	on := "no"
	if f.enabled {
		on = "yes"
	}
	if err := os.WriteFile(f.h.ufwConf, []byte("ENABLED="+on+"\n"), 0o644); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(f.h.ufwDefaults, []byte("IPV6=yes\nDEFAULT_INPUT_POLICY=\""+f.policy+"\"\n"), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fakeFirewallHost) run(ctx context.Context, stdin string, name string, args ...string) ([]byte, error) {
	cmd := name + " " + strings.Join(args, " ")
	switch {
	case name == "nft" || name == "iptables" || name == "ip6tables":
		if f.fwd == nil {
			return nil, &exec.Error{Name: name, Err: exec.ErrNotFound}
		}
		return f.fwd.run(ctx, stdin, name, args...)
	case name == "sshd" || name == "/usr/sbin/sshd":
		if f.sshdT == "" {
			return []byte("sshd: no hostkeys"), errors.New("exit status 1")
		}
		return []byte(f.sshdT), nil
	case cmd == "systemctl is-active firewalld.service":
		if f.firewalld {
			return []byte("active\n"), nil
		}
		return []byte("inactive\n"), errors.New("exit status 3")
	case name == "firewall-cmd":
		return nil, &exec.Error{Name: name, Err: exec.ErrNotFound}
	case strings.HasPrefix(cmd, "systemctl show -p Listen"):
		return nil, errors.New("no socket")
	case cmd == "systemctl is-active "+firewallRollbackUnit+".timer":
		if f.timer {
			return []byte("active\n"), nil
		}
		return []byte("inactive\n"), errors.New("exit status 3")
	case cmd == "systemctl is-active "+firewallRollbackUnit+".service":
		return []byte("inactive\n"), errors.New("exit status 3")
	case strings.HasPrefix(cmd, "systemctl stop "+firewallRollbackUnit):
		f.log = append(f.log, "timer stop")
		if f.fireOnStop && f.timer {
			f.runScript()
		}
		f.timer = false
		return nil, nil
	case strings.HasPrefix(cmd, "systemctl reset-failed"):
		return nil, nil
	case name == "systemd-run" && slices.Contains(args, "--unit="+firewallRollbackUnit):
		f.log = append(f.log, "timer arm")
		f.timer, f.script = true, args[len(args)-1]
		return nil, nil
	}
	a, ok := ufwArgs(f.t, name, args)
	if !ok {
		return nil, fmt.Errorf("unexpected command %s", cmd)
	}
	u := strings.Join(a, " ")
	if u != "show added" {
		f.log = append(f.log, "ufw "+u)
	}
	if (f.failOn != "" && u == f.failOn) || (f.failToo != "" && u == f.failToo) {
		return []byte("ERROR: problem running iptables"), errors.New("exit status 1")
	}
	if f.loseTimer != "" && u == f.loseTimer {
		f.timer = false
	}
	switch {
	case u == "status":
		if f.enabled {
			return []byte("Status: active\n"), nil
		}
		return []byte("Status: inactive\n"), nil
	case u == "show added":
		lines := []string{"Added user rules (see 'ufw status' for running firewall):"}
		for _, r := range f.rules {
			lines = append(lines, "ufw "+r)
		}
		return []byte(strings.Join(lines, "\n")), nil
	case u == "--force enable":
		f.enabled = true
		f.setForwardPolicy("DROP") // DEFAULT_FORWARD_POLICY="DROP", UFW's default
	case u == "--force disable":
		f.enabled = false
		f.setForwardPolicy("ACCEPT")
	case len(a) == 3 && a[0] == "default" && a[2] == "incoming":
		f.policy = map[string]string{"allow": "ACCEPT", "deny": "DROP", "reject": "REJECT"}[a[1]]
	case len(a) == 4 && a[0] == "allow" && a[2] == "comment":
		f.rules = append(f.rules, fmt.Sprintf("allow %s comment '%s'", a[1], a[3]))
	case len(a) == 5 && a[0] == "delete" && a[3] == "comment":
		rule := fmt.Sprintf("allow %s comment '%s'", a[2], a[4])
		f.rules = slices.DeleteFunc(f.rules, func(r string) bool { return r == rule })
	default:
		return nil, fmt.Errorf("unexpected ufw %q", u)
	}
	f.writeFiles()
	return []byte("ok"), nil
}

func (f *fakeFirewallHost) has(rule string) bool { return slices.Contains(f.rules, rule) }

func (f *fakeFirewallHost) setForwardPolicy(p string) {
	if f.fwd != nil {
		f.fwd.ipv4 = strings.Replace(f.fwd.ipv4, "-P FORWARD ACCEPT", "-P FORWARD "+p, 1)
		f.fwd.ipv4 = strings.Replace(f.fwd.ipv4, "-P FORWARD DROP", "-P FORWARD "+p, 1)
	}
}

// withForwardTools gives the host nft and iptables whose FORWARD policy is ACCEPT until UFW closes.
func (f *fakeFirewallHost) withForwardTools() *forwardFirewallFake {
	f.fwd = &forwardFirewallFake{ipv4: "-P FORWARD ACCEPT\n", ipv6: "-P FORWARD ACCEPT\n", versions: map[string]string{"iptables": "iptables v1.8.9 (nf_tables)"}}
	return f.fwd
}

// runScript does what the rollback timer's script does, as the fake understands it.
func (f *fakeFirewallHost) runScript() {
	f.policy = map[bool]string{true: "ACCEPT", false: "DROP"}[strings.Contains(f.script, "default allow")]
	if strings.Contains(f.script, "--force disable") {
		f.enabled = false
	}
	f.writeFiles()
	if err := os.WriteFile(f.h.firewallFile(firewallRolledBackName), []byte("1800000000\n"), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func TestEnableFirewallArmsTheRollbackFirstThenOpensWhatIsNeededAndCloses(t *testing.T) {
	f := newFirewallHost(t, false, "ACCEPT", "allow 22/tcp") // the installer's own SSH rule
	ctx := context.Background()
	req := FirewallRequest{KeepTCP: []uint16{22}, Web80: true, Exceptions: []FirewallException{{Protocol: "tcp", From: 8000, To: 8010, Note: "home"}}}
	p, err := f.h.EnableFirewall(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if f.log[0] != "timer stop" || f.log[1] != "timer arm" {
		t.Fatalf("the rollback is not armed before UFW changes: %q", f.log)
	}
	if last := f.log[len(f.log)-2:]; last[0] != "ufw default deny incoming" || last[1] != "ufw --force enable" {
		t.Fatalf("UFW closed before the rules were in: %q", f.log)
	}
	for _, r := range []string{
		"allow 2222/tcp comment 'mistgate-node-guard-v1-tcp-2222'",
		"allow 80/tcp comment 'mistgate-node-guard-v1-tcp-80'",
		"allow 8000:8010/tcp comment 'mistgate-node-guard-v1-tcp-8000:8010'",
		"allow 443/tcp comment 'mistgate-node-managed-tcp-v1-443'",
		"allow 20000:30000/udp comment 'mistgate-node-managed-udp-v1-20000:30000'",
		"allow 22/tcp",
	} {
		if !f.has(r) {
			t.Errorf("missing %q in %q", r, f.rules)
		}
	}
	if slices.Contains(f.rules, "allow 22/tcp comment 'mistgate-node-guard-v1-tcp-22'") {
		t.Error("the owner's SSH rule was doubled")
	}
	if !strings.Contains(f.script, "ufw default allow incoming && ufw --force disable && date") {
		t.Errorf("rollback script %q", f.script)
	}
	st := f.h.FirewallState()
	if !st.Managed || st.PrevEnabled || st.PrevPolicy != "allow" || st.ArmedUntil < time.Now().Add(170*time.Second).Unix() || p.ArmedUntil != st.ArmedUntil {
		t.Fatalf("state %+v plan %+v", st, p)
	}
	if !slices.Equal(p.SSH, []uint16{22, 2222}) {
		t.Errorf("ssh %v", p.SSH)
	}
	if err := f.h.ConfirmFirewall(ctx, p.ArmedUntil+1); !errors.Is(err, ErrFirewallStale) || !f.timer {
		t.Fatalf("a confirm for another enable: %v timer=%v", err, f.timer)
	}
	if err := f.h.ConfirmFirewall(ctx, p.ArmedUntil); err != nil || f.timer || f.h.FirewallState().ArmedUntil != 0 {
		t.Fatalf("confirm: %v timer=%v state=%+v", err, f.timer, f.h.FirewallState())
	}
}

func TestEnableFirewallUndoesEverythingWhenAStepFails(t *testing.T) {
	f := newFirewallHost(t, false, "ACCEPT", "deny 3306/tcp")
	f.failOn = "--force enable"
	if _, err := f.h.EnableFirewall(context.Background(), FirewallRequest{}); err == nil {
		t.Fatal("no error")
	}
	if f.enabled || f.policy != "ACCEPT" || f.timer || f.h.FirewallState().Managed {
		t.Fatalf("not undone: enabled=%v policy=%s timer=%v state=%+v", f.enabled, f.policy, f.timer, f.h.FirewallState())
	}
	if slices.ContainsFunc(f.rules, func(r string) bool { return strings.Contains(r, ufwGuardCommentPrefix) }) || !f.has("deny 3306/tcp") {
		t.Fatalf("rules after undo: %q", f.rules)
	}

	t.Run("the window ran out before closing", func(t *testing.T) {
		f := newFirewallHost(t, false, "ACCEPT")
		f.loseTimer = "allow 2222/tcp comment mistgate-node-guard-v1-tcp-2222"
		if _, err := f.h.EnableFirewall(context.Background(), FirewallRequest{}); err == nil {
			t.Fatal("no error")
		}
		if f.enabled || f.policy != "ACCEPT" || slices.Contains(f.log, "ufw default deny incoming") {
			t.Fatalf("closed without a rollback: %q", f.log)
		}
	})
	t.Run("the undo fails too", func(t *testing.T) {
		f := newFirewallHost(t, false, "ACCEPT")
		f.failOn, f.failToo = "--force enable", "default allow incoming"
		if _, err := f.h.EnableFirewall(context.Background(), FirewallRequest{}); err == nil {
			t.Fatal("no error")
		}
		// policy is still deny: the timer and the armed state must stay for the rollback to put it back
		if st := f.h.FirewallState(); !f.timer || !st.Managed || st.ArmedUntil == 0 {
			t.Fatalf("the safety net was taken away: timer=%v state=%+v", f.timer, st)
		}
		f.failOn, f.failToo = "", ""
		f.timer = false
		f.runScript()
		if err := f.h.SyncFirewallGuard(context.Background(), false); err != nil || f.h.FirewallState().Managed {
			t.Fatalf("sweep after the rollback: %v %+v", err, f.h.FirewallState())
		}
	})
}

func TestConfirmThatMeetsTheFiringTimerReportsTheRollback(t *testing.T) {
	f := newFirewallHost(t, false, "ACCEPT")
	ctx := context.Background()
	if _, err := f.h.EnableFirewall(ctx, FirewallRequest{}); err != nil {
		t.Fatal(err)
	}
	f.fireOnStop = true
	if err := f.h.ConfirmFirewall(ctx, 0); !errors.Is(err, ErrFirewallRolledBack) {
		t.Fatalf("confirm: %v", err)
	}
	if f.enabled || f.policy != "ACCEPT" || f.h.FirewallState().Managed || f.h.FirewallState().RolledBack != 1800000000 {
		t.Fatalf("enabled=%v policy=%s state=%+v", f.enabled, f.policy, f.h.FirewallState())
	}
}

func TestSSHDenialsInEveryFormUFWPrints(t *testing.T) {
	ssh := []uint16{22, 2222}
	for line, want := range map[string]string{
		"ufw deny 22/tcp":                                    "anywhere",
		"ufw reject 2000:3000/tcp":                           "anywhere",
		"ufw deny 22":                                        "anywhere",
		"ufw deny proto tcp to any port 80,2222":             "anywhere",
		"ufw deny OpenSSH":                                   "anywhere",
		"ufw insert 1 deny in from any to any app OpenSSH":   "anywhere",
		"ufw deny from 203.0.113.7":                          "listed",
		"ufw deny from 203.0.113.0/24 to any port 22":        "listed",
		"ufw deny 22/udp":                                    "",
		"ufw deny from 10.0.0.1 port 22 to any port 443":     "",
		"ufw allow 22/tcp":                                   "",
		"ufw deny out 22/tcp":                                "",
		"ufw deny 8443/tcp comment 'mistgate-node-guard-v1'": "",
	} {
		denials, anywhere := sshDenials([]string{line}, ssh)
		got := ""
		if anywhere {
			got = "anywhere"
		} else if len(denials) > 0 {
			got = "listed"
		}
		if got != want {
			t.Errorf("%q: %q, want %q", line, got, want)
		}
	}
}

func TestInboundSyncLeavesAPortTheGuardHolds(t *testing.T) {
	f := newFirewallHost(t, true, "ACCEPT")
	ctx := context.Background()
	if _, err := f.h.EnableFirewall(ctx, FirewallRequest{}); err != nil {
		t.Fatal(err)
	}
	// a profile now listens on the SSH port: UFW would retag the guard rule as an inbound one
	if err := f.h.SyncInboundPorts(ctx, nil, []uint16{443, 2222}); err != nil {
		t.Fatal(err)
	}
	if f.has("allow 2222/tcp comment 'mistgate-node-managed-tcp-v1-2222'") || !f.has("allow 2222/tcp comment 'mistgate-node-guard-v1-tcp-2222'") {
		t.Fatalf("rules %q", f.rules)
	}
}

func TestInboundSyncRetagsTheSSHRuleItOwnedInsteadOfDeletingIt(t *testing.T) {
	// the profile on the SSH port was there first, so its rule is the one that keeps SSH open
	f := newFirewallHost(t, true, "ACCEPT", "allow 2222/tcp comment 'mistgate-node-managed-tcp-v1-2222'")
	f.h.inboundTCP = []string{"443", "2222"}
	ctx := context.Background()
	if _, err := f.h.EnableFirewall(ctx, FirewallRequest{}); err != nil {
		t.Fatal(err)
	}
	if f.has("allow 2222/tcp comment 'mistgate-node-guard-v1-tcp-2222'") {
		t.Fatalf("doubled: %q", f.rules)
	}
	if err := f.h.SyncInboundPorts(ctx, nil, []uint16{443}); err != nil { // the profile is gone
		t.Fatal(err)
	}
	if slices.Contains(f.log, "ufw delete allow 2222/tcp comment mistgate-node-managed-tcp-v1-2222") {
		t.Fatalf("SSH rule deleted: %q", f.log)
	}
	if !slices.Contains(f.log, "ufw allow 2222/tcp comment mistgate-node-guard-v1-tcp-2222") {
		t.Fatalf("not retagged: %q", f.log)
	}
}

func TestPlanFirewallRefusesWhatItMustNotTouch(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		f    func() *fakeFirewallHost
		want string
	}{
		"firewalld": {func() *fakeFirewallHost { f := newFirewallHost(t, false, "ACCEPT"); f.firewalld = true; return f }, "firewalld"},
		"closed":    {func() *fakeFirewallHost { return newFirewallHost(t, true, "DROP") }, "already_closed"},
		"no sshd": {func() *fakeFirewallHost {
			f := newFirewallHost(t, false, "ACCEPT")
			f.sshdT = "" // and no sshd_config: the firewall does not guess 22
			return f
		}, "no_ssh_port"},
		"ssh denied": {func() *fakeFirewallHost { return newFirewallHost(t, false, "ACCEPT", "deny 2222/tcp") }, "ssh_denied"},
		"no ufw": {func() *fakeFirewallHost {
			f := newFirewallHost(t, false, "ACCEPT")
			f.h.ufwConf = filepath.Join(f.dir, "missing.conf")
			return f
		}, "no_ufw"},
	} {
		t.Run(name, func(t *testing.T) {
			f := c.f()
			p, err := f.h.PlanFirewall(ctx, FirewallRequest{})
			if err != nil || p.Refusal != c.want {
				t.Fatalf("plan %+v err %v, want refusal %s", p, err, c.want)
			}
			if _, err := f.h.EnableFirewall(ctx, FirewallRequest{}); !errors.Is(err, ErrFirewallRefused) || f.timer {
				t.Fatalf("enable: %v timer=%v", err, f.timer)
			}
		})
	}
}

func TestPlanFirewallListsTheOwnersRulesAndWhichOnesGetInTheWay(t *testing.T) {
	f := newFirewallHost(t, true, "ACCEPT", "deny 8443/udp", "allow 5432/tcp")
	p, err := f.h.PlanFirewall(context.Background(), FirewallRequest{})
	if err != nil || p.Refusal != "" {
		t.Fatalf("plan %+v %v", p, err)
	}
	if !slices.Equal(p.Foreign, []string{"allow 5432/tcp", "deny 8443/udp"}) || !slices.Equal(p.Conflicts, []string{"deny 8443/udp"}) {
		t.Fatalf("foreign %q conflicts %q", p.Foreign, p.Conflicts)
	}
}

func TestARollbackThatRanOrALostTimerEndsManagement(t *testing.T) {
	ctx := context.Background()
	t.Run("the timer ran", func(t *testing.T) {
		f := newFirewallHost(t, false, "ACCEPT")
		if _, err := f.h.EnableFirewall(ctx, FirewallRequest{}); err != nil {
			t.Fatal(err)
		}
		// what the timer's script does
		f.timer, f.enabled, f.policy = false, false, "ACCEPT"
		f.writeFiles()
		if err := os.WriteFile(f.h.firewallFile(firewallRolledBackName), []byte("1800000000\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := f.h.SyncFirewallGuard(ctx, false); err != nil {
			t.Fatal(err)
		}
		if st := f.h.FirewallState(); st.Managed || st.RolledBack != 1800000000 {
			t.Fatalf("state %+v", st)
		}
		if err := f.h.ConfirmFirewall(ctx, 0); !errors.Is(err, ErrFirewallRolledBack) {
			t.Fatalf("confirm after the rollback: %v", err)
		}
	})
	t.Run("a reboot took the timer", func(t *testing.T) {
		f := newFirewallHost(t, false, "ACCEPT")
		if _, err := f.h.EnableFirewall(ctx, FirewallRequest{}); err != nil {
			t.Fatal(err)
		}
		st := f.h.FirewallState()
		st.ArmedUntil = time.Now().Add(-time.Minute).Unix()
		if err := f.h.saveFirewallState(st); err != nil {
			t.Fatal(err)
		}
		f.timer = false
		if err := f.h.SyncFirewallGuard(ctx, false); err != nil {
			t.Fatal(err)
		}
		if f.enabled || f.policy != "ACCEPT" || f.h.FirewallState().Managed || f.h.FirewallState().RolledBack == 0 {
			t.Fatalf("not rolled back: enabled=%v policy=%s state=%+v", f.enabled, f.policy, f.h.FirewallState())
		}
	})
}

func TestDisableFirewallPutsBackWhatWasThereAndKeepsTheOwnersRules(t *testing.T) {
	f := newFirewallHost(t, true, "ACCEPT", "allow 5432/tcp")
	ctx := context.Background()
	if _, err := f.h.EnableFirewall(ctx, FirewallRequest{Exceptions: []FirewallException{{Protocol: "udp", From: 51820, To: 51820}}}); err != nil {
		t.Fatal(err)
	}
	if err := f.h.ConfirmFirewall(ctx, 0); err != nil {
		t.Fatal(err)
	}
	// a restore that fails keeps SSH open and the state, for another try
	f.failOn = "default allow incoming"
	if err := f.h.DisableFirewall(ctx); err == nil || !f.has("allow 2222/tcp comment 'mistgate-node-guard-v1-tcp-2222'") || !f.h.FirewallState().Managed {
		t.Fatalf("failed disable: %v rules %q state %+v", err, f.rules, f.h.FirewallState())
	}
	f.failOn = ""
	if err := f.h.DisableFirewall(ctx); err != nil {
		t.Fatal(err)
	}
	if !f.enabled || f.policy != "ACCEPT" || f.h.FirewallState().Managed {
		t.Fatalf("enabled=%v policy=%s state=%+v", f.enabled, f.policy, f.h.FirewallState())
	}
	if slices.ContainsFunc(f.rules, func(r string) bool { return strings.Contains(r, ufwGuardCommentPrefix) }) || !f.has("allow 5432/tcp") {
		t.Fatalf("rules %q", f.rules)
	}
	if err := f.h.DisableFirewall(ctx); !errors.Is(err, ErrFirewallNotManaged) {
		t.Fatalf("second disable: %v", err)
	}
}

func TestFirewallExceptionsFollowTheOwnerAndTheSSHPort(t *testing.T) {
	f := newFirewallHost(t, false, "ACCEPT")
	ctx := context.Background()
	if _, err := f.h.EnableFirewall(ctx, FirewallRequest{Exceptions: []FirewallException{{Protocol: "tcp", From: 9000, To: 9000}}}); err != nil {
		t.Fatal(err)
	}
	if err := f.h.ConfirmFirewall(ctx, 0); err != nil {
		t.Fatal(err)
	}
	f.failOn = "allow 51820/udp comment mistgate-node-guard-v1-udp-51820"
	if err := f.h.SetFirewallExceptions(ctx, []FirewallException{{Protocol: "udp", From: 51820, To: 51820}}); err == nil ||
		f.h.FirewallState().Exceptions[0].From != 9000 {
		t.Fatalf("a failed change was stored: %v %+v", err, f.h.FirewallState())
	}
	f.failOn = ""
	if err := f.h.SetFirewallExceptions(ctx, []FirewallException{{Protocol: "udp", From: 51820, To: 51820, Note: "wg"}}); err != nil {
		t.Fatal(err)
	}
	if f.has("allow 9000/tcp comment 'mistgate-node-guard-v1-tcp-9000'") || !f.has("allow 51820/udp comment 'mistgate-node-guard-v1-udp-51820'") {
		t.Fatalf("rules %q", f.rules)
	}
	// sshd moves to 2200: the next sweep opens it and closes the old one
	f.sshdT = "port 2200\n"
	f.h.guardKey = ""
	if err := f.h.SyncFirewallGuard(ctx, false); err != nil {
		t.Fatal(err)
	}
	if !f.has("allow 2200/tcp comment 'mistgate-node-guard-v1-tcp-2200'") || f.has("allow 2222/tcp comment 'mistgate-node-guard-v1-tcp-2222'") {
		t.Fatalf("rules %q", f.rules)
	}
	// sshd does not answer once: its rule stays, nothing is dropped on a guess
	f.sshdT = ""
	f.h.guardKey = ""
	if err := f.h.SyncFirewallGuard(ctx, false); err != nil || !f.has("allow 2200/tcp comment 'mistgate-node-guard-v1-tcp-2200'") {
		t.Fatalf("err %v rules %q", err, f.rules)
	}
	// the inbound sync does not take the guard's rules for the owner's
	owned, foreign, err := parseUFWRules("ufw allow 51820/udp comment 'mistgate-node-guard-v1-udp-51820'")
	if err != nil || len(owned) != 0 || len(foreign) != 0 {
		t.Fatalf("owned %v foreign %v err %v", owned, foreign, err)
	}
	if err := ValidateFirewallExceptions([]FirewallException{{Protocol: "icmp", From: 1, To: 1}}); err == nil {
		t.Error("an icmp exception passed")
	}
}

func TestEnableFirewallLetsMistgateForwardingThroughTheClosedUFW(t *testing.T) {
	ctx := context.Background()
	t.Run("a node that forwards", func(t *testing.T) {
		f := newFirewallHost(t, false, "ACCEPT")
		fake := f.withForwardTools()
		f.h.rly.desired, f.h.rly.hasDesired = []Forward{fwd("rly_test", "tcp", 8443, "203.0.113.20", 443)}, true
		f.h.rly.addrs = func() ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("203.0.113.10")}, nil }
		p, err := f.h.EnableFirewall(ctx, FirewallRequest{Forward: []string{"awg", "relay"}})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(p.Forward, []string{"awg", "relay"}) {
			t.Errorf("plan forward %v", p.Forward)
		}
		// UFW's FORWARD drop is open for the AWG interface, its replies and the current relay flow, and for nothing else
		for _, m := range []string{"awg-fwd", "awg-reply", "relay-tcp-8443-203-0-113-10-203-0-113-20-443-original", "relay-tcp-8443-203-0-113-10-203-0-113-20-443-reply"} {
			if !strings.Contains(fake.ipv4, forwardExceptionPrefix+m) {
				t.Errorf("no %s rule:\n%s", m, fake.ipv4)
			}
		}
		if strings.Contains(fake.ipv4, "-A FORWARD -j ACCEPT") || strings.Count(fake.ipv4, forwardExceptionPrefix) != 4 {
			t.Errorf("more than the doctor fix puts in:\n%s", fake.ipv4)
		}
		if !f.h.forwardStateEnabled() || !f.h.FirewallState().ForwardOwned {
			t.Fatalf("the exceptions are not kept for the sweep: state file %v, %+v", f.h.forwardStateEnabled(), f.h.FirewallState())
		}
		// a firewall reload that wipes them is repaired by the agent's sweep, as after the doctor fix
		fake.ipv4 = "-P FORWARD DROP\n"
		if err := f.h.ReassertForwardExceptions(ctx); err != nil || !strings.Contains(fake.ipv4, forwardExceptionPrefix+"awg-fwd") {
			t.Fatalf("reassert: %v\n%s", err, fake.ipv4)
		}
		if err := f.h.ConfirmFirewall(ctx, p.ArmedUntil); err != nil {
			t.Fatal(err)
		}
		// turning management off takes them away together with the closed UFW
		if err := f.h.DisableFirewall(ctx); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(fake.ipv4, forwardExceptionPrefix) || f.h.forwardStateEnabled() || f.h.FirewallState().ForwardOwned {
			t.Fatalf("the exceptions stayed after the disable (state %v):\n%s", f.h.forwardStateEnabled(), fake.ipv4)
		}
	})
	t.Run("a node that forwards nothing", func(t *testing.T) {
		f := newFirewallHost(t, false, "ACCEPT")
		fake := f.withForwardTools()
		if _, err := f.h.EnableFirewall(ctx, FirewallRequest{}); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(fake.ipv4, forwardExceptionPrefix) || f.h.forwardStateEnabled() || f.h.FirewallState().ForwardOwned {
			t.Fatalf("a forwarding exception without forwarded traffic:\n%s", fake.ipv4)
		}
		if len(fake.calls) != 0 {
			t.Errorf("the host's firewall tools were touched: %v", fake.calls)
		}
	})
	t.Run("exceptions the owner approved before stay", func(t *testing.T) {
		f := newFirewallHost(t, false, "ACCEPT")
		f.withForwardTools()
		if err := os.WriteFile(f.h.forwardStateFile, []byte("enabled\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := f.h.EnableFirewall(ctx, FirewallRequest{Forward: []string{"awg"}}); err != nil {
			t.Fatal(err)
		}
		if f.h.FirewallState().ForwardOwned {
			t.Fatal("the enable took the doctor fix's exceptions as its own")
		}
		if err := f.h.DisableFirewall(ctx); err != nil {
			t.Fatal(err)
		}
		if !f.h.forwardStateEnabled() {
			t.Fatal("the disable removed the exceptions of the doctor fix")
		}
	})
	t.Run("the forwarding fix fails", func(t *testing.T) {
		f := newFirewallHost(t, false, "ACCEPT")
		f.withForwardTools()
		inner := f.h.run
		f.h.run = func(ctx context.Context, stdin, name string, args ...string) ([]byte, error) {
			if name == "iptables" && len(args) > 2 && args[2] == "-N" {
				return []byte("boom"), errors.New("exit status 4")
			}
			return inner(ctx, stdin, name, args...)
		}
		if _, err := f.h.EnableFirewall(ctx, FirewallRequest{Forward: []string{"awg"}}); err == nil {
			t.Fatal("no error")
		}
		if f.enabled || f.policy != "ACCEPT" || f.h.FirewallState().Managed || f.h.forwardStateEnabled() {
			t.Fatalf("not undone: enabled=%v policy=%s state=%+v", f.enabled, f.policy, f.h.FirewallState())
		}
	})
}

// `sshd -T` reads the file: a port changed there and not restarted yet is not the one people log in on. The old port's rule
// goes only once nothing listens on it.
func TestGuardKeepsTheSSHPortStillListenedOn(t *testing.T) {
	f := newFirewallHost(t, false, "ACCEPT")
	f.h.procRoot = t.TempDir()
	if err := os.MkdirAll(filepath.Join(f.h.procRoot, "net"), 0o755); err != nil {
		t.Fatal(err)
	}
	listen := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(f.h.procRoot, "net", "tcp"), []byte("  sl  local_address rem_address   st\n"+body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	listen("   0: 00000000:08AE 00000000:0000 0A\n") // 2222
	ctx := context.Background()
	if _, err := f.h.EnableFirewall(ctx, FirewallRequest{}); err != nil {
		t.Fatal(err)
	}
	if err := f.h.ConfirmFirewall(ctx, 0); err != nil {
		t.Fatal(err)
	}
	sweep := func() {
		t.Helper()
		f.h.guardAt = time.Now().Add(-firewallGuardResync - time.Second)
		if err := f.h.SyncFirewallGuard(ctx, false); err != nil {
			t.Fatal(err)
		}
	}
	old, fresh := "allow 2222/tcp comment 'mistgate-node-guard-v1-tcp-2222'", "allow 2022/tcp comment 'mistgate-node-guard-v1-tcp-2022'"
	f.sshdT = "port 2022\n"
	sweep()
	sweep()
	if !f.has(old) || !f.has(fresh) {
		t.Fatalf("while sshd still listens on 2222: %q", f.rules)
	}
	listen("   0: 00000000:07E6 00000000:0000 0A\n   1: 00000000:08AE 00000000:0000 01\n") // 2022; an open session on 2222 is no listener
	sweep()
	if f.has(old) || !f.has(fresh) {
		t.Fatalf("after sshd moved: %q", f.rules)
	}
}

// The port was changed in sshd's file and sshd not restarted: managing the firewall must not close the port people still log in
// on. Once nothing listens there its rule goes.
func TestEnableFirewallKeepsPort22WhileItIsListenedOn(t *testing.T) {
	f := newFirewallHost(t, false, "ACCEPT")
	f.h.procRoot = t.TempDir()
	if err := os.MkdirAll(filepath.Join(f.h.procRoot, "net"), 0o755); err != nil {
		t.Fatal(err)
	}
	tcp := filepath.Join(f.h.procRoot, "net", "tcp")
	if err := os.WriteFile(tcp, []byte("  sl  local_address rem_address   st\n   0: 00000000:0016 00000000:0000 0A\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.sshdT = "port 2022\n"
	ctx := context.Background()
	if _, err := f.h.EnableFirewall(ctx, FirewallRequest{}); err != nil {
		t.Fatal(err)
	}
	old, fresh := "allow 22/tcp comment 'mistgate-node-guard-v1-tcp-22'", "allow 2022/tcp comment 'mistgate-node-guard-v1-tcp-2022'"
	if !f.has(old) || !f.has(fresh) {
		t.Fatalf("while sshd still listens on 22: %q", f.rules)
	}
	if err := f.h.ConfirmFirewall(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tcp, []byte("  sl  local_address rem_address   st\n   0: 00000000:07E6 00000000:0000 0A\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.h.guardAt = time.Now().Add(-firewallGuardResync - time.Second)
	if err := f.h.SyncFirewallGuard(ctx, false); err != nil {
		t.Fatal(err)
	}
	if f.has(old) || !f.has(fresh) {
		t.Fatalf("after sshd moved: %q", f.rules)
	}
}

// A UFW that was off before goes off again without the agent's port rules: the inbound sync never touches an inactive one,
// so they would open those ports whenever the owner switched it on. One that was on keeps them.
func TestDisableFirewallTakesThePortRulesOfAUFWThatGoesOff(t *testing.T) {
	for _, was := range []bool{false, true} {
		f := newFirewallHost(t, was, "ACCEPT", "allow 5432/tcp")
		ctx := context.Background()
		if _, err := f.h.EnableFirewall(ctx, FirewallRequest{}); err != nil {
			t.Fatal(err)
		}
		if err := f.h.ConfirmFirewall(ctx, 0); err != nil {
			t.Fatal(err)
		}
		if err := f.h.DisableFirewall(ctx); err != nil {
			t.Fatal(err)
		}
		tagged := slices.ContainsFunc(f.rules, func(r string) bool { return strings.Contains(r, "mistgate-node-managed-") })
		if tagged != was || !f.has("allow 5432/tcp") {
			t.Errorf("UFW on before: %v, rules after: %q", was, f.rules)
		}
	}
}

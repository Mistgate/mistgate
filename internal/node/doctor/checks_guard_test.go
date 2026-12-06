package doctor

import (
	"encoding/hex"
	"errors"
	"testing"

	"github.com/mistgate/mistgate/internal/node/hostctl"
)

const sshChain = "nft list chain inet mistgate_node ssh"

// ufwTuple writes a user.rules line as UFW does; comment is hex encoded in the file.
func ufwTuple(action, proto, dport, src, comment string) string {
	line := "### tuple ### " + action + " " + proto + " " + dport + " 0.0.0.0/0 any " + src + " in"
	if comment != "" {
		line += " comment=" + hex.EncodeToString([]byte(comment))
	}
	return line + "\n-A ufw-user-input -p " + proto + " --dport " + dport + " -j ACCEPT\n"
}

func guardInbounds(e *Env) {
	e.Inbounds = func() []Inbound {
		return []Inbound{
			{ID: "inb_vless", Enabled: true, Network: "tcp", Port: 443},
			{ID: "inb_hy2", Enabled: true, Network: "udp", Port: 8443, HopFrom: 20000, HopTo: 30000},
			{ID: "inb_off", Enabled: false, Network: "tcp", Port: 9999},
		}
	}
}

func ufwHost(t *testing.T, policy string, rules ...string) *fake {
	t.Helper()
	f := newFake(t)
	f.put("/etc/ufw/ufw.conf", "# comment\nENABLED=yes\nLOGLEVEL=low\n")
	f.put("/etc/default/ufw", "IPV6=yes\nDEFAULT_INPUT_POLICY=\""+policy+"\"\n")
	body := "*filter\n### RULES ###\n"
	for _, r := range rules {
		body += r
	}
	f.put("/etc/ufw/user.rules", body+"### END RULES ###\n")
	f.put("/etc/ufw/user6.rules", body+"### END RULES ###\n") // UFW writes v4 and v6 copies; each rule counts once
	return f
}

func TestHostFirewallUFWOpensOurPorts(t *testing.T) {
	f := ufwHost(t, "DROP",
		ufwTuple("allow", "tcp", "22", "0.0.0.0/0", ""),
		ufwTuple("allow", "tcp", "443", "0.0.0.0/0", "mistgate-node-managed-tcp-v1-443"),
		ufwTuple("allow", "udp", "8443", "0.0.0.0/0", "mistgate-node-managed-udp-v1-8443"),
		ufwTuple("allow", "udp", "20000:30000", "0.0.0.0/0", "mistgate-node-managed-udp-v1-20000:30000"),
		ufwTuple("allow", "tcp", "5432", "10.0.0.0/8", ""), // from one network only: someone else's, opens nothing for people
	)
	r := run(t, f.doctor(guardInbounds), CheckHostFirewall)
	if r.Status != OK || r.Code != CodeFirewallUFW {
		t.Fatalf("result = %+v", r)
	}
	want := map[string]string{"policy": "deny", "ours": "3", "foreign": "2", "ports": "443/tcp,8443/udp,20000-30000/udp"}
	for k, v := range want {
		if r.Params[k] != v {
			t.Errorf("params[%s] = %q, want %q (all %v)", k, r.Params[k], v, r.Params)
		}
	}
}

func TestHostFirewallUFWSaysWhichOfOurPortsItBlocks(t *testing.T) {
	f := ufwHost(t, "DROP",
		ufwTuple("allow", "tcp", "443", "0.0.0.0/0", "mistgate-node-managed-tcp-v1-443"),
		ufwTuple("deny_log", "udp", "8443", "0.0.0.0/0", ""),                   // the owner's deny over our port
		ufwTuple("allow", "udp", "20000:25000", "0.0.0.0/0", "something else"), // half of the hop range is not enough
	)
	r := run(t, f.doctor(guardInbounds), CheckHostFirewall)
	if r.Status != Warn || r.Code != CodeFirewallBlocks {
		t.Fatalf("result = %+v", r)
	}
	if r.Params["denied"] != "8443/udp" || r.Params["closed"] != "20000-30000/udp" || r.Params["blocked"] != "8443/udp,20000-30000/udp" {
		t.Fatalf("params = %v", r.Params)
	}
}

func TestHostFirewallUFWWithAnOpenPolicyClosesNothing(t *testing.T) {
	r := run(t, ufwHost(t, "ACCEPT").doctor(guardInbounds), CheckHostFirewall)
	if r.Status != OK || r.Code != CodeFirewallUFW || r.Params["policy"] != "allow" || r.Params["ours"] != "0" {
		t.Fatalf("result = %+v", r)
	}
}

func TestHostFirewallFirewalldAndOff(t *testing.T) {
	t.Run("firewalld runs", func(t *testing.T) {
		f := newFake(t)
		f.put("/etc/ufw/ufw.conf", "ENABLED=no\n")
		f.bin("firewall-cmd")
		f.cmd("systemctl is-active firewalld.service", "active\n", nil)
		r := run(t, f.doctor(guardInbounds), CheckHostFirewall)
		if r.Status != OK || r.Code != CodeFirewallFirewalld || r.Params["ports"] != "443/tcp,8443/udp,20000-30000/udp" {
			t.Fatalf("result = %+v", r)
		}
	})
	t.Run("firewalld installed but stopped", func(t *testing.T) {
		f := newFake(t)
		f.bin("firewall-cmd")
		f.cmd("systemctl is-active firewalld.service", "inactive\n", errors.New("exit status 3"))
		if r := run(t, f.doctor(guardInbounds), CheckHostFirewall); r.Code != CodeFirewallOff {
			t.Fatalf("result = %+v", r)
		}
	})
	t.Run("nothing", func(t *testing.T) {
		if r := run(t, newFake(t).doctor(guardInbounds), CheckHostFirewall); r.Status != OK || r.Code != CodeFirewallOff {
			t.Fatalf("result = %+v", r)
		}
	})
}

func TestHostFirewallTellsAManagedUFWAndARollbackApart(t *testing.T) {
	t.Run("managed", func(t *testing.T) {
		f := ufwHost(t, "DROP",
			ufwTuple("allow", "tcp", "443", "0.0.0.0/0", "mistgate-node-managed-tcp-v1-443"),
			ufwTuple("allow", "udp", "8443", "0.0.0.0/0", "mistgate-node-managed-udp-v1-8443"),
			ufwTuple("allow", "udp", "20000:30000", "0.0.0.0/0", "mistgate-node-managed-udp-v1-20000:30000"),
			ufwTuple("allow", "tcp", "2222", "0.0.0.0/0", "mistgate-node-guard-v1-tcp-2222"), // the SSH rule is ours too
		)
		st := hostctl.FirewallState{Managed: true, ArmedUntil: 1700000180,
			Exceptions: []hostctl.FirewallException{{Protocol: "tcp", From: 8080, To: 8080, Note: "grafana"}}}
		r := run(t, f.doctor(guardInbounds, func(e *Env) { e.Firewall = func() hostctl.FirewallState { return st } }), CheckHostFirewall)
		want := map[string]string{"managed": "1", "ours": "4", "foreign": "0", "armed_until": "1700000180",
			"exceptions_json": `[{"protocol":"tcp","from":8080,"to":8080,"note":"grafana"}]`}
		if r.Status != OK || r.Code != CodeFirewallManaged {
			t.Fatalf("result = %+v", r)
		}
		for k, v := range want {
			if r.Params[k] != v {
				t.Errorf("params[%s] = %q, want %q", k, r.Params[k], v)
			}
		}
	})
	t.Run("rolled back to off", func(t *testing.T) {
		f := newFake(t)
		f.put("/etc/ufw/ufw.conf", "ENABLED=no\n")
		st := hostctl.FirewallState{RolledBack: 1700000200}
		r := run(t, f.doctor(guardInbounds, func(e *Env) { e.Firewall = func() hostctl.FirewallState { return st } }), CheckHostFirewall)
		if r.Code != CodeFirewallOff || r.Params["ufw"] != "1" || r.Params["rolled_back"] != "1700000200" || r.Params["managed"] != "" {
			t.Fatalf("result = %+v", r)
		}
	})
}

func TestParseUFWTuplesLeavesOutRoutesAndOutbound(t *testing.T) {
	text := "### tuple ### route:allow any any 0.0.0.0/0 any 10.8.0.0/24 in_wg0!out_eth0\n" +
		"### tuple ### allow tcp 25 0.0.0.0/0 any 0.0.0.0/0 out\n" +
		"### tuple ### allow any 22 0.0.0.0/0 any 0.0.0.0/0 OpenSSH - in\n" +
		"### tuple ### allow tcp 80,443 0.0.0.0/0 any 0.0.0.0/0 in\n"
	rules := parseUFWTuples(text)
	if len(rules) != 2 || rules[0].proto != "any" || len(rules[1].ports) != 2 {
		t.Fatalf("rules = %+v", rules)
	}
}

func TestSSHGuard(t *testing.T) {
	chain := `table inet mistgate_node {
	chain ssh {
		type filter hook input priority filter; policy accept;
		iifname "lo" accept
		tcp dport { 22, 2222 } ct state new add @ssh_v4 { ip saddr limit rate over 6/minute burst 10 packets } drop comment "ssh:new-rate"
		tcp dport { 22, 2222 } ct state new add @ssh_v6 { ip6 saddr & ffff:ffff:ffff:ffff:: limit rate over 6/minute burst 10 packets } drop comment "ssh:new-rate"
	}
}`
	t.Run("on", func(t *testing.T) {
		f := newFake(t)
		f.bin("nft")
		f.cmd(sshChain, chain, nil)
		r := run(t, f.doctor(), CheckSSHGuard)
		if r.Status != OK || r.Code != CodeSSHGuardOn || r.Params["ports"] != "22,2222" {
			t.Fatalf("result = %+v", r)
		}
	})
	t.Run("one port as nft prints it", func(t *testing.T) {
		f := newFake(t)
		f.bin("nft")
		f.cmd(sshChain, "tcp dport 2200 ct state new drop", nil)
		if r := run(t, f.doctor(), CheckSSHGuard); r.Params["ports"] != "2200" {
			t.Fatalf("result = %+v", r)
		}
	})
	t.Run("no chain offers the baseline", func(t *testing.T) {
		f := newFake(t)
		f.bin("nft")
		f.cmd(sshChain, "", errors.New("Error: No such file or directory; did you mean chain 'input' in table inet 'mistgate_node'?"))
		r := run(t, f.doctor(), CheckSSHGuard)
		if r.Status != Warn || r.Code != CodeSSHGuardOff || r.FixID != FixApplyBaseline {
			t.Fatalf("result = %+v", r)
		}
	})
	t.Run("no nft", func(t *testing.T) {
		r := run(t, newFake(t).doctor(), CheckSSHGuard)
		if r.Status != Warn || r.Code != CodeSSHGuardNoNft || r.FixID != "" {
			t.Fatalf("result = %+v", r)
		}
	})
	t.Run("unreadable is not a warning", func(t *testing.T) {
		f := newFake(t)
		f.bin("nft")
		f.cmd(sshChain, "", errors.New("Error: Operation not permitted"))
		if r := run(t, f.doctor(), CheckSSHGuard); r.Status != OK || r.Code != CodeSSHGuardUnreadable {
			t.Fatalf("result = %+v", r)
		}
	})
}

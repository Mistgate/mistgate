package doctor

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/mistgate/mistgate/internal/node/hostctl"
)

// host_firewall and ssh_guard: what protects the server, as the Server tab's "Protection" card shows it (issue #82). Both only
// read; neither changes a rule. Two checks, not one: a rate limit on new SSH connections does not mean the other ports are
// closed, and the owner should see the two apart.
//
// host_firewall reads UFW from its files, the way the agent's sandbox can (the agent's own UFW steps run ufw outside it, see
// hostctl.SyncInboundPorts): /etc/ufw/ufw.conf says whether it is on, /etc/default/ufw the incoming policy, and user.rules and
// user6.rules hold one "### tuple ###" line per rule, ours marked by the comment hostctl writes. From them: how many rules are
// ours and how many are someone else's, which of our ports nothing opens while the policy drops, and which ones another rule
// denies. firewalld is only asked whether its unit runs (Mistgate never edits it). Neither on: nothing to say about other rules here,
// foreign_nft looks at nftables.
//
// ssh_guard reads the agent's own nftables chain (hostctl: table inet mistgate_node, chain ssh) and the SSH ports it limits.

const (
	guardMaxList = 16 // ports in one list param
	ufwOurUDP    = "mistgate-node-managed-udp-v1-"
	ufwOurTCP    = "mistgate-node-managed-tcp-v1-"
	ufwOurGuard  = "mistgate-node-guard-v1-" // SSH, 80 and the owner's exceptions of a managed UFW (hostctl)
)

// ufwRule is one inbound rule of user.rules as UFW stores it.
type ufwRule struct {
	action string // allow | deny | reject | limit
	proto  string // tcp | udp | any
	ports  [][2]int
	anySrc bool // from anywhere: only such a rule opens or closes a port for people
	ours   bool
	key    string // the same rule in user.rules and user6.rules counts once
}

// parseUFWTuples reads the "### tuple ###" lines of user.rules/user6.rules: action proto dport dst sport src [dapp sapp]
// direction [comment=<hex>]. Route (forwarding) rules and outbound rules are not about who reaches the server and are left out.
func parseUFWTuples(text string) []ufwRule {
	var out []ufwRule
	for line := range strings.SplitSeq(text, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "### tuple ###")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		comment := ""
		if n := len(f); n > 0 && strings.HasPrefix(f[n-1], "comment=") {
			if b, err := hex.DecodeString(strings.TrimPrefix(f[n-1], "comment=")); err == nil {
				comment = string(b)
			}
			f = f[:n-1]
		}
		if len(f) < 7 || strings.Contains(f[0], ":") || !strings.HasPrefix(f[len(f)-1], "in") {
			continue
		}
		action, _, _ := strings.Cut(f[0], "_") // allow_log, deny_log-all
		r := ufwRule{action: action, proto: f[1], anySrc: f[5] == "0.0.0.0/0" || f[5] == "::/0" || f[5] == "any"}
		if f[2] == "any" {
			r.ports = [][2]int{{1, 65535}}
		} else {
			for part := range strings.SplitSeq(f[2], ",") {
				lo, hi, rng := strings.Cut(part, ":")
				a, errA := strconv.Atoi(lo)
				b := a
				var errB error
				if rng {
					b, errB = strconv.Atoi(hi)
				}
				if errA == nil && errB == nil && a > 0 && b >= a && b <= 65535 {
					r.ports = append(r.ports, [2]int{a, b})
				}
			}
		}
		if len(r.ports) == 0 {
			continue
		}
		r.ours = strings.HasPrefix(comment, ufwOurUDP) || strings.HasPrefix(comment, ufwOurTCP) || strings.HasPrefix(comment, ufwOurGuard)
		src := "any"
		if !r.anySrc {
			src = f[5]
		}
		r.key = strings.Join([]string{action, r.proto, f[2], src, f[len(f)-1], comment}, " ")
		out = append(out, r)
	}
	return out
}

func (r ufwRule) protoFits(network string) bool { return r.proto == "any" || r.proto == network }

// covers says the rule takes in the whole of our port range.
func (r ufwRule) covers(s portSpec) bool {
	if !r.protoFits(s.network) {
		return false
	}
	for _, p := range r.ports {
		if p[0] <= s.from && s.to <= p[1] {
			return true
		}
	}
	return false
}

func (r ufwRule) touches(s portSpec) bool {
	if !r.protoFits(s.network) {
		return false
	}
	for _, p := range r.ports {
		if p[0] <= s.to && s.from <= p[1] {
			return true
		}
	}
	return false
}

func (s portSpec) String() string {
	if s.from == s.to {
		return strconv.Itoa(s.from) + "/" + s.network
	}
	return strconv.Itoa(s.from) + "-" + strconv.Itoa(s.to) + "/" + s.network
}

// guardPorts is our ports once each, in port order, as "443/tcp" and "20000-30000/udp".
func guardPorts(ibs []Inbound) []portSpec {
	seen := map[portSpec]bool{}
	var out []portSpec
	for _, s := range portSpecs(ibs) {
		if s.from > 0 && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].from != out[j].from {
			return out[i].from < out[j].from
		}
		return out[i].network < out[j].network
	})
	return out
}

func specList(ss []portSpec) string {
	if len(ss) > guardMaxList {
		ss = ss[:guardMaxList]
	}
	parts := make([]string, len(ss))
	for i, s := range ss {
		parts[i] = s.String()
	}
	return strings.Join(parts, ",")
}

// ufwPolicy maps DEFAULT_INPUT_POLICY of /etc/default/ufw to deny | reject | allow ("" when the file does not say).
func ufwPolicy(defaults string) string {
	for line := range strings.SplitSeq(defaults, "\n") {
		v, ok := strings.CutPrefix(strings.TrimSpace(line), "DEFAULT_INPUT_POLICY=")
		if !ok {
			continue
		}
		switch strings.ToUpper(strings.Trim(v, `"' `)) {
		case "DROP":
			return "deny"
		case "REJECT":
			return "reject"
		case "ACCEPT":
			return "allow"
		}
	}
	return ""
}

func checkHostFirewall(ctx context.Context, e *Env) Result {
	var st hostctl.FirewallState
	if e.Firewall != nil {
		st = e.Firewall()
	}
	r := hostFirewall(ctx, e, st)
	if st.Managed {
		r.Params = withParam(r.Params, "managed", "1")
		if len(st.Exceptions) > 0 {
			if b, err := json.Marshal(st.Exceptions); err == nil {
				r.Params["exceptions_json"] = string(b)
			}
		}
		if st.ArmedUntil > 0 {
			r.Params["armed_until"] = strconv.FormatInt(st.ArmedUntil, 10)
		}
	} else if st.RolledBack > 0 {
		r.Params = withParam(r.Params, "rolled_back", strconv.FormatInt(st.RolledBack, 10))
	}
	return r
}

func withParam(m map[string]string, k, v string) map[string]string {
	if m == nil {
		m = map[string]string{}
	}
	m[k] = v
	return m
}

func hostFirewall(ctx context.Context, e *Env, st hostctl.FirewallState) Result {
	ports := guardPorts(e.Inbounds())
	conf, confErr := e.read("/etc/ufw/ufw.conf")
	if confErr == nil && ufwOn(conf) {
		defaults, _ := e.read("/etc/default/ufw")
		v4, err4 := e.read("/etc/ufw/user.rules")
		v6, _ := e.read("/etc/ufw/user6.rules")
		if err4 != nil {
			return Result{Status: OK, Code: CodeFirewallUnreadable, Detail: "UFW is on, its rules could not be read"}
		}
		r := ufwResult(ufwPolicy(defaults), append(parseUFWTuples(v4), parseUFWTuples(v6)...), ports)
		if st.Managed && r.Code == CodeFirewallUFW {
			r.Code = CodeFirewallManaged
			r.Detail = "Mistgate manages UFW (incoming " + r.Params["policy"] + "): " + r.Params["ours"] + " Mistgate rules, " + r.Params["foreign"] + " others"
		}
		return r
	}
	if e.has("firewall-cmd") {
		// systemctl, not firewall-cmd --state: the sandbox may keep the latter from D-Bus, and a running firewalld must not read as off
		if out, _ := e.Run(ctx, "systemctl", "is-active", "firewalld.service"); strings.TrimSpace(string(out)) == "active" {
			return Result{Status: OK, Code: CodeFirewallFirewalld, Detail: "firewalld is running; Mistgate does not edit it",
				Params: p("ports", specList(ports))}
		}
	}
	params := p("ports", specList(ports))
	if confErr == nil {
		params["ufw"] = "1" // installed and off: it can be managed
	}
	return Result{Status: OK, Code: CodeFirewallOff, Detail: "neither UFW nor firewalld is on", Params: params}
}

// ufwOn reads ENABLED= of ufw.conf, as hostctl does.
func ufwOn(conf string) bool {
	for line := range strings.SplitSeq(conf, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "ENABLED="); ok {
			return strings.EqualFold(strings.Trim(v, `"' `), "yes")
		}
	}
	return false
}

func ufwResult(policy string, rules []ufwRule, ports []portSpec) Result {
	seen := map[string]bool{}
	ours, foreign := 0, 0
	var unique []ufwRule
	for _, r := range rules {
		if seen[r.key] {
			continue
		}
		seen[r.key] = true
		unique = append(unique, r)
		if r.ours {
			ours++
		} else {
			foreign++
		}
	}
	// denied: another rule turns people away from our port; closed: the policy drops and no rule lets them in.
	var denied, closed []portSpec
	for _, s := range ports {
		open, deny := policy == "allow", false
		for _, r := range unique {
			if !r.anySrc {
				continue
			}
			if (r.action == "allow" || r.action == "limit") && r.covers(s) {
				open = true
			}
			if (r.action == "deny" || r.action == "reject") && r.touches(s) {
				deny = true
			}
		}
		if deny {
			denied = append(denied, s)
		} else if !open {
			closed = append(closed, s)
		}
	}
	if policy == "" {
		policy = "deny" // UFW's own default when the file says nothing
	}
	params := p("policy", policy, "ours", strconv.Itoa(ours), "foreign", strconv.Itoa(foreign), "ports", specList(ports))
	if len(denied) == 0 && len(closed) == 0 {
		return Result{Status: OK, Code: CodeFirewallUFW, Params: params,
			Detail: "UFW is on (incoming " + policy + "): " + strconv.Itoa(ours) + " Mistgate rules, " + strconv.Itoa(foreign) + " others"}
	}
	detail := "UFW is on and keeps people from"
	if len(denied) > 0 {
		params["denied"] = specList(denied)
		detail += " " + params["denied"] + " (denied)"
	}
	if len(closed) > 0 {
		params["closed"] = specList(closed)
		detail += " " + params["closed"] + " (not opened)"
	}
	params["blocked"] = specList(append(append([]portSpec{}, denied...), closed...))
	return Result{Status: Warn, Code: CodeFirewallBlocks, Params: params, Detail: clip(detail, 200)}
}

var sshGuardPortsRe = regexp.MustCompile(`tcp dport (?:\{ ([0-9, ]+) \}|(\d+))`)

func checkSSHGuard(ctx context.Context, e *Env) Result {
	if !e.has("nft") {
		return Result{Status: Warn, Code: CodeSSHGuardNoNft, Detail: "the nft command is not installed, so the SSH guard cannot work", Params: p("hint", "no_nft")}
	}
	out, err := e.Run(ctx, "nft", "list", "chain", "inet", hostctl.NftTable, "ssh")
	if err != nil {
		if strings.Contains(err.Error(), "No such file or directory") {
			return Result{Status: Warn, Code: CodeSSHGuardOff, Detail: "the SSH guard is not set up", FixID: FixApplyBaseline}
		}
		return Result{Status: OK, Code: CodeSSHGuardUnreadable, Detail: "the SSH guard's rules could not be read"}
	}
	return sshGuardResult(string(out))
}

func sshGuardResult(chain string) Result {
	seen := map[int]bool{}
	var ports []int
	for _, m := range sshGuardPortsRe.FindAllStringSubmatch(chain, -1) {
		list := m[1]
		if list == "" {
			list = m[2]
		}
		for part := range strings.SplitSeq(list, ",") {
			if n, err := strconv.Atoi(strings.TrimSpace(part)); err == nil && n > 0 && n <= 65535 && !seen[n] {
				seen[n] = true
				ports = append(ports, n)
			}
		}
	}
	if len(ports) == 0 {
		return Result{Status: Warn, Code: CodeSSHGuardOff, Detail: "the SSH guard's chain has no SSH port", FixID: FixApplyBaseline}
	}
	sort.Ints(ports)
	if len(ports) > guardMaxList {
		ports = ports[:guardMaxList]
	}
	s := make([]string, len(ports))
	for i, n := range ports {
		s[i] = strconv.Itoa(n)
	}
	list := strings.Join(s, ",")
	return Result{Status: OK, Code: CodeSSHGuardOn, Detail: "the SSH guard limits new connections to port " + list, Params: p("ports", list)}
}

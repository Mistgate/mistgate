//go:build linux

package hostctl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The Linux side of FirewallManager (firewall_manage.go). Every change runs ufw outside the sandbox (h.ufw), under h.fw.

const (
	ufwGuardCommentPrefix   = "mistgate-node-guard-v1-"
	defaultUFWDefaults      = "/etc/default/ufw"
	firewallStateFileName   = "firewall.json"
	firewallRolledBackName  = "firewall-rolled-back"
	firewallRollbackUnit    = "mistgate-firewall-rollback"
	firewallGuardResync     = 10 * time.Minute // a sweep re-reads the SSH ports and re-checks the guard rules this often
	firewallUndoTimeout     = time.Minute      // an undo after a failed enable gets its own time
	firewallCloseMargin     = 20 * time.Second // UFW closes only while the rollback is at least this far away
	firewallRollbackOverdue = 30 * time.Second // the timer is late by more than this: it is gone (a reboot), the agent rolls back
)

// guardRule is one rule of the guard set (SSH, 80/tcp, the owner's exceptions): proto/expr like the inbound rules.
type guardRule = ufwInboundRule

func guardComment(r guardRule) string { return ufwGuardCommentPrefix + r.protocol + "-" + r.expr }

func (h *linuxHost) firewallFile(name string) string {
	h.forwardMu.Lock()
	defer h.forwardMu.Unlock()
	if h.stateDir == "" {
		return ""
	}
	return filepath.Join(h.stateDir, name)
}

func (h *linuxHost) loadFirewallState() FirewallState {
	var st FirewallState
	if p := h.firewallFile(firewallStateFileName); p != "" {
		if b, err := os.ReadFile(p); err == nil {
			_ = json.Unmarshal(b, &st)
		}
	}
	return st
}

func (h *linuxHost) saveFirewallState(st FirewallState) error {
	p := h.firewallFile(firewallStateFileName)
	if p == "" {
		return errors.New("no state directory for the firewall state")
	}
	if !st.Managed && st.RolledBack == 0 {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = writeIfChanged(p, string(b)+"\n", 0o600)
	return err
}

func (h *linuxHost) FirewallState() FirewallState {
	h.fw.Lock()
	defer h.fw.Unlock()
	return h.loadFirewallState()
}

// ufwInstalled: the package put ufw.conf in place. An absent file means no UFW, so nothing can be managed.
func (h *linuxHost) ufwInstalled() bool {
	if h.ufwConf == "" {
		return false
	}
	_, err := os.Stat(h.ufwConf)
	return err == nil
}

// ufwInputPolicy reads DEFAULT_INPUT_POLICY: allow | deny | reject; "deny" when the file does not say (UFW's default).
func (h *linuxHost) ufwInputPolicy() string {
	path := h.ufwDefaults
	if path == "" {
		path = defaultUFWDefaults
	}
	b, _ := os.ReadFile(path)
	for line := range strings.SplitSeq(string(b), "\n") {
		v, ok := strings.CutPrefix(strings.TrimSpace(line), "DEFAULT_INPUT_POLICY=")
		if !ok {
			continue
		}
		switch strings.ToUpper(strings.Trim(v, `"' `)) {
		case "ACCEPT":
			return "allow"
		case "REJECT":
			return "reject"
		}
		return "deny"
	}
	return "deny"
}

func (h *linuxHost) firewalldActive(ctx context.Context) bool {
	out, _ := h.run(ctx, "", "systemctl", "is-active", "firewalld.service")
	return strings.TrimSpace(string(out)) == "active"
}

// ufwRuleSets lists the rules UFW holds: Mistgate's guard ones, Mistgate's inbound ones, and the owner's simple ones by action.
func (h *linuxHost) ufwRuleSets(ctx context.Context) (guard, owned map[string]struct{}, foreign map[string]string, err error) {
	guard, owned, foreign, _, err = h.ufwRuleLines(ctx)
	return guard, owned, foreign, err
}

// ufwRuleLines is ufwRuleSets plus every rule line that is not a guard rule, as `ufw show added` prints it.
func (h *linuxHost) ufwRuleLines(ctx context.Context) (guard, owned map[string]struct{}, foreign map[string]string, rest []string, err error) {
	added, err := h.ufw(ctx, "show", "added")
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("list UFW rules: %w: %s", err, strings.TrimSpace(string(added)))
	}
	guard = map[string]struct{}{}
	for _, raw := range strings.Split(string(added), "\n") {
		line := strings.TrimSpace(raw)
		if !strings.Contains(line, ufwGuardCommentPrefix) {
			rest = append(rest, line)
			continue
		}
		k, ok := guardRuleKey(line)
		if !ok {
			return nil, nil, nil, nil, fmt.Errorf("cannot safely reconcile Mistgate UFW rule %q", line)
		}
		guard[k] = struct{}{}
	}
	owned, foreign, err = parseUFWRules(strings.Join(rest, "\n"))
	return guard, owned, foreign, rest, err
}

// guardRuleKey reads a guard rule line of `ufw show added`. Ranges are fine for both protocols here (an exception
// "8000:8010/tcp"), unlike the inbound rules, whose TCP side is single ports.
func guardRuleKey(line string) (string, bool) {
	comment, ok := ufwRuleComment(line)
	if !ok || !strings.HasPrefix(comment, ufwGuardCommentPrefix) {
		return "", false
	}
	protocol, expr, ok := strings.Cut(strings.TrimPrefix(comment, ufwGuardCommentPrefix), "-")
	if !ok || (protocol != "tcp" && protocol != "udp") || !canonicalPortExpr(expr) || !isUFWAllowInboundLine(line, expr, protocol) {
		return "", false
	}
	return ufwInboundRuleKey(protocol, expr), true
}

// canonicalPortExpr: "8080" or "5000:5010" exactly as FirewallException.expr writes them (any width, any ports).
func canonicalPortExpr(expr string) bool {
	lo, hi, rng := strings.Cut(expr, ":")
	a, err := strconv.Atoi(lo)
	if err != nil || a < 1 || a > 65535 || strconv.Itoa(a) != lo {
		return false
	}
	if !rng {
		return true
	}
	b, err := strconv.Atoi(hi)
	return err == nil && b > a && b <= 65535 && strconv.Itoa(b) == hi
}

// guardKeysIn lists the guard rules of a `ufw show added` output, for the inbound sync to leave their ports alone.
func guardKeysIn(added string) map[string]struct{} {
	out := map[string]struct{}{}
	for _, raw := range strings.Split(added, "\n") {
		if line := strings.TrimSpace(raw); strings.Contains(line, ufwGuardCommentPrefix) {
			if k, ok := guardRuleKey(line); ok {
				out[k] = struct{}{}
			}
		}
	}
	return out
}

// sshDenials lists the owner's deny and reject rules that touch an SSH port, in any form UFW prints (a range, "to any
// port", proto any, the OpenSSH profile, no port at all). anywhere: one of them is from any source, so enabling would
// lock everyone out of SSH. A rule from one source only is listed but does not refuse (fail2ban's bans look like that).
func sshDenials(lines []string, ssh []uint16) (denials []string, anywhere bool) {
	for _, line := range lines {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "ufw" {
			continue
		}
		i := 1
		if f[i] == "insert" {
			i += 2
		} else if f[i] == "prepend" {
			i++
		}
		if i >= len(f) || (f[i] != "deny" && f[i] != "reject") || strings.Contains(line, ufwGuardCommentPrefix) {
			continue
		}
		rest := f[i+1:]
		if len(rest) > 0 && (rest[0] == "out" || strings.HasPrefix(rest[0], "route")) {
			continue
		}
		proto, src, ports, place := "any", "any", "", ""
		for j := 0; j < len(rest); j++ {
			tok := rest[j]
			next := ""
			if j+1 < len(rest) {
				next = rest[j+1]
			}
			switch tok {
			case "comment":
				j = len(rest)
			case "in", "log", "log-all":
			case "on":
				j++
			case "from":
				src, place = next, "from"
				j++
			case "to":
				place = "to"
				j++
			case "proto":
				proto = next
				j++
			case "port":
				if place != "from" { // "from X port Y" is a source port
					ports = next
				}
				j++
			case "app":
				if place != "from" && strings.EqualFold(next, "OpenSSH") {
					ports, proto = "22", "tcp"
				}
				j++
			default:
				if place == "" { // the short form: "22", "22/tcp", "20:30/tcp", "OpenSSH"
					expr, pr, _ := strings.Cut(tok, "/")
					if strings.EqualFold(expr, "OpenSSH") {
						expr, pr = "22", "tcp"
					}
					ports = expr
					if pr != "" {
						proto = pr
					}
				}
			}
		}
		if proto != "any" && proto != "tcp" {
			continue
		}
		if !portsTouch(ports, ssh) {
			continue
		}
		denials = append(denials, strings.TrimPrefix(line, "ufw "))
		if src == "any" || src == "0.0.0.0/0" || src == "::/0" {
			anywhere = true
		}
	}
	return denials, anywhere
}

// portsTouch: a UFW port list ("22", "20:30", "80,22") holds one of the ports; "" (no port) holds them all.
func portsTouch(list string, ports []uint16) bool {
	if list == "" {
		return len(ports) > 0
	}
	for _, part := range strings.Split(list, ",") {
		lo, hi, rng := strings.Cut(part, ":")
		a, errA := strconv.Atoi(lo)
		b := a
		var errB error
		if rng {
			b, errB = strconv.Atoi(hi)
		}
		if errA != nil || errB != nil {
			continue
		}
		for _, p := range ports {
			if int(p) >= a && int(p) <= b {
				return true
			}
		}
	}
	return false
}

// guardWanted is the guard set: the SSH ports and the panel's SSH port, 80/tcp for HTTP-01, and the exceptions.
func guardWanted(ssh []uint16, web80 bool, exceptions []FirewallException) []guardRule {
	seen := map[string]bool{}
	var out []guardRule
	add := func(r guardRule) {
		if k := ufwInboundRuleKey(r.protocol, r.expr); !seen[k] {
			seen[k] = true
			out = append(out, r)
		}
	}
	for _, p := range ssh {
		add(guardRule{protocol: "tcp", expr: strconv.Itoa(int(p))})
	}
	if web80 {
		add(guardRule{protocol: "tcp", expr: "80"})
	}
	for _, e := range exceptions {
		add(guardRule{protocol: e.Protocol, expr: e.expr()})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].protocol != out[j].protocol {
			return out[i].protocol < out[j].protocol
		}
		return out[i].expr < out[j].expr
	})
	return out
}

// guardSSH is the SSH part of the guard set of a managed UFW: what sshd says now, the panel's SSH port, and a port that had
// an SSH rule and is still listened on. `sshd -T` reads the file, so a port changed there before sshd is restarted is not
// yet the one people log in on: its rule may only go once nothing listens there.
func (h *linuxHost) guardSSH(ssh []uint16, st FirewallState) []uint16 {
	listening := h.listenPorts()
	for _, p := range st.SSH {
		if listening[p] {
			ssh = append(ssh, p)
		}
	}
	return normalizePorts(append(ssh, st.KeepTCP...))
}

// listenPorts is the TCP ports anything on the host listens on.
func (h *linuxHost) listenPorts() map[uint16]bool {
	out := map[uint16]bool{}
	for _, f := range []string{"net/tcp", "net/tcp6"} {
		addListenPorts(h.read(f), out)
	}
	return out
}

// syncGuardRules makes UFW hold exactly the wanted guard rules. A rule the owner or the inbound sync already has for the
// same port is not doubled (UFW would rewrite its comment): the port is open either way.
func (h *linuxHost) syncGuardRules(ctx context.Context, wanted []guardRule) error {
	guard, owned, foreign, err := h.ufwRuleSets(ctx)
	if err != nil {
		return err
	}
	want := map[string]struct{}{}
	for _, r := range wanted {
		want[ufwInboundRuleKey(r.protocol, r.expr)] = struct{}{}
	}
	h.guardHold = want // the inbound sync retags rather than deletes one of these
	// add before delete: a new SSH port is open before the old one closes, and a failed add closes nothing
	for _, r := range wanted {
		k := ufwInboundRuleKey(r.protocol, r.expr)
		_, mine := guard[k]
		_, inbound := owned[k]
		_, theirs := foreign[k]
		if mine || inbound || theirs {
			continue
		}
		if err := h.runGuardRule(ctx, "allow", r); err != nil {
			return err
		}
	}
	stale := make([]string, 0)
	for k := range guard {
		if _, ok := want[k]; !ok {
			stale = append(stale, k)
		}
	}
	sort.Strings(stale)
	for _, k := range stale {
		r, _ := splitUFWInboundRuleKey(k)
		if err := h.runGuardRule(ctx, "delete", r); err != nil {
			return err
		}
	}
	return nil
}

func (h *linuxHost) runGuardRule(ctx context.Context, action string, r guardRule) error {
	args := []string{"allow", r.expr + "/" + r.protocol, "comment", guardComment(r)}
	if action == "delete" {
		args = append([]string{"delete"}, args...)
	}
	if out, err := h.ufw(ctx, args...); err != nil {
		return fmt.Errorf("ufw %s %s/%s: %w: %s", action, r.expr, r.protocol, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// planFirewallLocked looks at the host. The plan is filled even with a refusal, so the panel can still show the facts.
func (h *linuxHost) planFirewallLocked(ctx context.Context, req FirewallRequest) (FirewallPlan, error) {
	st := h.loadFirewallState()
	p := FirewallPlan{Web80: req.Web80, Forward: req.Forward, Exceptions: req.Exceptions, ArmedUntil: st.ArmedUntil, Managed: st.Managed, RolledBack: st.RolledBack}
	if !h.ufwInstalled() {
		p.Refusal = "no_ufw"
		return p, nil
	}
	p.UFWEnabled, p.Policy = ufwEnabled(h.ufwConf), h.ufwInputPolicy()
	if st.Managed && req.Exceptions == nil {
		p.Exceptions = st.Exceptions
	}
	ssh, found := h.detectSSHPortsFound(ctx)
	if !found {
		ssh = nil
	} else if h.listenPorts()[22] {
		// sshd not restarted since its port was changed in the file: people still log in on the old one. guardSSH drops the
		// rule once nothing listens there.
		ssh = append(ssh, 22)
	}
	p.SSH = normalizePorts(append(append(ssh, req.KeepTCP...), st.KeepTCP...))
	p.UDP, p.TCP = slices.Clone(h.inboundUDP), slices.Clone(h.inboundTCP)
	_, _, foreign, lines, err := h.ufwRuleLines(ctx)
	if err != nil {
		return p, err
	}
	needed := map[string]bool{}
	for _, r := range guardWanted(p.SSH, p.Web80, p.Exceptions) {
		needed[ufwInboundRuleKey(r.protocol, r.expr)] = true
	}
	for _, e := range p.UDP {
		needed[ufwInboundRuleKey("udp", e)] = true
	}
	for _, e := range p.TCP {
		needed[ufwInboundRuleKey("tcp", e)] = true
	}
	sshDenied := false
	keys := make([]string, 0, len(foreign))
	for k := range foreign {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		r, _ := splitUFWInboundRuleKey(k)
		line := foreign[k] + " " + r.expr + "/" + r.protocol
		p.Foreign = append(p.Foreign, line)
		if (foreign[k] == "deny" || foreign[k] == "reject") && needed[k] {
			p.Conflicts = append(p.Conflicts, line)
		}
	}
	denials, sshDenied := sshDenials(lines, p.SSH)
	for _, d := range denials {
		if !slices.Contains(p.Conflicts, d) {
			p.Conflicts = append(p.Conflicts, d)
		}
	}
	switch {
	case st.Managed:
		p.Refusal = "managed"
	case h.firewalldActive(ctx):
		p.Refusal = "firewalld"
	case p.UFWEnabled && p.Policy != "allow":
		p.Refusal = "already_closed"
	case len(p.SSH) == 0:
		p.Refusal = "no_ssh_port"
	case sshDenied:
		p.Refusal = "ssh_denied"
	}
	return p, nil
}

func (h *linuxHost) PlanFirewall(ctx context.Context, req FirewallRequest) (FirewallPlan, error) {
	if err := ValidateFirewallExceptions(req.Exceptions); err != nil {
		return FirewallPlan{}, err
	}
	h.fw.Lock()
	defer h.fw.Unlock()
	return h.planFirewallLocked(ctx, req)
}

// rollbackScript is what the timer runs as root outside the sandbox: the old policy, the old ENABLED, and a mark the agent reads.
func rollbackScript(st FirewallState, mark string) (string, error) {
	if st.PrevPolicy != "allow" && st.PrevPolicy != "deny" && st.PrevPolicy != "reject" {
		return "", fmt.Errorf("previous UFW policy %q", st.PrevPolicy)
	}
	if strings.ContainsAny(mark, "'\n") {
		return "", fmt.Errorf("state path %q", mark)
	}
	// the mark only after every step worked: without it the agent restores by itself once the deadline has passed
	s := "ufw default " + st.PrevPolicy + " incoming"
	if !st.PrevEnabled {
		s += " && ufw --force disable"
	}
	return s + " && date +%s > '" + mark + "'", nil
}

func (h *linuxHost) stopRollbackTimer(ctx context.Context) {
	_, _ = h.run(ctx, "", "systemctl", "stop", firewallRollbackUnit+".timer", firewallRollbackUnit+".service")
	_, _ = h.run(ctx, "", "systemctl", "reset-failed", firewallRollbackUnit+".timer", firewallRollbackUnit+".service")
}

// rollbackRunning says the rollback service has started (the timer fired) and has not finished yet. An answer
// systemctl does not give clearly is an error: a confirm must not pass on a guess.
func (h *linuxHost) rollbackRunning(ctx context.Context) (bool, error) {
	out, err := h.run(ctx, "", "systemctl", "is-active", firewallRollbackUnit+".service")
	switch s := strings.TrimSpace(string(out)); s {
	case "active", "activating", "deactivating", "reloading":
		return true, nil
	case "inactive", "failed":
		return false, nil
	default:
		return false, fmt.Errorf("systemctl is-active %s.service: %q: %v", firewallRollbackUnit, s, err)
	}
}

func (h *linuxHost) rollbackBusy(ctx context.Context) bool {
	running, err := h.rollbackRunning(ctx)
	return running || err != nil
}

func (h *linuxHost) rollbackTimerActive(ctx context.Context) bool {
	out, _ := h.run(ctx, "", "systemctl", "is-active", firewallRollbackUnit+".timer")
	return strings.TrimSpace(string(out)) == "active"
}

// restoreLocked puts UFW back as st says it was and removes the guard rules. The agent's inbound rules stay in a UFW that
// stays on, where the inbound sync keeps them. In one that goes off again they are removed too: the sync never touches an
// inactive UFW, so they would open those ports the day the owner switches it on, whether or not anything still serves them.
func (h *linuxHost) restoreLocked(ctx context.Context, st FirewallState) error {
	var errs []error
	if st.PrevPolicy == "allow" || st.PrevPolicy == "deny" || st.PrevPolicy == "reject" {
		if out, err := h.ufw(ctx, "default", st.PrevPolicy, "incoming"); err != nil {
			errs = append(errs, fmt.Errorf("ufw default %s incoming: %w: %s", st.PrevPolicy, err, strings.TrimSpace(string(out))))
		}
	}
	if !st.PrevEnabled {
		if out, err := h.ufw(ctx, "--force", "disable"); err != nil {
			errs = append(errs, fmt.Errorf("ufw disable: %w: %s", err, strings.TrimSpace(string(out))))
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...) // UFW may still close: the guard rules (SSH) stay until the policy is back
	}
	if st.ForwardOwned {
		// best effort: the rules are narrow and harmless once the FORWARD drop is gone, and the state file goes either way
		_ = h.cleanupForwardExceptions(ctx)
	}
	h.inboundSynced = false
	var inbound error
	if !st.PrevEnabled {
		inbound = h.removeInboundRulesLocked(ctx)
	}
	return errors.Join(inbound, h.syncGuardRules(ctx, nil))
}

// removeInboundRulesLocked deletes the agent's tagged port rules whatever UFW's state (UFW lists and deletes rules while
// it is off too). Rules that are not tagged as the agent's are never selected.
func (h *linuxHost) removeInboundRulesLocked(ctx context.Context) error {
	_, owned, _, err := h.ufwRuleSets(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, k := range slices.Sorted(maps.Keys(owned)) {
		if r, ok := splitUFWInboundRuleKey(k); ok {
			errs = append(errs, h.runUFWRule(ctx, "delete", r.protocol, r.expr))
		}
	}
	h.inboundSynced = false
	return errors.Join(errs...)
}

func (h *linuxHost) EnableFirewall(ctx context.Context, req FirewallRequest) (FirewallPlan, error) {
	if err := ValidateFirewallExceptions(req.Exceptions); err != nil {
		return FirewallPlan{}, err
	}
	h.fw.Lock()
	defer h.fw.Unlock()
	p, err := h.planFirewallLocked(ctx, req)
	if err != nil {
		return p, err
	}
	if p.Refusal != "" {
		return p, fmt.Errorf("%w: %s", ErrFirewallRefused, p.Refusal)
	}
	mark := h.firewallFile(firewallRolledBackName)
	if mark == "" {
		return p, errors.New("no state directory for the firewall state")
	}
	_ = os.Remove(mark)
	wait := FirewallRollbackOf(req.Rollback)
	st := FirewallState{Managed: true, PrevEnabled: p.UFWEnabled, PrevPolicy: p.Policy, Exceptions: req.Exceptions,
		KeepTCP: normalizePorts(req.KeepTCP), SSH: p.SSH, ArmedUntil: time.Now().Add(wait).Unix()}
	script, err := rollbackScript(st, mark)
	if err != nil {
		return p, err
	}
	if err := h.saveFirewallState(st); err != nil {
		return p, err
	}
	// undo restores first, with a context of its own (the action's may be what ran out), and only then takes the timer
	// away. When the restore fails the timer and the armed state stay: the timer still runs, and the sweep after it.
	undo := func(cause error) (FirewallPlan, error) {
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), firewallUndoTimeout)
		defer cancel()
		if rerr := h.restoreLocked(uctx, st); rerr != nil {
			return p, errors.Join(cause, fmt.Errorf("undo: %w (the rollback timer stays armed)", rerr))
		}
		h.stopRollbackTimer(uctx)
		_ = os.Remove(mark)
		_ = h.saveFirewallState(FirewallState{})
		return p, cause
	}
	// 1. the rollback, before anything closes
	h.stopRollbackTimer(ctx)
	if out, err := h.run(ctx, "", "systemd-run", "--unit="+firewallRollbackUnit, "--on-active="+strconv.Itoa(int(wait/time.Second)),
		"--timer-property=AccuracySec=1s", "--collect", "--", "/bin/sh", "-c", script); err != nil {
		_ = h.saveFirewallState(FirewallState{})
		return p, fmt.Errorf("arm the firewall rollback: %w: %s", err, strings.TrimSpace(string(out)))
	}
	// 2. everything that stays open (UFW takes rules while it is off too)
	if err := h.addInboundRulesLocked(ctx); err != nil {
		return undo(err)
	}
	if err := h.syncGuardRules(ctx, guardWanted(p.SSH, p.Web80, req.Exceptions)); err != nil {
		return undo(err)
	}
	// 3. close, only while the rollback still has time to run after it
	if time.Now().Add(firewallCloseMargin).Unix() > st.ArmedUntil || !h.rollbackTimerActive(ctx) {
		return undo(errors.New("the rollback window ran out before UFW could close; nothing was closed"))
	}
	if out, err := h.ufw(ctx, "default", "deny", "incoming"); err != nil {
		return undo(fmt.Errorf("ufw default deny incoming: %w: %s", err, strings.TrimSpace(string(out))))
	}
	if !p.UFWEnabled {
		if out, err := h.ufw(ctx, "--force", "enable"); err != nil {
			return undo(fmt.Errorf("ufw enable: %w: %s", err, strings.TrimSpace(string(out))))
		}
	}
	// a closed UFW drops forwarded packets: let this node's AWG clients, relays and WARP through, as the doctor fix does. The
	// owner enabling the firewall is the consent; the exceptions are the fix's, no wider.
	if len(req.Forward) > 0 {
		fresh := !h.forwardStateEnabled()
		if _, err := h.ApplyForwardExceptions(ctx); err != nil && !errors.Is(err, ErrUnsupported) {
			return undo(fmt.Errorf("allow Mistgate forwarding: %w", err))
		}
		if fresh && h.forwardStateEnabled() {
			st.ForwardOwned = true
			if err := h.saveFirewallState(st); err != nil {
				return undo(err)
			}
		}
	}
	// the timer may have run between the check and the close: then it restored before UFW closed, so restore again now
	if _, err := os.Stat(mark); err == nil || !h.rollbackTimerActive(ctx) {
		for i := 0; i < 60 && h.rollbackBusy(ctx); i++ {
			sleepCtx(ctx, 500*time.Millisecond)
		}
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), firewallUndoTimeout)
		defer cancel()
		return p, h.noticeRollbackLocked(uctx, st)
	}
	h.inboundSynced, h.guardKey = false, ""
	p.ArmedUntil, p.UFWEnabled, p.Policy = st.ArmedUntil, true, "deny"
	return p, nil
}

// addInboundRulesLocked adds the agent's own allow rules of the last inbound sync whatever UFW's state (the inbound sync
// itself only changes an active UFW). The owner's rules for the same port are left alone, as there.
func (h *linuxHost) addInboundRulesLocked(ctx context.Context) error {
	guard, owned, foreign, err := h.ufwRuleSets(ctx)
	if err != nil {
		return err
	}
	add := func(protocol string, exprs []string) error {
		for _, e := range exprs {
			k := ufwInboundRuleKey(protocol, e)
			if _, ok := owned[k]; ok {
				continue
			}
			if _, ok := guard[k]; ok {
				continue
			}
			if _, ok := foreign[k]; ok {
				continue
			}
			if err := h.runUFWRule(ctx, "allow", protocol, e); err != nil {
				return err
			}
		}
		return nil
	}
	if err := add("udp", h.inboundUDP); err != nil {
		return err
	}
	return add("tcp", h.inboundTCP)
}

func (h *linuxHost) ConfirmFirewall(ctx context.Context, armedUntil int64) error {
	h.fw.Lock()
	defer h.fw.Unlock()
	st := h.loadFirewallState()
	if !st.Managed {
		if st.RolledBack > 0 {
			return ErrFirewallRolledBack
		}
		return ErrFirewallNotManaged
	}
	if armedUntil != 0 && st.ArmedUntil != armedUntil {
		if st.ArmedUntil == 0 {
			return nil // that enable was confirmed already
		}
		return ErrFirewallStale // a check that began before another enable must not keep it
	}
	if st.ArmedUntil == 0 {
		return nil // already confirmed
	}
	if !h.rollbackTimerActive(ctx) {
		return h.noticeRollbackLocked(ctx, st)
	}
	// Stop the timer only, never the service: if it fired just now, the restore it runs must finish.
	if out, err := h.run(ctx, "", "systemctl", "stop", firewallRollbackUnit+".timer"); err != nil {
		return fmt.Errorf("stop the firewall rollback: %w: %s", err, strings.TrimSpace(string(out)))
	}
	running, err := h.rollbackRunning(ctx)
	if err != nil {
		return fmt.Errorf("the rollback is stopped, but whether it had already started is unknown: %w", err)
	}
	if _, merr := os.Stat(h.firewallFile(firewallRolledBackName)); merr == nil || running {
		for i := 0; i < 60 && h.rollbackBusy(ctx); i++ {
			sleepCtx(ctx, 500*time.Millisecond)
		}
		return h.noticeRollbackLocked(ctx, st)
	}
	_, _ = h.run(ctx, "", "systemctl", "reset-failed", firewallRollbackUnit+".timer")
	st.ArmedUntil = 0
	return h.saveFirewallState(st)
}

// noticeRollbackLocked handles an armed state whose timer is gone: it ran (its mark is there), or it vanished with a
// reboot, or its script failed. The agent restores either way (the same steps again cost nothing, and an enable that
// closed after the timer ran is undone here); management ends and ErrFirewallRolledBack says so. A restore that fails
// keeps the armed state, so the next sweep tries again.
func (h *linuxHost) noticeRollbackLocked(ctx context.Context, st FirewallState) error {
	mark := h.firewallFile(firewallRolledBackName)
	at := time.Now().Unix()
	if b, err := os.ReadFile(mark); err == nil {
		if n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil && n > 0 {
			at = n
		}
	}
	if err := h.restoreLocked(ctx, st); err != nil {
		return fmt.Errorf("roll the firewall back: %w", err)
	}
	_ = os.Remove(mark)
	h.inboundSynced, h.guardKey = false, ""
	if err := h.saveFirewallState(FirewallState{RolledBack: at}); err != nil {
		return err
	}
	return ErrFirewallRolledBack
}

func (h *linuxHost) SetFirewallExceptions(ctx context.Context, exceptions []FirewallException) error {
	if err := ValidateFirewallExceptions(exceptions); err != nil {
		return err
	}
	h.fw.Lock()
	defer h.fw.Unlock()
	st := h.loadFirewallState()
	if !st.Managed {
		return ErrFirewallNotManaged
	}
	ssh, found := h.detectSSHPortsFound(ctx)
	if !found {
		return errors.New("sshd did not say which ports it listens on; nothing was changed, try again") // never drop SSH on a guess
	}
	h.guardKey = ""
	ssh = h.guardSSH(ssh, st)
	// apply, then store: after a failed sync the stored (old) set is what the next sweep puts back
	if err := h.syncGuardRules(ctx, guardWanted(ssh, h.guardWeb80, exceptions)); err != nil {
		return err
	}
	st.Exceptions, st.SSH = exceptions, ssh
	return h.saveFirewallState(st)
}

func (h *linuxHost) DisableFirewall(ctx context.Context) error {
	h.fw.Lock()
	defer h.fw.Unlock()
	st := h.loadFirewallState()
	if !st.Managed {
		return ErrFirewallNotManaged
	}
	// restore first: a failed restore keeps the timer of an unconfirmed enable and the state, for another try
	if err := h.restoreLocked(ctx, st); err != nil {
		return err
	}
	h.stopRollbackTimer(ctx)
	_ = os.Remove(h.firewallFile(firewallRolledBackName))
	h.guardKey = ""
	return h.saveFirewallState(FirewallState{})
}

func (h *linuxHost) SyncFirewallGuard(ctx context.Context, web80 bool) error {
	h.fw.Lock()
	defer h.fw.Unlock()
	h.guardWeb80 = web80
	st := h.loadFirewallState()
	if !st.Managed {
		return nil
	}
	if st.ArmedUntil > 0 {
		_, markErr := os.Stat(h.firewallFile(firewallRolledBackName))
		overdue := time.Now().Unix() > st.ArmedUntil+int64(firewallRollbackOverdue/time.Second)
		if (markErr == nil && !h.rollbackBusy(ctx)) || (overdue && !h.rollbackTimerActive(ctx) && !h.rollbackBusy(ctx)) {
			if err := h.noticeRollbackLocked(ctx, st); !errors.Is(err, ErrFirewallRolledBack) {
				return err // the restore failed: the armed state stays, the next sweep tries again
			}
			return nil
		}
		return nil // the window is open: nothing changes until it is confirmed
	}
	if !ufwEnabled(h.ufwConf) {
		// the owner turned UFW off by hand: management ends, nothing is changed back
		h.guardKey = ""
		return h.saveFirewallState(FirewallState{})
	}
	if h.guardKey != "" && time.Since(h.guardAt) < firewallGuardResync && h.guardKey == fmt.Sprint(web80, st.Exceptions, st.KeepTCP) {
		return h.guardErr
	}
	ssh, found := h.detectSSHPortsFound(ctx)
	if !found {
		return nil // sshd did not answer this time: the SSH rules stay as they are, never dropped on a guess
	}
	ssh = h.guardSSH(ssh, st)
	h.guardErr = h.syncGuardRules(ctx, guardWanted(ssh, web80, st.Exceptions))
	if h.guardErr == nil && !slices.Equal(ssh, st.SSH) {
		st.SSH = ssh
		h.guardErr = h.saveFirewallState(st)
	}
	h.guardKey, h.guardAt = fmt.Sprint(web80, st.Exceptions, st.KeepTCP), time.Now()
	return h.guardErr
}

// sleepCtx waits d or until ctx ends.
func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

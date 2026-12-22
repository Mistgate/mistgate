//go:build linux

package hostctl

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// tunHost is testHost plus a fake /proc/sys for forwarding and a runner that answers `nft list counters`.
func tunHost(t *testing.T) (*linuxHost, *[]call, *string) {
	t.Helper()
	h, calls := testHost(t)
	counters := new(string)
	base := h.run
	h.run = func(ctx context.Context, stdin, name string, args ...string) ([]byte, error) {
		if name == "nft" && len(args) > 0 && args[0] == "-j" {
			*calls = append(*calls, call{stdin, name, strings.Join(args, " ")})
			return []byte(*counters), nil
		}
		return base(ctx, stdin, name, args...)
	}
	for f, v := range map[string]string{
		"net/ipv4/ip_forward":             "0\n",
		"net/ipv6/conf/all/forwarding":    "0\n",
		"net/ipv6/conf/eth0/accept_ra":    "1\n",
		"net/ipv6/conf/ens3/accept_ra":    "2\n",
		"net/ipv6/conf/default/accept_ra": "1\n",
	} {
		p := filepath.Join(h.procSys, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return h, calls, counters
}

func counterJSON(port string, packets int) string {
	return `{"nftables":[{"metainfo":{"version":"1.0.9"}},{"counter":{"family":"inet","name":"udp_` + port + `","table":"mistgate_awg","handle":2,"packets":` +
		itoa(packets) + `,"bytes":1}}]}`
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

func readSys(t *testing.T, h *linuxHost, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(h.procSys, rel))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

func TestSetTunnelsInstallsOnceAndEnablesForwarding(t *testing.T) {
	h, calls, _ := tunHost(t)
	ctx := context.Background()
	ts := []Tunnel{tun(51842, "10.66.4.0/22", "fd66:66:0:1::/64")}
	if err := h.SetTunnels(ctx, ts, nil); err != nil {
		t.Fatal(err)
	}
	var nft []call
	for _, c := range *calls {
		if c.name == "nft" && c.args == "-f -" {
			nft = append(nft, c)
		}
	}
	if len(nft) != 1 || !strings.Contains(nft[0].stdin, "table inet mistgate_awg {") {
		t.Fatalf("calls: %+v", *calls)
	}
	if readSys(t, h, "net/ipv4/ip_forward") != "1" || readSys(t, h, "net/ipv6/conf/all/forwarding") != "1" {
		t.Error("forwarding is not on")
	}
	// The host's own RA acceptance survives IPv6 forwarding: accept_ra 1 -> 2, 2 stays.
	if readSys(t, h, "net/ipv6/conf/eth0/accept_ra") != "2" || readSys(t, h, "net/ipv6/conf/ens3/accept_ra") != "2" {
		t.Error("accept_ra was not raised to 2 before IPv6 forwarding")
	}
	// The same set again touches nothing.
	n := len(*calls)
	if err := h.SetTunnels(ctx, ts, nil); err != nil || len(*calls) != n {
		t.Fatalf("second call: err=%v calls=%d->%d", err, n, len(*calls))
	}
}

func TestSetTunnelsReappliesWhenPublishedPortsChange(t *testing.T) {
	h, calls, _ := tunHost(t)
	ctx := context.Background()
	ts := []Tunnel{tun(51842, "10.66.4.0/22", "")}
	first := []PublishedPort{{Network: "tcp", Port: 8443}, {Network: "udp", Port: 9443}}
	if err := h.SetTunnels(ctx, ts, first); err != nil {
		t.Fatal(err)
	}
	countApply := func() int {
		n := 0
		for _, c := range *calls {
			if c.name == "nft" && c.args == "-f -" && strings.Contains(c.stdin, "table inet mistgate_awg {") {
				n++
			}
		}
		return n
	}
	initial := countApply()
	if initial != 1 {
		t.Fatalf("initial tunnel table installs = %d", initial)
	}
	// Listener order and duplicate entries do not cause an unnecessary table replacement.
	if err := h.SetTunnels(ctx, ts, []PublishedPort{
		{Network: "udp", Port: 9443}, {Network: "tcp", Port: 8443}, {Network: "tcp", Port: 8443},
	}); err != nil || countApply() != initial {
		t.Fatalf("same listener set: err=%v installs=%d", err, countApply())
	}
	if err := h.SetTunnels(ctx, ts, []PublishedPort{{Network: "tcp", Port: 10443}}); err != nil {
		t.Fatal(err)
	}
	if countApply() != initial+1 {
		t.Fatalf("a changed listener port did not replace the tunnel table: installs=%d", countApply())
	}
	var last string
	found := false
	for i := len(*calls) - 1; i >= 0; i-- {
		if (*calls)[i].name == "nft" && (*calls)[i].args == "-f -" && strings.Contains((*calls)[i].stdin, "table inet mistgate_awg {") {
			last, found = (*calls)[i].stdin, true
			break
		}
	}
	if !found || !strings.Contains(last, `tcp dport { 443, 10443 } accept`) || strings.Contains(last, "8443") || strings.Contains(last, "9443") {
		t.Fatalf("replacement rules did not follow the listener set:\n%s", last)
	}
	if err := h.SetTunnels(ctx, ts, []PublishedPort{{Network: "tcp", Port: 10443}}); err != nil || countApply() != initial+1 {
		t.Fatalf("unchanged listener set reinstalled: err=%v installs=%d", err, countApply())
	}
}

func TestSetTunnelsIPv4OnlyLeavesIPv6Alone(t *testing.T) {
	h, _, _ := tunHost(t)
	if err := h.SetTunnels(context.Background(), []Tunnel{tun(51842, "10.66.4.0/22", "")}, nil); err != nil {
		t.Fatal(err)
	}
	if readSys(t, h, "net/ipv4/ip_forward") != "1" || readSys(t, h, "net/ipv6/conf/all/forwarding") != "0" ||
		readSys(t, h, "net/ipv6/conf/eth0/accept_ra") != "1" {
		t.Error("an IPv4-only tunnel changed IPv6 sysctls")
	}
}

func TestTunnelCountersSurviveReplacement(t *testing.T) {
	h, _, counters := tunHost(t)
	ctx := context.Background()
	a := tun(51842, "10.66.4.0/22", "")
	if err := h.SetTunnels(ctx, []Tunnel{a}, nil); err != nil {
		t.Fatal(err)
	}
	*counters = counterJSON("51842", 100)
	got, err := h.TunnelCounters(ctx)
	if err != nil || got[51842] != 100 {
		t.Fatalf("counters = %v, %v", got, err)
	}
	// A second tunnel replaces the table (the nft counters restart at 0): the 100 are carried over.
	if err := h.SetTunnels(ctx, []Tunnel{a, tun(40001, "10.66.8.0/22", "")}, nil); err != nil {
		t.Fatal(err)
	}
	*counters = counterJSON("51842", 7)
	got, _ = h.TunnelCounters(ctx)
	if got[51842] != 107 || got[40001] != 0 {
		t.Fatalf("after replacement: %v", got)
	}
	// A port that is removed and comes back starts from zero.
	if err := h.SetTunnels(ctx, []Tunnel{tun(40001, "10.66.8.0/22", "")}, nil); err != nil {
		t.Fatal(err)
	}
	if err := h.SetTunnels(ctx, []Tunnel{a, tun(40001, "10.66.8.0/22", "")}, nil); err != nil {
		t.Fatal(err)
	}
	*counters = counterJSON("51842", 1)
	if got, _ = h.TunnelCounters(ctx); got[51842] != 1 {
		t.Fatalf("a re-added port kept the old count: %v", got)
	}
}

func TestSetTunnelsBadInputTouchesNothing(t *testing.T) {
	h, calls, _ := tunHost(t)
	bad := tun(51842, "10.66.4.0/22", "")
	bad.Iface = "eth0"
	if err := h.SetTunnels(context.Background(), []Tunnel{bad}, nil); err == nil {
		t.Fatal("accepted")
	}
	if len(*calls) != 0 || readSys(t, h, "net/ipv4/ip_forward") != "0" {
		t.Errorf("a rejected set had effects: %+v", *calls)
	}
	if err := h.SetTunnels(context.Background(), []Tunnel{tun(51842, "10.66.4.0/22", "")}, []PublishedPort{{Network: "tcp", Port: 65536}}); err == nil {
		t.Fatal("accepted an out-of-range published port")
	}
	if len(*calls) != 0 || readSys(t, h, "net/ipv4/ip_forward") != "0" {
		t.Errorf("a rejected published-port set had effects: %+v", *calls)
	}
}

func TestSetTunnelsRetriesAfterSysctlFailure(t *testing.T) {
	h, calls, _ := tunHost(t)
	ts := []Tunnel{tun(51842, "10.66.4.0/22", "")}
	if err := os.Remove(filepath.Join(h.procSys, "net/ipv4/ip_forward")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(h.procSys, "net/ipv4/ip_forward"), 0o755); err != nil { // unwritable as a file
		t.Fatal(err)
	}
	if err := h.SetTunnels(context.Background(), ts, nil); err == nil {
		t.Fatal("a sysctl failure was not reported")
	}
	n := len(*calls)
	_ = h.SetTunnels(context.Background(), ts, nil)
	if len(*calls) == n {
		t.Error("the failed set was remembered as installed and never retried")
	}
}

// failNft makes `nft -f -` fail for a script that contains any of words, like a kernel without that part of nftables.
func failNft(h *linuxHost, calls *[]call, words ...string) {
	base := h.run
	h.run = func(ctx context.Context, stdin, name string, args ...string) ([]byte, error) {
		if name == "nft" && len(args) > 0 && args[0] == "-f" {
			for _, w := range words {
				if strings.Contains(stdin, w) {
					*calls = append(*calls, call{stdin, name, strings.Join(args, " ")})
					return []byte("Error: Could not process rule: No such file or directory"), errors.New("exit status 1")
				}
			}
		}
		return base(ctx, stdin, name, args...)
	}
}

func lastNft(calls []call) string {
	for i := len(calls) - 1; i >= 0; i-- {
		if calls[i].name == "nft" && calls[i].args == "-f -" {
			return calls[i].stdin
		}
	}
	return ""
}

func nftApplyScripts(calls []call) []string {
	var scripts []string
	for _, c := range calls {
		if c.name == "nft" && c.args == "-f -" {
			scripts = append(scripts, c.stdin)
		}
	}
	return scripts
}

// A kernel without nft reject must not take every tunnel of the node down: the IPv6 rule falls back to drop (it
// still keeps IPv6 off, only the app waits for a timeout), and if even that is refused, to no rule; the rest of the
// table (masquerade, isolation, input policy) is installed either way.
func TestSetTunnelsFallsBackWhenTheKernelHasNoReject(t *testing.T) {
	a := tun(51842, "10.66.4.0/22", "fd66:66:0:1::/64")
	a.RejectV6 = true
	for name, tc := range map[string]struct {
		fail     []string
		want     string // a line the installed script has
		wantNot  string
		fallback string
	}{
		"no reject":        {fail: []string{"reject"}, want: "meta nfproto ipv6 drop", wantNot: "reject", fallback: "drop"},
		"no ipv6 verdicts": {fail: []string{"reject", "nfproto ipv6 drop"}, want: "masquerade", wantNot: "nov6", fallback: "none"},
	} {
		t.Run(name, func(t *testing.T) {
			h, calls, _ := tunHost(t)
			failNft(h, calls, tc.fail...)
			ctx := context.Background()
			if err := h.SetTunnels(ctx, []Tunnel{a}, nil); err != nil {
				t.Fatalf("a missing IPv6 verdict dropped the whole tunnel table: %v", err)
			}
			got := lastNft(*calls)
			if !strings.Contains(got, tc.want) || strings.Contains(got, tc.wantNot) || !strings.Contains(got, "ip saddr 10.66.4.0/22") {
				t.Errorf("installed script:\n%s", got)
			}
			if readSys(t, h, "net/ipv4/ip_forward") != "1" {
				t.Error("forwarding is not on")
			}
			if got := h.TunnelV6Fallback(); got != tc.fallback {
				t.Errorf("fallback = %q, want %q", got, tc.fallback)
			}
			n := len(*calls)
			if err := h.SetTunnels(ctx, []Tunnel{a}, nil); err != nil || len(*calls) != n {
				t.Errorf("the same set was applied again: err=%v calls=%d->%d", err, n, len(*calls))
			}
			// the verdict that works is tried first again for the next set: reject is not remembered as broken
			b := tun(40001, "10.66.8.0/22", "")
			if err := h.SetTunnels(ctx, []Tunnel{a, b}, nil); err != nil || h.TunnelV6Fallback() != tc.fallback {
				t.Errorf("a changed set: err=%v fallback=%q", err, h.TunnelV6Fallback())
			}
		})
	}
	t.Run("a table nft refuses for another reason is still an error", func(t *testing.T) {
		h, calls, _ := tunHost(t)
		failNft(h, calls, "table inet")
		if err := h.SetTunnels(context.Background(), []Tunnel{a}, nil); err == nil {
			t.Fatal("not reported")
		}
		if h.TunnelV6Fallback() != "" {
			t.Errorf("fallback = %q", h.TunnelV6Fallback())
		}
	})
	t.Run("without the IPv6 rule nothing is retried", func(t *testing.T) {
		h, calls, _ := tunHost(t)
		failNft(h, calls, "table inet")
		plain := tun(51842, "10.66.4.0/22", "fd66:66:0:1::/64")
		if err := h.SetTunnels(context.Background(), []Tunnel{plain}, nil); err == nil {
			t.Fatal("not reported")
		}
		if n := len(*calls); n != 1 {
			t.Errorf("%d nft calls, want 1", n)
		}
	})
}

func TestSetTunnelsRetriesRejectOnceBeforeFallingBack(t *testing.T) {
	h, calls, _ := tunHost(t)
	a := tun(51842, "10.66.4.0/22", "fd66:66:0:1::/64")
	a.RejectV6 = true
	base := h.run
	failed := false
	h.run = func(ctx context.Context, stdin, name string, args ...string) ([]byte, error) {
		if name == "nft" && len(args) > 0 && args[0] == "-f" && strings.Contains(stdin, "meta nfproto ipv6 jump nov6rej") && !failed {
			failed = true
			*calls = append(*calls, call{stdin, name, strings.Join(args, " ")})
			return []byte("temporary nft failure"), errors.New("exit status 1")
		}
		return base(ctx, stdin, name, args...)
	}

	if err := h.SetTunnels(context.Background(), []Tunnel{a}, nil); err != nil {
		t.Fatal(err)
	}
	var rejected []string
	for _, script := range nftApplyScripts(*calls) {
		if strings.Contains(script, "meta nfproto ipv6 jump nov6rej") {
			rejected = append(rejected, script)
		}
	}
	if len(rejected) != 2 || rejected[0] != rejected[1] {
		t.Fatalf("reject scripts = %d, want one failed attempt followed by an identical retry: %#v", len(rejected), rejected)
	}
	if !strings.Contains(lastNft(*calls), "meta nfproto ipv6 jump nov6rej") || h.TunnelV6Fallback() != "" {
		t.Fatalf("transient failure fell back: script=\n%s\nfallback=%q", lastNft(*calls), h.TunnelV6Fallback())
	}
}

func TestSetTunnelsRetriesRejectOnSlowCadence(t *testing.T) {
	h, calls, _ := tunHost(t)
	now := time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)
	h.tun.now = func() time.Time { return now }
	a := tun(51842, "10.66.4.0/22", "fd66:66:0:1::/64")
	a.RejectV6 = true
	acceptReject := false
	base := h.run
	h.run = func(ctx context.Context, stdin, name string, args ...string) ([]byte, error) {
		if name == "nft" && len(args) > 0 && args[0] == "-f" &&
			strings.Contains(stdin, "meta nfproto ipv6 jump nov6rej") && !acceptReject {
			*calls = append(*calls, call{stdin, name, strings.Join(args, " ")})
			return []byte("Error: reject is not supported"), errors.New("exit status 1")
		}
		return base(ctx, stdin, name, args...)
	}
	if err := h.SetTunnels(context.Background(), []Tunnel{a}, nil); err != nil {
		t.Fatal(err)
	}
	if h.TunnelV6Fallback() != "drop" {
		t.Fatalf("initial fallback = %q, want drop", h.TunnelV6Fallback())
	}
	initialScripts := len(nftApplyScripts(*calls))
	acceptReject = true

	now = now.Add(tunnelV6RetryInterval - time.Nanosecond)
	if err := h.SetTunnels(context.Background(), []Tunnel{a}, nil); err != nil {
		t.Fatal(err)
	}
	if got := len(nftApplyScripts(*calls)); got != initialScripts || h.TunnelV6Fallback() != "drop" {
		t.Fatalf("retried before cadence: nft scripts %d->%d, fallback=%q", initialScripts, got, h.TunnelV6Fallback())
	}

	now = now.Add(time.Nanosecond)
	if err := h.SetTunnels(context.Background(), []Tunnel{a}, nil); err != nil {
		t.Fatal(err)
	}
	if got := len(nftApplyScripts(*calls)); got != initialScripts+1 || h.TunnelV6Fallback() != "" ||
		!strings.Contains(lastNft(*calls), "meta nfproto ipv6 jump nov6rej") {
		t.Fatalf("retry at cadence: nft scripts %d->%d, fallback=%q, last=\n%s", initialScripts, got, h.TunnelV6Fallback(), lastNft(*calls))
	}
}

func TestCleanupRemovesTunnelTableAndLinks(t *testing.T) {
	h, calls, _ := tunHost(t)
	linksDeleted := 0
	h.links = func() error { linksDeleted++; return nil }
	ctx := context.Background()
	if err := h.SetTunnels(ctx, []Tunnel{tun(51842, "10.66.4.0/22", "")}, nil); err != nil {
		t.Fatal(err)
	}
	*calls = nil
	if err := h.Cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	var deleted bool
	for _, c := range *calls {
		if c.name == "nft" && c.args == "-f -" && c.stdin == "add table inet mistgate_awg\ndelete table inet mistgate_awg\n" {
			deleted = true
		}
	}
	if !deleted || linksDeleted != 1 {
		t.Errorf("tunnel table deleted=%v, link cleanups=%d, calls=%+v", deleted, linksDeleted, *calls)
	}
	// After Cleanup the same set is installed again (the agent restarts into a clean host).
	*calls = nil
	if err := h.SetTunnels(ctx, []Tunnel{tun(51842, "10.66.4.0/22", "")}, nil); err != nil || len(*calls) == 0 {
		t.Errorf("not re-installed after cleanup: %v %+v", err, *calls)
	}
}

func TestOwnLink(t *testing.T) {
	for n, want := range map[string]bool{"mgawg51842": true, "mgawg": false, "mgwarp": true, "eth0": false, "wg0": false, "awg0": false, "mgwarp2": false, "lo": false} {
		if ownLink(n) != want {
			t.Errorf("ownLink(%q) = %v", n, !want)
		}
	}
}

// TestRenderedTunnelRulesetParses asks the real nft to parse the rendered script (-c: check only, nothing is installed).
// It needs nft and root (the kernel is consulted), so it is opt-in: MG_ROOT_TESTS=1, in WSL or a disposable VM.
func TestRenderedTunnelRulesetParses(t *testing.T) {
	if os.Getenv("MG_ROOT_TESTS") == "" || os.Geteuid() != 0 {
		t.Skip("set MG_ROOT_TESTS=1 and run as root")
	}
	if _, err := exec.LookPath("nft"); err != nil {
		t.Skip("no nft")
	}
	a := tun(51842, "10.66.4.0/22", "fd66:66:0:1::/64")
	b := tun(40001, "10.66.8.0/22", "")
	b.ViaWarp = true
	aDNS, bDNS := a, b
	aDNS.DNSPorts, bDNS.DNSPorts = [2]uint16{15353, 15354}, [2]uint16{18353, 18354}
	check := func(name, script string) {
		t.Helper()
		cmd := exec.Command("nft", "-c", "-f", "-")
		cmd.Stdin = strings.NewReader(script)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: nft rejects the script: %v\n%s\n%s", name, err, out, script)
		}
	}
	check("DNS table", renderTunnelDNS([]Tunnel{aDNS, bDNS}))
	for name, ports := range map[string][]PublishedPort{
		"no ports":   nil,
		"one tcp":    {{Network: "tcp", Port: 8443}},
		"tcp+udp":    {{Network: "tcp", Port: 8443}, {Network: "udp", Port: 3478}},
		"many mixed": {{Network: "udp", Port: 9000}, {Network: "udp", Port: 3478}, {Network: "tcp", Port: 8443}, {Network: "tcp", Port: 65535}},
	} {
		for tname, ts := range map[string][]Tunnel{"two": {a, b}, "one": {a}, "warp only": {b}, "resolver on": {aDNS, bDNS}, "none": nil} {
			script, err := RenderTunnels(ts, ports)
			if err != nil {
				t.Fatal(err)
			}
			check(name+"/"+tname, script)
		}
	}
}

// The agent restarted and no socket opened: the redirect the process before left on the host is deleted all the same.
func TestTunnelDNSWithoutPortsDeletesALeftover(t *testing.T) {
	h, calls, _ := tunHost(t)
	if err := h.SetTunnelDNS(context.Background(), []Tunnel{tun(51842, "10.66.4.0/22", "")}); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 || !strings.HasSuffix((*calls)[0].stdin, "delete table inet mistgate_awg_dns\n") {
		t.Fatalf("calls: %+v", *calls)
	}
}

func TestTunnelDNSIsApartFromTheTunnelTable(t *testing.T) {
	h, calls, _ := tunHost(t)
	now := time.Now()
	h.tun.now = func() time.Time { return now }
	refuse := true
	base := h.run
	h.run = func(ctx context.Context, stdin, name string, args ...string) ([]byte, error) {
		out, err := base(ctx, stdin, name, args...)
		if refuse && strings.Contains(stdin, "dnat") {
			return []byte("Error: Could not process rule: No such file or directory"), errors.New("exit status 1")
		}
		return out, err
	}
	ctx := context.Background()
	ts := []Tunnel{tun(51842, "10.66.4.0/22", "")}
	ts[0].DNSPorts = [2]uint16{16353, 16354}
	// A kernel without nft dnat: the tunnels stand, only their DNS is reported as missing.
	if err := h.SetTunnels(ctx, ts, nil); err != nil {
		t.Fatalf("the tunnel table depends on dnat: %v", err)
	}
	if err := h.SetTunnelDNS(ctx, ts); err == nil {
		t.Fatal("a refused dnat was not reported")
	}
	n := len(*calls)
	now = now.Add(tunnelDNSRetryInterval - time.Nanosecond)
	if err := h.SetTunnelDNS(ctx, ts); err == nil || len(*calls) != n {
		t.Fatalf("before the retry time: err %v, calls %d -> %d", err, n, len(*calls))
	}
	h.RetryNow()
	if err := h.SetTunnelDNS(ctx, ts); err == nil || len(*calls) == n {
		t.Fatalf("asked to retry now: err %v, calls %d -> %d", err, n, len(*calls))
	}
	n, now = len(*calls), now.Add(tunnelDNSRetryInterval-time.Nanosecond)
	refuse = false
	now = now.Add(time.Nanosecond)
	if err := h.SetTunnelDNS(ctx, ts); err != nil || len(*calls) == n {
		t.Fatalf("no retry: %v", err)
	}
	n = len(*calls)
	if err := h.SetTunnelDNS(ctx, ts); err != nil || len(*calls) != n {
		t.Fatalf("an installed set was installed again: %v", err)
	}
	// A tunnel whose sockets did not open has no redirect: the table goes, with nothing refused for a port 0.
	without := []Tunnel{tun(51842, "10.66.4.0/22", "")}
	if err := h.SetTunnelDNS(ctx, without); err != nil || strings.Contains((*calls)[len(*calls)-1].stdin, "dnat") || len(h.tun.dnsPorts) != 0 {
		t.Fatalf("without ports: %v %+v %v", err, (*calls)[len(*calls)-1], h.tun.dnsPorts)
	}
	if err := h.SetTunnelDNS(ctx, ts); err != nil || !slices.Equal(h.tun.dnsPorts, []string{"16353", "16354"}) {
		t.Fatalf("ports of the redirect: %v %v", err, h.tun.dnsPorts)
	}
	if err := h.SetTunnelDNS(ctx, nil); err != nil || !strings.HasSuffix((*calls)[len(*calls)-1].stdin, "delete table inet mistgate_awg_dns\n") {
		t.Fatalf("not deleted: %v %+v", err, (*calls)[len(*calls)-1])
	}
	n = len(*calls)
	bad := tun(51842, "10.66.4.0/22", "")
	bad.Iface = `x" accept`
	if err := h.SetTunnelDNS(ctx, []Tunnel{bad}); err == nil || len(*calls) != n {
		t.Fatalf("an unchecked name reached nft: %v", err)
	}
	// Cleanup deletes the table and forgets it was installed.
	if err := h.SetTunnelDNS(ctx, ts); err != nil {
		t.Fatal(err)
	}
	n = len(*calls)
	if err := h.cleanupTunnels(ctx); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc((*calls)[n:], func(c call) bool { return strings.HasSuffix(c.stdin, "delete table inet mistgate_awg_dns\n") }) {
		t.Fatalf("cleanup left the DNS table: %+v", (*calls)[n:])
	}
	n = len(*calls)
	if err := h.SetTunnelDNS(ctx, ts); err != nil || len(*calls) == n {
		t.Fatalf("not installed again after cleanup: %v", err)
	}
	if !OwnNftTable("inet", NftTunnelDNSTable) {
		t.Error("the doctor would take the DNS table for a foreign one")
	}
}

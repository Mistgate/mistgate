package ownprobe

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect"

	ownprobev1 "github.com/mistgate/mistgate/gen/mistgate/ownprobe/v1"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/countryreach"
	"github.com/mistgate/mistgate/internal/panel/store"
)

const (
	apiPrefix = "/aaaaaaaaaaaaaaaaaaaaaaaa/"
	apiURL    = "https://panel.example.test"
)

// The four commands a person can paste: the router's and the server's, to install and to update. The same download, the same hash
// check, the same timeouts; only what runs the script differs.
func TestCommandBuilders(t *testing.T) {
	hash := ScriptHash()
	token := "mgp_" + strings.Repeat("a", 52)
	const base = "https://panel.example.test/aaaaaaaaaaaaaaaaaaaaaaaa"
	got := map[string]func() (string, error){
		"router install": func() (string, error) { return BuildInstallCommand(apiURL, apiPrefix, token, hash) },
		"server install": func() (string, error) { return BuildServerInstallCommand(apiURL, apiPrefix, token, hash) },
		"router update":  func() (string, error) { return BuildUpdateCommand(apiURL, apiPrefix, hash) },
		"server update":  func() (string, error) { return BuildServerUpdateCommand(apiURL, apiPrefix, hash) },
	}
	want := map[string]string{
		"router install": "i(){ opkg install \"$1\" || { opkg update; opkg install \"$1\"; }; }; command -v curl >/dev/null || i curl; command -v sha256sum >/dev/null || i coreutils-sha256sum; [ -s /opt/etc/ssl/certs/ca-certificates.crt ] || i ca-bundle; cd /tmp &&\ncurl -fsS --connect-timeout 15 -m 120 -o mgp.sh '" + base + "/probe.sh'" +
			" && echo '" + hash + "  mgp.sh' | sha256sum -c - &&\nsh mgp.sh install '" + base + "' '" + token + "'",
		"server install": `f=$(mktemp) && curl -fsS --connect-timeout 15 -m 120 -o "$f" '` + base + `/probe.sh'` +
			` && echo "` + hash + `  $f" | sha256sum -c - && sudo sh "$f" install '` + base + "' '" + token + "'",
		"router update": "cd /tmp &&\ncurl -fsS --connect-timeout 15 -m 120 -o mgp.sh '" + base + "/probe.sh'" +
			" && echo '" + hash + "  mgp.sh' | sha256sum -c - &&\nsh mgp.sh upgrade '" + base + "'",
		"server update": `f=$(mktemp) && curl -fsS --connect-timeout 15 -m 120 -o "$f" '` + base + `/probe.sh'` +
			` && echo "` + hash + `  $f" | sha256sum -c - && sudo sh "$f" upgrade '` + base + "'",
	}
	for name, build := range got {
		command, err := build()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if command != want[name] {
			t.Errorf("%s:\n got %s\nwant %s", name, command, want[name])
		}
		isInstall := strings.Contains(name, "install")
		if strings.Contains(command, token) != isInstall || (strings.Contains(command, "opkg") != (name == "router install")) || strings.Contains(command, "sudo") != strings.HasPrefix(name, "server") {
			t.Errorf("%s has the wrong parts: %s", name, command)
		}
		if strings.Contains(command, "sha256sum -c -") == false || !strings.Contains(command, "--connect-timeout 15 -m 120") || strings.Contains(command, " -L") {
			t.Errorf("%s does not check the hash or bound the download: %s", name, command)
		}
	}
}

// Issue 410: the shell of Entware drops what is past 512 bytes of a pasted line, so with the longest address a command can have every
// line of the router's commands stays well below that, and every line but the last ends in &&, so nothing runs before the last one is read.
func TestRouterCommandLinesFitTheShellOfEntware(t *testing.T) {
	const maxLine = 400
	longest := "https://" + strings.Repeat("a", 200-len("https://")-len(strings.TrimSuffix(apiPrefix, "/")))
	if _, err := BuildUpdateCommand(longest+"a", apiPrefix, ScriptHash()); err == nil {
		t.Fatal("a longer address is accepted: this is not the longest one")
	}
	install, err := BuildInstallCommand(longest, apiPrefix, "mgp_"+strings.Repeat("a", 52), ScriptHash())
	if err != nil {
		t.Fatal(err)
	}
	update, err := BuildUpdateCommand(longest, apiPrefix, ScriptHash())
	if err != nil {
		t.Fatal(err)
	}
	for name, command := range map[string]string{"install": install, "update": update} {
		lines := strings.Split(command, "\n")
		for i, line := range lines {
			if len(line) > maxLine {
				t.Errorf("%s: line %d is %d bytes, more than %d: %s", name, i+1, len(line), maxLine, line)
			}
			if i < len(lines)-1 && !strings.HasSuffix(line, " &&") {
				t.Errorf("%s: line %d would run before the rest is read: %s", name, i+1, line)
			}
		}
	}
}

func TestCommandBuildersRejectUnusableInput(t *testing.T) {
	hash := ScriptHash()
	token := "mgp_" + strings.Repeat("a", 52)
	builders := map[string]func(url, prefix, hash string) (string, error){
		"router install": func(u, p, h string) (string, error) { return BuildInstallCommand(u, p, token, h) },
		"server install": func(u, p, h string) (string, error) { return BuildServerInstallCommand(u, p, token, h) },
		"router update":  BuildUpdateCommand,
		"server update":  BuildServerUpdateCommand,
	}
	hostileURLs := []string{
		"https://panel.example.test/'; touch /tmp/x; '", "https://panel.example.test/$(touch x)", "https://panel.example.test/`id`",
		"https://panel.example.test/a b", "https://panel.example.test/\n touch x", "https://panel.example.test/\"; id; \"", "https://user:pw@panel.example.test",
		"https://panel.example.test?x=1", "https://panel.example.test?", "https://panel.example.test#f", "http://panel.example.test", "panel.example.test", "https://",
		"https://pa'nel.example.test", "https://panel.example.test/a'b/", "https://panel.example.test/a\x00b", "https://panel.example.test/${IFS}x",
		"https://panel.example.test/a", "https://[2001:db8::1]", "https://" + strings.Repeat("a", 170),
	}
	badPrefixes := []string{"/aaaaaaaaaaaaaaaaaaaa;touch/", "/aaaa/", "aaaaaaaaaaaaaaaaaaaaaaaaaa", "/AAAAAAAAAAAAAAAAAAAAAAAA/", "/aaaaaaaaaaaaaaaaaaaa$(x)/", "/aaaaaaaaaaaaaaaaaaaa'''a/", ""}
	badHashes := []string{strings.Repeat("a", 60) + ";id;", "abc", strings.ToUpper(hash), hash + "a", "", strings.Repeat("a", 63) + "'", strings.Repeat("a", 62) + "$f"}
	for name, build := range builders {
		for _, u := range hostileURLs {
			if got, err := build(u, apiPrefix, hash); err == nil {
				t.Errorf("%s: unusable public URL %q produced a command: %s", name, u, got)
			}
		}
		for _, p := range badPrefixes {
			if _, err := build(apiURL, p, hash); err == nil {
				t.Errorf("%s: prefix %q accepted", name, p)
			}
		}
		for _, h := range badHashes {
			if _, err := build(apiURL, apiPrefix, h); err == nil {
				t.Errorf("%s: hash %q accepted", name, h)
			}
		}
	}
	// an install without a good token is no install, and the update has none to leak
	for _, bad := range []string{"", "mgp_aaaa", "mgp_" + strings.Repeat("a", 51) + "'", "mgp_" + strings.Repeat("A", 52), strings.Repeat("a", 56)} {
		if _, err := BuildInstallCommand(apiURL, apiPrefix, bad, hash); err == nil {
			t.Errorf("router install with token %q accepted", bad)
		}
		if _, err := BuildServerInstallCommand(apiURL, apiPrefix, bad, hash); err == nil {
			t.Errorf("server install with token %q accepted", bad)
		}
	}
}

// What the panel serves and what the commands check are one file: the hash in every command is the sha256 of the bytes of
// /probe.sh, and Get names the version the probes report.
func TestCommandsCheckTheServedFileAndGetNamesItsVersion(t *testing.T) {
	f := probeFixture(t)
	served := get(f.PublicHandler(""), "/probe.sh", homeIP)
	sum := sha256.Sum256(served.Body.Bytes())
	served256 := hex.EncodeToString(sum[:])
	ctx := auth.WithAdmin(context.Background(), store.Admin{ID: "adm_owner", Role: store.RoleOwner})
	r := rpc{f.Service}

	update, err := r.UpdateCommand(ctx, connect.NewRequest(&ownprobev1.OwnProbeServiceUpdateCommandRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	created, err := r.Create(ctx, connect.NewRequest(&ownprobev1.OwnProbeServiceCreateRequest{Name: "office", City: "Springfield", Kind: "home"}))
	if err != nil {
		t.Fatal(err)
	}
	for name, command := range map[string]string{"update": update.Msg.Command, "update (server)": update.Msg.ServerCommand,
		"install": created.Msg.Command, "install (server)": created.Msg.ServerCommand} {
		if !strings.Contains(command, served256+"  ") || !strings.Contains(command, "/aaaaaaaaaaaaaaaaaaaaaaaa/probe.sh") {
			t.Errorf("%s does not check the served file (%s): %s", name, served256, command)
		}
	}
	if !strings.Contains(created.Msg.Command, created.Msg.Token) || !strings.Contains(created.Msg.ServerCommand, created.Msg.Token) || created.Msg.ScriptSha256 != served256 {
		t.Errorf("Create = %+v", created.Msg)
	}
	// The token is random base32 and can spell "sudo" or "opkg" itself (one did: "...445mzsudoe5zjgha"): the words are looked
	// for in the commands without it.
	router := strings.ReplaceAll(created.Msg.Command, created.Msg.Token, "TOKEN")
	server := strings.ReplaceAll(created.Msg.ServerCommand, created.Msg.Token, "TOKEN")
	if strings.Contains(router, "sudo") || !strings.Contains(router, "opkg") || strings.Contains(server, "opkg") || !strings.Contains(server, "sudo sh") {
		t.Errorf("the two install commands are not for a router and for a server: %s | %s", created.Msg.Command, created.Msg.ServerCommand)
	}
	for _, c := range []string{update.Msg.Command, update.Msg.ServerCommand} {
		if strings.Contains(c, "mgp_") || strings.Contains(c, "install") || !strings.HasSuffix(c, " upgrade '"+apiURL+strings.TrimSuffix(apiPrefix, "/")+"'") {
			t.Errorf("an update command carries a token or does not pass the panel address: %s", c)
		}
	}
	// the version a probe is compared with is what Get says, the first 12 characters of that hash
	got, err := r.Get(ctx, connect.NewRequest(&ownprobev1.OwnProbeServiceGetRequest{}))
	if err != nil || got.Msg.ScriptVersion != served256[:12] || update.Msg.ScriptVersion != served256[:12] || ScriptVersion() != served256[:12] {
		t.Fatalf("Get script version = %q, %v; want %q", got.Msg.GetScriptVersion(), err, served256[:12])
	}
}

// The update command is the owner's, like every call of the service, and needs a public HTTPS address to be built.
func TestUpdateCommandIsOwnersAndNeedsAnAddress(t *testing.T) {
	f := probeFixture(t)
	r := rpc{f.Service}
	for name, c := range map[string]context.Context{
		"no admin": context.Background(), "helper": auth.WithAdmin(context.Background(), store.Admin{ID: "adm_x", Role: store.RoleHelper}),
		"token": auth.WithAdmin(context.Background(), store.Admin{ID: "token:abc", Role: store.RoleOwner}),
		"mcp":   auth.WithAdmin(context.Background(), store.Admin{ID: "mcp:abc", Role: store.RoleOwner}),
	} {
		if _, err := r.UpdateCommand(c, connect.NewRequest(&ownprobev1.OwnProbeServiceUpdateCommandRequest{})); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Errorf("UpdateCommand as %s: %v", name, err)
		}
	}
	for _, publicURL := range []string{"", "http://panel.example.test", "https://"} {
		g := probeFixture(t, func(c *Config) { c.PublicURL = func() string { return publicURL } })
		ctx := auth.WithAdmin(context.Background(), store.Admin{ID: "adm_owner", Role: store.RoleOwner})
		if _, err := (rpc{g.Service}).UpdateCommand(ctx, connect.NewRequest(&ownprobev1.OwnProbeServiceUpdateCommandRequest{})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Errorf("UpdateCommand with public URL %q: %v", publicURL, err)
		}
	}
}

func TestProbeCommandsFollowLivePublicURL(t *testing.T) {
	publicURL := ""
	f := probeFixture(t, func(c *Config) { c.PublicURL = func() string { return publicURL } })
	ctx := auth.WithAdmin(context.Background(), store.Admin{ID: "adm_owner", Role: store.RoleOwner})
	r := rpc{f.Service}
	request := &ownprobev1.OwnProbeServiceCreateRequest{Name: "office", City: "Springfield", Kind: "home"}
	if _, err := r.Create(ctx, connect.NewRequest(request)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("install without a public address: %v", err)
	}

	publicURL = "https://sub.example.com"
	created, err := r.Create(ctx, connect.NewRequest(request))
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{created.Msg.Command, created.Msg.ServerCommand} {
		if !strings.Contains(cmd, publicURL+"/") {
			t.Fatal("install did not use the subscription host")
		}
	}

	publicURL = "https://panel.example.com"
	updated, err := r.UpdateCommand(ctx, connect.NewRequest(&ownprobev1.OwnProbeServiceUpdateCommandRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{updated.Msg.Command, updated.Msg.ServerCommand} {
		if !strings.HasSuffix(cmd, " upgrade '"+publicURL+strings.TrimSuffix(apiPrefix, "/")+"'") {
			t.Fatal("update did not pass the restored address to the installed probe")
		}
	}
}

// A point names its probe in a field of its own, its operator and city stay in the network, and the port the reason comes from
// is the port of the target that gave it.
func TestPointCarriesTheProbeNameAndThePortOfItsReason(t *testing.T) {
	probe := store.OwnProbe{ID: "prb_de1", Name: "office", City: "Springfield", Kind: "home", ASN: 64512, Operator: "ExampleNet"}
	at := func(port uint16, kind string) Target {
		return Target{NodeID: "nod_de1", IP: "203.0.113.12", Port: port, Kind: kind, SNI: "target.example.test"}
	}
	ok := SyncResult{TCP: "ok", TLS: "ok", Fetch: "full"}
	judge := func(reference string, items ...targetResult) countryreach.Vantage {
		return judgeProbe(probe, items, reference, probeFixture(t).now)
	}

	dark := judge("blocked", targetResult{at(8443, "tls"), SyncResult{TCP: "ok", TLS: "reset", Fetch: "-"}})
	if dark.State != "dark" || dark.Why != "tls_reset" || dark.Port != 8443 || dark.ProbeName != "office" || dark.Network != "ExampleNet · Springfield" || dark.Kind != "home" {
		t.Errorf("a reset TLS = %+v", dark)
	}
	// the first dark target is the one named
	two := judge("blocked", targetResult{at(443, "tcp"), SyncResult{TCP: "timeout", TLS: "-", Fetch: "-"}}, targetResult{at(8443, "tls"), SyncResult{TCP: "ok", TLS: "reset", Fetch: "-"}})
	if two.Why != "tcp_timeout" || two.Port != 443 {
		t.Errorf("two dark targets = %+v", two)
	}
	// another port that reaches wins over the dark one: no reason, no port
	reach := judge("blocked", targetResult{at(443, "tls"), SyncResult{TCP: "timeout", TLS: "-", Fetch: "-"}}, targetResult{at(8443, "tls"), ok})
	if reach.State != "reach" || reach.Why != "" || reach.Port != 0 {
		t.Errorf("one port reaches = %+v", reach)
	}
	// a point that reaches but proves nothing, or says nothing about a target, names no port
	if v := judge("open", targetResult{at(443, "tls"), ok}); v.State != "uncertain" || v.Why != "no_filter" || v.Port != 0 {
		t.Errorf("an open reference = %+v", v)
	}
	if v := judge("blocked", targetResult{at(2053, "tls"), SyncResult{TCP: "refused", TLS: "-", Fetch: "-"}}); v.State != "uncertain" || v.Why != "tcp_reset" || v.Port != 2053 {
		t.Errorf("a refused port = %+v", v)
	}
	if v := makeVantage(probe, "uncertain", "no_control", false, false, probeFixture(t).now); v.Port != 0 || v.ProbeName != "office" || strings.Contains(v.Network, "probe") {
		t.Errorf("a point without a control = %+v", v)
	}
	// the name of an unnamed-network probe and the alert text: no word of any language in the network, the name in quotes
	bare := store.OwnProbe{ID: "prb_x", Name: "kitchen", ASN: 64496}
	if v := makeVantage(bare, "reach", "", true, true, probeFixture(t).now); v.Network != "AS64496" || v.ProbeName != "kitchen" {
		t.Errorf("a probe without operator or city = %+v", v)
	}
}

// What the probe's last finished round said of the reference address reaches the owner with the probe, before any point, and
// stays through the owner's "check now".
func TestProbeCarriesTheReferenceOfItsLastRound(t *testing.T) {
	f := probeFixture(t)
	f.enable(t)
	p, secret := f.probe(t, "prb_de1", "de1")
	ctx := auth.WithAdmin(context.Background(), store.Admin{ID: "adm_owner", Role: store.RoleOwner})
	r := rpc{f.Service}
	reference := func() string {
		t.Helper()
		got, err := r.Get(ctx, connect.NewRequest(&ownprobev1.OwnProbeServiceGetRequest{}))
		if err != nil || len(got.Msg.Probes) != 1 {
			t.Fatalf("Get = %+v, %v", got, err)
		}
		return got.Msg.Probes[0].Reference
	}
	if got := reference(); got != "" {
		t.Fatalf("a probe that has not finished a round says %q", got)
	}
	for _, c := range []struct{ wire, want string }{{"blocked", "filtered"}, {"open", "open"}, {"fail", "unavailable"}, {"blocked", "filtered"}} {
		f.setJob(t, p.ID, testJobID, defaultTargets)
		if w := post(f.PublicHandler(""), "/sync", homeIP, "Bearer "+secret, report(testJobID, "ok", c.wire, rowTLSOnly)); w.Code != http.StatusOK {
			t.Fatalf("sync = %d", w.Code)
		}
		if got := reference(); got != c.want {
			t.Fatalf("reference %q is shown as %q, want %q", c.wire, got, c.want)
		}
	}
	// "check now" and the switch-off do not make the probe forget it; a revocation and a new network do
	if _, err := r.CheckNow(ctx, connect.NewRequest(&ownprobev1.OwnProbeServiceCheckNowRequest{Id: p.ID})); err != nil {
		t.Fatal(err)
	}
	if got := reference(); got != "filtered" {
		t.Fatalf("after check now: %q", got)
	}
	if _, err := r.Disconnect(ctx, connect.NewRequest(&ownprobev1.OwnProbeServiceDisconnectRequest{})); err != nil {
		t.Fatal(err)
	}
	if got := reference(); got != "filtered" {
		t.Fatalf("after the switch-off: %q", got)
	}
	f.enable(t)
	if w := post(f.PublicHandler(""), "/sync", otherIP, "Bearer "+secret, report(noJobID, "ok", "blocked")); w.Code != http.StatusOK {
		t.Fatalf("sync from another network = %d", w.Code)
	}
	if got := reference(); got != "" {
		t.Fatalf("a probe on a network that nobody confirmed still shows %q", got)
	}
}

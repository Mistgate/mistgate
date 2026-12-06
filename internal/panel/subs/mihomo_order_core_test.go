package subs

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Observe the effective order in the core, not merely the order of the rendered YAML.
// Mihomo v1.19.34 reapplies multi-part filter priorities across providers after assembling a group.
func TestMihomoCoreOrderedGroups(t *testing.T) {
	bin := os.Getenv("MIHOMO_BIN")
	if bin == "" {
		t.Skip("set MIHOMO_BIN to the Mihomo v1.19.34 executable")
	}

	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead || r.URL.Path != "/health" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Connection", "close")
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(health.Close)
	healthURL := health.URL + "/health"
	target := health.Listener.Addr().(*net.TCPAddr)
	httpPort := orderedMihomoHTTPProxy(t, target.String())
	socksPort := orderedMihomoSOCKSProxy(t, target.Port)
	proxy := func(name, kind string, port int) string {
		return fmt.Sprintf("- {name: %q, type: %s, server: 127.0.0.1, port: %d}\n", name, kind, port)
	}
	p := mihomoProfile{title: "Order fixture"}
	for _, node := range []string{"DE-2", "LV", "DE-1", "KZ", "RU"} {
		// Both the country order and the order of transports deliberately differ from name sorting.
		p.names = append(p.names, node+" socks5", node+" http")
		p.lines = append(p.lines, proxy("fragment", "socks5", socksPort), proxy("fragment", "http", httpPort))
	}

	dir := t.TempDir()
	for _, provider := range []struct{ file, name string }{
		{"pasha.yaml", "Pasha"}, {"oversecure.yaml", "Oversecure"},
	} {
		var file strings.Builder
		file.WriteString("proxies:\n")
		for _, country := range []string{"DE", "KZ", "RU"} {
			file.WriteString(proxy(provider.name+" "+country, "http", httpPort))
		}
		if err := os.WriteFile(filepath.Join(dir, provider.file), []byte(file.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	tpl := fmt.Sprintf(`external-controller: '127.0.0.1:0'
log-level: info
geo-auto-update: false
unified-delay: false
proxies:
  - {name: '16', type: http, server: 127.0.0.1, port: %[3]d}
proxy-providers:
  mistgate-ordered-proxies:
    type: file
    path: pasha.yaml
    health-check: {enable: true, url: %[1]q, expected-status: '204'}
  oversecure:
    type: file
    path: oversecure.yaml
    health-check: {enable: true, url: %[1]q, expected-status: '204'}
proxy-groups:
  - name: Auto
    type: fallback
    mistgate-ordered-proxies: true
    use: [oversecure, mistgate-ordered-proxies]
    url: %[1]q
    expected-status: '204'
  - name: AI Auto
    type: fallback
    mistgate-ordered-proxies: true
    use: [mistgate-ordered-proxies, oversecure]
    filter: %[2]q
    exclude-filter: '(^| )RU( |$)'
    url: %[1]q
    expected-status: '204'
  - name: Native all proxies
    type: select
    include-all-proxies: true
  - name: Provider only
    type: select
    use: [mistgate-ordered-proxies, oversecure]
  - name: Numeric filter and folded proxies key
    type: select
    mistgate-ordered-proxies: true
    PROXIES: [DIRECT]
    filter: 0x10
  - name: Numeric fallback
    type: select
    mistgate-ordered-proxies: true
    filter: '^No match$'
    empty-fallback: 0x10
  - name: Exact proxies key
    type: select
    mistgate-ordered-proxies: true
    PROXIES: [REJECT]
    proxies: [DIRECT]
    filter: '^KZ'
rules: ['MATCH,Auto']
`, healthURL, "KZ`.*", httpPort)
	out, used := templated(t, tpl, p)
	if !used {
		t.Fatal("the built-in profile was sent")
	}
	if strings.Contains(out, "mistgate-ordered-proxies: true") || !strings.Contains(out, "include-all-proxies: true") {
		t.Fatal("rendered profile must strip Mistgate's directive and retain the native flag")
	}

	alphabetical := append(slices.Clone(p.names), "16")
	slices.Sort(alphabetical)

	got := orderedMihomoCoreProxies(t, bin, dir, out, healthURL, p.names)
	for _, want := range []struct {
		group, kind string
		all         []string
	}{
		{"Auto", "Fallback", []string{
			"DE-2 socks5", "DE-2 http", "LV socks5", "LV http", "DE-1 socks5", "DE-1 http", "KZ socks5", "KZ http", "RU socks5", "RU http",
			"16", "Oversecure DE", "Oversecure KZ", "Oversecure RU", "Pasha DE", "Pasha KZ", "Pasha RU",
		}},
		{"AI Auto", "Fallback", []string{
			"KZ socks5", "KZ http", "Pasha KZ", "Oversecure KZ",
			"DE-2 socks5", "DE-2 http", "LV socks5", "LV http", "DE-1 socks5", "DE-1 http", "16", "Pasha DE", "Oversecure DE",
		}},
		{"Provider only", "Selector", []string{"Pasha DE", "Pasha KZ", "Pasha RU", "Oversecure DE", "Oversecure KZ", "Oversecure RU"}},
		{"Native all proxies", "Selector", alphabetical},
		{"Numeric filter and folded proxies key", "Selector", []string{"DIRECT", "16"}},
		{"Numeric fallback", "Selector", []string{"16"}},
		{"Exact proxies key", "Selector", []string{"DIRECT", "KZ socks5", "KZ http"}},
	} {
		g := got[want.group]
		if g.Type != want.kind || !slices.Equal(g.All, want.all) || g.Now != want.all[0] {
			t.Errorf("%s: type=%q all=%q now=%q; want type=%q all=%q now=%q", want.group, g.Type, g.All, g.Now, want.kind, want.all, want.all[0])
		}
	}
}

type orderedMihomoProxy struct {
	Type  string   `json:"type"`
	All   []string `json:"all"`
	Now   string   `json:"now"`
	Extra map[string]struct {
		Alive   bool `json:"alive"`
		History []struct {
			Delay uint16 `json:"delay"`
		} `json:"history"`
	} `json:"extra"`
}

func orderedMihomoCoreProxies(t *testing.T, bin, dir, config, healthURL string, locals []string) map[string]orderedMihomoProxy {
	t.Helper()
	cfg := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfg, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	logFile, err := os.Create(filepath.Join(dir, "mihomo.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, bin, "-d", dir, "-f", cfg)
	// Don't inherit controller overrides, shell hooks or proxy environment variables.
	cmd.Env = []string{"NO_COLOR=1"}
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var exitErr error
	go func() {
		exitErr = cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		if t.Failed() {
			log, _ := os.ReadFile(logFile.Name())
			t.Logf("Mihomo output:\n%s", log)
		}
	})

	// Let the core bind port zero itself; reserving and releasing a Go listener would race other tests.
	bound := regexp.MustCompile(`RESTful API listening at: (127\.0\.0\.1:[0-9]+)`)
	client := &http.Client{Transport: &http.Transport{}, Timeout: time.Second}
	defer client.CloseIdleConnections()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	var status, endpoint string
	for {
		if endpoint == "" {
			status = "waiting for the loopback controller"
			log, err := os.ReadFile(logFile.Name())
			if err != nil {
				t.Fatal(err)
			}
			if m := bound.FindSubmatch(log); m != nil {
				endpoint = "http://" + string(m[1]) + "/proxies"
			}
		}
		if endpoint != "" {
			if got, err := orderedMihomoSnapshot(ctx, client, endpoint, healthURL, locals); err == nil {
				return got
			} else {
				status = err.Error()
			}
		}
		select {
		case <-done:
			t.Fatalf("Mihomo exited (%v): %s", exitErr, status)
		case <-ctx.Done():
			t.Fatalf("Mihomo did not become ready: %s", status)
		case <-tick.C:
		}
	}
}

func orderedMihomoSnapshot(ctx context.Context, client *http.Client, endpoint, healthURL string, locals []string) (map[string]orderedMihomoProxy, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET /proxies: %s", resp.Status)
	}
	var snapshot struct {
		Proxies map[string]orderedMihomoProxy `json:"proxies"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&snapshot); err != nil {
		return nil, err
	}
	// The controller can respond before provider loading or before the first health pass.
	all := snapshot.Proxies["Provider only"].All
	if !slices.Contains(all, "Pasha DE") || !slices.Contains(all, "Oversecure DE") {
		return nil, fmt.Errorf("file providers not loaded: %q", all)
	}
	for _, name := range locals {
		h := snapshot.Proxies[name].Extra[healthURL]
		// Before the first actual check, Mihomo considers proxies alive by default.
		if n := len(h.History); !h.Alive || n == 0 || h.History[n-1].Delay == 0 {
			return nil, fmt.Errorf("%q has no successful health check at %s", name, healthURL)
		}
	}
	return snapshot.Proxies, nil
}

func orderedMihomoHTTPProxy(t *testing.T, target string) int {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != target {
			http.Error(w, "only the local health endpoint is allowed", http.StatusForbidden)
			return
		}
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		orderedMihomoTunnel(conn, rw, target, func() error {
			if _, err := rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
				return err
			}
			return rw.Flush()
		})
	}))
	t.Cleanup(s.Close)
	return s.Listener.Addr().(*net.TCPAddr).Port
}

func orderedMihomoSOCKSProxy(t *testing.T, targetPort int) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	target := fmt.Sprintf("127.0.0.1:%d", targetPort)
	want := [10]byte{5, 1, 0, 1, 127, 0, 0, 1, byte(targetPort >> 8), byte(targetPort)}
	var workers sync.WaitGroup
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			workers.Go(func() {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
				// Accept only no-auth negotiation and an IPv4 CONNECT to the health fixture.
				var hello [3]byte
				if _, err := io.ReadFull(conn, hello[:]); err != nil || hello != [3]byte{5, 1, 0} {
					return
				}
				if _, err := conn.Write([]byte{5, 0}); err != nil {
					return
				}
				var request [10]byte
				if _, err := io.ReadFull(conn, request[:]); err != nil || request != want {
					return
				}
				orderedMihomoTunnel(conn, conn, target, func() error {
					_, err := conn.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0})
					return err
				})
			})
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-done
		workers.Wait()
	})
	return ln.Addr().(*net.TCPAddr).Port
}

func orderedMihomoTunnel(client net.Conn, in io.Reader, target string, ready func() error) {
	upstream, err := net.DialTimeout("tcp4", target, time.Second)
	if err != nil {
		return
	}
	defer upstream.Close()
	_ = upstream.SetDeadline(time.Now().Add(2 * time.Second))
	if err := ready(); err != nil {
		return
	}
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(upstream, in)
		_ = upstream.(*net.TCPConn).CloseWrite()
		close(done)
	}()
	_, _ = io.Copy(client, upstream)
	_ = client.Close()
	<-done
}

package nodecheck

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mistgate/mistgate/internal/node/blockpage"
	"github.com/mistgate/mistgate/internal/plugin"
)

// The site access check (backend-checks-plan PR2): which sites open from the node's own address. For each site of the command the
// agent resolves the name with the system's resolver, connects to port 443, makes the TLS handshake with a certificate check and
// asks GET https://host/path, with one redirect at most and at most 64 KB of the page. The layer it reports is the first that
// failed. It does not judge: whether a layer is a block is the panel's decision, from the table of its rules. Controls (sites that
// are open everywhere) go first; if none opens the node itself has no network and no other site is asked.
//
// Nothing here puts the node's address into a request, a log line or the answer: the answer holds the ids of the command and words.

// The limits of one run (plan PR2): a site 15 s, the whole run 120 s, four sites at a time, a page 64 KB, one redirect, 40 sites.
const (
	siteTimeout    = 15 * time.Second
	siteOverall    = 120 * time.Second
	siteParallel   = 4
	siteBodyLimit  = 64 << 10
	siteRedirects  = 1
	maxSiteCount   = 40
	maxMarkers     = 8
	maxMarkerBytes = 128
	maxPathBytes   = 128
	siteDialLimit  = 5 * time.Second // a connection that does not open in this long is tcp_timeout
	maxDialTries   = 3               // the addresses of a name that are tried
)

// ErrControlFailed is the answer of a run whose controls all failed: the node has no network (or no resolver) and no other site was
// asked. On a v6 run it is ErrNoIPv6, the same word as the IP region check says.
var ErrControlFailed = errors.New("control_failed")

// The layers of a site (agent.proto "NODE CHECKS"): the first that failed, or "ok".
const (
	LayerDNSFail        = "dns_fail"        // the name does not resolve on this family
	LayerDNSStub        = "dns_stub"        // it resolves to addresses that are not public: a stub of a resolver
	LayerTCPRefused     = "tcp_refused"     // the connection was refused or cannot be made
	LayerTCPTimeout     = "tcp_timeout"     // nobody answered the connection
	LayerTLSReset       = "tls_reset"       // the handshake did not finish: reset, closed or silent
	LayerTLSCert        = "tls_cert"        // the certificate is not one for this name
	LayerHTTPStatus     = "http_status"     // an answer with its status (0: no answer after the handshake)
	LayerBodyMarker     = "body_marker"     // the page holds one of the command's markers
	LayerRedirectRegion = "redirect_region" // the address of the redirect holds one of the command's markers
	LayerOK             = "ok"
)

// Site is one site of a command. A control is a site that is open everywhere: it tells a node without a network from a site that is
// shut. Markers are phrases, matched in lower case anywhere in the page and in the address a redirect leads to.
type Site struct {
	ID      string
	Host    string // a DNS name, never an address
	Path    string // starts with /
	Control bool
	Markers []string
}

// SiteEntry is what one site said, as the agent reports it. Marker is the index of the first marker that matched (-1: none) and Rule
// the name of the common block-page rule that matched (internal/node/blockpage); Challenge is a Cloudflare challenge.
type SiteEntry struct {
	ID        string `json:"id"`
	Layer     string `json:"layer"`
	HTTP      int    `json:"http"`
	MS        int    `json:"ms"`
	Marker    int    `json:"marker"`
	Rule      string `json:"rule"`
	Challenge bool   `json:"challenge"`
}

// SiteResult is the JSON of the answer. A site that was not finished when the run's time ran out is not in it.
type SiteResult struct {
	Sites []SiteEntry `json:"sites"`
}

// SiteOptions is one run. The zero values of the limits take the plan's; the unexported ones are the seams of the tests.
type SiteOptions struct {
	Family   int
	Sites    []Site
	Overall  time.Duration
	Request  time.Duration
	Parallel int

	dialLimit  time.Duration
	resolve    func(ctx context.Context, network, host string) ([]netip.Addr, error)
	dial       func(ctx context.Context, network, addr string) (net.Conn, error)
	allowLocal bool
	rootCAs    *x509.CertPool
}

var siteID = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)

// ValidSites says the command is one this agent runs: 1 to 40 sites with an id, a DNS name (never an address), a path and markers
// within the limits, at least one control, no id twice.
func ValidSites(sites []Site) bool {
	if len(sites) == 0 || len(sites) > maxSiteCount {
		return false
	}
	seen := map[string]bool{}
	controls := 0
	for _, s := range sites {
		if !siteID.MatchString(s.ID) || seen[s.ID] || !plugin.ValidWarpReachDomain(s.Host) || !validPath(s.Host, s.Path) || len(s.Markers) > maxMarkers {
			return false
		}
		if _, err := netip.ParseAddr(s.Host); err == nil {
			return false
		}
		seen[s.ID] = true
		for _, m := range s.Markers {
			if m == "" || len(m) > maxMarkerBytes || !utf8.ValidString(m) {
				return false
			}
		}
		if s.Control {
			controls++
		}
	}
	return controls > 0
}

func validPath(host, p string) bool {
	if p == "" || p[0] != '/' || len(p) > maxPathBytes {
		return false
	}
	for _, r := range p {
		if r <= ' ' || r == 0x7f || r == '#' {
			return false
		}
	}
	u, err := url.Parse("https://" + host + p)
	return err == nil && u.Host == host && u.User == nil
}

// RunSites asks the sites of the command (controls first, then four at a time) and reports what each said. A site that fails fails
// alone. It returns ErrControlFailed (ErrNoIPv6 on a v6 run) when no control opened, ErrBadParams for a command it does not run, and
// the context's error when ctx ends: then there is no result at all. When only the run's own time ends the sites that were done are
// the result.
func RunSites(ctx context.Context, o SiteOptions) (SiteResult, error) {
	if (o.Family != 4 && o.Family != 6) || !ValidSites(o.Sites) {
		return SiteResult{}, ErrBadParams
	}
	o.Overall = orDefault(o.Overall, siteOverall)
	o.Request = orDefault(o.Request, siteTimeout)
	if o.Parallel <= 0 {
		o.Parallel = siteParallel
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, o.Overall)
	defer cancel()
	r := newSiteRun(o)

	var controls, others []Site
	for _, s := range o.Sites {
		if s.Control {
			controls = append(controls, s)
		} else {
			others = append(others, s)
		}
	}
	done := r.checkAll(ctx, controls)
	if err := parent.Err(); err != nil {
		return SiteResult{}, err
	}
	opened := false
	for _, e := range done {
		opened = opened || e.HTTP > 0
	}
	if !opened {
		if o.Family == 6 {
			return SiteResult{}, ErrNoIPv6
		}
		return SiteResult{}, ErrControlFailed
	}
	done = append(done, r.checkAll(ctx, others)...)
	if err := parent.Err(); err != nil {
		return SiteResult{}, err
	}
	return SiteResult{Sites: done}, nil
}

// siteRun is one run: a transport of its own (no proxy, no kept connections) that dials the family of the run and nothing else.
type siteRun struct {
	o       SiteOptions
	network string // tcp4 | tcp6
	ipnet   string // ip4 | ip6
	hc      *http.Client
}

func newSiteRun(o SiteOptions) *siteRun {
	r := &siteRun{o: o, network: "tcp4", ipnet: "ip4"}
	if o.Family == 6 {
		r.network, r.ipnet = "tcp6", "ip6"
	}
	tr := &http.Transport{
		Proxy:                 nil, // the node's own route, not whatever the environment says
		DisableKeepAlives:     true,
		DialTLSContext:        r.dialTLS,
		ResponseHeaderTimeout: o.Request,
	}
	r.hc = &http.Client{Transport: tr, Timeout: o.Request + 5*time.Second} // no Jar: no cookies
	r.hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > siteRedirects || req.URL.Scheme != "https" {
			return http.ErrUseLastResponse
		}
		return nil
	}
	return r
}

// checkAll checks the sites in parallel and returns those that were finished, in the order of the command.
func (r *siteRun) checkAll(ctx context.Context, sites []Site) []SiteEntry {
	entries := make([]SiteEntry, len(sites))
	ok := make([]bool, len(sites))
	var wg sync.WaitGroup
	sem := make(chan struct{}, r.o.Parallel)
	for i, s := range sites {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			entries[i], ok[i] = r.check(ctx, s)
		}()
	}
	wg.Wait()
	var out []SiteEntry
	for i := range entries {
		if ok[i] {
			out = append(out, entries[i])
		}
	}
	return out
}

// check asks one site; once more when nobody answered the connection and the site's time allows. It is false when the run's own
// context ended: the site is not finished.
func (r *siteRun) check(ctx context.Context, s Site) (SiteEntry, bool) {
	start := time.Now()
	sctx, cancel := context.WithTimeout(ctx, r.o.Request)
	defer cancel()
	e := r.attempt(sctx, s)
	if e.Layer == LayerTCPTimeout && sctx.Err() == nil {
		e = r.attempt(sctx, s)
	}
	if ctx.Err() != nil {
		return SiteEntry{}, false
	}
	e.MS = int(min(time.Since(start).Milliseconds(), maxMS))
	return e, true
}

// layerError is a failure that has its layer: the dial functions return it and attempt reads it back.
type layerError struct {
	layer string
	err   error
}

func (e *layerError) Error() string { return e.layer + ": " + e.err.Error() }
func (e *layerError) Unwrap() error { return e.err }

// attempt is one request and the layer it ended in.
func (r *siteRun) attempt(ctx context.Context, s Site) SiteEntry {
	e := SiteEntry{ID: s.ID, Marker: -1}
	redirected := false
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+s.Host+s.Path, nil)
	if err != nil {
		e.Layer = LayerHTTPStatus
		return e
	}
	req.Header.Set("User-Agent", userAgentBrowser)
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	hc := *r.hc
	check := hc.CheckRedirect
	hc.CheckRedirect = func(rq *http.Request, via []*http.Request) error {
		redirected = true
		return check(rq, via)
	}
	resp, err := hc.Do(req)
	if err != nil {
		var le *layerError
		if errors.As(err, &le) {
			e.Layer = le.layer
		} else {
			e.Layer = LayerHTTPStatus // the handshake was made and then nothing came: no status
		}
		return e
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, siteBodyLimit)) // a cut-off page still has its status and its head
	e.HTTP = resp.StatusCode
	verdict, rule := blockpage.Classify(resp.StatusCode, resp.Header, body)
	e.Rule, e.Challenge = rule, verdict == blockpage.Challenge

	// where a redirect leads (a 3xx that was not followed names it in Location; one that was followed is the request's address)
	var leads []string
	if loc := resp.Header.Get("Location"); loc != "" {
		leads = append(leads, strings.ToLower(loc))
	}
	if redirected {
		leads = append(leads, strings.ToLower(resp.Request.URL.String()))
	}
	page := strings.ToLower(string(body))
	switch {
	case markerIn(s.Markers, leads, &e.Marker):
		e.Layer = LayerRedirectRegion
	case markerIn(s.Markers, []string{page}, &e.Marker):
		e.Layer = LayerBodyMarker
	case verdict == blockpage.OK && resp.StatusCode < 400:
		e.Layer = LayerOK
	default:
		e.Layer = LayerHTTPStatus
	}
	return e
}

// markerIn sets idx to the first marker (in the order of the command) found in any of the texts.
func markerIn(markers, texts []string, idx *int) bool {
	for i, m := range markers {
		m = strings.ToLower(m)
		for _, t := range texts {
			if strings.Contains(t, m) {
				*idx = i
				return true
			}
		}
	}
	return false
}

// dialTLS is the transport's dial for https: it resolves the name (the system's resolver, the run's family), refuses a name that
// leads to no public address, connects to one of the first addresses and makes the handshake. Each failure is a layerError.
func (r *siteRun) dialTLS(ctx context.Context, _, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, &layerError{LayerDNSFail, err}
	}
	resolve := r.o.resolve
	if resolve == nil {
		resolve = func(ctx context.Context, network, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, network, host)
		}
	}
	all, err := resolve(ctx, r.ipnet, host)
	if err != nil || len(all) == 0 {
		return nil, &layerError{LayerDNSFail, orErr(err, errors.New("no address"))}
	}
	var addrs []netip.Addr
	for _, a := range all {
		a = a.Unmap().WithZone("")
		if r.o.allowLocal || publicAddr(a) {
			addrs = append(addrs, a)
		}
	}
	if len(addrs) == 0 {
		return nil, &layerError{LayerDNSStub, errNonPublic}
	}
	dial := r.o.dial
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	dctx, cancel := context.WithTimeout(ctx, orDefault(r.o.dialLimit, siteDialLimit))
	defer cancel()
	var conn net.Conn
	var derr error
	for _, a := range addrs[:min(len(addrs), maxDialTries)] {
		if conn, derr = dial(dctx, r.network, net.JoinHostPort(a.String(), port)); derr == nil {
			break
		}
		if dctx.Err() != nil {
			break
		}
	}
	if conn == nil {
		layer := LayerTCPRefused
		var ne net.Error
		if dctx.Err() != nil || (errors.As(derr, &ne) && ne.Timeout()) {
			layer = LayerTCPTimeout
		}
		return nil, &layerError{layer, derr}
	}
	tc := tls.Client(conn, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12, RootCAs: r.o.rootCAs})
	if err := tc.HandshakeContext(ctx); err != nil {
		conn.Close()
		layer := LayerTLSReset
		var cv *tls.CertificateVerificationError
		var inv x509.CertificateInvalidError
		var unk x509.UnknownAuthorityError
		var hn x509.HostnameError
		if errors.As(err, &cv) || errors.As(err, &inv) || errors.As(err, &unk) || errors.As(err, &hn) {
			layer = LayerTLSCert
		}
		return nil, &layerError{layer, err}
	}
	return tc, nil
}

func orErr(err, def error) error {
	if err != nil {
		return err
	}
	return def
}

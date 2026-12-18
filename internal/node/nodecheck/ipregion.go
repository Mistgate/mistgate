package nodecheck

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"syscall"
	"time"
)

// The limits of one run (plan PR1): a request 15 s, the whole run of a family 90 s, four requests at a time, a body 256 KiB, three
// redirects.
const (
	requestTimeout = 15 * time.Second
	overallTimeout = 90 * time.Second
	parallelism    = 4
	maxBody        = 256 << 10
	maxRedirects   = 3
	maxSources     = 40
	maxMS          = 120_000
)

var (
	// ErrNoNetwork is the answer of a v4 run whose canary did not answer: the node has no network, so no source can be judged.
	ErrNoNetwork = errors.New("no_network")
	// ErrNoIPv6 is the same on a v6 run: the node has no working IPv6, which is not a fault.
	ErrNoIPv6 = errors.New("no_ipv6")
	// ErrBadParams is a request the agent does not run.
	ErrBadParams = errors.New("bad_params")

	errInsecureRedirect = errors.New("redirect to a non-https address")
	errNonPublic        = errors.New("non-public address")
)

// Entry is what one source said, as the agent reports it.
type Entry struct {
	ID      string `json:"id"`
	Country string `json:"country,omitempty"`
	Value   string `json:"value,omitempty"`
	Reason  string `json:"reason"`
	MS      int    `json:"ms,omitempty"`
	Anon    string `json:"anon,omitempty"`
	Type    string `json:"type,omitempty"`
}

// Result is the JSON of the answer: params["result"] of the CommandResult. Egress is the address the node goes out from, as the
// canary saw it; the panel uses it in memory and keeps it nowhere.
type Result struct {
	Egress  string  `json:"egress"`
	Sources []Entry `json:"sources"`
}

// Options is one run. Family is 4 or 6 and every dial of the run uses it only. The zero values of the rest take the plan's limits;
// the unexported ones are the seams of the tests.
type Options struct {
	Family   int
	Sources  []string // ids to ask; empty = every source that is not OptIn
	Overall  time.Duration
	Request  time.Duration
	Parallel int

	table      []Source
	dial       func(ctx context.Context, network, addr string) (net.Conn, error)
	allowLocal bool
	rootCAs    *x509.CertPool
}

// Run asks the sources of the table (in parallel, the canary first) and reports what each said. A source that fails fails alone.
// It returns ErrNoNetwork or ErrNoIPv6 when the canary says the node cannot reach anything, and the context's error when ctx ends:
// then there is no result at all.
func Run(ctx context.Context, o Options) (Result, error) {
	if o.Family != 4 && o.Family != 6 {
		return Result{}, ErrBadParams
	}
	tbl := o.table
	if tbl == nil {
		tbl = table
	}
	ids := o.Sources
	if len(ids) == 0 {
		for _, s := range tbl {
			if !s.OptIn {
				ids = append(ids, s.ID)
			}
		}
	}
	if len(ids) > maxSources {
		return Result{}, ErrBadParams
	}
	o.Overall = orDefault(o.Overall, overallTimeout)
	o.Request = orDefault(o.Request, requestTimeout)
	if o.Parallel <= 0 {
		o.Parallel = parallelism
	}

	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, o.Overall)
	defer cancel()
	c := newClient(o)

	var res Result
	entries := make([]Entry, len(ids))
	byID := map[string]int{}
	var todo []int
	for i, id := range ids {
		entries[i] = Entry{ID: id}
		src, ok := lookup(tbl, id)
		if _, dup := byID[id]; dup || !ok {
			entries[i].Reason = ReasonUnsupported
			continue
		}
		byID[id] = i
		if o.Family == 6 && !src.V6 {
			entries[i].Reason = ReasonNoFamily
			continue
		}
		todo = append(todo, i)
	}

	// the canary: if it is not among the sources asked it is asked all the same, and left out of the answer
	canary, hasCanary := lookup(tbl, Canary)
	if hasCanary && !(o.Family == 6 && !canary.V6) {
		i, asked := byID[Canary]
		e, rd := c.ask(ctx, canary)
		if err := parent.Err(); err != nil {
			return Result{}, err
		}
		if e.Reason == ReasonNoAnswer {
			if o.Family == 6 {
				return Result{}, ErrNoIPv6
			}
			return Result{}, ErrNoNetwork
		}
		if rd.Egress.IsValid() && rd.Egress.Is4() == (o.Family == 4) {
			res.Egress = rd.Egress.String()
		}
		if asked {
			entries[i] = e
			todo = remove(todo, i)
		}
	}

	var wg sync.WaitGroup
	sem := make(chan struct{}, o.Parallel)
	for _, i := range todo {
		src, _ := lookup(tbl, ids[i])
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			entries[i], _ = c.ask(ctx, src)
		}()
	}
	wg.Wait()
	if err := parent.Err(); err != nil {
		return Result{}, err
	}
	res.Sources = entries
	return res, nil
}

func orDefault(d, def time.Duration) time.Duration {
	if d <= 0 {
		return def
	}
	return d
}

func lookup(tbl []Source, id string) (Source, bool) {
	for _, s := range tbl {
		if s.ID == id {
			return s, true
		}
	}
	return Source{}, false
}

func remove(s []int, v int) []int {
	out := s[:0:0]
	for _, x := range s {
		if x != v {
			out = append(out, x)
		}
	}
	return out
}

// ---------------------------------------------------------------------------------------------------------------------
// the client

type client struct {
	hc      *http.Client
	timeout time.Duration
}

// newClient is a client of its own for one run: no proxy, no cookies, no kept connections, redirects only to https and at most
// three, every dial on the family of the run and refused for an address that is not public.
func newClient(o Options) *client {
	network := "tcp4"
	if o.Family == 6 {
		network = "tcp6"
	}
	d := &net.Dialer{Timeout: 10 * time.Second}
	if !o.allowLocal {
		d.Control = rejectNonPublic
	}
	dial := d.DialContext
	if o.dial != nil {
		dial = o.dial
	}
	tr := &http.Transport{
		Proxy: nil, // the node's own route, not whatever the environment says
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			return dial(ctx, network, addr) // whatever the URL's scheme asked, the family of the run
		},
		DisableKeepAlives:     true,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: o.Request,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: o.rootCAs},
	}
	hc := &http.Client{Transport: tr, Timeout: o.Request + 5*time.Second} // no Jar: no cookies
	hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > maxRedirects {
			return fmt.Errorf("more than %d redirects", maxRedirects)
		}
		if req.URL.Scheme != "https" {
			return errInsecureRedirect
		}
		return nil
	}
	return &client{hc: hc, timeout: o.Request}
}

// rejectNonPublic is the dialer's guard (as speedtest's): a private, link-local, loopback or shared (CGNAT) address is never dialled,
// so a name that a source or a redirect points into the node's own network gets nothing.
func rejectNonPublic(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return errNonPublic
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !publicAddr(ip.WithZone("")) {
		return errNonPublic
	}
	return nil
}

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

func publicAddr(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsGlobalUnicast() && !a.IsPrivate() && !cgnat.Contains(a)
}

// get makes one request. A plain-http source is not redirected. With wantBody false the body is not read.
func (c *client) get(ctx context.Context, rawurl string, s Source, wantBody bool) (Response, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawurl, nil)
	if err != nil {
		return Response{}, err
	}
	req.Header.Set("User-Agent", userAgentAPI)
	if s.Page {
		req.Header.Set("User-Agent", userAgentBrowser)
		req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	}
	hc := c.hc
	if s.Plain {
		cp := *hc
		cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		hc = &cp
	}
	resp, err := hc.Do(req)
	if err != nil {
		return Response{}, err
	}
	defer resp.Body.Close()
	r := Response{Status: resp.StatusCode, Header: resp.Header, URL: resp.Request.URL.String()}
	if wantBody {
		r.Body, err = io.ReadAll(io.LimitReader(resp.Body, maxBody))
		if err != nil {
			return Response{}, err
		}
	}
	return r, nil
}

// ask runs one source and turns whatever happened into an Entry. Nothing it returns carries the text of an error or of a body.
func (c *client) ask(ctx context.Context, s Source) (Entry, Reading) {
	start := time.Now()
	e := Entry{ID: s.ID}
	var rd Reading
	var err error
	if s.run != nil {
		rd, err = s.run(ctx, c)
	} else {
		var r Response
		r, err = c.get(ctx, s.URL, s, true)
		switch {
		case err != nil:
		case r.Status >= 500:
			err = errUnavailable
		default:
			rd, err = s.parse(r)
		}
	}
	e.MS = int(min(time.Since(start).Milliseconds(), maxMS))
	switch {
	case err == nil:
		e.Reason, e.Country, e.Value, e.Anon, e.Type = ReasonOK, rd.Country, rd.Value, rd.Anon, rd.Type
	case errors.Is(err, errLimited):
		e.Reason = ReasonLimited
	case errors.Is(err, errParser):
		e.Reason = ReasonParser
	default: // the network, a timeout, a 5xx, a refused redirect, a cancelled run
		e.Reason = ReasonNoAnswer
	}
	return e, rd
}

var errUnavailable = errors.New("server error")

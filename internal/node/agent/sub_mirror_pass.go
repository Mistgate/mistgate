package agent

// The live pass of a subscription mirror (design/adr/0020-subscription-mirrors.md): a request under the role's prefix goes
// on to the panel's public subscription address, with the node's pass and the client's address, and the panel's fresh answer
// is shown. Only when the panel cannot be asked does the node answer from its records (sub_mirror_serve.go). The panel marks
// its answers to a trusted pass, so anything unmarked (a foreign page, a captive portal, a proxy's error) is not the panel.
//
// The address holds the token and net/http puts addresses into its errors, so no error of a pass is kept or logged: only a
// code, once per change between "the panel answers" and "it does not".

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mistgate/mistgate/internal/subclient"
)

const (
	mirrorPassBody   = 128 << 10 // of a request: the largest is the report of a server check
	mirrorPassBuffer = 1 << 20   // of an answer, read before any of it is sent: a cut connection can still be answered offline
	mirrorPassAtOnce = 16        // no more: a subscription host before the panel takes 16 of one address when it is busy
	mirrorPassEach   = 6         // of one source

	mirrorDialWait     = 3 * time.Second  // connect and TLS
	mirrorSnapshotWait = 4 * time.Second  // the whole answer, when a snapshot can stand in for it
	mirrorPanelWait    = 12 * time.Second // and when nothing can
	mirrorSealedWait   = 9 * time.Second  // of the Mistgate client, which gives a mirror 10 s: the node must see the silence first
	mirrorVain         = time.Second      // a failure after this long is a wait worth sparing the others
	mirrorAway         = 15 * time.Second // after waiting in vain; then one request looks again
	mirrorSayEvery     = time.Minute      // the log: any client can bring about an unmarked answer
)

// mirrorPass is the way to one panel address with one pass; a role with another address or secret gets another one, so what
// it remembers of the panel being away starts over.
type mirrorPass struct {
	base      *url.URL
	auth      string // "<node id> <pass secret>"; a secret
	transport *http.Transport
	roots     *x509.CertPool      // of the panel's certificate; nil = the system's (tests set it)
	dialAt    func(string) string // where an address is dialled (ownHostAddr); nil = as it is
	now       func() time.Time
	places    *mirrorPlaces
	// Fields so that tests can shorten them.
	dialWait, snapshotWait, panelWait, sealedWait, vain, away time.Duration

	mu      sync.Mutex
	until   time.Time // nobody waits for the panel until then; zero = requests go on to it
	probing bool      // one request is looking whether it is back
	last    time.Time // when it last answered
	lost    bool      // the last try brought no answer of the panel, as the log says
	said    time.Time // when the log last said so, or that it is back
}

// newMirrorPass is the pass of role for the node nodeID. Every request has a connection of its own: networks that freeze a
// foreign TLS connection count its bytes (16 KB in Russia), so a shared one would die after a few small answers and take the
// later requests with it.
func newMirrorPass(nodeID string, role *mirrorRole, now func() time.Time) *mirrorPass {
	base, err := url.Parse(role.BaseURL)
	if err != nil {
		return nil // mirrorRole.valid has parsed it
	}
	p := &mirrorPass{base: base, auth: nodeID + " " + role.PassSecret, now: now, places: newMirrorPlaces(mirrorPassAtOnce, mirrorPassEach),
		dialWait: mirrorDialWait, snapshotWait: mirrorSnapshotWait, panelWait: mirrorPanelWait, sealedWait: mirrorSealedWait, vain: mirrorVain, away: mirrorAway}
	// No Proxy: the environment's does not apply. No compression of its own: the client's Accept-Encoding goes through.
	p.transport = &http.Transport{DialTLSContext: p.dial, DisableCompression: true, DisableKeepAlives: true,
		MaxResponseHeaderBytes: 32 << 10}
	return p
}

func (p *mirrorPass) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, p.dialWait)
	defer cancel()
	if p.dialAt != nil {
		addr = p.dialAt(addr)
	}
	d := tls.Dialer{Config: &tls.Config{ServerName: p.base.Hostname(), RootCAs: p.roots, MinVersion: tls.VersionTLS12}}
	return d.DialContext(ctx, network, addr)
}

// ownHostAddr is where the node dials addr: the loopback when it is itself the subscription host of that name, because its
// own public address may not be reachable from inside (1:1 NAT).
func (a *Agent) ownHostAddr(addr string) string {
	role, ok := a.hostRole()
	host, _, err := net.SplitHostPort(addr)
	if ok && err == nil && slices.Contains(role.Names, strings.ToLower(strings.TrimSuffix(host, "."))) {
		return net.JoinHostPort("127.0.0.1", strconv.Itoa(int(subHostPort)))
	}
	return addr
}

// admit says whether a request may try the panel, and whether it is the one that looks if the panel is back.
func (p *mirrorPass) admit() (probe, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.until.IsZero() {
		return false, true
	}
	if p.probing || p.now().Before(p.until) {
		return false, false
	}
	p.probing = true
	return true, true
}

// release ends a try that says nothing about the panel: the client went away.
func (p *mirrorPass) release(probe bool) {
	if probe {
		p.mu.Lock()
		p.probing = false
		p.mu.Unlock()
	}
}

// ended ends a try that waited since began: answered by the panel or not; there says it began an answer, which is as good a
// sign of it as a whole one. A request that waited in vain, while the panel answered nobody else, spares the others the wait
// for a while. A failure that came at once spares nobody anything and must not stop them: a request that never leaves, or
// that a proxy before the panel refuses (a header too large, a word its filter dislikes), is easily made by anyone who has a
// link. say is whether the log should tell of the change.
func (p *mirrorPass) ended(probe, answered, there bool, began time.Time) (say bool) {
	p.release(probe)
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case answered || there:
		p.until, p.last = time.Time{}, time.Now()
	case time.Since(began) >= p.vain && !p.last.After(began):
		p.until = p.now().Add(p.away)
	}
	if p.lost != answered || p.now().Sub(p.said) < mirrorSayEvery {
		return false
	}
	p.lost, p.said = !answered, p.now()
	return true
}

// passedHeader is what of a client's headers goes to the panel: not those of the connection, not what claims to say where the
// request came from, and not the Referer, which holds the token.
func passedHeader(in http.Header) http.Header {
	out := in.Clone()
	dropHopByHop(out)
	for name := range out {
		if strings.HasPrefix(name, "X-Forwarded-") || strings.HasPrefix(name, "Cf-") {
			delete(out, name)
		}
	}
	for _, name := range []string{"Forwarded", "X-Real-Ip", "Referer", "Expect", "Content-Length",
		subclient.MirrorHeader, subclient.MirrorClientHeader} {
		out.Del(name)
	}
	return out
}

func dropHopByHop(h http.Header) {
	for _, v := range h.Values("Connection") {
		for _, name := range strings.Split(v, ",") {
			h.Del(strings.TrimSpace(name))
		}
	}
	for _, name := range []string{"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization",
		"Te", "Trailer", "Transfer-Encoding", "Upgrade"} {
		h.Del(name)
	}
}

// outgoing is r as the panel gets it: the same method, path, query and body on the panel's address. The path is canonical
// (ServeHTTP), so its decoded form says all of it.
func (h *subMirrorHandler) outgoing(ctx context.Context, r *http.Request, client netip.Addr, body []byte) *http.Request {
	p := h.pass
	hd := passedHeader(r.Header)
	hd.Set(subclient.MirrorHeader, p.auth)
	hd.Set(subclient.MirrorClientHeader, client.Unmap().WithZone("").String())
	// The page was served from the mirror, and the panel takes changes from its own origin only.
	if hd.Get("Origin") == "https://"+h.name {
		hd.Set("Origin", "https://"+p.base.Host)
	}
	if hd.Get("User-Agent") == "" {
		hd.Set("User-Agent", "") // not Go's own
	}
	out := &http.Request{Method: r.Method, Header: hd,
		URL: &url.URL{Scheme: "https", Host: p.base.Host, Path: r.URL.Path, RawQuery: r.URL.RawQuery, ForceQuery: r.URL.ForceQuery}}
	if len(body) != 0 { // without GetBody the transport can never send it a second time
		out.Body, out.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	}
	return out.WithContext(ctx)
}

// serveLive passes r on and sends what the panel says; sent is called when body is not needed any more.
func (h *subMirrorHandler) serveLive(w http.ResponseWriter, r *http.Request, key ed25519.PublicKey, body []byte, sent func()) mirrorOutcome {
	p := h.pass
	client, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return mirrorNoAnswer
	}
	source := mirrorSource(r.RemoteAddr, 48)
	if ok, _ := p.places.try(source); !ok {
		return mirrorNoAnswer
	}
	done := func() { p.places.give(source) }
	defer func() { done() }()
	probe, ok := p.admit()
	if !ok {
		return mirrorNoAnswer
	}
	holds := h.holds(key, r)
	wait := p.panelWait
	switch {
	case holds && len(body) == 0:
		wait = p.snapshotWait
	case r.URL.Path == h.prefix+"/client/sealed":
		wait = p.sealedWait
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	timer := time.AfterFunc(wait, cancel)
	defer timer.Stop()

	// The wait for an answer begins with the connection: a lost packet on the way to it costs a second by itself, and then a
	// refusal that came at once would look like waiting in vain. Without a connection it is the wait for that.
	began := time.Now()
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { began = time.Now() }})
	// fail ends a try that brought no answer of the panel; there says the panel had begun one. A client that left says
	// nothing about it (and whatever the node then writes, nobody reads).
	fail := func(there bool) mirrorOutcome {
		if r.Context().Err() != nil {
			p.release(probe)
			return mirrorNoAnswer
		}
		h.m.passFailed.Add(1)
		if p.ended(probe, false, there, began) {
			h.m.log.Warn("subscription mirror cannot reach the panel", "code", "sub_mirror_panel_away")
		}
		return mirrorNoAnswer
	}
	resp, err := p.transport.RoundTrip(h.outgoing(ctx, r, client.Addr(), body))
	sent()
	if err != nil {
		return fail(false)
	}
	defer resp.Body.Close()
	resp.Request = nil // it holds the body, whose place is given back
	mark := resp.Header.Get(subclient.MirrorHeader)
	if mark != subclient.MirrorPassed && mark != subclient.MirrorDecoy {
		return fail(false)
	}
	first, err := io.ReadAll(io.LimitReader(resp.Body, mirrorPassBuffer))
	if len(first) == mirrorPassBuffer { // there is more to read while the client takes this, for as long as that may last
		timer.Reset(mirrorSendLimit)
		err = ctx.Err()
	}
	if err != nil {
		return fail(true) // a network that cuts large answers lets the small ones through
	}
	h.m.lastPass.Store(h.now().Unix())
	if p.ended(probe, true, true, began) {
		h.m.log.Warn("subscription mirror reaches the panel again", "code", "sub_mirror_panel_back")
	}
	if mark == subclient.MirrorDecoy {
		return mirrorShowDecoy
	}
	// The panel is in trouble, or has had enough of this node's requests, and the records have this very answer.
	if (resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests) && holds {
		return mirrorNoAnswer
	}

	if len(first) < mirrorPassBuffer {
		if done, ok = h.sendFrom(p.places, source, len(first)); !ok {
			mirrorRefuse(w, r, mirrorRetryPanel)
			return mirrorAnswered
		}
	}
	dropHopByHop(resp.Header)
	hd := w.Header()
	for name, values := range resp.Header {
		switch name {
		case subclient.MirrorHeader, "Server", "Via", "Alt-Svc", "Nel", "Report-To", "Strict-Transport-Security", "Date", "Content-Length":
		default:
			if !strings.HasPrefix(name, "Cf-") {
				hd[name] = values
			}
		}
	}
	length := resp.ContentLength // -1 = unknown; of a HEAD, what a GET would send
	if r.Method != http.MethodHead && len(first) < mirrorPassBuffer {
		length = int64(len(first))
	}
	if length >= 0 && resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusNotModified {
		hd.Set("Content-Length", strconv.FormatInt(length, 10))
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(first)
	if len(first) == mirrorPassBuffer {
		if _, err := io.Copy(w, resp.Body); err != nil {
			panic(http.ErrAbortHandler) // the client must not take a part for the whole
		}
	}
	return mirrorAnswered
}

package agent

// The handler of a subscription mirror (design/adr/0020-subscription-mirrors.md). A request under the prefix goes to the
// panel first (sub_mirror_pass.go). When it cannot be asked, the answer is the last snapshot of the asking device; for a link
// the node knows but cannot answer, "try later"; for everything else, the node's decoy, so that a mirror looks like any other
// site. Nothing here logs a request: every one carries a token or a key.

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mistgate/mistgate/internal/reqlimit"
	"github.com/mistgate/mistgate/internal/subclient"
	"github.com/mistgate/mistgate/internal/submirror"
)

const (
	mirrorOpenAtOnce  = 4  // a record is up to 1 MiB and unpacks to 8 MiB, on a small VPS
	mirrorOpenEach    = 2  // of one source
	mirrorBodyAtOnce  = 64 // requests whose body is in memory, up to mirrorPassBody each
	mirrorBodyEach    = 8
	mirrorSendAtOnce  = 64 // answers of up to mirrorSendBody that are ready and wait for their clients
	mirrorSendEach    = 8
	mirrorSendBody    = 512 << 10
	mirrorSendSmall   = 4 << 10          // the server's own buffers take as much
	mirrorBodyWait    = 10 * time.Second // for a body
	mirrorWait        = 5 * time.Second
	mirrorRetryPanel  = "60"   // seconds: the panel may be back
	mirrorRetryDevice = "3600" // seconds: only the panel can make the snapshot that is missing
	// Requests a second of one source and its burst, as the panel has them for one address, and how many sources are
	// remembered. A whole IPv6 /48 has a budget too: it holds 65536 sources.
	mirrorRate, mirrorBurst, mirrorSources = 10, 60, 4096
	mirrorNetRate, mirrorNetBurst          = 20, 100
)

// mirrorRule is one of the owner's format rules, as the node holds it.
type mirrorRule struct {
	UAContains string         `json:"ua_contains"`
	Kind       subclient.Kind `json:"format"`
}

// GetUaContains is what subclient.Match reads.
func (r mirrorRule) GetUaContains() string { return r.UAContains }

type subMirrorHandler struct {
	m      *subMirror
	prefix string // the secret path prefix of the subscription links
	rules  []mirrorRule
	decoy  http.Handler
	now    func() time.Time
	open   *mirrorPlaces // of the requests that have records in memory
	bodies *mirrorPlaces // of those that have a body there
	// sending are the places of ready answers: who reads slowly waits here and not where the others need to pass.
	sending  *mirrorPlaces
	netLimit *reqlimit.Limiter
	wait     time.Duration // for a place, at most: slow readers may hold them all
	bodyWait time.Duration
	limit    *reqlimit.Limiter
	name     string      // the mirror's own, as in the Origin of its page
	pass     *mirrorPass // to the panel; nil = the records only
}

// newSubMirrorHandler answers from the records of m. decoy gets, untouched, every request that is not ours.
func newSubMirrorHandler(m *subMirror, prefix string, rules []mirrorRule, decoy http.Handler, now func() time.Time) *subMirrorHandler {
	return &subMirrorHandler{m: m, prefix: strings.TrimRight(prefix, "/"), rules: rules, decoy: decoy, now: now,
		open: newMirrorPlaces(mirrorOpenAtOnce, mirrorOpenEach), bodies: newMirrorPlaces(mirrorBodyAtOnce, mirrorBodyEach),
		sending: newMirrorPlaces(mirrorSendAtOnce, mirrorSendEach), wait: mirrorWait, bodyWait: mirrorBodyWait, netLimit: reqlimit.New(mirrorNetRate, mirrorNetBurst, mirrorSources), limit: reqlimit.New(mirrorRate, mirrorBurst, mirrorSources)}
}

// mirrorSource is what one client counts as: its IPv4 address, or its IPv6 network of so many bits. A subscriber line has a
// /64, a rented server often a whole /48.
func mirrorSource(remote string, bits int) string {
	ap, err := netip.ParseAddrPort(remote)
	if err != nil {
		return remote
	}
	a := ap.Addr().Unmap()
	if a.Is6() {
		p, _ := a.WithZone("").Prefix(bits)
		return p.String()
	}
	return a.String()
}

// kind is what the request gets, chosen as the panel chooses it.
func (h *subMirrorHandler) kind(r *http.Request) subclient.Kind {
	k := subclient.Fallback(r.UserAgent())
	if i := subclient.Match(h.rules, r.UserAgent()); i >= 0 {
		k = h.rules[i].Kind
	}
	return subclient.Param(r, k)
}

// mirrorFormat is the snapshot an app of kind k reads; like the panel, anything else is the list.
func mirrorFormat(k subclient.Kind) submirror.Format {
	switch k {
	case subclient.Mihomo:
		return submirror.FormatMihomo
	case subclient.XrayJSON:
		return submirror.FormatXrayJSON
	case subclient.SingBox:
		return submirror.FormatSingBox
	}
	return submirror.FormatList
}

// mirrorOutcome is what became of a request.
type mirrorOutcome int

const (
	mirrorNoAnswer mirrorOutcome = iota // the panel gave none: the records are asked
	mirrorAnswered
	mirrorShowDecoy // ServeHTTP shows it after the places are given back: who does not read it holds none
)

func (h *subMirrorHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key := h.m.servingKey()
	rest, under := strings.CutPrefix(r.URL.Path, h.prefix)
	// A path the panel would not route gets no marked answer from it and must not look like the panel being away; the methods
	// are the ones it knows here (over HTTP/2 any text may arrive as one). A request with a mirror's pass was passed on by one:
	// passing it again could go round for ever.
	method := r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodPost
	if key == nil || !method || !under || !strings.HasPrefix(rest, "/") || !subclient.CanonicalPath(r) ||
		len(r.Header.Values(subclient.MirrorHeader)) != 0 || subclient.IsLinkPreview(r.UserAgent()) {
		h.decoy.ServeHTTP(w, r)
		return
	}
	// Only requests under the prefix count.
	if !h.allow(r) {
		h.overLimit(w, r)
		return
	}
	// client/debug sends up to 1 MiB over minutes: it does not go through a mirror.
	outcome := mirrorNoAnswer
	if h.pass != nil && rest != "/client/debug" {
		outcome = h.live(w, r, key)
	}
	if outcome == mirrorNoAnswer {
		outcome = h.offline(w, r, key, rest)
	}
	if outcome == mirrorShowDecoy {
		h.decoy.ServeHTTP(w, r)
	}
}

// allow spends one request of r's source, and of its /48 when it has one.
func (h *subMirrorHandler) allow(r *http.Request) bool {
	source, network := mirrorSource(r.RemoteAddr, 64), mirrorSource(r.RemoteAddr, 48)
	ok, _ := h.limit.Allow(source)
	if ok && network != source {
		ok, _ = h.netLimit.Allow(network)
	}
	return ok
}

// overLimit says "later" to a link the node knows: behind a carrier's address the one who asks may not be the one who asked
// too much, and an app must not take the decoy for its subscription. Anyone else gets the decoy, as for any other path.
func (h *subMirrorHandler) overLimit(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, h.prefix+"/client/") && hasDeviceKey(r) {
		writePanelUnavailable(w, r)
		return
	}
	if token, _, ok := subclient.RouteOf(r, h.prefix); ok {
		if _, err := os.Stat(h.m.recordDir(submirror.IDOf(token))); err == nil {
			mirrorRefuse(w, r, mirrorRetryPanel)
			return
		}
	}
	h.decoy.ServeHTTP(w, r)
}

// live reads the body, if there is one, and passes r on.
func (h *subMirrorHandler) live(w http.ResponseWriter, r *http.Request, key ed25519.PublicKey) mirrorOutcome {
	var body []byte
	sent := func() {}
	if r.ContentLength != 0 {
		source := mirrorSource(r.RemoteAddr, 48)
		if ok, _ := h.bodies.try(source); !ok {
			mirrorRefuse(w, r, mirrorRetryPanel)
			return mirrorAnswered
		}
		sent = sync.OnceFunc(func() { h.bodies.give(source) })
		defer sent()
		// Read whole before the pass, so that a slow client holds none of its places, and not for long: a few of them must not
		// keep the others from sending theirs.
		rc := http.NewResponseController(w)
		_ = rc.SetReadDeadline(time.Now().Add(h.bodyWait))
		var err error
		if body, err = io.ReadAll(http.MaxBytesReader(w, r.Body, mirrorPassBody)); err != nil {
			var tooBig *http.MaxBytesError
			status := http.StatusBadRequest
			if errors.As(err, &tooBig) {
				status = http.StatusRequestEntityTooLarge
			}
			mirrorWrite(w, r, status, nil)
			return mirrorAnswered
		}
	}
	return h.serveLive(w, r, key, body, sent)
}

// hasDeviceKey reports the shape of a device's key (subs/clientenrol.go, bearerKey): a node cannot tell whose it is.
func hasDeviceKey(r *http.Request) bool {
	scheme, value, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	key, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(value))
	return strings.EqualFold(scheme, "Bearer") && err == nil && len(key) == 32
}

// wanted reads the kept record of the device and format r asks for; known says the file holds a record of the token, ours
// that it is that very one: the signature says the panel made the record, not that it is the one of this file name.
func (h *subMirrorHandler) wanted(key ed25519.PublicKey, token string, kind subclient.Kind, r *http.Request) (rec submirror.Record, known, ours bool) {
	id := submirror.IDOf(token)
	device := submirror.DeviceOf(token, subclient.CanonHWID(r.Header.Get("X-HWID")))
	format := mirrorFormat(kind)
	rec, known = h.record(key, filepath.Join(h.m.recordDir(id), recordName(device, format)), id)
	return rec, known, known && rec.Device == device && rec.Format == format
}

// holds says whether a snapshot would answer r.
func (h *subMirrorHandler) holds(key ed25519.PublicKey, r *http.Request) bool {
	token, sub, ok := subclient.RouteOf(r, h.prefix)
	if !ok || sub != "" {
		return false
	}
	kind := h.kind(r)
	if kind == subclient.Page || kind == subclient.Decoy {
		return false
	}
	_, _, ours := h.wanted(key, token, kind, r)
	return ours
}

// offline answers from the records.
func (h *subMirrorHandler) offline(w http.ResponseWriter, r *http.Request, key ed25519.PublicKey, rest string) mirrorOutcome {
	switch rest {
	case "/client/sync", "/client/leave", "/client/debug", "/client/debug/decline":
		if !hasDeviceKey(r) {
			return mirrorShowDecoy
		}
		writePanelUnavailable(w, r)
		return mirrorAnswered
	}
	token, sub, ok := subclient.RouteOf(r, h.prefix)
	if !ok {
		return mirrorShowDecoy
	}
	var kind subclient.Kind // of the subscription itself; the calls of the page have none
	if sub == "" {
		if kind = h.kind(r); kind == subclient.Decoy {
			return mirrorShowDecoy
		}
	}
	id := submirror.IDOf(token)
	dir := h.m.recordDir(id)
	// A stranger's token has no directory: it gets the decoy without waiting for a place, as any other path does.
	if _, err := os.Stat(dir); err != nil {
		return mirrorShowDecoy
	}
	ctx, cancel := context.WithTimeout(r.Context(), h.wait)
	defer cancel()
	source := mirrorSource(r.RemoteAddr, 48)
	if !h.open.take(ctx, source) {
		mirrorRefuse(w, r, mirrorRetryPanel)
		return mirrorAnswered
	}
	done := func() { h.open.give(source) }
	defer func() { done() }()

	// The wanted file first; the others only when it does not serve.
	known := false
	if sub == "" && kind != subclient.Page {
		var rec submirror.Record
		var ours bool
		if rec, known, ours = h.wanted(key, token, kind, r); ours {
			if a, err := rec.Open(token); err == nil {
				body := packSnapshot(w, r, a)
				if done, ok = h.sendFrom(h.open, source, len(body)); !ok {
					clear(w.Header())
					mirrorRefuse(w, r, mirrorRetryPanel)
					return mirrorAnswered
				}
				h.m.snapshotsServed.Add(1)
				mirrorWrite(w, r, http.StatusOK, body)
				return mirrorAnswered
			}
		}
	}
	switch {
	case !known && !h.anyRecord(key, dir, id):
		return mirrorShowDecoy
	case sub != "":
		writePanelUnavailable(w, r)
	case kind == subclient.Page:
		writeMirrorPage(w, r)
	default:
		h.m.devicesRefused.Add(1)
		mirrorRefuse(w, r, mirrorRetryDevice)
	}
	return mirrorAnswered
}

// record reads one kept file: a snapshot of the token with this id that the panel signed and that has not expired. A file
// that is gone, because apply just removed it, is simply not there.
func (h *subMirrorHandler) record(key ed25519.PublicKey, path string, id submirror.ID) (submirror.Record, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return submirror.Record{}, false
	}
	r, err := submirror.Verify(key, raw, h.now())
	return r, err == nil && !r.Tombstone && r.ID == id
}

// anyRecord says whether the node knows the token: it holds a snapshot of it that can still be served.
func (h *subMirrorHandler) anyRecord(key ed25519.PublicKey, dir string, id submirror.ID) bool {
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if _, ok := h.record(key, filepath.Join(dir, f.Name()), id); ok {
			return true
		}
	}
	return false
}

// mirrorDropped are the headers of a snapshot the node does not pass on: they belong to a connection, to the encoding it
// chooses itself or to a server, and no subscription answer needs one.
var mirrorDropped = map[string]bool{
	"Alt-Svc": true, "Connection": true, "Content-Encoding": true, "Content-Length": true, "Date": true, "Keep-Alive": true,
	"Server": true, "Set-Cookie": true, "Strict-Transport-Security": true, "Trailer": true, "Transfer-Encoding": true, "Upgrade": true,
}

// packSnapshot sets the headers of the answer the panel gave this device and returns its body as it is sent.
func packSnapshot(w http.ResponseWriter, r *http.Request, a submirror.Answer) []byte {
	hd := w.Header()
	for name, values := range a.Header {
		if name = http.CanonicalHeaderKey(name); !mirrorDropped[name] {
			hd[name] = values
		}
	}
	body := a.Body
	if subclient.AcceptsGzip(r) {
		var packed bytes.Buffer
		zw := gzip.NewWriter(&packed)
		_, _ = zw.Write(body) // a bytes.Buffer does not fail
		_ = zw.Close()
		body = packed.Bytes()
		hd.Set("Content-Encoding", "gzip")
	}
	hd.Set("Vary", "Accept-Encoding")
	return body
}

// mirrorWrite ends an answer of the node's own; a HEAD gets the headers of the GET.
func mirrorWrite(w http.ResponseWriter, r *http.Request, status int, body []byte) {
	hd := w.Header()
	hd.Set("Cache-Control", "no-store")
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

func mirrorRefuse(w http.ResponseWriter, r *http.Request, retryAfter string) {
	w.Header().Set("Retry-After", retryAfter)
	mirrorWrite(w, r, http.StatusServiceUnavailable, nil)
}

// writePanelUnavailable answers a call of the user page or of an app in the shape of the panel's own errors there.
func writePanelUnavailable(w http.ResponseWriter, r *http.Request) {
	hd := w.Header()
	hd.Set("Retry-After", mirrorRetryPanel)
	hd.Set("Content-Type", "application/json; charset=utf-8")
	hd.Set("Referrer-Policy", "no-referrer")
	mirrorWrite(w, r, http.StatusServiceUnavailable, []byte(`{"error":"panel_unavailable"}`))
}

// The page a browser gets for a known link: no data of the person, no brand, nothing loaded from anywhere.
const mirrorPageStyle = "body{margin:20vh auto;max-width:32rem;padding:0 1rem;text-align:center;font:16px/1.5 system-ui,sans-serif}"

func mirrorPage(lang, title, text string) []byte {
	return []byte(`<!doctype html>
<html lang="` + lang + `"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>` + title + `</title><style>` + mirrorPageStyle + `</style></head>
<body><h1>` + title + `</h1><p>` + text + `</p></body></html>
`)
}

var (
	mirrorPageEN = mirrorPage("en", "This page is temporarily unavailable",
		"The subscription server cannot be reached. Your VPN keeps working and there is no need to refresh the subscription now. Please try again later.")
	mirrorPageRU = mirrorPage("ru", "Страница временно недоступна",
		"Не удаётся связаться с сервером подписки. VPN продолжает работать, обновлять подписку сейчас не нужно. Попробуйте открыть страницу позже.")
	mirrorPageCSP = func() string {
		sum := sha256.Sum256([]byte(mirrorPageStyle))
		return "default-src 'none'; style-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) +
			"'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	}()
)

// prefersRussian reports whether Accept-Language names Russian before English; browsers list the preferred first.
func prefersRussian(accept string) bool {
	for _, part := range strings.Split(accept, ",") {
		tag, _, _ := strings.Cut(part, ";")
		tag, _, _ = strings.Cut(strings.TrimSpace(tag), "-")
		switch strings.ToLower(tag) {
		case "ru":
			return true
		case "en":
			return false
		}
	}
	return false
}

func writeMirrorPage(w http.ResponseWriter, r *http.Request) {
	page := mirrorPageEN
	if prefersRussian(r.Header.Get("Accept-Language")) {
		page = mirrorPageRU
	}
	hd := w.Header()
	hd.Set("Content-Type", "text/html; charset=utf-8")
	hd.Set("Content-Security-Policy", mirrorPageCSP)
	hd.Set("Referrer-Policy", "no-referrer") // the address holds the token
	hd.Set("X-Robots-Tag", "noindex, nofollow")
	mirrorWrite(w, r, http.StatusServiceUnavailable, page)
}

package agent

// What a subscription mirror answers when the panel cannot be asked (design/adr/0020-subscription-mirrors.md): the last
// snapshot of the asking device; for a link the node knows but cannot answer, "try later"; for everything else, the node's
// decoy, so that a mirror looks like any other site. Nothing here is logged: every request carries a token.

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mistgate/mistgate/internal/reqlimit"
	"github.com/mistgate/mistgate/internal/subclient"
	"github.com/mistgate/mistgate/internal/submirror"
)

const (
	mirrorOpenAtOnce  = 4 // a record is up to 1 MiB and unpacks to 8 MiB, on a small VPS
	mirrorWait        = 5 * time.Second
	mirrorRetryPanel  = "60"   // seconds: the panel may be back
	mirrorRetryDevice = "3600" // seconds: only the panel can make the snapshot that is missing
	// Requests a second of one source and its burst, and how many sources are remembered.
	mirrorRate, mirrorBurst, mirrorSources = 5, 30, 4096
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
	open   chan struct{} // a place per request that has records in memory
	wait   time.Duration // for a place, at most: slow readers may hold them all
	limit  *reqlimit.Limiter
}

// newSubMirrorHandler answers from the records of m. decoy gets, untouched, every request that is not ours.
func newSubMirrorHandler(m *subMirror, prefix string, rules []mirrorRule, decoy http.Handler, now func() time.Time) *subMirrorHandler {
	return &subMirrorHandler{m: m, prefix: strings.TrimRight(prefix, "/"), rules: rules, decoy: decoy, now: now,
		open: make(chan struct{}, mirrorOpenAtOnce), wait: mirrorWait, limit: reqlimit.New(mirrorRate, mirrorBurst, mirrorSources)}
}

// mirrorSource is what one client counts as: its IPv4 address, or its IPv6 /64.
func mirrorSource(remote string) string {
	ap, err := netip.ParseAddrPort(remote)
	if err != nil {
		return remote
	}
	a := ap.Addr().Unmap()
	if a.Is6() {
		p, _ := a.WithZone("").Prefix(64)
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

func (h *subMirrorHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key := h.m.servingKey()
	token, sub, ok := subclient.RouteOf(r, h.prefix)
	// RouteOf takes a path with or without the prefix, for the panel's mux; a node's site gets every path.
	if key == nil || !ok || !strings.HasPrefix(r.URL.Path, h.prefix+"/") || subclient.IsLinkPreview(r.UserAgent()) {
		h.decoy.ServeHTTP(w, r)
		return
	}
	// Only requests for the subscription count. Over the limit a link looks like any other path.
	if ok, _ := h.limit.Allow(mirrorSource(r.RemoteAddr)); !ok {
		h.decoy.ServeHTTP(w, r)
		return
	}
	var kind subclient.Kind // of the subscription itself; the calls of the page have none
	if sub == "" {
		if kind = h.kind(r); kind == subclient.Decoy {
			h.decoy.ServeHTTP(w, r)
			return
		}
	}
	id := submirror.IDOf(token)
	dir := h.m.recordDir(id)
	// A stranger's token has no directory: it gets the decoy without waiting for a place, as any other path does.
	if _, err := os.Stat(dir); err != nil {
		h.decoy.ServeHTTP(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), h.wait)
	defer cancel()
	select {
	case h.open <- struct{}{}:
		defer func() { <-h.open }() // held while the answer is written: it is in memory until then
	case <-ctx.Done():
		mirrorRefuse(w, r, mirrorRetryPanel)
		return
	}

	// The wanted file first; the others only when it does not serve.
	known := false
	if sub == "" && kind != subclient.Page {
		device := submirror.DeviceOf(token, subclient.CanonHWID(r.Header.Get("X-HWID")))
		format := mirrorFormat(kind)
		var rec submirror.Record
		rec, known = h.record(key, filepath.Join(dir, recordName(device, format)), id)
		// The signature says the panel made the record, not that it is the one of this file name.
		if known && rec.Device == device && rec.Format == format {
			if a, err := rec.Open(token); err == nil {
				h.m.snapshotsServed.Add(1)
				writeSnapshot(w, r, a)
				return
			}
		}
	}
	switch {
	case !known && !h.anyRecord(key, dir, id):
		h.decoy.ServeHTTP(w, r)
	case sub != "":
		writePanelUnavailable(w, r)
	case kind == subclient.Page:
		writeMirrorPage(w, r)
	default:
		h.m.devicesRefused.Add(1)
		mirrorRefuse(w, r, mirrorRetryDevice)
	}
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

// writeSnapshot repeats the answer the panel gave this device.
func writeSnapshot(w http.ResponseWriter, r *http.Request, a submirror.Answer) {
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
	mirrorWrite(w, r, http.StatusOK, body)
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

package httpserver

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	nodedecoy "github.com/mistgate/mistgate/internal/decoy"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/subclient"
)

// Built-in decoy pages. Every install ships the same ones, so they are recognisable;
// --decoy-dir with your own site is the recommended setup. The first two are the node's own (internal/decoy): one text, so the
// library's preview shows what is served.
var (
	comingSoonHTML = nodedecoy.BuiltinHTML()
	notFoundHTML   = nodedecoy.NotFoundHTML()
)

const (
	tooManyHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>429 Too Many Requests</title></head>
<body><h1>Too Many Requests</h1><p>Too many requests. Please try again later.</p></body></html>
`
)

// robotsTXT is what the public listener answers for /robots.txt when the decoy dir has none: known AI
// crawlers are shut out, everyone else is welcome. It names no path of the panel.
var robotsTXT = func() string {
	var b strings.Builder
	for _, ua := range []string{"GPTBot", "ChatGPT-User", "OAI-SearchBot", "ClaudeBot", "Claude-Web", "anthropic-ai", "CCBot",
		"Google-Extended", "Bytespider", "PerplexityBot", "Amazonbot", "Applebot-Extended", "meta-externalagent", "cohere-ai", "Diffbot"} {
		b.WriteString("User-agent: " + ua + "\n")
	}
	b.WriteString("Disallow: /\n\nUser-agent: *\nAllow: /\n")
	return b.String()
}()

// notFoundFloor is the least time a decoy 404 takes. An unknown subscription token costs one database
// read before it is answered with the decoy and an unknown path costs none; padding both to the same
// floor hides the difference. It has to exceed a lookup and stay far below a human wait.
const notFoundFloor = 8 * time.Millisecond

type startKey struct{}

// withStart records when the request reached the public listener, for notFoundFloor.
func withStart(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), startKey{}, time.Now()))
}

// decoy is the site shown to everyone who is not the admin: files from dir, or the
// built-in page. Unknown paths, wrong admin prefixes and non-canonical paths all end
// up in the same two code paths (serve / notFound), so they cannot be told apart.
type decoy struct {
	dir fs.FS // nil means built-in
	// lib, when set, lets the owner choose the panel's own site in the library of decoy sites (setting decoy_panel_source): the
	// built-in page, dir or a library site, changed without a restart. Nil on the edge, which keeps no library.
	lib librarySource
}

// librarySource says what the library chose for the panel: kind "builtin" (the built-in page), "site" (fsys is the site) or
// anything else for the directory (or the built-in page when there is no directory).
type librarySource interface {
	resolve() (kind string, fsys fs.FS)
}

// site is the file system the decoy serves now; nil is the built-in page.
func (d *decoy) site() fs.FS {
	if d.lib != nil {
		switch kind, fsys := d.lib.resolve(); kind {
		case "builtin":
			return nil
		case "site":
			return fsys
		}
	}
	return d.dir
}

type emptyFS struct{}

func (emptyFS) Open(name string) (fs.File, error) {
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}

type rootedFS struct{ dir string }

func (r rootedFS) Open(name string) (fs.File, error) {
	root, err := os.OpenRoot(r.dir)
	if err != nil {
		return nil, err
	}
	f, err := root.FS().Open(name)
	if err != nil {
		root.Close()
		return nil, err
	}
	return &rootedFile{File: f, root: root}, nil
}

type rootedFile struct {
	fs.File
	root *os.Root
}

// Seek keeps the file an io.ReadSeeker, so serveFile streams it instead of reading it whole into memory.
func (f *rootedFile) Seek(offset int64, whence int) (int64, error) {
	s, ok := f.File.(io.Seeker)
	if !ok {
		return 0, errors.ErrUnsupported
	}
	return s.Seek(offset, whence)
}

func (f *rootedFile) Close() error {
	if err := f.File.Close(); err != nil {
		f.root.Close()
		return err
	}
	return f.root.Close()
}

// NewDecoy returns the handler for a secret mount (the subscription endpoint) to answer with whatever is
// not its own: the same 404 the public listener gives every unknown path, for any path and method. It is
// not the decoy site itself: a mount sees its prefix stripped, so the site's "/" page would answer the
// bare prefix with 200 and tell a guessed prefix from a wrong one.
func NewDecoy(dir string) http.Handler { return NewDecoyFor(dir, nil) }

// NewDecoyFor is NewDecoy for a panel that has the library of decoy sites: the 404 is the one of the site the owner chose for the
// panel, like the public listener's, so a secret mount cannot be told from a stranger's path.
func NewDecoyFor(dir string, st *store.Store) http.Handler {
	return http.HandlerFunc(newDecoy(dir, nil, st).notFound)
}

// NewTooMany returns the 429 of the decoy site (429.html of the decoy dir, else the built-in page, Retry-After in whole
// seconds). A secret mount answers with it when a stranger has failed too often, so the limit looks like the one of the site.
func NewTooMany(dir string) func(w http.ResponseWriter, r *http.Request, retry time.Duration) {
	return NewTooManyFor(dir, nil)
}

// NewTooManyFor is NewTooMany for a panel that has the library of decoy sites (see NewDecoyFor).
func NewTooManyFor(dir string, st *store.Store) func(w http.ResponseWriter, r *http.Request, retry time.Duration) {
	return newDecoy(dir, nil, st).tooMany
}

func newDecoy(dir string, log *slog.Logger, st *store.Store) *decoy {
	d := newDirDecoy(dir, log)
	if st != nil {
		d.lib = newLibrary(st)
	}
	return d
}

func newDirDecoy(dir string, log *slog.Logger) *decoy {
	if dir == "" {
		return &decoy{}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		if log != nil {
			log.Warn("open decoy directory", "err", err)
		}
		return &decoy{dir: emptyFS{}}
	}
	if err := root.Close(); err != nil && log != nil {
		log.Warn("close decoy directory root", "err", err)
	}
	return &decoy{dir: rootedFS{dir}}
}

func (d *decoy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.isolate(w, r)
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		d.notFound(w, r)
		return
	}
	p := r.URL.Path
	dir := d.site()
	if dir == nil {
		switch p {
		case "/":
			writeHTML(w, r, http.StatusOK, comingSoonHTML)
		case "/robots.txt":
			d.robots(w, r)
		default:
			d.notFound(w, r)
		}
		return
	}
	name := strings.TrimPrefix(p, "/")
	if name == "" || strings.HasSuffix(name, "/") {
		name += "index.html"
	}
	if !fs.ValidPath(name) || hasDotSegment(name) {
		d.notFound(w, r)
		return
	}
	if st, err := fs.Stat(dir, name); err == nil && st.IsDir() {
		name = path.Join(name, "index.html")
	}
	f, err := dir.Open(name)
	if err != nil {
		if p == "/robots.txt" {
			d.robots(w, r)
			return
		}
		d.notFound(w, r)
		return
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || st.IsDir() {
		d.notFound(w, r)
		return
	}
	if !serveFile(d, w, r, name, f) {
		d.notFound(w, r)
	}
}

// isolate keeps the pages of a library site out of the panel's own origin: the admin and the panel's own site can share an
// address, and the files of a library site are written through the panel. Sandboxed, its scripts run in an origin of their
// own and reach nothing stored for the panel; its fonts and requests to its own files then need CORS.
// Only the browser of a signed-in admin gets these headers (Server.adminBrowser). Everyone else has nothing here to protect,
// and a header that ordinary sites do not send would let a scan find every panel with such a site.
// ponytail: an admin who is not signed in yet, or follows a link from another site (the cookie is SameSite=Strict), gets the
// page unsandboxed. Its scripts do not learn the cookie (HttpOnly) or the admin's path (secret), but they can write what the
// origin stores, so the admin trusts nothing it reads from there (web/public/splash.js).
// The owner's directory and the built-in page are served as they are.
func (d *decoy) isolate(w http.ResponseWriter, r *http.Request) {
	if d.lib == nil {
		return
	}
	if kind, _ := d.lib.resolve(); kind != "site" {
		return
	}
	if admin, _ := r.Context().Value(adminBrowserKey{}).(func() bool); admin == nil || !admin() {
		return
	}
	h := w.Header()
	h["Content-Security-Policy"] = headerSiteCSP[:1:1]
	h["Access-Control-Allow-Origin"] = headerAnyOrigin[:1:1]
}

// robots is the built-in robots.txt, used when the decoy dir has none of its own.
func (d *decoy) robots(w http.ResponseWriter, r *http.Request) {
	writeBody(w, r, http.StatusOK, headerContentTypePlainText[:1:1], robotsTXT)
}

// notFound answers with 404.html from the decoy dir if there is one, else the built-in page. It does not
// return before notFoundFloor has passed since the request arrived.
func (d *decoy) notFound(w http.ResponseWriter, r *http.Request) {
	w.Header().Del("Service-Worker-Allowed")
	if start, ok := r.Context().Value(startKey{}).(time.Time); ok {
		if wait := notFoundFloor - time.Since(start); wait > 0 {
			time.Sleep(wait)
		}
	}
	d.isolate(w, r)
	writeHTML(w, r, http.StatusNotFound, d.notFoundBody())
}

func hasServiceWorkerHeader(r *http.Request) bool {
	for name := range r.Header {
		if strings.EqualFold(name, "Service-Worker") {
			return true
		}
	}
	return false
}

// tooMany answers 429 in the style of the decoy (429.html from the decoy dir, else the built-in page),
// with Retry-After in whole seconds.
func (d *decoy) tooMany(w http.ResponseWriter, r *http.Request, retry time.Duration) {
	secs := int((retry + time.Second - 1) / time.Second)
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	d.isolate(w, r)
	writeHTML(w, r, http.StatusTooManyRequests, d.pageBody("429.html", tooManyHTML))
}

func (d *decoy) notFoundBody() string { return d.pageBody("404.html", notFoundHTML) }

// pageBody is the named file of the decoy dir if there is one, else builtin.
func (d *decoy) pageBody(name, builtin string) string {
	if dir := d.site(); dir != nil {
		if f, err := dir.Open(name); err == nil {
			defer f.Close()
			if b, err := io.ReadAll(io.LimitReader(f, 1<<20)); err == nil {
				return string(b)
			}
		}
	}
	return builtin
}

func hasDotSegment(name string) bool {
	for _, seg := range strings.Split(name, "/") {
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

func writeHTML(w http.ResponseWriter, r *http.Request, status int, body string) {
	writeBody(w, r, status, headerContentTypeHTML[:1:1], body)
}

func writeBody(w http.ResponseWriter, r *http.Request, status int, contentType []string, body string) {
	h := w.Header()
	h["Content-Type"] = contentType[:1:1]
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		io.WriteString(w, body)
	}
}

// serveFile sends opened files without Last-Modified or ETag so filesystem details do not leak. Both the decoy and SPA
// use this point to hide JavaScript from Service-Worker requests.
func serveFile(d *decoy, w http.ResponseWriter, r *http.Request, name string, f fs.File) bool {
	rs, ok := f.(io.ReadSeeker)
	if !ok {
		b, err := io.ReadAll(f)
		if err != nil {
			return false
		}
		rs = bytes.NewReader(b)
	}
	contentType := w.Header().Get("Content-Type")
	if contentType == "" {
		contentType = mime.TypeByExtension(path.Ext(name))
	}
	if hasServiceWorkerHeader(r) && isJavaScriptMIMEType(contentType) {
		d.notFound(w, r)
		return true
	}
	http.ServeContent(w, r, name, time.Time{}, rs)
	return true
}

func isJavaScriptMIMEType(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	switch strings.ToLower(mediaType) {
	case "application/ecmascript", "application/javascript", "application/x-ecmascript", "application/x-javascript",
		"text/ecmascript", "text/javascript", "text/javascript1.0", "text/javascript1.1", "text/javascript1.2",
		"text/javascript1.3", "text/javascript1.4", "text/javascript1.5", "text/jscript", "text/livescript",
		"text/x-ecmascript", "text/x-javascript":
		return true
	default:
		return false
	}
}

// swapErrors wraps a secret mount so that nothing it answers with 404 or 405 differs from the decoy's 404:
// the ServeMux and http.NotFound inside a mount write Go's own plain-text replies (and an Allow header),
// which would tell a guessed prefix from a wrong one (security review F6). Headers the handler set for
// the swapped reply are dropped with it.
func (d *decoy) swapErrors(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(&swapWriter{ResponseWriter: w, r: r, d: d}, r)
	})
}

type swapWriter struct {
	http.ResponseWriter
	r       *http.Request
	d       *decoy
	wrote   bool
	swapped bool
}

func (s *swapWriter) WriteHeader(code int) {
	if s.wrote {
		return
	}
	s.wrote = true
	if code == http.StatusNotFound || code == http.StatusMethodNotAllowed {
		h := s.ResponseWriter.Header()
		for k := range h {
			delete(h, k)
		}
		s.swapped = true
		s.d.notFound(s.ResponseWriter, s.r)
		return
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *swapWriter) Write(p []byte) (int, error) {
	if !s.wrote {
		s.WriteHeader(http.StatusOK)
	}
	if s.swapped {
		return len(p), nil
	}
	return s.ResponseWriter.Write(p)
}

func (s *swapWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// mirrorWriter is the answer to a mirror node, already marked as passed. Where the panel would show its decoy (swapErrors
// makes every such answer of a mount the same 404) the node shows its own instead: it gets an empty 404 that says so.
type mirrorWriter struct {
	http.ResponseWriter
	decoy bool
}

func (m *mirrorWriter) WriteHeader(code int) {
	if code == http.StatusNotFound {
		h := m.Header()
		clear(h)
		h.Set(subclient.MirrorHeader, subclient.MirrorDecoy)
		h.Set("Content-Length", "0")
		m.decoy = true
	}
	m.ResponseWriter.WriteHeader(code)
}

func (m *mirrorWriter) Write(p []byte) (int, error) {
	if m.decoy {
		return len(p), nil
	}
	return m.ResponseWriter.Write(p)
}

func (m *mirrorWriter) Unwrap() http.ResponseWriter { return m.ResponseWriter }

package subs

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/mistgate/mistgate/internal/panel/mirror"
	"github.com/mistgate/mistgate/internal/panel/protocols"
	"github.com/mistgate/mistgate/internal/panel/securitylimit"
	"github.com/mistgate/mistgate/internal/panel/subhdr"
	"github.com/mistgate/mistgate/internal/submirror"
)

const (
	sealedClock = 5 * time.Minute  // how far the clock of a client may be off
	sealedOnce  = 15 * time.Minute // how long a sealed request is remembered: longer than its time is accepted for
)

// ClientMirrors lets the Mistgate client reach the panel through the mirror nodes when its address is blocked (ADR 0020): sync
// names the mirrors, and a mirror passes on what the client sealed for the panel (POST <base>/client/sealed).
type ClientMirrors struct {
	Key   *submirror.ClientKey
	Names func(context.Context) ([]string, error) // of the mirrors, in the order the client gets them
}

// clientSyncMirrors is where the client asks when the panel's own address does not answer, and the key it seals for.
type clientSyncMirrors struct {
	Key   string   `json:"key"`
	Bases []string `json:"bases"`
}

// clientMirrors is the mirrors of an answer to a client with these capabilities; nil when it did not ask or there are none.
func (h *handler) clientMirrors(ctx context.Context, caps []string) (*clientSyncMirrors, error) {
	m := h.cfg.ClientMirrors
	if m == nil || !protocols.HasCapability(caps, "mirrors", submirror.ClientVersion) {
		return nil, nil
	}
	names, err := m.Names(ctx)
	if err != nil {
		return nil, err
	}
	out := &clientSyncMirrors{Key: m.Key.Public()}
	for _, name := range names {
		if u := mirror.URL(h.baseURL(), name); u != "" {
			out.Bases = append(out.Bases, u+"client")
		}
	}
	if len(out.Bases) == 0 {
		return nil, nil
	}
	return out, nil
}

// sealedCall is the ResponseWriter of a sync that came sealed: it keeps the answer, and what is shown to the mirror instead of one.
type sealedCall struct {
	answerRecord
	id       string // of the sealed bytes
	stranger bool   // nobody's key: the decoy, and a miss unless the network is locked out
	locked   bool
	repeated bool // these bytes came before: the decoy
}

// serveClientSealed answers a sync that a mirror node passed on without being able to read it. What does not open, or names no
// device, is a stranger's; everything else gets a sealed answer, so the node learns neither who asked nor what the panel said. The
// same bytes are taken once: whoever recorded a request cannot spend the device's budget with it. The order is the time (a wrong one
// is told, sealed, before anybody is looked up), the device, that it is new, the budget (serveClientAPI), then the sync itself.
func (h *handler) serveClientSealed(w http.ResponseWriter, r *http.Request, client string) {
	ctx := r.Context()
	var q *submirror.ClientRequest
	if r.Method == http.MethodPost && h.cfg.ClientMirrors != nil {
		if raw, err := io.ReadAll(io.LimitReader(r.Body, submirror.MaxClientRequest+1)); err == nil {
			q, _ = h.cfg.ClientMirrors.Key.Open(raw)
		}
	}
	if q == nil {
		h.clientAPIMiss(w, r, client, h.blocked(ctx, client))
		return
	}
	call := &sealedCall{answerRecord: answerRecord{header: http.Header{}, status: http.StatusOK}, id: q.ID}
	now, off := h.cfg.Now().Unix(), int64(sealedClock/time.Second)
	if q.Time < now-off || q.Time > now+off {
		writeJSON(call, http.StatusConflict, struct {
			Error string `json:"error"`
			Now   int64  `json:"now"`
		}{"clock", now})
	} else {
		q.Header.Set("Authorization", "Bearer "+q.Key)
		in := &http.Request{Method: http.MethodGet, URL: &url.URL{Path: h.prefix + "/client/sync"}, Header: q.Header}
		h.serveClientAPI(call, in.WithContext(ctx), "sync", client)
	}
	switch {
	case call.stranger:
		h.clientAPIMiss(w, r, client, call.locked)
		return
	case call.repeated:
		h.decoy.ServeHTTP(w, r)
		return
	}
	base := h.clientBase()
	call.header.Set(submirror.BaseHeader, base)
	sealed, err := q.Seal(call.status, call.header, call.body.Bytes())
	if err != nil { // an answer too large
		h.cfg.Log.Error("client API request failed", "code", "client_api_seal_failed", "err", err)
		if sealed, err = q.Seal(http.StatusInternalServerError, http.Header{submirror.BaseHeader: {base}}, []byte(`{"error":"internal"}`)); err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
	}
	hd := w.Header()
	hd.Set(subhdr.ContentType, "application/octet-stream")
	hd.Set(subhdr.CacheControl, "no-store, no-transform")
	hd[subhdr.XContentTypeOptions] = headerNoSniff[:1:1]
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(sealed)
}

// sealedIsNew remembers the sealed request c and reports whether it is the first with these bytes; when it is not, or that cannot be
// told, c has its answer.
func (h *handler) sealedIsNew(ctx context.Context, c *sealedCall) bool {
	d, err := h.cfg.Limiter.Record(ctx, securitylimit.Window{Name: "subscription-client-sealed", Limit: 1, Span: sealedOnce}, c.id)
	if err != nil {
		h.clientAPIRetry(c, "sealed", err)
		return false
	}
	c.repeated = !d.Allowed
	return d.Allowed
}

package subs

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"

	"github.com/mistgate/mistgate/internal/panel/routers"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/subhdr"
	"github.com/mistgate/mistgate/internal/routerlink"
)

// The talk of a router with Mistgate: POST <base>/router/hello and /router/poll. The device key says whose router it is, as in sync;
// the signatures inside the bodies are the business of internal/panel/routers.

const (
	routeRouterHello = "router/hello"
	routeRouterPoll  = "router/poll"

	routerHelloPerHour = 10
	// routerPollPerHour leaves room for an hour of the fastest pace (every 5 seconds), each poll sent twice: a router whose way through
	// the VPN fails asks again without it.
	routerPollPerHour = 1800
)

// Router answers the routers; *routers.Service implements it. A *routers.Refusal is an answer, any other error is a 500.
type Router interface {
	Hello(ctx context.Context, dev store.AccessDevice, body []byte) ([]byte, error)
	Poll(ctx context.Context, dev store.AccessDevice, body []byte) ([]byte, error)
}

// clientSyncRouter says which version of the talk the panel knows.
type clientSyncRouter struct {
	V int `json:"v"`
}

func routerRoute(route string) bool { return route == routeRouterHello || route == routeRouterPoll }

func (h *handler) serveClientRouter(w http.ResponseWriter, r *http.Request, dev store.AccessDevice, route string) {
	limit, answer := routerlink.MaxPoll, h.cfg.Router.Poll
	if route == routeRouterHello {
		limit, answer = routerlink.MaxHello, h.cfg.Router.Hello
	}
	if t, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || t != "application/octet-stream" {
		jsonError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, int64(limit)+1))
	if err != nil {
		jsonError(w, http.StatusBadRequest, "bad_request", "")
		return
	}
	if len(body) > limit {
		jsonError(w, http.StatusRequestEntityTooLarge, "too_large", "")
		return
	}
	out, err := answer(r.Context(), dev, body)
	var no *routers.Refusal
	switch {
	case errors.As(err, &no) && no.Status == http.StatusServiceUnavailable:
		h.clientAPIRetry(w, route, err)
		return
	case errors.As(err, &no):
		jsonError(w, no.Status, no.Code, "")
		return
	case err != nil:
		h.clientAPIFailed(w, "client_api_router_failed", err)
		return
	}
	hd := w.Header()
	hd.Set(subhdr.ContentType, "application/octet-stream")
	hd.Set(subhdr.CacheControl, "no-store, no-transform")
	hd[subhdr.XContentTypeOptions] = headerNoSniff[:1:1]
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
}

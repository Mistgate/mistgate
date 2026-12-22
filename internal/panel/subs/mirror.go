package subs

import (
	"bytes"
	"context"
	"net/http"
	"slices"
	"time"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/mirror"
	"github.com/mistgate/mistgate/internal/panel/subhdr"
	"github.com/mistgate/mistgate/internal/plugin"
	"github.com/mistgate/mistgate/internal/submirror"
)

// Mirror keeps the answers the apps got for the subscription mirrors (*mirror.Service, ADR 0020).
type Mirror interface {
	Save(ctx context.Context, v mirror.View) error
}

// mirrorFormats are the formats a snapshot can hold, by what the view was rendered in.
var mirrorFormats = map[plugin.ClientFormat]submirror.Format{
	plugin.FormatURIList:  submirror.FormatList,
	plugin.FormatMihomo:   submirror.FormatMihomo,
	plugin.FormatXrayJSON: submirror.FormatXrayJSON,
	plugin.FormatSingbox:  submirror.FormatSingBox,
}

// keepForMirrors hands the mirrors the answer an app just got, off the request. It is rendered again, for them: without the load of
// the nodes, which would make every fetch of Happ a new snapshot and is stale by the time a mirror serves it, not compressed, and
// without the headers that are the listener's or say something about this one request. Only the answer to a person with
// access is kept: a snapshot of "your term ended" would outlive the reason. made is the time just before v was read.
func (h *handler) keepForMirrors(r *http.Request, token string, v access.SubView, set *adminv1.SubscriptionSettings, sf adminv1.SubFormat, format plugin.ClientFormat, hint access.DeviceHint, made time.Time) {
	if r.Method != http.MethodGet || h.cfg.Mirror == nil || !v.Mirrored || v.Status != access.StatusActive || v.Refusal != "" {
		return
	}
	r = r.Clone(context.WithoutCancel(r.Context()))
	r.Header.Del("Accept-Encoding")
	v.Servers = slices.Clone(v.Servers) // the view is cached and shared
	for i := range v.Servers {
		v.Servers[i].LoadPercent = nil
	}
	h.after(func() {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		rec := &answerRecord{header: http.Header{}, status: http.StatusOK}
		h.respond(rec, r.WithContext(ctx), token, v, set, sf, format)
		if rec.status != http.StatusOK {
			return // the renderer logged why
		}
		rec.header.Del(subhdr.Vary) // the mirror decides on compression for the app that asks it
		// These two offer the app calls to the panel (a probe report, the client API). A mirror serves a snapshot only while
		// the panel cannot be asked, when nobody takes them.
		rec.header.Del(subhdr.ProbeReport)
		rec.header.Del(subhdr.MistgateClientAPI)
		if err := h.cfg.Mirror.Save(ctx, mirror.View{At: made, Token: token, UserID: v.UserID, HWID: hint.HWID, Shared: v.SharedPlace, Format: mirrorFormats[format],
			Expires: v.Expires, Answer: submirror.Answer{Header: rec.header, Body: rec.body.Bytes()}}); err != nil {
			h.cfg.Log.Warn("keep a subscription answer for the mirrors", "code", "subscription_mirror_save_failed", "err", err)
		}
	})
}

// answerRecord is a ResponseWriter that keeps the answer.
type answerRecord struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (a *answerRecord) Header() http.Header         { return a.header }
func (a *answerRecord) WriteHeader(status int)      { a.status = status }
func (a *answerRecord) Write(p []byte) (int, error) { return a.body.Write(p) }

package subs

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/mirror"
	"github.com/mistgate/mistgate/internal/panel/subhdr"
	"github.com/mistgate/mistgate/internal/plugin"
	"github.com/mistgate/mistgate/internal/submirror"
)

// Mirror keeps the answers the apps got for the subscription mirrors (*mirror.Service, ADR 0020). Wanted does no I/O.
type Mirror interface {
	Wanted() bool
	Save(ctx context.Context, v mirror.View) error
}

// mirrorFormats are the formats a snapshot can hold, by what the view was rendered in.
var mirrorFormats = map[plugin.ClientFormat]submirror.Format{
	plugin.FormatURIList:  submirror.FormatList,
	plugin.FormatMihomo:   submirror.FormatMihomo,
	plugin.FormatXrayJSON: submirror.FormatXrayJSON,
	plugin.FormatSingbox:  submirror.FormatSingBox,
}

// mirrored returns the writer to answer an app through and what to call once the answer is written: it hands a copy of the answer
// to the mirrors, off the request. Only an answer with servers is kept: a snapshot of "your term ended" would outlive the reason.
// The headers already on w are the listener's, not the subscription's, so they are left out.
func (h *handler) mirrored(w http.ResponseWriter, r *http.Request, token string, v access.SubView, hint access.DeviceHint, format plugin.ClientFormat, app bool) (http.ResponseWriter, func()) {
	if !app || r.Method != http.MethodGet || h.cfg.Mirror == nil || v.Status != access.StatusActive || v.Refusal != "" || !h.cfg.Mirror.Wanted() {
		return w, func() {}
	}
	before := w.Header().Clone()
	c := &answerCopy{ResponseWriter: w, status: http.StatusOK}
	return c, func() {
		if c.status != http.StatusOK {
			return
		}
		header := w.Header().Clone()
		for name, values := range before {
			if slices.Equal(header[name], values) {
				delete(header, name)
			}
		}
		packed := header.Get(subhdr.ContentEncoding) == "gzip"
		header.Del(subhdr.ContentEncoding) // the mirror decides on compression for the app that asks it
		header.Del(subhdr.Vary)
		h.after(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			body, err := c.body.Bytes(), error(nil)
			if packed {
				body, err = gunzipped(body)
			}
			if err == nil {
				err = h.cfg.Mirror.Save(ctx, mirror.View{Token: token, UserID: v.UserID, HWID: hint.HWID, Format: mirrorFormats[format], Expires: v.Expires,
					Answer: submirror.Answer{Header: header, Body: body}})
			}
			if err != nil {
				h.cfg.Log.Warn("keep a subscription answer for the mirrors", "code", "subscription_mirror_save_failed", "err", err)
			}
		})
	}
}

// answerCopy keeps a copy of the answer that goes through it.
type answerCopy struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (c *answerCopy) WriteHeader(status int) {
	c.status = status
	c.ResponseWriter.WriteHeader(status)
}

func (c *answerCopy) Write(p []byte) (int, error) {
	c.body.Write(p)
	return c.ResponseWriter.Write(p)
}

// gunzipped undoes gzipped; the input is the panel's own answer, so its size needs no limit.
func gunzipped(p []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(p))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(zr)
}

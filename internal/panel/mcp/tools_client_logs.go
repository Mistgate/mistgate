//go:build !js

package mcp

import (
	"errors"

	"connectrpc.com/connect"

	opsv1 "github.com/mistgate/mistgate/gen/mistgate/ops/v1"
	"github.com/mistgate/mistgate/gen/mistgate/ops/v1/opsv1connect"
)

// The logs people's Mistgate apps send for support (asked for by the owner in the panel, or sent unasked). Read only, admin profile
// only: asking for logs, downloading and deleting them stay in the panel. The records were cleaned when they came and the panel cuts
// its current secret names on the way out; the node capture's attribute allow-list is not applied here, since it would drop the
// app's own keys (server, via, path, reason ...), which the panel already limits to the contract's.

func clientLogsTool() toolDef {
	return readTool("client_logs", ProfileAdmin, procs(opsv1connect.OpsServiceListClientDebugProcedure, opsv1connect.OpsServiceGetClientDebugProcedure),
		"Logs that people's Mistgate apps sent for support, kept 7 days. Without id: the requests and bundles, newest first, at most 100, of one person (user_id) or of everyone; "+
			"each has its id, the person, the device (platform, model), state (open, received, declined, cancelled, expired), whether it was sent unasked, and the times. "+
			"With id (a received bundle): its records oldest first, with the filters min_level (debug, info, warn, error), source (one source such as check, diag, engine), query (substring of the message or attribute values, at most 100 characters) and limit (100 by default, at most 500); "+
			"next_cursor continues the walk: pass it back as cursor. Server ids in the records are path ids (pth_...), not addresses. The first read of a bundle is audit-logged.",
		func(c *call, in clientLogsArg) (any, error) { return c.clientLogs(in) })
}

type clientLogsArg struct {
	ID       string `json:"id,omitempty" jsonschema:"a bundle id (dbr_...) from the list; empty = the list"`
	UserID   string `json:"user_id,omitempty" jsonschema:"only the list of this person; empty = everyone"`
	MinLevel string `json:"min_level,omitempty" jsonschema:"debug, info, warn or error; empty = everything"`
	Source   string `json:"source,omitempty" jsonschema:"one log source, for example check, diag or engine"`
	Query    string `json:"query,omitempty" jsonschema:"substring of the message or of an attribute value; at most 100 characters"`
	Limit    int    `json:"limit,omitempty" jsonschema:"default 100, at most 500"`
	Cursor   int64  `json:"cursor,omitempty" jsonschema:"next_cursor of the previous page"`
}

// ClientLogV is one request or bundle as client_logs shows it.
type ClientLogV struct {
	ID          string `json:"id"`
	UserID      string `json:"user_id"`
	User        string `json:"user"`
	DeviceID    string `json:"device_id"`
	Platform    string `json:"platform,omitempty"`
	Model       string `json:"model,omitempty"`
	State       string `json:"state"`
	Level       string `json:"level,omitempty"`
	Note        string `json:"note,omitempty"`
	Unasked     bool   `json:"unasked,omitempty"`
	RequestedAt int64  `json:"requested_unix,omitempty"`
	ExpiresAt   int64  `json:"expires_unix,omitempty"`
	ClosedAt    int64  `json:"closed_unix,omitempty"`
	App         string `json:"app,omitempty"`
	Records     uint32 `json:"records,omitempty"`
}

// ClientLogsV is the client_logs result: a list, or one bundle with its records.
type ClientLogsV struct {
	Items      []ClientLogV   `json:"items,omitempty"`
	Bundle     *ClientLogV    `json:"bundle,omitempty"`
	Sources    []string       `json:"sources_seen,omitempty"`
	NextCursor int64          `json:"next_cursor,omitempty"`
	Records    []debugRecordV `json:"records,omitempty"`
}

func clientLogView(i *opsv1.ClientDebugInfo) ClientLogV {
	return ClientLogV{ID: clean(i.GetId(), 64), UserID: clean(i.GetUserId(), 64), User: clean(i.GetUserName(), 64), DeviceID: clean(i.GetDeviceId(), 64),
		Platform: clean(i.GetDevicePlatform(), 32), Model: clean(i.GetDeviceModel(), 64), State: clean(i.GetState(), 16), Level: clean(i.GetLevel(), 8),
		Note: clean(i.GetNote(), 300), Unasked: i.GetUnasked(), RequestedAt: i.GetRequestedUnix(), ExpiresAt: i.GetExpiresUnix(),
		ClosedAt: i.GetClosedUnix(), App: clean(i.GetApp(), 64), Records: i.GetRecords()}
}

func (c *call) clientLogs(in clientLogsArg) (any, error) {
	if in.Cursor < 0 {
		return nil, errors.New("cursor must not be negative")
	}
	if in.ID == "" {
		if in.UserID != "" {
			if err := validID("user_id", in.UserID); err != nil {
				return nil, err
			}
		}
		r, err := c.cl.Ops.ListClientDebug(c.ctx, connect.NewRequest(&opsv1.ListClientDebugRequest{UserId: in.UserID}))
		if err != nil {
			return nil, apiError(err)
		}
		v := &ClientLogsV{Items: []ClientLogV{}}
		for _, i := range r.Msg.GetItems() {
			v.Items = append(v.Items, clientLogView(i))
		}
		return v, nil
	}
	if err := validID("id", in.ID); err != nil {
		return nil, err
	}
	r, err := c.cl.Ops.GetClientDebug(c.ctx, connect.NewRequest(&opsv1.GetClientDebugRequest{Id: in.ID, MinLevel: in.MinLevel, Source: in.Source, Query: in.Query,
		Limit: uint32(min(max(in.Limit, 0), 500)), AfterSeq: in.Cursor}))
	if err != nil {
		return nil, apiError(err)
	}
	b := clientLogView(r.Msg.GetBundle())
	v := &ClientLogsV{Bundle: &b, NextCursor: r.Msg.GetNextCursor(), Records: []debugRecordV{}}
	for _, s := range r.Msg.GetSources() {
		v.Sources = append(v.Sources, clean(s, 32))
	}
	for _, e := range r.Msg.GetRecords() {
		rec := debugRecordV{Seq: e.GetSeq(), TimeMs: e.GetTimeUnixMs(), Level: clean(e.GetLevel(), 8), Source: clean(e.GetSource(), 32), Message: clean(e.GetMessage(), 300)}
		for k, val := range e.GetAttrs() {
			if rec.Attrs == nil {
				rec.Attrs = map[string]string{}
			}
			rec.Attrs[clean(k, 40)] = clean(val, 200)
		}
		v.Records = append(v.Records, rec)
	}
	return v, nil
}

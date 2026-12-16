//go:build !js

package mcp

import (
	"errors"
	"math"

	"connectrpc.com/connect"

	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
	"github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1/nodecheckv1connect"
)

// node_speed: what the weekly speed check stored for a node: the speed to the fleet's own node in Russia, ping and jitter, and the weeks
// before. It reads what is stored and starts nothing (the owner runs a measurement from the admin UI, with a pause), and no answer
// carries an address: the target is named by its node's name.

const nodeSpeedNote = "Measured once a week from the node to a node of this fleet in Russia (a node whose country is RU), over one TCP connection: ten pings, then " +
	"an upload and a download of at most 64 MiB or 8 seconds each, so about 100 to 130 MiB a run. down and up are megabits a second of one connection (a lower bound of the " +
	"channel, not its width: channel_measure measures that); ping is the median round trip and jitter the mean difference of consecutive round trips, in milliseconds. " +
	"State: done, stale (older than 10 days), error (the last run failed; error says how and last is the run before), never_run, queued, running, unsupported (old agent), " +
	"node_offline, or no_target (the fleet has no node in Russia, so there is nothing to measure against; nothing is shown as slow because of it). target says whether the " +
	"measuring point is available now: ok, no_target or target_offline (nodes in Russia exist but none is connected with an agent that can serve)."

type nodeSpeedArg struct {
	Node  string `json:"node" jsonschema:"the node: id or exact name"`
	Weeks int    `json:"weeks,omitempty" jsonschema:"weeks of history, 1 to 26; empty = 12"`
}

// speedRunV is one run of the history.
type speedRunV struct {
	AtUnix   int64   `json:"at_unix"`
	State    string  `json:"state"` // done | error
	Error    string  `json:"error,omitempty"`
	Trigger  string  `json:"trigger,omitempty"`
	Target   string  `json:"target,omitempty"` // the name of the node in Russia
	DownMbit float64 `json:"down_mbit_s,omitempty"`
	UpMbit   float64 `json:"up_mbit_s,omitempty"`
	PingMS   float64 `json:"ping_ms,omitempty"`
	JitterMS float64 `json:"jitter_ms,omitempty"`
	VolumeMB uint32  `json:"volume_mb,omitempty"`
}

// NodeSpeedV is the node_speed result.
type NodeSpeedV struct {
	Node        string      `json:"node"`
	State       string      `json:"state"`
	Error       string      `json:"error,omitempty"`
	Target      string      `json:"target"`
	TargetName  string      `json:"target_name,omitempty"`
	AtUnix      int64       `json:"at_unix,omitempty"`
	RetryAfterS uint32      `json:"retry_after_s,omitempty"`
	Last        *speedRunV  `json:"last,omitempty"`
	History     []speedRunV `json:"history"`
	Note        string      `json:"note"`
}

func nodeSpeedTools() []toolDef {
	return []toolDef{
		readTool("node_speed", ProfileReadonly, procs(adminv1connect.NodeServiceListNodesProcedure, nodecheckv1connect.NodeCheckServiceGetNodeSpeedProcedure),
			"The weekly speed of a node to the fleet's own node in Russia, from the last measurement the panel stored: download and upload in megabits a second, ping and jitter in "+
				"milliseconds, when it was measured and against which node (by name), the weeks before it, and why there is nothing when there is nothing (no node in Russia in the "+
				"fleet, that node offline, an old agent). It reads what is stored and starts nothing. The address of a node is never part of the answer.",
			func(c *call, in nodeSpeedArg) (any, error) { return c.nodeSpeed(in) }),
	}
}

// tenth is a figure of the wire (a float32) with one decimal, as the panel measured it.
func tenth(f float32) float64 { return math.Round(float64(f)*10) / 10 }

func (c *call) nodeSpeed(in nodeSpeedArg) (any, error) {
	if in.Weeks < 0 || in.Weeks > 26 {
		return nil, errors.New("weeks: 1 to 26 or empty")
	}
	id, _, err := c.nodeRef(in.Node)
	if err != nil {
		return nil, err
	}
	r, err := c.cl.NodeCheck.GetNodeSpeed(c.ctx, connect.NewRequest(&nodecheckv1.GetNodeSpeedRequest{NodeId: id, Weeks: uint32(in.Weeks)}))
	if err != nil {
		return nil, apiError(err)
	}
	h := r.Msg.GetHead()
	v := &NodeSpeedV{Node: nm(r.Msg.GetNodeName()), State: clean(h.GetState(), 20), Error: clean(h.GetError(), 20), Target: clean(r.Msg.GetTarget(), 20),
		TargetName: nm(r.Msg.GetTargetName()), AtUnix: h.GetFinishedUnix(), RetryAfterS: h.GetRetryAfterS(), History: []speedRunV{}, Note: nodeSpeedNote}
	run := func(s *nodecheckv1.SpeedResult) speedRunV {
		return speedRunV{AtUnix: s.GetAtUnix(), State: clean(s.GetState(), 8), Error: clean(s.GetError(), 20), Trigger: clean(s.GetTrigger(), 12), Target: nm(s.GetTargetName()),
			DownMbit: tenth(s.GetDownMbitS()), UpMbit: tenth(s.GetUpMbitS()), PingMS: tenth(s.GetPingMs()), JitterMS: tenth(s.GetJitterMs()), VolumeMB: s.GetVolumeMb()}
	}
	if s := r.Msg.GetLast(); s != nil {
		l := run(s)
		v.Last = &l
	}
	for _, s := range r.Msg.GetHistory() {
		v.History = append(v.History, run(s))
	}
	return v, nil
}

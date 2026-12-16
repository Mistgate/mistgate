//go:build !js

package nodecheck

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
	"github.com/mistgate/mistgate/internal/panel/countryreach"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// maxDPITargets bounds the list of targets of the outbound view.
const maxDPITargets = 100

// lastProbeRun is the part of the TSPU probe's last run (setting tspu.last_run) the outbound view reads.
type lastProbeRun struct {
	Status string `json:"status"`
	Node   string `json:"node"`
	Reason string `json:"reason"`
}

// dpiFromNode is spec 4, for a node in the country the panel looks from: the TSPU probe runs from a node of that country, so the
// rows in which the node is the probe say what the TSPU and the operator cut on the way out to the rest of the fleet. UDP targets
// are listed as unknown: the probe is TCP only.
func (s *Service) dpiFromNode(ctx context.Context, node store.NodeRow, cfg reachConfig, online bool) (*nodecheckv1.DpiFromNode, error) {
	now := s.now()
	rows, err := s.st.TSPUHistory(ctx, node.ID, 1) // the newest row of each target that this node probed
	if err != nil {
		return nil, err
	}
	out := &nodecheckv1.DpiFromNode{Head: &nodecheckv1.CheckState{Check: "dpi_from_node", Family: 4, Trigger: "schedule"}}
	kv, err := s.st.SettingValues(ctx, []string{"tspu.last_run"})
	if err != nil {
		return nil, err
	}
	var run lastProbeRun
	_ = json.Unmarshal([]byte(kv["tspu.last_run"]), &run)
	nodes, err := s.st.Nodes(ctx, true)
	if err != nil {
		return nil, err
	}
	names := make(map[string]string, len(nodes))
	for _, n := range nodes {
		names[n.ID] = n.Name
	}
	var udp []store.PortCheck
	if len(rows) > 0 {
		if udp, err = s.st.PortChecks(ctx); err != nil {
			return nil, err
		}
	}

	var newest time.Time
	controlFailed := false
	for _, row := range rows {
		name, ok := names[row.NodeID]
		if !ok || row.NodeID == node.ID {
			continue
		}
		newest = laterOf(newest, row.At)
		controlFailed = controlFailed || !row.ControlOK
		for _, p := range countryreach.ParseTSPUDetail(row.DetailJSON) {
			t := &nodecheckv1.DpiTarget{NodeName: reachText(name, 200), Port: uint32(p.Port), Proto: "tcp", Verdict: p.Verdict}
			switch {
			case !row.ControlOK:
				t.Verdict, t.Note = "unknown", "control_failed"
			case p.Verdict == "blocked":
				t.DpiHop = uint32(max(row.DPIHop, 0))
			}
			out.Targets = append(out.Targets, t)
		}
		for _, c := range udp {
			if c.NodeID == row.NodeID {
				out.Targets = append(out.Targets, &nodecheckv1.DpiTarget{NodeName: reachText(name, 200), Port: uint32(c.Port), Proto: "udp",
					Verdict: "unknown", Note: "udp_not_supported_by_tspuprobe"})
			}
		}
	}
	slices.SortStableFunc(out.Targets, func(a, b *nodecheckv1.DpiTarget) int { return strings.Compare(a.NodeName, b.NodeName) })
	if len(out.Targets) > maxDPITargets {
		out.Targets = out.Targets[:maxDPITargets]
	}

	// The two references of the probe: the open one must open, the blocked one must be cut (the run says when it was not).
	if len(rows) > 0 {
		out.ReferenceOpen = "ok"
		if controlFailed {
			out.ReferenceOpen = "failed"
		}
	}
	if run.Node == node.ID {
		switch {
		case run.Status == "ok":
			out.ReferenceBlocked = "ok"
		case run.Status == "no_dpi_hop" && run.Reason != "":
			out.ReferenceBlocked = run.Reason // refs_pass: the blocked reference answered; no_hops: no router showed the route
		case run.Status == "no_dpi_hop":
			out.ReferenceBlocked = "no_dpi_hop"
		}
	}

	head := out.Head
	if !newest.IsZero() {
		head.FinishedUnix = newest.Unix()
	}
	switch {
	case !online:
		head.State = "node_offline"
	case len(rows) == 0:
		head.State = "never_run"
	case controlFailed:
		head.State, head.Error = "error", "control_failed"
	case now.Sub(newest) > cfg.staleAfter(srcTSPU):
		head.State = "stale"
	case run.Node == node.ID && (run.Status == "no_dpi_hop" || run.Status == "busy"):
		head.State = "partial"
	default:
		head.State = "done"
	}
	return out, nil
}

//go:build !js

package health

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/mistgate/mistgate/internal/panel/countryreach"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The VPS part of the silent-port evidence (silent_evidence.go): the panel's own check, the path probes between nodes and the own
// probes. A file of its own with a stub for the Cloudflare edition (silent_evidence_js.go): the edition has no path probes or own
// probes, and its Workers have a size limit (scripts/check-edge-sizes.sh).

const pathProbeRead = 200 // path probes read at most, newest first

// silentNativeEvidence returns the items of the three sources for the nodes whose findings are quiet. names are the node names by id.
func (s *Service) silentNativeEvidence(ctx context.Context, sn *snapshot, nodes []string, from int64, names map[string]string) ([]evItem, error) {
	var items []evItem

	// The panel's check: the newest round of each server's client-eye check says the server answers, or does not.
	samples, err := s.st.LatestProbeSamples(ctx, "")
	if err != nil {
		return nil, err
	}
	for _, sm := range samples {
		t := sn.targets[sm.InboundID]
		if t == nil || t.err != nil || !slices.Contains(nodes, t.node.ID) {
			continue
		}
		v := map[int]string{1: "open", 2: "other", 3: "closed"}[sm.Status]
		if v != "" {
			items = append(items, evItem{Node: t.node.ID, Port: t.nodePort(), Net: t.spec.Listen.Network,
				SilentEvidence: store.SilentEvidence{Source: "panel_check", Verdict: v, At: sm.At.Unix()}})
		}
	}

	// Path probes from one node to another (an IPv6 probe says nothing about the address people use).
	rows, err := s.st.PathProbes(ctx, time.Unix(from, 0), "", pathProbeRead)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		var res struct {
			Error  string `json:"error"`
			Family string `json:"family"`
			Ports  []struct {
				Port    uint16 `json:"port"`
				Verdict string `json:"verdict"`
			} `json:"ports"`
		}
		by := names[r.FromID]
		if by == "" || !slices.Contains(nodes, r.ToID) || json.Unmarshal([]byte(r.ResultJSON), &res) != nil || res.Error != "" || res.Family == "6" {
			continue
		}
		net, verdict := "udp", udpVerdict
		if r.Kind != "udp" { // tcp and tls ask the TCP check's question
			net, verdict = "tcp", tcpVerdict
		}
		for _, p := range res.Ports {
			if v := verdict(p.Verdict); v != "" {
				items = append(items, evItem{Node: r.ToID, Port: p.Port, Net: net,
					SilentEvidence: store.SilentEvidence{Source: "path_probe", Verdict: v, By: by, At: r.At.Unix()}})
			}
		}
	}

	// Own probes: the newest round carries the latest point of every active probe. A point that got through says the node answers
	// somewhere (port 0: it speaks for an address, not for one port); one that did not names the port of the target that failed.
	exts, err := s.st.RecentExtChecks(ctx, 1, countryreach.SourceProbes)
	if err != nil {
		return nil, err
	}
	for _, row := range exts {
		var detail countryreach.ExtDetail
		if !slices.Contains(nodes, row.NodeID) || json.Unmarshal([]byte(row.DetailJSON), &detail) != nil {
			continue
		}
		for _, v := range detail.Vantages {
			verdict := map[string]string{countryreach.VantageStateReach: "open", countryreach.VantageStateDark: "closed"}[v.State]
			by := v.ProbeName
			if by == "" {
				by = v.Network
			}
			if verdict == "" || !strings.HasPrefix(v.Key, "probe:") || by == "" {
				continue
			}
			at := v.At
			if at == 0 {
				at = row.At.Unix()
			}
			items = append(items, evItem{Node: row.NodeID, Port: v.Port, SilentEvidence: store.SilentEvidence{Source: "own_probe", Verdict: verdict, By: by, At: at}})
		}
	}
	return items, nil
}

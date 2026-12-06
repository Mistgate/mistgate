package fleet

import (
	"context"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
)

// silentPortMessages are the findings of the silent-port detector for one node, as the evaluator stored them at its last hourly
// count (store.SilentPorts: jobs on the edge, the panel on the VPS write it, so this only reads one setting). The fleet does not know
// the detector, only its stored type, and that type holds no address: no node address, IPv6 entry or client address is in a message.
func (f *Fleet) silentPortMessages(ctx context.Context, nodeID string) ([]*adminv1.SilentPort, error) {
	r, err := f.st.SilentPorts(ctx)
	if err != nil {
		return nil, err
	}
	var out []*adminv1.SilentPort
	for _, x := range r.Nodes[nodeID] {
		m := &adminv1.SilentPort{InboundId: x.InboundID, ProfileName: x.Profile, Protocol: x.Protocol, Port: uint32(x.Port), Network: x.Network,
			State: x.State, Reason: x.Reason, Variant: x.Variant, SinceUnix: x.Since, BaselineDevices: x.Baseline, MovedDevices: x.Moved,
			MovedPeople: x.MovedPeople, StayedDevices: x.Stayed, Confirm: x.Confirm, JudgedUnix: r.Hour + 3600, // the count ends with the hour it judged
			Ipv6Entry: x.IPv6Entry, Ipv6Verdict: x.IPv6Verdict, RelayEntries: x.RelayEntries}
		for _, p := range x.Ports {
			m.Ports = append(m.Ports, uint32(p))
		}
		for _, e := range x.Evidence {
			m.Evidence = append(m.Evidence, &adminv1.SilentEvidence{Source: e.Source, Verdict: e.Verdict, By: e.By, AtUnix: e.At, Count: e.Count})
		}
		out = append(out, m)
	}
	return out, nil
}

package store

import "context"

// EnabledInbound is an enabled inbound of a node: the name of the profile it deploys, and its stored failure. A server the
// agent does not run at all (it crashed on it, WARP or the routes are down, its name is taken on a shared port) is not in the
// node's statistics: only the stored failure tells.
type EnabledInbound struct {
	Profile string
	Failed  bool
	Error   string // why, when Failed
}

// FleetEnabledInbounds returns the enabled inbounds of every node: node id -> inbound id. One query for the whole fleet: the Overview and the node list ask on every
// poll, and the status of a node needs them (no profiles at all, which profile failed, how many there are).
func (s *Store) FleetEnabledInbounds(ctx context.Context) (map[string]map[string]EnabledInbound, error) {
	rows, err := s.R.QueryContext(ctx, `
		SELECT i.node_id, i.id, p.name, i.state = 'failed', i.last_error FROM inbound i JOIN profile p ON p.id = i.profile_id WHERE i.enabled = 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]EnabledInbound{}
	for rows.Next() {
		var node, id string
		var in EnabledInbound
		if err := rows.Scan(&node, &id, &in.Profile, &in.Failed, &in.Error); err != nil {
			return nil, err
		}
		if out[node] == nil {
			out[node] = map[string]EnabledInbound{}
		}
		out[node][id] = in
	}
	return out, rows.Err()
}

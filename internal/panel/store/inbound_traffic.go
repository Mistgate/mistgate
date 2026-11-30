package store

import "context"

// InboundTraffic is the running total of the traffic booked on the servers (inbounds) of one node with one profile.
type InboundTraffic struct {
	Node, Profile, Protocol string
	BytesUp, BytesDown      int64
}

// InboundTrafficTotals reads every server's running total in one query (migration 00162; IngestStats adds to it). A name is
// unique per profile but a retired node may share its name, so servers with one label set are summed into one row.
func (s *Store) InboundTrafficTotals(ctx context.Context) ([]InboundTraffic, error) {
	rows, err := s.R.QueryContext(ctx, `
		SELECT n.name, p.name, p.protocol, SUM(t.bytes_up), SUM(t.bytes_down)
		FROM inbound_traffic t
		JOIN inbound i ON i.id = t.inbound_id
		JOIN node n ON n.id = i.node_id
		JOIN profile p ON p.id = i.profile_id
		GROUP BY n.name, p.name, p.protocol
		ORDER BY n.name, p.name, p.protocol`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InboundTraffic
	for rows.Next() {
		var t InboundTraffic
		if err := rows.Scan(&t.Node, &t.Profile, &t.Protocol, &t.BytesUp, &t.BytesDown); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

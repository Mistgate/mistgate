package store

import "context"

// NodeAddressStrings is every string that tells where a node is or which certificate it holds: the node's address and the address
// of its IPv6 entry, the IPv6 addresses its doctor reports, the host of its saved SSH access, the name the server gives itself and
// the pins of its inbounds' certificates. A token the owner has not allowed to see node addresses gets none of them in an answer
// (internal/panel/auth, CutText).
func (s *Store) NodeAddressStrings(ctx context.Context) ([]string, error) {
	var out []string
	for _, q := range [...]string{
		`SELECT address FROM node`,
		`SELECT ipv6_entry FROM node WHERE ipv6_entry <> ''`,
		`SELECT ssh_host FROM node_server_access`,
		`SELECT hostname FROM node_facts WHERE hostname LIKE '%.%'`, // a one-word name a server calls itself ("ubuntu", "node") is an ordinary word of the answers
		`SELECT cert_pin_sha256 FROM inbound WHERE cert_pin_sha256 <> ''`,
	} {
		rows, err := s.R.QueryContext(ctx, q)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				rows.Close()
				return nil, err
			}
			out = append(out, v)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	doctors, err := s.IPv6Doctors(ctx)
	if err != nil {
		return nil, err
	}
	for _, d := range doctors {
		if d.Src != "" {
			out = append(out, d.Src)
		}
		for _, p := range d.Addrs {
			out = append(out, p.Addr().String())
		}
	}
	return out, nil
}

//go:build !js

package store

import (
	"context"
	"time"
)

// The reads behind the TSPU matrix and the latency map of the node checks (nodecheck.GetTspuMatrix, GetLatencyMap). They only
// read what the country check sources already keep; the Cloudflare edition has no caller, so this file is not in the Workers' wasm.

// NodeCountryChecks reads the rounds of one node, country and address family since a time, newest first, at most limit.
func (s *Store) NodeCountryChecks(ctx context.Context, nodeID, country string, family int, since time.Time, limit int) ([]CountryCheck, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT at, verdict, detail_json FROM country_check
		WHERE node_id = ? AND country = ? AND family = ? AND at >= ? ORDER BY at DESC LIMIT ?`, nodeID, country, family, unix(since), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CountryCheck
	for rows.Next() {
		c := CountryCheck{NodeID: nodeID, Country: country, Family: family}
		var at int64
		if err := rows.Scan(&at, &c.Verdict, &c.Detail); err != nil {
			return nil, err
		}
		c.At = fromUnix(at)
		out = append(out, c)
	}
	return out, rows.Err()
}

// NodeExtChecks reads the newest row of every external source of one node, ordered by source.
func (s *Store) NodeExtChecks(ctx context.Context, nodeID string) ([]ExtCheck, error) {
	rows, err := s.R.QueryContext(ctx, `SELECT source, at, verdict, detail_json FROM (
			SELECT source, at, verdict, detail_json, ROW_NUMBER() OVER (PARTITION BY source ORDER BY at DESC) AS rank
			FROM country_ext_check WHERE node_id = ?) WHERE rank = 1 ORDER BY source`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ExtCheck
	for rows.Next() {
		c := ExtCheck{NodeID: nodeID}
		var at int64
		if err := rows.Scan(&c.Source, &at, &c.Verdict, &c.DetailJSON); err != nil {
			return nil, err
		}
		c.At = fromUnix(at)
		out = append(out, c)
	}
	return out, rows.Err()
}

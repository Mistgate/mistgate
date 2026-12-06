//go:build js

package health

import "context"

// The Cloudflare edition has no path probes or own probes and does not use the panel's check as evidence (silent_evidence_native.go).
func (s *Service) silentNativeEvidence(context.Context, *snapshot, []string, int64, map[string]string) ([]evItem, error) {
	return nil, nil
}

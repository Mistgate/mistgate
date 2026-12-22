//go:build !js

package nodecheck

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/mistgate/mistgate/internal/node/nodecheck"
	"github.com/mistgate/mistgate/internal/panel/health"
)

const (
	alertCountryMismatch = "ip_country_mismatch"
	alertFlagLost        = "ip_service_flag_lost"
	flagLostAfter        = 2 // runs in a row with a flag worse than it had been
)

// Conditions are the alerts of the IP region check, from the stored rows only (no network, no agent): a country the databases put
// the node in that is not the node's, for two runs in a row until two runs agree again; a service that worked from the address and
// has not for two runs. A row older than 36 hours opens nothing: the alert is about what the last runs say, and they are old.
// The owner's switches are read once and laid over the rows: with the canary (or every source) switched off the check is off and opens
// nothing, and a source or flag that is off is not counted (its country is out of the consensus, a lost flag is no alert).
// Register it with health.AddConditionSource.
func (s *Service) Conditions(ctx context.Context) []health.ExtCond {
	// a read that fails holds what is open
	held := []health.ExtCond{{Kind: alertCountryMismatch, Hold: true}, {Kind: alertFlagLost, Hold: true}}
	rows, err := s.st.AllNodeChecks(ctx, kindIPRegion)
	if err != nil {
		return held
	}
	if len(rows) == 0 {
		return nil
	}
	kv, err := s.switchValues(ctx)
	if err != nil {
		return held
	}
	off := offSet(kindIPRegion, kv)
	if checkOff(kindIPRegion, off) {
		return nil
	}
	nodes, err := s.st.Nodes(ctx, false)
	if err != nil {
		return held
	}
	by := map[string]string{}
	for _, n := range nodes {
		if n.State == "active" {
			by[n.ID] = strings.ToUpper(n.CountryCode)
		}
	}
	now := s.now()
	var out []health.ExtCond
	for _, r := range rows {
		declared, ok := by[r.NodeID]
		if !ok || r.State == "no_ipv6" || isStale(r.AtUnix, now, 36*time.Hour) {
			continue
		}
		rec := decodeRecord(&r).overlay(off)
		fam := strconv.FormatInt(r.Family, 10)
		if rec.Open && declared != "" {
			t := tally(rec.Sources, nodecheck.GeoDB)
			seen := t.consensus
			if seen == "" { // a tie, or nothing answered: the last consensus that was not a tie
				seen = rec.Consensus
			}
			if seen != "" && !switchesCloseMismatch(rec, declared) {
				out = append(out, health.ExtCond{Kind: alertCountryMismatch, NodeID: r.NodeID, Subject: "v" + fam, Severity: 2,
					Why:    "health.alert." + alertCountryMismatch + ".why",
					Params: map[string]string{"family": fam, "seen": seen, "declared": declared, "votes": strconv.Itoa(int(t.votes)), "answered": strconv.Itoa(int(t.answered))}})
			}
		}
		for _, f := range rec.Flags {
			if f.Reason != reasonDisabled && rec.Lost[f.ID] >= flagLostAfter {
				out = append(out, health.ExtCond{Kind: alertFlagLost, NodeID: r.NodeID, Subject: f.ID + "/v" + fam, Severity: 2,
					Why:    "health.alert." + alertFlagLost + ".why",
					Params: map[string]string{"flag": f.ID, "family": fam}})
			}
		}
	}
	return out
}

// switchesCloseMismatch says the alert of a country that does not match is closed by the owner's switches: a source that had voted
// in the run is off now (rec.silenced: a service or a flag that is off changes no vote, and neither does a source that was off when
// the run was made, as one that is off by default is), and the votes that are left are none, or name the declared country. A tie among
// them is not that: it closes nothing. (The hysteresis of the run counted the votes it had; what the switches took away is not held
// against the node.) rec is the record with the switches laid over it.
func switchesCloseMismatch(rec record, declared string) bool {
	if !rec.silenced {
		return false
	}
	t := tally(rec.Sources, nodecheck.GeoDB)
	return t.answered == 0 || t.consensus != "" && strings.EqualFold(t.consensus, declared)
}

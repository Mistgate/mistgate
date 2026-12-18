//go:build !js

package nodecheck

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/node/blockpage"
	"github.com/mistgate/mistgate/internal/node/nodecheck"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The site access check (backend-checks-plan PR2): which sites open from the node's own address, on IPv4 and on IPv6. The agent
// reports for each site the first layer that failed, the status, and whether a marker or a common block page matched; this file
// judges that into one verdict per site. The agent never says "blocked": the table of rules below does, and a page it cannot read
// stays "unknown", so a miss is possible but a false "blocked" is not.

const (
	kindSiteReach = "site_reach"

	siteReachEvery    = 24 * time.Hour
	siteReachCooldown = 30 * time.Minute // the button
	siteReachWait     = 130 * time.Second
	siteReachStale    = 36 * time.Hour
)

// The verdicts of a site (proto SiteResult).
const (
	verdictAvailable      = "available"
	verdictGeoBlocked     = "geo_blocked"
	verdictBlockedNetwork = "blocked_network"
	verdictChallenge      = "challenge"
	verdictUnknown        = "unknown"
)

func init() {
	kinds[kindSiteReach] = &kindSpec{
		cap: agentcap.SiteReach, every: siteReachEvery, cooldown: siteReachCooldown, wait: siteReachWait, stale: siteReachStale,
		request: (*Service).siteReachRequest, judge: (*Service).siteReachJudge,
		failed: (*Service).siteReachErrorRow, noIPv6: (*Service).siteReachNoIPv6Row,
	}
}

// siteRec is one site of the stored record: the verdict and the layer that gave it. Nothing of the page is kept.
type siteRec struct {
	ID      string `json:"id"`
	Group   string `json:"group"`
	Verdict string `json:"verdict"`
	Layer   string `json:"layer,omitempty"` // "" = the site was not finished
	HTTP    uint32 `json:"http,omitempty"`
	MS      uint32 `json:"ms,omitempty"`
}

// siteRecord is the result_json of a site_reach row. It holds no address.
type siteRecord struct {
	V         int       `json:"v"`
	Error     string    `json:"error,omitempty"` // no_network | control_failed | failed: the run failed and the rest is the previous run's
	ControlOK bool      `json:"control_ok"`
	Sites     []siteRec `json:"sites,omitempty"`
}

func decodeSiteRecord(row *store.NodeCheckRow) siteRecord {
	var r siteRecord
	if row != nil {
		_ = json.Unmarshal([]byte(row.ResultJSON), &r) // a row that cannot be read is no data
	}
	return r
}

// siteReachRequest reads the switches and makes the command (see siteReachAsk). A switch state that cannot be read asks nothing.
func (s *Service) siteReachRequest(ctx context.Context, j *job) *agentv1.NodeCheck {
	kv, err := s.switchValues(ctx)
	if err != nil {
		s.warn(ctx, "read the check source switches", "node_check_read_failed", err)
		return nil
	}
	return siteReachAsk(j, kv)
}

// siteReachAsk is the command: the sites that are switched on, the controls first. The same list goes to both families. nil when the
// check is off: no control is on (the agent refuses a command without one, and a site that is shut could not be told from a node that
// has no network), or no site is.
//
// One control is enough: the agent runs the controls first and goes on when any one of them opens, so the only thing a second control
// buys is that a single control's own outage is not taken for the node's. That outage ends the run as control_failed, which keeps the
// earlier result and says so; it never makes a site "blocked".
func siteReachAsk(j *job, kv map[string]string) *agentv1.NodeCheck {
	j.off = offSet(kindSiteReach, kv)
	if checkOff(kindSiteReach, j.off) {
		return nil
	}
	req := &agentv1.NodeCheck{Check: kindSiteReach, Family: uint32(j.family)}
	for _, pass := range []bool{true, false} {
		for _, d := range siteList {
			if d.Control == pass && !j.off[d.ID] {
				req.Sites = append(req.Sites, &agentv1.NodeCheckSite{Id: d.ID, Host: d.Host, Path: d.Path, Control: d.Control, Markers: slices.Clone(d.Markers)})
			}
		}
	}
	return req
}

// ---------------------------------------------------------------------------------------------------------------------
// the judgement

// agentSites is the JSON an agent answers with; it is read strictly.
type agentSites struct {
	Sites []struct {
		ID        string `json:"id"`
		Layer     string `json:"layer"`
		HTTP      int    `json:"http"`
		MS        int    `json:"ms"`
		Marker    int    `json:"marker"`
		Rule      string `json:"rule"`
		Challenge bool   `json:"challenge"`
	} `json:"sites"`
}

var siteLayers = []string{nodecheck.LayerDNSFail, nodecheck.LayerDNSStub, nodecheck.LayerTCPRefused, nodecheck.LayerTCPTimeout, nodecheck.LayerTLSReset,
	nodecheck.LayerTLSCert, nodecheck.LayerHTTPStatus, nodecheck.LayerBodyMarker, nodecheck.LayerRedirectRegion, nodecheck.LayerOK}

// siteVerdict is the table of rules. layer is the agent's; the result is the verdict and the layer to show with it.
//
//	dns_fail, dns_stub, tcp_refused, tcp_timeout, tls_reset, tls_cert    -> blocked_network
//	HTTP 451, a marker of the site, or a common block page's rule         -> geo_blocked (body_marker / redirect_region, else http_status)
//	a challenge (Cloudflare's CF-Mitigated), with none of the above       -> challenge
//	a 2xx or 3xx                                                          -> available
//	429, 5xx, a bare 403 or 404, no answer after the handshake            -> unknown
//
// A redirect is no block, and neither is a Cloudflare 403: only a marker or a rule that names a refusal makes one.
func siteVerdict(layer string, status, marker int, rule string, challenge bool) (verdict, shownLayer string) {
	switch layer {
	case nodecheck.LayerDNSFail, nodecheck.LayerDNSStub, nodecheck.LayerTCPRefused, nodecheck.LayerTCPTimeout, nodecheck.LayerTLSReset, nodecheck.LayerTLSCert:
		return verdictBlockedNetwork, layer
	}
	switch {
	case marker >= 0 || status == 451 || rule != "":
		if layer == nodecheck.LayerBodyMarker || layer == nodecheck.LayerRedirectRegion {
			return verdictGeoBlocked, layer
		}
		return verdictGeoBlocked, nodecheck.LayerHTTPStatus
	case challenge:
		return verdictChallenge, nodecheck.LayerHTTPStatus
	case status >= 200 && status < 400:
		return verdictAvailable, nodecheck.LayerOK
	}
	return verdictUnknown, nodecheck.LayerHTTPStatus
}

// parsedSite is one entry of an answer that passed the strict reading.
type parsedSite struct {
	layer     string
	status    int
	ms        int
	marker    int
	rule      string
	challenge bool
}

// parseSiteResult reads the answer: at most 64 KB, ids that were asked, each at most once, a layer from the vocabulary, a status of 0
// or 100 to 599, a marker index within the site's markers, a rule that is in the table. An entry that is not so is as if the site had
// not answered. Whatever else the JSON holds is dropped.
func parseSiteResult(raw string, req *agentv1.NodeCheck) (map[string]parsedSite, error) {
	var ar agentSites
	if len(raw) > maxResultJSON || json.NewDecoder(strings.NewReader(raw)).Decode(&ar) != nil {
		return nil, errBadResult
	}
	asked := map[string]*agentv1.NodeCheckSite{}
	for _, s := range req.Sites {
		asked[s.Id] = s
	}
	out := map[string]parsedSite{}
	for _, e := range ar.Sites {
		def, ok := asked[e.ID]
		_, dup := out[e.ID]
		if !ok || dup || !slices.Contains(siteLayers, e.Layer) || (e.HTTP != 0 && (e.HTTP < 100 || e.HTTP > 599)) ||
			e.Marker < -1 || e.Marker >= len(def.Markers) || (e.Rule != "" && !blockpage.KnownRule(e.Rule)) {
			continue
		}
		out[e.ID] = parsedSite{layer: e.Layer, status: e.HTTP, ms: max(0, min(e.MS, maxMS)), marker: e.Marker, rule: e.Rule, challenge: e.Challenge}
	}
	return out, nil
}

// siteReachJudge turns an agent's answer into the row to store. A control that none opened makes the run an error (the agent says
// so itself; this is the same rule for an answer that holds no open control). A site that was asked and is missing from the answer was
// not finished: it is "unknown", and the run is partial.
func (s *Service) siteReachJudge(j job, res *agentv1.CommandResult) (judged, error) {
	req := j.req // what was sent, not what would be sent now
	if req == nil {
		return judged{}, errBadResult
	}
	got, err := parseSiteResult(res.Params["result"], req)
	if err != nil {
		return judged{}, err
	}
	controlOK := false
	for _, d := range req.Sites {
		if p, ok := got[d.Id]; d.Control && ok && p.status > 0 {
			controlOK = true
		}
	}
	if !controlOK {
		row, err := s.siteReachErrorRow(j, "control_failed")
		return judged{row: row}, err
	}
	rec := siteRecord{V: 1, ControlOK: true}
	state := "done"
	for _, d := range siteList {
		if d.Control {
			continue
		}
		r := siteRec{ID: d.ID, Group: d.Group, Verdict: verdictUnknown}
		if j.off[d.ID] { // not asked: switched off by the owner, which is no failure and leaves the run done
			r.Verdict = verdictDisabled
			rec.Sites = append(rec.Sites, r)
			continue
		}
		if p, ok := got[d.ID]; ok {
			r.Verdict, r.Layer = siteVerdict(p.layer, p.status, p.marker, p.rule, p.challenge)
			r.HTTP, r.MS = uint32(p.status), uint32(p.ms)
		}
		if r.Verdict == verdictUnknown {
			state = "partial"
		}
		rec.Sites = append(rec.Sites, r)
	}
	return s.newSiteRow(j, state, rec)
}

func (s *Service) newSiteRow(j job, state string, rec siteRecord) (judged, error) {
	b, err := json.Marshal(rec)
	if err != nil {
		return judged{}, err
	}
	return judged{row: store.NodeCheckRow{NodeID: j.node.ID, Kind: kindSiteReach, Family: int64(j.family), AtUnix: s.now().Unix(), StartedUnix: j.started.Unix(),
		Trigger: j.trigger, State: state, AddrTag: addrTag(j.node.Address), ResultJSON: string(b)}}, nil
}

// siteReachErrorRow is the row of a run that failed (the agent said control_failed, no_network or failed): the previous run's data stay,
// with the error word on top, so that a failure does not erase what is known.
func (s *Service) siteReachErrorRow(j job, code string) (store.NodeCheckRow, error) {
	rec := decodeSiteRecord(j.prev)
	rec.V, rec.Error = 1, code
	jd, err := s.newSiteRow(j, "error", rec)
	return jd.row, err
}

// siteReachNoIPv6Row is the row of a v6 run of a node that has no IPv6.
func (s *Service) siteReachNoIPv6Row(j job) (store.NodeCheckRow, error) {
	jd, err := s.newSiteRow(j, "no_ipv6", siteRecord{V: 1})
	return jd.row, err
}

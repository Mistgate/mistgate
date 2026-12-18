//go:build !js

package nodecheck

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/node/nodecheck"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The IP region check (backend-checks-plan PR1): the country the node's address is seen in, by GeoIP databases and by services, the
// regional availability of some of them, and the reputation of the address.
//
// The node's agent asks the "me" endpoints (internal/node/nodecheck) and answers with what each said and the address it goes out from
// (egress). The panel adds the offline votes (IPtoASN, DB-IP Lite) and the lists for that address in memory and drops it: the stored
// record has no address (only addr_tag, the hash of node.address, tells that it changed), and no answer of the panel carries one.

const (
	kindIPRegion = "ip_region"

	ipRegionEvery    = 24 * time.Hour
	ipRegionCooldown = 10 * time.Minute // the button
	ipRegionWait     = 100 * time.Second
	ipRegionStale    = 36 * time.Hour
	maxResultJSON    = 64 << 10
	maxMS            = 120_000

	sourceIPtoASN = "iptoasn"
	sourceDBIP    = "dbip_lite"

	pauseLimited  = 24 * time.Hour // a source that limits this address is not asked for a day
	brokenStreak  = 3              // parser_broken this many runs in a row...
	brokenRetry   = 24 * time.Hour // ...and the source is asked once a day
	alertAfter    = 2              // two bad runs open an alert, two good ones close it
	minAnswers    = 2              // fewer answers of the geo_db group than this is no ground for an alert
	changesWindow = 30 * 24 * time.Hour
)

func init() {
	kinds[kindIPRegion] = &kindSpec{
		cap: agentcap.IPRegion, every: ipRegionEvery, cooldown: ipRegionCooldown, wait: ipRegionWait, stale: ipRegionStale,
		request: (*Service).ipRegionRequest, judge: (*Service).ipRegionJudge,
		failed: (*Service).ipRegionErrorRow, noIPv6: (*Service).ipRegionNoIPv6Row,
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// the stored record

type srcRec struct {
	ID      string `json:"id"`
	Group   string `json:"group"`
	Kind    string `json:"kind"` // online | offline
	Country string `json:"country,omitempty"`
	Reason  string `json:"reason"`
	MS      uint32 `json:"ms,omitempty"`
}

type flagRec struct {
	ID     string `json:"id"`
	Value  string `json:"value,omitempty"`
	Reason string `json:"reason"`
}

// record is the result_json of an ip_region row. It holds no address. The counters live in it so that they outlive a restart.
type record struct {
	V int `json:"v"`
	// silenced is set by overlay (it is never stored): a source that had voted in the run is off now, and its vote is gone from the record.
	// A source that was off when the run was made had no vote to lose.
	silenced   bool
	Error      string `json:"error,omitempty"` // no_network | control_failed | failed: the run failed and the rest is the previous run's
	NodeEgress bool   `json:"node_egress"`     // the node goes out from the address the panel lists for it
	ASN        uint32 `json:"asn,omitempty"`
	Org        string `json:"org,omitempty"`
	IPType     string `json:"ip_type,omitempty"` // hosting | mobile | ""
	Anon       string `json:"anon,omitempty"`    // yes | no | ""
	// AnonFrom and TypeFrom are the sources the two came from, so that a switch can take them back with the source.
	AnonFrom   string    `json:"anon_from,omitempty"`
	TypeFrom   string    `json:"type_from,omitempty"`
	Lists      []string  `json:"lists,omitempty"`
	ListsKnown bool      `json:"lists_known,omitempty"`
	Sources    []srcRec  `json:"sources,omitempty"`
	Flags      []flagRec `json:"flags,omitempty"`
	Consensus  string    `json:"consensus,omitempty"` // the last geo_db consensus that was not a tie

	Pause   map[string]int64 `json:"pause,omitempty"` // source -> not asked before (unix)
	Fail    map[string]int   `json:"fail,omitempty"`  // source -> runs in a row with parser_broken
	Tried   map[string]int64 `json:"tried,omitempty"` // source -> last ask while it is broken (unix)
	Lost    map[string]int   `json:"lost,omitempty"`  // flag -> runs in a row that it was worse than it had been
	WasGood map[string]bool  `json:"was_good,omitempty"`
	// Mismatch, Match and Open are the hysteresis of ip_country_mismatch.
	Mismatch int  `json:"mismatch,omitempty"`
	Match    int  `json:"match,omitempty"`
	Open     bool `json:"open,omitempty"`
}

func decodeRecord(row *store.NodeCheckRow) record {
	var r record
	if row != nil {
		_ = json.Unmarshal([]byte(row.ResultJSON), &r) // a row that cannot be read starts the counters afresh
	}
	return r
}

// goodValue is the value of a flag that is good news (spec 1.2): a captcha in the search is bad, the rest are good when "yes".
var goodValue = map[string]string{"search_captcha": nodecheck.No, "youtube_premium": nodecheck.Yes, "youtube_music": nodecheck.Yes,
	"chatgpt": nodecheck.Yes, "reddit_guest": nodecheck.Yes, "netflix": nodecheck.Yes}

// flagGood says "good", "bad" or "" (no data) for a flag's value.
func flagGood(id, value string) string {
	g, ok := goodValue[id]
	switch {
	case !ok || value == "":
		return ""
	case value == g:
		return "good"
	}
	return "bad"
}

// srcInfo is what the panel knows of an online source: the agent's table, as the panel builds it with.
type srcInfo = nodecheck.Info

func knownSources() map[string]srcInfo {
	m := map[string]srcInfo{}
	for _, in := range nodecheck.Sources() {
		m[in.ID] = in
	}
	return m
}

var countryRE = regexp.MustCompile(`^[A-Z]{2}$`)

// ---------------------------------------------------------------------------------------------------------------------
// the request

func addrTag(address string) string {
	sum := sha256.Sum256([]byte(address))
	return hex.EncodeToString(sum[:8])
}

// ipRegionRequest reads the switches and makes the command (see ipRegionAsk). A switch state that cannot be read asks nothing.
func (s *Service) ipRegionRequest(ctx context.Context, j *job) *agentv1.NodeCheck {
	kv, err := s.switchValues(ctx)
	if err != nil {
		s.warn(ctx, "read the check source switches", "node_check_read_failed", err)
		return nil
	}
	return s.ipRegionAsk(j, kv)
}

// ipRegionAsk names the sources to ask: all that can be asked on this family, without those the owner switched off, those on a pause
// and those that are broken and were tried within the day. nil when the check is off (the canary, or every source, is switched off).
// The list may be empty, and then it is not sent (runFamily).
func (s *Service) ipRegionAsk(j *job, kv map[string]string) *agentv1.NodeCheck {
	j.off = offSet(kindIPRegion, kv)
	if checkOff(kindIPRegion, j.off) {
		return nil
	}
	prev := prevOf(*j)
	now := s.now().Unix()
	j.at = now
	var ids []string
	for _, in := range nodecheck.Sources() {
		if j.off[in.ID] || j.family == 6 && !in.V6 || skipped(prev, in.ID, now) {
			continue
		}
		ids = append(ids, in.ID)
	}
	return &agentv1.NodeCheck{Check: kindIPRegion, Family: uint32(j.family), Sources: ids}
}

// skipUntil is the unix time a source is not asked before: it limited this address (its pause), or it has been broken for runs and was
// tried less than a day ago. A time that is not after now is a source that is asked.
func skipUntil(prev record, id string) int64 {
	until := prev.Pause[id]
	if prev.Fail[id] >= brokenStreak {
		until = max(until, prev.Tried[id]+int64(brokenRetry/time.Second))
	}
	return until
}

// skipped says the source is not asked now.
func skipped(prev record, id string, now int64) bool { return skipUntil(prev, id) > now }

// ---------------------------------------------------------------------------------------------------------------------
// the judgement

// agentResult is the JSON an agent answers with; it is read strictly.
type agentResult struct {
	Egress  string `json:"egress"`
	Sources []struct {
		ID      string `json:"id"`
		Country string `json:"country"`
		Value   string `json:"value"`
		Reason  string `json:"reason"`
		MS      int    `json:"ms"`
		Anon    string `json:"anon"`
		Type    string `json:"type"`
	} `json:"sources"`
}

var reasons = map[string]bool{nodecheck.ReasonOK: true, nodecheck.ReasonNoAnswer: true, nodecheck.ReasonLimited: true,
	nodecheck.ReasonParser: true, nodecheck.ReasonNoFamily: true}

var errBadResult = errors.New("the agent's result is not the result of this check")

// parsed is what an agent's answer holds after the strict reading. The egress is text still: it is used in memory and dropped.
type parsed struct {
	egress       string
	srcs         []srcRec
	flags        []flagRec
	anon, ipType string
	anonFrom     string // the source that gave anon, and the one that gave ipType
	typeFrom     string
}

// parseAgentResult reads the answer: at most 64 KB, ids that were asked and are known, each at most once, a reason from the
// vocabulary, a country of two capital letters, a value of a flag from its list. A source that says "ok" with a value that is not
// one becomes parser_broken. Whatever else the JSON holds is dropped.
func parseAgentResult(raw string, asked []string, known map[string]srcInfo) (parsed, error) {
	var ar agentResult
	if len(raw) > maxResultJSON {
		return parsed{}, errBadResult
	}
	if json.NewDecoder(strings.NewReader(raw)).Decode(&ar) != nil {
		return parsed{}, errBadResult
	}
	p := parsed{egress: ar.Egress}
	seen := map[string]bool{}
	for _, e := range ar.Sources {
		in, ok := known[e.ID]
		if !ok || seen[e.ID] || !slices.Contains(asked, e.ID) || !reasons[e.Reason] {
			continue
		}
		seen[e.ID] = true
		reason := e.Reason
		ms := uint32(max(0, min(e.MS, maxMS)))
		if in.Group == nodecheck.Flags {
			v := e.Value
			if reason == nodecheck.ReasonOK && v != nodecheck.Yes && v != nodecheck.No && v != nodecheck.OriginalsOnly {
				reason, v = nodecheck.ReasonParser, ""
			}
			if reason != nodecheck.ReasonOK {
				v = ""
			}
			p.flags = append(p.flags, flagRec{ID: e.ID, Value: v, Reason: reason})
			continue
		}
		c := e.Country
		if reason == nodecheck.ReasonOK && !countryRE.MatchString(c) {
			reason, c = nodecheck.ReasonParser, ""
		}
		if reason != nodecheck.ReasonOK {
			c = ""
		}
		p.srcs = append(p.srcs, srcRec{ID: e.ID, Group: in.Group, Kind: "online", Country: c, Reason: reason, MS: ms})
		if reason == nodecheck.ReasonOK && in.Group == nodecheck.GeoDB {
			if p.anon == "" && (e.Anon == nodecheck.Yes || e.Anon == nodecheck.No) {
				p.anon, p.anonFrom = e.Anon, e.ID
			}
			if p.ipType == "" && (e.Type == "hosting" || e.Type == "mobile") {
				p.ipType, p.typeFrom = e.Type, e.ID
			}
		}
	}
	return p, nil
}

// ipRegionJudge turns an agent's answer into the row to store, with the changes of consensus to record. The egress address is used
// here, in memory, for the offline votes and the comparison with the node's address, and is not kept.
func (s *Service) ipRegionJudge(j job, res *agentv1.CommandResult) (judged, error) {
	known := knownSources()
	req := j.req // what was sent, not what would be sent now
	if req == nil {
		return judged{}, errBadResult
	}
	pr, err := parseAgentResult(res.Params["result"], req.Sources, known)
	if err != nil {
		return judged{}, err
	}
	srcs, flags, anon, ipType := pr.srcs, pr.flags, pr.anon, pr.ipType
	prev := prevOf(j)
	if prev.Open && switchesCloseMismatch(prev.overlay(j.off), strings.ToUpper(j.node.CountryCode)) {
		// the owner's switches closed the alert (Conditions and the view have said so since): it stays closed, and the hysteresis starts
		// again from this run; the sources that were switched off are "disabled" in this record and could not close it a second time
		prev.Open, prev.Mismatch, prev.Match = false, 0, 0
	}
	now := s.now()
	rec := record{V: 1, Pause: map[string]int64{}, Fail: map[string]int{}, Tried: map[string]int64{}, Lost: map[string]int{}, WasGood: map[string]bool{},
		Consensus: prev.Consensus, Mismatch: prev.Mismatch, Match: prev.Match, Open: prev.Open}
	for k, v := range prev.Pause {
		if v > now.Unix() {
			rec.Pause[k] = v
		}
	}
	for k, v := range prev.Fail {
		rec.Fail[k] = v
	}
	for k, v := range prev.Tried {
		rec.Tried[k] = v
	}
	for k, v := range prev.Lost {
		rec.Lost[k] = v
	}
	for k, v := range prev.WasGood {
		rec.WasGood[k] = v
	}

	// a source that was asked and is missing from the answer did not answer
	asked := map[string]bool{}
	for _, id := range req.Sources {
		asked[id] = true
	}
	got := map[string]bool{}
	for _, e := range srcs {
		got[e.ID] = true
	}
	for _, f := range flags {
		got[f.ID] = true
	}
	for _, id := range req.Sources {
		if got[id] {
			continue
		}
		if in := known[id]; in.Group == nodecheck.Flags {
			flags = append(flags, flagRec{ID: id, Reason: nodecheck.ReasonNoAnswer})
		} else {
			srcs = append(srcs, srcRec{ID: id, Group: in.Group, Kind: "online", Reason: nodecheck.ReasonNoAnswer})
		}
	}
	// the sources that were not asked are shown as why they were not
	for _, in := range nodecheck.Sources() {
		if asked[in.ID] {
			continue
		}
		reason := nodecheck.ReasonNoFamily
		switch {
		case j.off[in.ID]: // the owner's word comes first: a source that is off is not "limited" or "broken" whatever its counters say
			reason = reasonDisabled
		case prev.Pause[in.ID] > now.Unix():
			reason = nodecheck.ReasonLimited
		case skipped(prev, in.ID, now.Unix()):
			reason = nodecheck.ReasonParser
		}
		if in.Group == nodecheck.Flags {
			flags = append(flags, flagRec{ID: in.ID, Reason: reason})
		} else {
			srcs = append(srcs, srcRec{ID: in.ID, Group: in.Group, Kind: "online", Reason: reason})
		}
	}

	// the counters of the sources that were asked
	count := func(id, reason string) {
		switch reason {
		case nodecheck.ReasonOK:
			delete(rec.Fail, id)
			delete(rec.Pause, id)
			delete(rec.Tried, id)
		case nodecheck.ReasonLimited:
			rec.Pause[id] = now.Add(pauseLimited).Unix()
		case nodecheck.ReasonParser:
			rec.Fail[id]++
			if rec.Fail[id] >= brokenStreak {
				rec.Tried[id] = now.Unix()
			}
		}
	}
	for _, e := range srcs {
		if asked[e.ID] {
			count(e.ID, e.Reason)
		}
	}
	for _, f := range flags {
		if asked[f.ID] {
			count(f.ID, f.Reason)
		}
		if f.Reason == reasonDisabled {
			// a flag that is off is not "worse than it had been": forget its history, or ip_service_flag_lost would stay open for a
			// service nobody asks any more
			delete(rec.Lost, f.ID)
			delete(rec.WasGood, f.ID)
			continue
		}
		if f.Reason != nodecheck.ReasonOK {
			continue
		}
		if flagGood(f.ID, f.Value) == "good" {
			rec.WasGood[f.ID] = true
			delete(rec.Lost, f.ID)
		} else if rec.WasGood[f.ID] {
			rec.Lost[f.ID]++
		}
	}

	// the address: in memory only
	egress, _ := netip.ParseAddr(pr.egress)
	egress = egress.Unmap()
	if egress.IsValid() && egress.Is4() != (j.family == 4) {
		egress = netip.Addr{}
	}
	rec.NodeEgress = s.egressIsNodeAddress(j.node.Address, egress)
	offline, org, asn := s.offlineVotes(egress)
	srcs = append(srcs, offline...)
	rec.ASN, rec.Org = asn, org
	rec.Anon, rec.IPType, rec.AnonFrom, rec.TypeFrom = anon, ipType, pr.anonFrom, pr.typeFrom
	if egress.IsValid() {
		lists, ok := s.geo.lists(egress)
		rec.Lists, rec.ListsKnown = lists, ok
		if slices.Contains(lists, listTor) {
			rec.Anon, rec.AnonFrom = nodecheck.Yes, "" // the panel's own list says it, whatever the sources
		}
	}
	order := map[string]int{}
	for i, in := range nodecheck.Sources() {
		order[in.ID] = i + 1
	}
	pos := func(id string) int { // the offline votes have no place in the table: they go last
		if i := order[id]; i != 0 {
			return i
		}
		return 1 << 20
	}
	slices.SortStableFunc(srcs, func(a, b srcRec) int { return pos(a.ID) - pos(b.ID) })
	slices.SortStableFunc(flags, func(a, b flagRec) int { return pos(a.ID) - pos(b.ID) })
	rec.Sources, rec.Flags = srcs, flags

	// the consensus and the hysteresis of the alert
	geo := tally(srcs, nodecheck.GeoDB)
	var changes []store.NodeCheckChange
	if geo.consensus != "" {
		if prev.Consensus != "" && prev.Consensus != geo.consensus {
			changes = append(changes, store.NodeCheckChange{NodeID: j.node.ID, Kind: kindIPRegion, Family: int64(j.family), AtUnix: now.Unix(),
				OldValue: prev.Consensus, NewValue: geo.consensus})
		}
		rec.Consensus = geo.consensus
	}
	switch declared := strings.ToUpper(j.node.CountryCode); {
	case geo.consensus == "" || declared == "" || geo.answered < minAnswers: // one answer is not a consensus
	case geo.consensus != declared:
		rec.Mismatch, rec.Match = rec.Mismatch+1, 0
	default:
		rec.Match, rec.Mismatch = rec.Match+1, 0
	}
	if rec.Mismatch >= alertAfter {
		rec.Open = true
	}
	if rec.Match >= alertAfter {
		rec.Open = false
	}

	state := "done"
	for _, e := range srcs {
		if e.Reason == nodecheck.ReasonNoAnswer || e.Reason == nodecheck.ReasonLimited || e.Reason == nodecheck.ReasonParser {
			state = "partial"
		}
	}
	for _, f := range flags {
		if f.Reason == nodecheck.ReasonNoAnswer || f.Reason == nodecheck.ReasonLimited || f.Reason == nodecheck.ReasonParser {
			state = "partial"
		}
	}
	return s.newRow(j, state, rec, changes)
}

// newRow is the row of a finished run.
func (s *Service) newRow(j job, state string, rec record, changes []store.NodeCheckChange) (judged, error) {
	b, err := json.Marshal(rec)
	if err != nil {
		return judged{}, err
	}
	return judged{row: store.NodeCheckRow{NodeID: j.node.ID, Kind: kindIPRegion, Family: int64(j.family), AtUnix: s.now().Unix(), StartedUnix: j.started.Unix(),
		Trigger: j.trigger, State: state, AddrTag: addrTag(j.node.Address), ResultJSON: string(b)}, changes: changes}, nil
}

// errorRow is the row of a run that failed (the agent said no_network, control_failed or failed): the previous run's data stay, with
// the error word on top, so that a failure does not erase what is known.
func (s *Service) ipRegionErrorRow(j job, code string) (store.NodeCheckRow, error) {
	rec := prevOf(j)
	rec.V, rec.Error = 1, code
	jd, err := s.newRow(j, "error", rec, nil)
	return jd.row, err
}

// noIPv6Row is the row of a v6 run of a node that has no IPv6.
func (s *Service) ipRegionNoIPv6Row(j job) (store.NodeCheckRow, error) {
	jd, err := s.newRow(j, "no_ipv6", record{V: 1}, nil)
	return jd.row, err
}

// egressIsNodeAddress says whether the address the node goes out from is one the panel lists for it. A node listed by name is
// resolved with the system's resolver; when that fails the answer is "yes" (nothing says otherwise).
func (s *Service) egressIsNodeAddress(address string, egress netip.Addr) bool {
	if !egress.IsValid() {
		return true
	}
	address = strings.Trim(address, "[]")
	if a, err := netip.ParseAddr(address); err == nil {
		return a.Unmap() == egress
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	addrs, err := s.resolve(ctx, address)
	if err != nil || len(addrs) == 0 {
		return true
	}
	for _, a := range addrs {
		if a.Unmap() == egress {
			return true
		}
	}
	return false
}

// offlineVotes are the votes of the panel's own data for an address: IPtoASN (the country of the AS's registration) and DB-IP
// Lite. A source with no data for the address is no_answer and counts as not answered.
func (s *Service) offlineVotes(egress netip.Addr) (votes []srcRec, org string, asn uint32) {
	asnVote := srcRec{ID: sourceIPtoASN, Group: nodecheck.GeoDB, Kind: "offline", Reason: nodecheck.ReasonNoAnswer}
	dbipVote := srcRec{ID: sourceDBIP, Group: nodecheck.GeoDB, Kind: "offline", Reason: nodecheck.ReasonNoAnswer}
	if egress.IsValid() {
		if s.ip.ASN != nil {
			if n, country, name := s.ip.ASN(egress); n != 0 {
				asn, org = n, cleanText(name, 64)
				if countryRE.MatchString(country) {
					asnVote.Country, asnVote.Reason = country, nodecheck.ReasonOK
				}
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if got, ok := s.geo.countries(ctx, egress); ok {
			if c := got[egress]; countryRE.MatchString(c) {
				dbipVote.Country, dbipVote.Reason = c, nodecheck.ReasonOK
			}
		}
	}
	return []srcRec{asnVote, dbipVote}, org, asn
}

func cleanText(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if len(s) > max {
		s = strings.ToValidUTF8(s[:max], "")
	}
	return s
}

// ---------------------------------------------------------------------------------------------------------------------
// the votes of a group

type tallied struct {
	consensus       string
	votes, answered uint32
	total           uint32
	dissent         map[string]uint32
}

// tally counts the answers of a group: the consensus is the country with the most votes, a tie is no consensus. answered is the
// sources that said ok, total those that could be asked (a source without IPv6 on a v6 run is not one of them, and neither is one the
// owner switched off).
func tally(srcs []srcRec, group string) tallied {
	t := tallied{dissent: map[string]uint32{}}
	votes := map[string]uint32{}
	for _, e := range srcs {
		if e.Group != group || e.Reason == nodecheck.ReasonNoFamily || e.Reason == reasonDisabled {
			continue
		}
		t.total++
		if e.Reason == nodecheck.ReasonOK && e.Country != "" {
			t.answered++
			votes[e.Country]++
		}
	}
	var top uint32
	var winners []string
	for c, n := range votes {
		switch {
		case n > top:
			top, winners = n, []string{c}
		case n == top:
			winners = append(winners, c)
		}
	}
	t.votes = top
	if len(winners) == 1 {
		t.consensus = winners[0]
		for c, n := range votes {
			if c != t.consensus {
				t.dissent[c] = n
			}
		}
	} else {
		for c, n := range votes {
			t.dissent[c] = n
		}
	}
	return t
}

// isStaleUnix says a row is older than the kind's age.
func isStale(at int64, now time.Time, age time.Duration) bool {
	return now.Sub(time.Unix(at, 0)) > age
}

// prevOf is the record of the run before this one. Its pauses are counted for the address it was made at: when the address of the node
// has changed since, they are dropped (the limit was the old address's). The window of a broken source stays: a source that is broken
// is broken whatever the address.
func prevOf(j job) record {
	prev := decodeRecord(j.prev)
	if j.prev != nil && j.prev.AddrTag != addrTag(j.node.Address) {
		prev.Pause = nil
	}
	return prev
}

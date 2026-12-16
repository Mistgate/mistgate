//go:build !js

package nodecheck

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"connectrpc.com/connect"

	"github.com/mistgate/mistgate/internal/logscrub"
	"github.com/mistgate/mistgate/internal/panel/countryreach"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// What the TSPU matrix, the latency map and the fleet summary share: the settings of the sources of the country check, the node a
// request names, and the text that came from a source. These checks start nothing: they read what Globalping, the TSPU probe, the
// own probes, cheburcheck, the path probes and the path-loss check already stored. A source's JSON holds addresses of targets, so
// every field is copied by name (a struct per shape), never the whole document, and every free text goes through reachText.

// The ids of the sources as the matrix names them (SourceInfo.id, Vantage.source).
const (
	srcGlobalping = "globalping"
	srcTSPU       = "tspuprobe"
	srcOwnProbe   = "ownprobe"
	srcCheburchk  = "cheburcheck"
	srcBsbord     = "bsbord"
)

// reachSource is one source of the country check: the settings that say whether it is on and how often it runs (a result is stale
// after three intervals), and whether it is given the node's address (the owner agreed to it per source; the matrix only shows it).
type reachSource struct {
	id                      string
	enabledKey, intervalKey string
	// def, lo, hi are the default and the allowed range of the interval in minutes: what the source's own settings accept
	// (globalping.minInterval.., countryprobe.MinIntervalMin.., ownprobe, cheburcheck, bsbord). Anything else reads as the default.
	def, lo, hi   int
	addressShared bool
	// ext lists the country_ext_check sources that belong to it.
	ext []string
}

var reachSources = []reachSource{
	{id: srcGlobalping, enabledKey: "globalping.enabled", intervalKey: "globalping.interval_min", def: 15, lo: 10, hi: 1440, addressShared: true},
	{id: srcTSPU, enabledKey: "tspu.enabled", intervalKey: "tspu.interval_min", def: 120, lo: 30, hi: 1440},
	{id: srcOwnProbe, enabledKey: "probes.enabled", intervalKey: "probes.interval_min", def: 60, lo: 30, hi: 240, ext: []string{countryreach.SourceProbes}},
	{id: srcCheburchk, enabledKey: "cheburcheck.enabled", intervalKey: "cheburcheck.interval_min", def: 180, lo: 180, hi: 10080, addressShared: true,
		ext: []string{countryreach.SourceCheburcheck, countryreach.SourceCheburcheckOwn}},
	{id: srcBsbord, enabledKey: "bsbord.enabled", intervalKey: "bsbord.interval_min", def: 1440, lo: 60, hi: 10080,
		ext: []string{countryreach.SourceBsbord, countryreach.SourceBsbordTunnel, countryreach.SourceBsbordGeo}},
}

// reachConfig is the stored state of the sources at one moment.
type reachConfig struct {
	country  string
	enabled  map[string]bool
	interval map[string]time.Duration // a result older than three of these is stale
}

func (c reachConfig) staleAfter(id string) time.Duration { return 3 * c.interval[id] }

func (s *Service) reachConfig(ctx context.Context) (reachConfig, error) {
	keys := []string{countryreach.CountrySetting}
	for _, src := range reachSources {
		keys = append(keys, src.enabledKey, src.intervalKey)
	}
	kv, err := s.st.SettingValues(ctx, keys)
	if err != nil {
		return reachConfig{}, err
	}
	c := reachConfig{country: countryreach.ParseCountry(kv[countryreach.CountrySetting]), enabled: map[string]bool{}, interval: map[string]time.Duration{}}
	for _, src := range reachSources {
		v := kv[src.enabledKey]
		c.enabled[src.id] = v == "1" || strings.EqualFold(v, "true")
		minutes := src.def
		if n, err := strconv.Atoi(kv[src.intervalKey]); err == nil && n >= src.lo && n <= src.hi {
			minutes = n
		}
		c.interval[src.id] = time.Duration(minutes) * time.Minute
	}
	return c, nil
}

// reachNode reads the node a request names: a missing, retired or unnamed one is not found, without saying which.
func (s *Service) reachNode(ctx context.Context, id string) (store.NodeRow, error) {
	if id == "" || len(id) > 80 {
		return store.NodeRow{}, connect.NewError(connect.CodeInvalidArgument, errors.New("node_id is required"))
	}
	n, err := s.st.Node(ctx, id)
	if errors.Is(err, store.ErrNotFound) || err == nil && n.State == "retired" {
		return store.NodeRow{}, connect.NewError(connect.CodeNotFound, errors.New("node not found"))
	}
	if err != nil {
		return store.NodeRow{}, s.readFailed(ctx, "read node", err)
	}
	return n, nil
}

// readFailed logs a store failure (its text may name a path or a value) and answers with the plain word; a cancelled request keeps
// its own code.
func (s *Service) readFailed(ctx context.Context, what string, err error) error {
	if ctx.Err() != nil {
		return connect.NewError(connect.CodeCanceled, errors.New("canceled"))
	}
	s.log.Error("nodecheck: "+what, "code", "nodecheck_read_failed", "err", err)
	return connect.NewError(connect.CodeInternal, errors.New("internal error"))
}

// reachOnline says whether the panel holds the node's agent connection right now.
func (s *Service) reachOnline(ctx context.Context, nodeID string) (bool, error) {
	rows, err := s.st.NodeLive(ctx, s.now(), nodeID, false)
	if err != nil {
		return false, err
	}
	return len(rows) > 0 && rows[0].Connected, nil
}

// reachFamily reads the family of a request: 0 and 4 are IPv4.
func reachFamily(f uint32) (int, error) {
	switch f {
	case 0, 4:
		return 4, nil
	case 6:
		return 6, nil
	}
	return 0, connect.NewError(connect.CodeInvalidArgument, errors.New("family must be 4 or 6"))
}

// reachText is a text from a source or an owner's label, safe to show: no address in it, no control characters, at most max runes.
func reachText(s string, max int) string {
	s = logscrub.Addrs(s)
	var b strings.Builder
	n := 0
	space := true
	for _, r := range s {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		if unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Co, r) {
			continue
		}
		if n == max {
			return strings.TrimRight(b.String(), " ") + "…"
		}
		space = false
		b.WriteRune(r)
		n++
	}
	return strings.TrimRight(b.String(), " ")
}

func asnNumber(s string) uint32 {
	n, err := strconv.ParseUint(strings.TrimPrefix(strings.ToUpper(s), "AS"), 10, 32)
	if err != nil {
		return 0
	}
	return uint32(n)
}

// The groups of the latency map and the countries of each. The owner decides the lists (PR description): the neighbours are the
// countries around Russia and the CIS, Europe is the European states outside them, the world is every other country. A node
// or a point with no country belongs to no group.
const (
	groupRU        = "ru"
	groupNeighbors = "neighbors"
	groupEurope    = "europe"
	groupWorld     = "world"
)

var latencyGroups = []string{groupRU, groupNeighbors, groupEurope, groupWorld}

var (
	neighborCountries = strings.Fields("BY UA MD KZ KG TJ TM UZ AM AZ GE TR MN")
	europeCountries   = strings.Fields("AD AL AT BA BE BG CH CY CZ DE DK EE ES FI FR GB GR HR HU IE IS IT LI LT LU LV MC ME MK MT NL NO PL PT RO RS SE SI SK SM VA XK")
)

// countryGroup is the group of a country code (any case); "" when there is no code.
func countryGroup(code string) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	switch {
	case len(code) != 2:
		return ""
	case code == "RU":
		return groupRU
	case slices.Contains(neighborCountries, code):
		return groupNeighbors
	case slices.Contains(europeCountries, code):
		return groupEurope
	}
	return groupWorld
}

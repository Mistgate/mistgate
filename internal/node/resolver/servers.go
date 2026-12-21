package resolver

import (
	"crypto/rand"
	"encoding/binary"
	"net/netip"
	"sort"
	"sync"
	"time"
)

// Tunables. They are variables so tests can shorten them.
var (
	caseMemory = time.Hour // how long a server that rewrites the question case is left alone
	exploreOne = 13        // out of 256: about 1 in 20 queries asks the second-best server
)

const (
	stateMax    = 4096 // per-server state is bounded: 4096 servers
	maxNewRTT   = 50   // a server never seen before starts at a random 0..50 ms
	srttDivisor = 8    // srtt = 7/8 old + 1/8 new
)

// expiryMap is a bounded map of keys to expiry times. When it is full the entry
// that expires first is dropped.
type expiryMap struct {
	mu  sync.Mutex
	m   map[string]time.Time
	max int
}

func newExpiryMap(max int) *expiryMap {
	return &expiryMap{m: make(map[string]time.Time), max: max}
}

// live reports whether key has an entry that has not expired yet.
func (e *expiryMap) live(key string, now time.Time) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, ok := e.m[key]
	return ok && now.Before(t)
}

func (e *expiryMap) set(key string, until time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.m[key]; !ok && len(e.m) >= e.max {
		e.prune(time.Now())
	}
	e.m[key] = until
}

// prune drops expired entries and, when nothing was expired, the entry that
// expires first. The caller holds the lock.
func (e *expiryMap) prune(now time.Time) {
	oldest := ""
	var oldestAt time.Time
	for k, t := range e.m {
		if !now.Before(t) {
			delete(e.m, k)
			continue
		}
		if oldest == "" || t.Before(oldestAt) {
			oldest, oldestAt = k, t
		}
	}
	if len(e.m) >= e.max && oldest != "" {
		delete(e.m, oldest)
	}
}

// rttState is the smoothed round-trip time of one server.
type rttState struct {
	srtt time.Duration
	at   time.Time
}

// rttTable is a bounded map of server address to smoothed RTT.
type rttTable struct {
	mu  sync.Mutex
	m   map[string]*rttState
	max int
}

func newRTTTable(max int) *rttTable {
	return &rttTable{m: make(map[string]*rttState), max: max}
}

// srtt returns the smoothed RTT of a server. A server never seen before gets a
// small random value, so a new server is tried instead of being pushed last.
func (t *rttTable) srtt(key string, now time.Time) time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	if s := t.m[key]; s != nil {
		return s.srtt
	}
	if len(t.m) >= t.max {
		t.prune(now)
	}
	s := &rttState{srtt: randomMillis(maxNewRTT), at: now}
	t.m[key] = s
	return s.srtt
}

// observe folds one measurement into the smoothed RTT: 7/8 old + 1/8 new.
func (t *rttTable) observe(key string, d time.Duration, now time.Time) {
	if d < 0 {
		d = 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.m[key]
	if s == nil {
		if len(t.m) >= t.max {
			t.prune(now)
		}
		s = &rttState{srtt: randomMillis(maxNewRTT)}
		t.m[key] = s
	}
	s.srtt = (srttDivisor-1)*s.srtt/srttDivisor + d/srttDivisor
	s.at = now
}

// prune drops the entries that have not been measured for longest. The caller
// holds the lock.
func (t *rttTable) prune(now time.Time) {
	oldest := ""
	var oldestAt time.Time
	for k, s := range t.m {
		if oldest == "" || s.at.Before(oldestAt) {
			oldest, oldestAt = k, s.at
		}
	}
	if oldest != "" {
		delete(t.m, oldest)
	}
}

// order returns the servers sorted by smoothed RTT. About one query in twenty
// asks the second-best server instead of the best, so a server that has become
// slow is noticed.
func (rc *recursor) order(servers []netip.AddrPort) []netip.AddrPort {
	if len(servers) < 2 {
		return servers
	}
	now := time.Now()
	type measured struct {
		addr netip.AddrPort
		rtt  time.Duration
	}
	ms := make([]measured, len(servers))
	for i, s := range servers {
		ms[i] = measured{addr: s, rtt: rc.rtt.srtt(s.String(), now)}
	}
	sort.SliceStable(ms, func(i, j int) bool { return ms[i].rtt < ms[j].rtt })
	if explore() {
		ms[0], ms[1] = ms[1], ms[0]
	}
	out := make([]netip.AddrPort, len(ms))
	for i := range ms {
		out[i] = ms[i].addr
	}
	return out
}

// observe records how long a server took. A timeout is charged as twice the
// current timeout, so a silent server sinks without being called dead forever.
func (rc *recursor) observe(server netip.AddrPort, d time.Duration) {
	rc.rtt.observe(server.String(), d, time.Now())
}

// caseOK reports whether the server may be asked with a randomised question
// case (0x20). A server that did not echo the case is left alone for an hour.
func (rc *recursor) caseOK(ip netip.Addr) bool {
	return !rc.noCase.live(ip.String(), time.Now())
}

func (rc *recursor) noCaseFor(ip netip.Addr) {
	rc.noCase.set(ip.String(), time.Now().Add(caseMemory))
}

func explore() bool {
	var b [1]byte
	if _, err := rand.Read(b[:]); err != nil {
		return false
	}
	return int(b[0]) < exploreOne
}

func randomMillis(max int) time.Duration {
	var b [2]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0
	}
	return time.Duration(binary.BigEndian.Uint16(b[:])%uint16(max)) * time.Millisecond
}

// randomCase returns name with the case of every ASCII letter chosen at
// random: the 0x20 encoding. Servers that echo the question are checked for it,
// which makes off-path answer spoofing harder.
func randomCase(name string) string {
	b := []byte(name)
	var r [8]byte
	left := 0
	for i, c := range b {
		if !isASCIILetter(c) {
			continue
		}
		if left == 0 {
			if _, err := rand.Read(r[:]); err != nil {
				return name
			}
			left = len(r)
		}
		left--
		if r[left]&1 == 0 {
			if c >= 'a' {
				b[i] = c - 'a' + 'A'
			} else {
				b[i] = c - 'A' + 'a'
			}
		}
	}
	return string(b)
}

func isASCIILetter(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

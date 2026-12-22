package egress

import (
	"sync"
	"sync/atomic"

	"github.com/mistgate/mistgate/internal/node/engine"
)

// UDPPerPerson is how many UDP sessions one person keeps open on the node, over all engines and exits. Each is a socket,
// so a local port out of the node's 28 thousand, and in VLESS a 64 KiB buffer. One program's UDP (a torrent client, a
// game, a call) is usually one session; a browser's QUIC connections and DNS lookups are hundreds at the very worst. The
// figure is of the order of what a carrier NAT gives a whole subscriber.
const UDPPerPerson = 1024

// UDPLimit counts the UDP sessions of each person. At the limit a new session closes the one that has been quiet the
// longest, as a NAT table does: refusing instead would stop new lookups while finished ones wait for their idle timeout.
type UDPLimit struct {
	max  int
	tick atomic.Uint64 // orders the sessions by their last datagram
	mu   sync.Mutex
	open map[string]map[*limitedUDP]struct{}
}

func NewUDPLimit(max int) *UDPLimit {
	return &UDPLimit{max: max, open: map[string]map[*limitedUDP]struct{}{}}
}

// Wrap counts the UDP sessions that engine.ForUser(e, id) opens; a dial for no one in particular passes as it is. One
// UDPLimit may wrap several egresses, which then share the count.
func (l *UDPLimit) Wrap(e engine.Egress) engine.Egress { return &limitedEgress{Egress: e, l: l} }

type limitedEgress struct {
	engine.Egress
	l    *UDPLimit
	user string
}

func (w *limitedEgress) ForUser(id string) engine.Egress {
	return &limitedEgress{Egress: engine.ForUser(w.Egress, id), l: w.l, user: id}
}

func (w *limitedEgress) UDP(addr string) (engine.EgressUDP, error) {
	c, err := w.Egress.UDP(addr)
	if err != nil || w.user == "" {
		return c, err
	}
	return w.l.add(w.user, c), nil
}

func (l *UDPLimit) add(user string, c engine.EgressUDP) *limitedUDP {
	u := &limitedUDP{EgressUDP: c, l: l, user: user}
	u.touch()
	var oldest *limitedUDP
	l.mu.Lock()
	set := l.open[user]
	if set == nil {
		set = map[*limitedUDP]struct{}{}
		l.open[user] = set
	}
	if len(set) >= l.max {
		// ponytail: a scan of the person's sessions for each one opened over the limit; a list kept in order of use would
		// cost a lock per datagram.
		for o := range set {
			if oldest == nil || o.last.Load() < oldest.last.Load() {
				oldest = o
			}
		}
		delete(set, oldest)
	}
	set[u] = struct{}{}
	l.mu.Unlock()
	if oldest != nil {
		_ = oldest.EgressUDP.Close() // its reader fails and the engine ends the session
	}
	return u
}

type limitedUDP struct {
	engine.EgressUDP
	l    *UDPLimit
	user string
	last atomic.Uint64
}

func (u *limitedUDP) touch() { u.last.Store(u.l.tick.Add(1)) }

func (u *limitedUDP) ReadFrom(b []byte) (int, string, error) {
	n, from, err := u.EgressUDP.ReadFrom(b)
	if err == nil {
		u.touch()
	}
	return n, from, err
}

func (u *limitedUDP) WriteTo(b []byte, addr string) (int, error) {
	u.touch()
	return u.EgressUDP.WriteTo(b, addr)
}

func (u *limitedUDP) Close() error {
	u.l.mu.Lock()
	if set := u.l.open[u.user]; set != nil {
		delete(set, u)
		if len(set) == 0 {
			delete(u.l.open, u.user)
		}
	}
	u.l.mu.Unlock()
	return u.EgressUDP.Close()
}

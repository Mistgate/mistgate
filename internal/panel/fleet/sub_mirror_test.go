package fleet

import (
	"bytes"
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/store"
)

func mirrorHello(caps ...string) *agentv1.ConnectRequest {
	m := hello("instance-mirror", 0, "")
	m.GetHello().Capabilities = caps
	return m
}

func mirrorSync(have uint64) *agentv1.ConnectRequest {
	return &agentv1.ConnectRequest{Message: &agentv1.ConnectRequest_SubMirrorSync{SubMirrorSync: &agentv1.SubMirrorSync{HaveSeq: have}}}
}

func (e *env) mirrorRecord(seq int, record string) {
	id := make([]byte, 32)
	id[0] = byte(seq)
	e.exec(`INSERT INTO sub_mirror_record (mirror_id, device, format, seq, issued_at, expires_at,
		user_id, token_hash, hwid_hash, content_hash, record) VALUES (?, zeroblob(16), 1, ?, 1, 2, 'u', x'01', NULL, x'01', ?)`,
		id, seq, []byte(record))
}

// Only a mirror node with the capability is told the key and gets records, at most once a second (Fleet.Link, the edge).
func TestSubMirrorOverLink(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	for name, c := range map[string]struct {
		mirror bool
		caps   []string
		want   bool
	}{
		"mirror":     {true, []string{agentcap.SubMirror}, true},
		"not chosen": {false, []string{agentcap.SubMirror}, false},
		"old agent":  {true, nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := newLinkRig(t, "alice-mirror")
			r.e.f.cfg.SubMirrorKey = key
			if c.mirror {
				r.e.exec(`INSERT INTO sub_mirror (node_id, created_at) VALUES (?, 1)`, r.nodeID)
			}
			r.e.mirrorRecord(5, "five")
			r.open(1)
			frames := linkFrames(t, r.frame(mirrorHello(c.caps...)))
			told := frames[0].GetHelloAck().GetSettings().GetSubMirrorKey()
			if c.want != bytes.Equal(told, key) || !c.want && len(told) != 0 {
				t.Fatalf("HelloAck key = %x, want it: %v", told, c.want)
			}
			got := linkFrames(t, r.frame(mirrorSync(0)))
			if !c.want {
				if len(got) != 0 {
					t.Fatalf("sync answered: %v", got)
				}
				return
			}
			if len(got) != 1 || got[0].GetSubMirrorRecords() == nil {
				t.Fatalf("sync = %v", got)
			}
			rec := got[0].GetSubMirrorRecords()
			if rec.AfterSeq != 0 || rec.LastSeq != 5 || rec.More || rec.Reset_ || len(rec.Records) != 1 || string(rec.Records[0]) != "five" {
				t.Fatalf("records = %v", rec)
			}
			r.e.mirrorRecord(6, "six")
			if early := r.frame(mirrorSync(5)); len(early.Frames) != 0 || early.Close != nil {
				t.Fatalf("an early sync was answered: %+v", early)
			}
			r.now = r.now.Add(time.Second)
			if next := linkFrames(t, r.frame(mirrorSync(5))); len(next) != 1 || next[0].GetSubMirrorRecords().LastSeq != 6 {
				t.Fatalf("a second later = %v", next)
			}
			r.now = r.now.Add(time.Second)
			if none := r.frame(mirrorSync(6)); len(none.Frames) != 0 {
				t.Fatalf("nothing new was answered: %v", linkFrames(t, none))
			}
			r.now = r.now.Add(time.Second)
			if ahead := linkFrames(t, r.frame(mirrorSync(9))); len(ahead) != 1 || !ahead[0].GetSubMirrorRecords().Reset_ {
				t.Fatalf("a node ahead = %v", ahead)
			}
		})
	}
}

// The same over a stream of the VPS, and the settings of a node that is no mirror keep their signature.
func TestSubMirrorOverStream(t *testing.T) {
	e := newEnv(t)
	e.f.cfg.SubMirrorKey = bytes.Repeat([]byte{7}, 32)
	a := e.enroll("alice-mirror")
	e.exec(`INSERT INTO sub_mirror (node_id, created_at) VALUES (?, 1)`, a.nodeID)
	e.mirrorRecord(5, "five")
	c := a.open()
	c.send(0, mirrorHello(agentcap.SubMirror))
	c.send(0, mirrorSync(0))
	got := c.wait(func(m *agentv1.ConnectResponse) bool { return m.GetSubMirrorRecords() != nil }).GetSubMirrorRecords()
	if got.LastSeq != 5 || len(got.Records) != 1 {
		t.Fatalf("records = %v", got)
	}

	plain := &agentv1.NodeSettings{}
	if settingsSig(plain) == settingsSig(&agentv1.NodeSettings{SubMirrorKey: e.f.cfg.SubMirrorKey}) {
		t.Fatal("the key is not in the settings signature")
	}
	if settingsSig(plain) != settingsSig(&agentv1.NodeSettings{SubMirrorKey: []byte{}}) {
		t.Fatal("no key changed the signature")
	}
}

// A named mirror gets its role when its agent can serve one. A role that cannot be read ends the session: settings without it
// would switch the mirror off.
func TestSubMirrorRole(t *testing.T) {
	serve := []string{agentcap.SubMirror, agentcap.SubMirrorServe}
	for name, c := range map[string]struct {
		row  string
		caps []string
		err  error
		want bool
	}{
		"a mirror":        {"m1.example.com", serve, nil, true},
		"no name":         {"", serve, nil, false},
		"only keeps":      {"m1.example.com", serve[:1], nil, false},
		"only serves":     {"m1.example.com", serve[1:], nil, false},
		"cannot be read":  {"m1.example.com", serve, errors.New("database"), false},
		"not a mirror":    {"-", serve, nil, false},
		"not read for it": {"-", serve, errors.New("database"), false},
	} {
		t.Run(name, func(t *testing.T) {
			r := newLinkRig(t, "alice-mirror")
			r.e.f.cfg.SubMirrorKey = bytes.Repeat([]byte{7}, 32)
			r.e.f.cfg.SubMirrorRole = func(_ context.Context, n store.NodeRow) (*agentv1.SubMirrorRole, error) {
				return &agentv1.SubMirrorRole{Name: n.SubMirrorName, PassSecret: "secret-pass"}, c.err
			}
			if c.row != "-" {
				r.e.exec(`INSERT INTO sub_mirror (node_id, name, created_at) VALUES (?, ?, 1)`, r.nodeID, c.row)
			}
			r.open(1)
			out := r.frame(mirrorHello(c.caps...))
			if fails := c.err != nil && c.row != "-"; fails != (out.Close != nil) {
				t.Fatalf("close = %v, want one: %v", out.Close, fails)
			} else if fails {
				return
			}
			role := linkFrames(t, out)[0].GetHelloAck().GetSettings().GetSubMirror()
			if (role != nil) != c.want || c.want && role.Name != c.row {
				t.Fatalf("role = %v, want one: %v", role, c.want)
			}
			if strings.Contains(r.state, "secret-pass") {
				t.Fatal("the pass is in the session's state")
			}
		})
	}
	role := &agentv1.SubMirrorRole{Name: "m1.example.com"}
	plain, with := settingsSig(&agentv1.NodeSettings{}), settingsSig(&agentv1.NodeSettings{SubMirror: role})
	if plain == with || with == settingsSig(&agentv1.NodeSettings{SubMirror: &agentv1.SubMirrorRole{Name: "m2.example.com"}}) {
		t.Fatal("the role is not in the settings signature")
	}
}

// What a mirror reports is kept: a change after half a minute, the counters alone after two, nothing for a node that is none,
// of another name or of long ago.
func TestSubMirrorStatusIsKept(t *testing.T) {
	r := newLinkRig(t, "alice-mirror")
	r.e.exec(`INSERT INTO sub_mirror (node_id, name, created_at) VALUES (?, 'm1.example.com', 1)`, r.nodeID)
	r.open(1)
	r.frame(mirrorHello(agentcap.SubMirror, agentcap.SubMirrorServe))
	seq, age := uint64(0), time.Duration(0)
	kept := func(after time.Duration, s *agentv1.SubMirrorStatus) string {
		t.Helper()
		r.now = r.now.Add(after)
		seq++
		end := r.now.Add(-age).Unix()
		m := statsBatch(end-1, end, nil, nil)
		m.Seq, m.GetStats().SubMirror = seq, s
		if out := r.frame(m); out.Close != nil {
			t.Fatalf("closed: %v", out.Close)
		}
		var got string
		if err := r.e.st.R.QueryRowContext(r.e.ctx, `SELECT coalesce(max(status_json), 'gone') FROM sub_mirror`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(got, " ", "")
	}
	if got := kept(time.Second, nil); got != "" {
		t.Fatalf("a batch without a report wrote %s", got)
	}
	future := r.now.Add(time.Hour).Unix()
	if got := kept(time.Second, &agentv1.SubMirrorStatus{Name: "m1.example.com", Served: 1, LastPassUnix: future, LastSyncUnix: future, Error: strings.Repeat("x", 500)}); !strings.Contains(got, `"served":"1"`) ||
		len(got) > 250 || strings.Contains(got, strconv.FormatInt(future, 10)) {
		t.Fatalf("the first report = %s", got)
	}
	same := &agentv1.SubMirrorStatus{Name: "m1.example.com", HaveSeq: 9, Served: 2, Error: strings.Repeat("x", 500)}
	if got := kept(time.Minute, same); !strings.Contains(got, `"served":"1"`) {
		t.Fatalf("a counter after a minute = %s", got)
	}
	if got := kept(time.Minute, same); !strings.Contains(got, `"served":"2"`) {
		t.Fatalf("a counter after two = %s", got)
	}
	age = 6 * time.Minute
	if got := kept(31*time.Second, &agentv1.SubMirrorStatus{Name: "m1.example.com", Served: 9}); !strings.Contains(got, `"served":"2"`) {
		t.Fatalf("a batch queued long ago = %s", got)
	}
	age = 0
	if got := kept(time.Second, &agentv1.SubMirrorStatus{Name: "old.example.com", Served: 9}); !strings.Contains(got, `"served":"2"`) {
		t.Fatalf("a report about another name = %s", got)
	}
	if got := kept(31*time.Second, &agentv1.SubMirrorStatus{Name: "m1.example.com", Served: 3, CertPublic: true}); !strings.Contains(got, `"served":"3"`) {
		t.Fatalf("a change after half a minute = %s", got)
	}
	r.e.exec(`UPDATE sub_mirror SET name = 'm2.example.com', status_json = ''`)
	renamed := &agentv1.SubMirrorStatus{Name: "m2.example.com", Served: 3, CertPublic: true}
	r.e.exec(`CREATE TRIGGER no_status BEFORE UPDATE ON sub_mirror BEGIN SELECT RAISE(ABORT, 'no'); END`)
	if got := kept(31*time.Second, renamed); got != "" {
		t.Fatalf("a write that failed = %s", got)
	}
	r.e.exec(`DROP TRIGGER no_status`)
	if got := kept(time.Second, renamed); !strings.Contains(got, "m2.example.com") {
		t.Fatalf("the new name, after a write that failed = %s", got)
	}
	r.e.exec(`DELETE FROM sub_mirror`)
	if got := kept(31*time.Second, &agentv1.SubMirrorStatus{Name: "m1.example.com", Served: 4}); got != "gone" {
		t.Fatalf("a node that is no mirror wrote %s", got)
	}

	r = newLinkRig(t, "bob-mirror")
	r.e.exec(`INSERT INTO sub_mirror (node_id, name, created_at) VALUES (?, 'm1.example.com', 1)`, r.nodeID)
	r.open(1)
	r.frame(mirrorHello(agentcap.SubMirror))
	seq = 0
	if got := kept(time.Second, &agentv1.SubMirrorStatus{Name: "m1.example.com", Served: 1}); got != "" {
		t.Fatalf("an agent that cannot serve wrote %s", got)
	}
}

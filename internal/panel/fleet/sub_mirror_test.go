package fleet

import (
	"bytes"
	"testing"
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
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

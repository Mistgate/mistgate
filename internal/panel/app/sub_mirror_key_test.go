//go:build !js

package app

import (
	"context"
	"crypto/sha256"
	"net/http/httptest"
	"testing"
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/fleet"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/submirror"
	"google.golang.org/protobuf/proto"
)

// The key the assembled panel tells a mirror node is the one its snapshots are signed with.
func TestMirrorNodeGetsTheSigningKey(t *testing.T) {
	ctx := context.Background()
	p := buildEdgeTickPanel(t, &edgeTickRemote{})
	now := time.Now().UTC()
	nodeID := addSilentNodeA(t, p, now)
	const token = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQ"
	hash := sha256.Sum256([]byte(token))
	if err := p.Store.Access().CreateGroup(ctx, store.AccessGroup{ID: "grp_m", Name: "m", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := p.Store.Access().CreateUser(ctx, store.AccessUser{
		ID: "usr_m", Name: "bob", GroupID: "grp_m", Status: "active", AppHapp: true, AllNodes: true, QuotaReset: "none",
		PeriodStart: now, DeviceLimit: 5, SubTokenHash: hash[:], SubTokenEnc: []byte("sealed"), CreatedAt: now,
	}, store.AccessDevice{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Store.W.ExecContext(ctx, `INSERT INTO sub_mirror (node_id, created_at) VALUES (?, 1)`, nodeID); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "https://example.com/sub/"+token, nil)
	req.Header.Set("User-Agent", "Happ/3.0")
	p.Handler.ServeHTTP(httptest.NewRecorder(), req)

	open, err := p.Fleet.Link(ctx, fleet.LinkIn{NodeID: nodeID, Kind: fleet.LinkOpen, At: now, Generation: 1})
	if err != nil {
		t.Fatal(err)
	}
	state := open.State
	call := func(m *agentv1.ConnectRequest) []*agentv1.ConnectResponse {
		raw, err := proto.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		out, err := p.Fleet.Link(ctx, fleet.LinkIn{NodeID: nodeID, Kind: fleet.LinkFrame, At: now, State: state, Frame: raw})
		if err != nil || out.Close != nil {
			t.Fatalf("link frame: %v, close %v", err, out.Close)
		}
		state = out.State
		var frames []*agentv1.ConnectResponse
		for _, b := range out.Frames {
			var f agentv1.ConnectResponse
			if err := proto.Unmarshal(b, &f); err != nil {
				t.Fatal(err)
			}
			frames = append(frames, &f)
		}
		return frames
	}
	frames := call(&agentv1.ConnectRequest{Message: &agentv1.ConnectRequest_Hello{Hello: &agentv1.Hello{
		ApiVersion: fleet.APIVersion, InstanceId: "instance", NextSeq: 1, Capabilities: []string{agentcap.SubMirror},
	}}})
	key := frames[0].GetHelloAck().GetSettings().GetSubMirrorKey()
	frames = call(&agentv1.ConnectRequest{Message: &agentv1.ConnectRequest_SubMirrorSync{SubMirrorSync: &agentv1.SubMirrorSync{}}})
	if len(frames) != 1 || len(frames[0].GetSubMirrorRecords().GetRecords()) != 1 {
		t.Fatalf("sync = %v", frames)
	}
	if _, err := submirror.Verify(key, frames[0].GetSubMirrorRecords().Records[0], now); err != nil {
		t.Fatalf("the record does not verify with the key in the settings: %v", err)
	}
}

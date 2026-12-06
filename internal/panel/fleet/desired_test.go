package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"slices"
	"sort"
	"testing"
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/plugin"
	"github.com/mistgate/mistgate/internal/statehash"
	"google.golang.org/protobuf/proto"
)

func TestRequiredProtocolCapability(t *testing.T) {
	tests := []struct {
		name string
		spec plugin.InboundSpec
		want string
	}{
		{name: "AWG", spec: plugin.InboundSpec{Protocol: "awg"}, want: agentcap.AWG},
		{name: "VLESS", spec: plugin.InboundSpec{Protocol: "vless"}, want: agentcap.VLESS},
		{name: "VLESS, another site", spec: plugin.InboundSpec{Protocol: "vless", Settings: []byte(`{"reality":{"target":"www.example.org:443"}}`)}, want: agentcap.VLESS},
		{name: "VLESS, a site chosen on the node", spec: plugin.InboundSpec{Protocol: "vless", TLS: plugin.TLS{ServerName: "shop.example.com"}, Settings: []byte(`{"reality":{"target":"shop.example.com:443"}}`)}, want: agentcap.VLESSTarget},
		{name: "VLESS, the node's own site", spec: plugin.InboundSpec{Protocol: "vless", Settings: []byte(`{"reality":{"target":"self"}}`)}, want: agentcap.VLESSSelf},
		{name: "VLESS TLS front", spec: plugin.InboundSpec{Protocol: "vless", Settings: []byte(`{"security":"tls"}`)}, want: agentcap.VLESSTLS},
		{name: "other L3 protocol", spec: plugin.InboundSpec{Tunnel: plugin.Tunnel{MTU: 1280}}, want: agentcap.AWG},
		{name: "MTProto", spec: plugin.InboundSpec{Protocol: "mtproto"}, want: agentcap.MTProto},
		{name: "MTProto, Fake TLS", spec: plugin.InboundSpec{Protocol: "mtproto", Settings: []byte(`{"domains":["tg.example.com"],"fallback":"decoy"}`)}, want: agentcap.MTProto},
		{name: "MTProto, Web Proxy", spec: plugin.InboundSpec{Protocol: "mtproto", Settings: []byte(`{"domains":["tg.example.com"],"fallback":"decoy","mode":"web"}`)}, want: agentcap.MTProtoWeb},
		{name: "TrustTunnel", spec: plugin.InboundSpec{Protocol: "trusttunnel"}, want: agentcap.TrustTunnel},
		{name: "TrustTunnel HTTP/2", spec: plugin.InboundSpec{Protocol: "trusttunnel", Settings: []byte(`{"h3":false}`)}, want: agentcap.TrustTunnel},
		{name: "TrustTunnel HTTP/3", spec: plugin.InboundSpec{Protocol: "trusttunnel", Settings: []byte(`{"h3":true}`)}, want: agentcap.TrustTunnelH3},
		{name: "DNS tunnel", spec: plugin.InboundSpec{Protocol: "dnstunnel"}, want: agentcap.DNSTunnel},
		{name: "Hysteria2", spec: plugin.InboundSpec{Protocol: "hysteria2"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := requiredCap(tt.spec); got != tt.want {
				t.Errorf("requiredCap() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestTrustTunnelInboundIsWithheldWithoutCapability(t *testing.T) {
	tt := plugin.InboundSpec{ID: "inb_tt", Protocol: "trusttunnel", Enabled: true,
		Listen: plugin.Listen{Network: "tcp", Port: 443}, Settings: []byte(`{"h3":false}`)}
	e := newEnv(t)
	e.f.cfg.Desired = func(context.Context, string) ([]statehash.Inbound, error) {
		return []statehash.Inbound{{Spec: tt}}, nil
	}
	node := store.NodeRow{ID: "nod_1", State: "active"}
	for _, tc := range []struct {
		name     string
		caps     []string
		held     bool
		withheld bool
	}{
		{name: "agent without TrustTunnel", withheld: true},
		{name: "agent with TrustTunnel", caps: []string{agentcap.TrustTunnel}, held: true},
	} {
		st, err := e.f.buildState(context.Background(), node, tc.caps)
		if err != nil {
			t.Fatal(err)
		}
		_, held := st.in[tt.ID]
		if held != tc.held || slices.Contains(st.withheld, tt.ID) != tc.withheld {
			t.Errorf("%s: held=%v withheld=%v, want held=%v withheld=%v", tc.name, held, st.withheld, tc.held, tc.withheld)
		}
	}
}

// An agent with the HTTP/2 engine alone (trusttunnel/1) rejects h3:true: the panel keeps that inbound from it.
func TestTrustTunnelHTTP3NeedsItsOwnCapability(t *testing.T) {
	tt := plugin.InboundSpec{ID: "inb_tt3", Protocol: "trusttunnel", Enabled: true,
		Listen: plugin.Listen{Network: "tcp", Port: 443}, Settings: []byte(`{"h3":true}`)}
	e := newEnv(t)
	e.f.cfg.Desired = func(context.Context, string) ([]statehash.Inbound, error) {
		return []statehash.Inbound{{Spec: tt}}, nil
	}
	node := store.NodeRow{ID: "nod_1", State: "active"}
	for _, tc := range []struct {
		name string
		caps []string
		held bool
	}{
		{name: "HTTP/2 engine only", caps: []string{agentcap.TrustTunnel}},
		{name: "HTTP/2 and HTTP/3", caps: []string{agentcap.TrustTunnel, agentcap.TrustTunnelH3}, held: true},
	} {
		st, err := e.f.buildState(context.Background(), node, tc.caps)
		if err != nil {
			t.Fatal(err)
		}
		if _, held := st.in[tt.ID]; held != tc.held || slices.Contains(st.withheld, tt.ID) == tc.held {
			t.Errorf("%s: held=%v withheld=%v, want held=%v", tc.name, held, st.withheld, tc.held)
		}
	}
}

// An agent with the MTProto engine alone (mtproto/1) ignores settings.mode and would start a Fake TLS proxy under the name of the
// Web Proxy: the panel keeps that inbound from it, and sends the agent's Fake TLS inbounds as before.
func TestMTProtoWebInboundIsWithheldWithoutCapability(t *testing.T) {
	fake := plugin.InboundSpec{ID: "inb_fake", Protocol: "mtproto", Enabled: true, Listen: plugin.Listen{Network: "tcp", Port: 8443},
		Settings: []byte(`{"domains":["de1.example.com"],"fallback":"decoy"}`)}
	web := plugin.InboundSpec{ID: "inb_web", Protocol: "mtproto", Enabled: true, Listen: plugin.Listen{Network: "tcp", Port: 443},
		Settings: []byte(`{"domains":["tg.example.com"],"fallback":"decoy","mode":"web"}`)}
	e := newEnv(t)
	e.f.cfg.Desired = func(context.Context, string) ([]statehash.Inbound, error) {
		return []statehash.Inbound{{Spec: fake}, {Spec: web}}, nil
	}
	node := store.NodeRow{ID: "nod_1", State: "active"}
	for _, tc := range []struct {
		name          string
		caps          []string
		held, wasHeld []string
	}{
		{name: "Fake TLS engine", caps: []string{agentcap.MTProto, agentcap.TCPShare}, held: []string{"inb_fake"}, wasHeld: []string{"inb_web"}},
		{name: "Web Proxy engine", caps: []string{agentcap.MTProto, agentcap.MTProtoWeb, agentcap.TCPShare}, held: []string{"inb_fake", "inb_web"}},
		{name: "no MTProto engine", caps: []string{agentcap.TCPShare}, wasHeld: []string{"inb_fake", "inb_web"}},
	} {
		st, err := e.f.buildState(context.Background(), node, tc.caps)
		if err != nil {
			t.Fatal(err)
		}
		if got := st.ids(); !slices.Equal(got, tc.held) {
			t.Errorf("%s: sent %v, want %v", tc.name, got, tc.held)
		}
		if got := slices.Sorted(slices.Values(st.withheld)); !slices.Equal(got, tc.wasHeld) {
			t.Errorf("%s: withheld %v, want %v", tc.name, got, tc.wasHeld)
		}
	}
}

func TestDiffStateDigestMatchesLegacy(t *testing.T) {
	rng := rand.New(rand.NewSource(0x6b3))
	var coverage digestTestCoverage
	for iteration := 0; iteration < 250; iteration++ {
		old := randomDigestTestState(rng)
		mutation := mutateDigestTestState(rng, old, iteration)
		next := mutation.state
		coverage.add(countDigestTestCoverage(old, next))
		coverage.timezoneNoops += mutation.timezoneNoops
		coverage.emptyDataNoops += mutation.emptyDataNoops
		gotInbounds, gotRemoved := diffState(sentDigestFor(old, uint64(iteration+1)), next)
		wantInbounds, wantRemoved := legacyDiffState(old, next)
		if len(gotInbounds) != len(wantInbounds) {
			t.Fatalf("iteration %d changed inbound count = %d, want %d", iteration, len(gotInbounds), len(wantInbounds))
		}
		for i := range gotInbounds {
			if !proto.Equal(gotInbounds[i], wantInbounds[i]) {
				t.Fatalf("iteration %d changed inbound %d differs:\ngot:  %v\nwant: %v", iteration, i, gotInbounds[i], wantInbounds[i])
			}
		}
		if !slices.Equal(gotRemoved, wantRemoved) {
			t.Fatalf("iteration %d removed inbounds = %v, want %v", iteration, gotRemoved, wantRemoved)
		}
	}
	for _, check := range []struct {
		name  string
		count int
	}{
		{"unchanged credentials", coverage.unchangedCredentials},
		{"added credentials", coverage.addedCredentials},
		{"removed credentials", coverage.removedCredentials},
		{"added inbounds", coverage.addedInbounds},
		{"removed inbounds", coverage.removedInbounds},
		{"changed specs", coverage.changedSpecs},
		{"equivalent timezone changes", coverage.timezoneNoops},
		{"nil/empty Data changes", coverage.emptyDataNoops},
	} {
		if check.count == 0 {
			t.Errorf("property generator did not cover %s", check.name)
		}
	}
}

func TestCredentialHashMatchesWireFields(t *testing.T) {
	base := plugin.UserCred{
		CredID: "crd_base", UserID: "usr_base", DeviceID: "dev_base", Data: json.RawMessage(`{"auth":"base"}`),
		RateLimitBps: 1000, ValidUntil: time.Unix(2_000_000_000, 0).UTC(),
	}
	baseHash := credentialHash(base)
	for name, mutate := range map[string]func(*plugin.UserCred){
		"credential id":     func(c *plugin.UserCred) { c.CredID += "_changed" },
		"user id":           func(c *plugin.UserCred) { c.UserID += "_changed" },
		"device id":         func(c *plugin.UserCred) { c.DeviceID += "_changed" },
		"data":              func(c *plugin.UserCred) { c.Data = json.RawMessage(`{"auth":"changed"}`) },
		"rate limit":        func(c *plugin.UserCred) { c.RateLimitBps++ },
		"person rate limit": func(c *plugin.UserCred) { c.UserRateLimitBps++ },
		"expiry second":     func(c *plugin.UserCred) { c.ValidUntil = c.ValidUntil.Add(time.Second) },
	} {
		changed := base
		mutate(&changed)
		if got := credentialHash(changed); got == baseHash {
			t.Errorf("%s changed a wire field without changing the credential hash", name)
		}
	}

	for name, equivalent := range map[string]plugin.UserCred{
		"subsecond expiry": func() plugin.UserCred {
			c := base
			c.ValidUntil = c.ValidUntil.Add(123 * time.Millisecond)
			return c
		}(),
		"expiry location": func() plugin.UserCred {
			c := base
			c.ValidUntil = c.ValidUntil.In(time.FixedZone("other", 3600))
			return c
		}(),
	} {
		if got := credentialHash(equivalent); got != baseHash {
			t.Errorf("%s changed the credential hash for equivalent wire fields", name)
		}
	}
	emptyData := base
	emptyData.Data = nil
	emptyDataHash := credentialHash(emptyData)
	emptyData.Data = []byte{}
	if got := credentialHash(emptyData); got != emptyDataHash {
		t.Error("nil and empty data changed the credential hash for equivalent wire fields")
	}
	zeroExpiry, unixEpoch := base, base
	zeroExpiry.ValidUntil = time.Time{}
	unixEpoch.ValidUntil = time.Unix(0, 0).UTC()
	if credentialHash(zeroExpiry) != credentialHash(unixEpoch) {
		t.Error("zero expiry and unix epoch changed the credential hash for equivalent wire fields")
	}
}

func TestDiffStateIgnoresSubsecondExpiryChanges(t *testing.T) {
	cred := plugin.UserCred{
		CredID: "crd_expiring", UserID: "usr_example", DeviceID: "dev_example",
		Data: json.RawMessage(`{"auth":"synthetic"}`), ValidUntil: time.Unix(2_000_000_000, 0).UTC(),
	}
	old := &nodeState{in: map[string]*inboundState{
		"inb_example": {specHash: "spec", creds: []plugin.UserCred{cred}},
	}}
	nextCred := cred
	nextCred.ValidUntil = nextCred.ValidUntil.Add(500 * time.Millisecond)
	next := &nodeState{in: map[string]*inboundState{
		"inb_example": {specHash: "spec", creds: []plugin.UserCred{nextCred}},
	}}
	changed, removed := diffState(sentDigestFor(old, 1), next)
	if len(changed) != 0 || len(removed) != 0 {
		t.Fatalf("subsecond expiry change sent a delta: changed=%v removed=%v", changed, removed)
	}

	nextCred.ValidUntil = nextCred.ValidUntil.Add(time.Second)
	next.in["inb_example"].creds[0] = nextCred
	changed, removed = diffState(sentDigestFor(old, 1), next)
	if len(changed) != 1 || len(removed) != 0 || len(changed[0].Creds) != 1 {
		t.Fatalf("expiry second change did not send one credential upsert: changed=%v removed=%v", changed, removed)
	}
}

func BenchmarkDiffStateOneCredentialChange(b *testing.B) {
	for _, count := range []int{1000, 10000} {
		b.Run(fmt.Sprintf("users_%d", count), func(b *testing.B) {
			initialCreds := make([]plugin.UserCred, count)
			for i := range initialCreds {
				initialCreds[i] = plugin.UserCred{
					CredID: fmt.Sprintf("crd_%05d", i), UserID: "usr_example", DeviceID: fmt.Sprintf("dev_%05d", i),
					Data: json.RawMessage(`{"auth":"synthetic"}`), RateLimitBps: 1_000_000,
					ValidUntil: time.Unix(2_000_000_000, 0).UTC(),
				}
			}
			initial := &nodeState{in: map[string]*inboundState{
				"inb_example": {specHash: "spec", creds: initialCreds},
			}}
			nextCreds := append([]plugin.UserCred(nil), initialCreds...)
			nextCreds[count/2].Data = json.RawMessage(`{"auth":"changed"}`)
			next := &nodeState{in: map[string]*inboundState{
				"inb_example": {specHash: "spec", creds: nextCreds},
			}}
			old := sentDigestFor(initial, 1)

			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				diffState(old, next)
			}
		})
	}
}

type digestMutation struct {
	state          *nodeState
	timezoneNoops  int
	emptyDataNoops int
}

type digestTestCoverage struct {
	unchangedCredentials int
	addedCredentials     int
	removedCredentials   int
	addedInbounds        int
	removedInbounds      int
	changedSpecs         int
	timezoneNoops        int
	emptyDataNoops       int
}

func (c *digestTestCoverage) add(other digestTestCoverage) {
	c.unchangedCredentials += other.unchangedCredentials
	c.addedCredentials += other.addedCredentials
	c.removedCredentials += other.removedCredentials
	c.addedInbounds += other.addedInbounds
	c.removedInbounds += other.removedInbounds
	c.changedSpecs += other.changedSpecs
	c.timezoneNoops += other.timezoneNoops
	c.emptyDataNoops += other.emptyDataNoops
}

func countDigestTestCoverage(old, next *nodeState) digestTestCoverage {
	coverage := digestTestCoverage{unchangedCredentials: countUnchangedDigestTestCredentials(old, next)}
	for inboundID, oldInbound := range old.in {
		nextInbound, ok := next.in[inboundID]
		if !ok {
			coverage.removedInbounds++
			continue
		}
		if oldInbound.specHash != nextInbound.specHash {
			coverage.changedSpecs++
			continue
		}
		oldByID := make(map[string]struct{}, len(oldInbound.creds))
		nextByID := make(map[string]struct{}, len(nextInbound.creds))
		for _, cred := range oldInbound.creds {
			oldByID[cred.CredID] = struct{}{}
		}
		for _, cred := range nextInbound.creds {
			nextByID[cred.CredID] = struct{}{}
		}
		for id := range oldByID {
			if _, ok := nextByID[id]; !ok {
				coverage.removedCredentials++
			}
		}
		for id := range nextByID {
			if _, ok := oldByID[id]; !ok {
				coverage.addedCredentials++
			}
		}
	}
	for inboundID := range next.in {
		if _, ok := old.in[inboundID]; !ok {
			coverage.addedInbounds++
		}
	}
	return coverage
}

func countUnchangedDigestTestCredentials(old, next *nodeState) int {
	unchanged := 0
	for inboundID, nextInbound := range next.in {
		oldInbound, ok := old.in[inboundID]
		if !ok || oldInbound.specHash != nextInbound.specHash {
			continue
		}
		oldByID := make(map[string]plugin.UserCred, len(oldInbound.creds))
		for _, cred := range oldInbound.creds {
			oldByID[cred.CredID] = cred
		}
		for _, cred := range nextInbound.creds {
			if oldCred, ok := oldByID[cred.CredID]; ok && legacySameCred(oldCred, cred) {
				unchanged++
			}
		}
	}
	return unchanged
}

func mutateDigestTestState(rng *rand.Rand, old *nodeState, iteration int) digestMutation {
	next := &nodeState{in: make(map[string]*inboundState), warp: old.warp, hash: old.hash, withheld: slices.Clone(old.withheld)}
	var mutation digestMutation
	for _, inboundID := range old.ids() {
		oldInbound := old.in[inboundID]
		if rng.Intn(8) == 0 {
			continue
		}
		entry := *oldInbound
		entry.creds = make([]plugin.UserCred, 0, len(oldInbound.creds)+1)
		if rng.Intn(5) == 0 {
			entry.spec.Version++
			entry.specHash = fmt.Sprintf("%s-mutated-%d", entry.specHash, iteration)
		}
		for _, original := range oldInbound.creds {
			cred := original
			switch rng.Intn(10) {
			case 0:
				continue
			case 1:
				mutateDigestTestCredential(rng, &cred)
			case 2:
				switch rng.Intn(2) {
				case 0:
					if !cred.ValidUntil.IsZero() {
						_, offset := cred.ValidUntil.Zone()
						cred.ValidUntil = cred.ValidUntil.In(time.FixedZone("alternate", offset+3600))
						mutation.timezoneNoops++
					} else if cred.Data == nil {
						cred.Data = json.RawMessage{}
						mutation.emptyDataNoops++
					} else if len(cred.Data) == 0 {
						cred.Data = nil
						mutation.emptyDataNoops++
					}
				case 1:
					if cred.Data == nil {
						cred.Data = json.RawMessage{}
						mutation.emptyDataNoops++
					} else if len(cred.Data) == 0 {
						cred.Data = nil
						mutation.emptyDataNoops++
					} else if !cred.ValidUntil.IsZero() {
						_, offset := cred.ValidUntil.Zone()
						cred.ValidUntil = cred.ValidUntil.In(time.FixedZone("alternate", offset+3600))
						mutation.timezoneNoops++
					}
				}
			}
			entry.creds = append(entry.creds, cred)
		}
		if rng.Intn(4) == 0 {
			entry.creds = append(entry.creds, plugin.UserCred{CredID: fmt.Sprintf("cred-added-%d-%s", iteration, inboundID),
				UserID: "user-added", DeviceID: "device-added", Data: json.RawMessage(`{"v":"added"}`)})
		}
		sort.Slice(entry.creds, func(i, j int) bool { return entry.creds[i].CredID < entry.creds[j].CredID })
		next.in[inboundID] = &entry
	}
	if rng.Intn(4) == 0 {
		id := fmt.Sprintf("inb-added-%d", iteration)
		cred := plugin.UserCred{CredID: fmt.Sprintf("cred-added-inbound-%d", iteration), UserID: "user-added", DeviceID: "device-added",
			Data: json.RawMessage(`{"v":"added-inbound"}`)}
		next.in[id] = &inboundState{spec: plugin.InboundSpec{ID: id, Protocol: "fakehy", Enabled: true}, specHash: "added-spec", creds: []plugin.UserCred{cred}}
	}
	mutation.state = next
	return mutation
}

func mutateDigestTestCredential(rng *rand.Rand, cred *plugin.UserCred) {
	switch rng.Intn(5) {
	case 0:
		cred.UserID += "-changed"
	case 1:
		cred.DeviceID += "-changed"
	case 2:
		cred.Data = json.RawMessage(`{"v":"changed"}`)
	case 3:
		cred.RateLimitBps++
	case 4:
		if cred.ValidUntil.IsZero() {
			cred.ValidUntil = time.Unix(1, 0).UTC()
		} else {
			cred.ValidUntil = cred.ValidUntil.Add(time.Second)
		}
	}
}

func TestWarpHashTellsSpecsApartAsDeepEqual(t *testing.T) {
	cases := [][2]*plugin.WarpSpec{
		{nil, nil},
		{{Enabled: true, PrivateKey: "key", Ports: []uint16{2408}, Reserved: []byte{1, 2, 3}}, {Enabled: true, PrivateKey: "key", Ports: []uint16{2408}, Reserved: []byte{1, 2, 3}}},
		{{Ports: nil, Reserved: nil}, {Ports: []uint16{}, Reserved: []byte{}}},
		{{Enabled: true, PrivateKey: "key"}, {Enabled: true, PrivateKey: "changed"}},
	}
	for i, pair := range cases {
		got := warpHash(pair[0]) == warpHash(pair[1])
		want := reflect.DeepEqual(pair[0], pair[1])
		if got != want {
			t.Errorf("case %d same hash = %v, want %v", i, got, want)
		}
	}
}

func TestSentDigestJSONSizeForLargeNode(t *testing.T) {
	state := &nodeState{in: make(map[string]*inboundState, 4), hash: "0123456789abcdef0123456789abcdef"}
	for inbound := 0; inbound < 4; inbound++ {
		id := fmt.Sprintf("inb_%08d", inbound)
		entry := &inboundState{specHash: "0123456789abcdef", creds: make([]plugin.UserCred, 300)}
		for cred := range entry.creds {
			entry.creds[cred] = plugin.UserCred{CredID: fmt.Sprintf("crd_%012d", cred), UserID: "usr_example", DeviceID: "dev_example",
				Data: json.RawMessage(`{"v":"synthetic"}`), RateLimitBps: 1_000_000, ValidUntil: time.Unix(2_000_000_000, 0).UTC()}
		}
		sort.Slice(entry.creds, func(i, j int) bool { return entry.creds[i].CredID < entry.creds[j].CredID })
		state.in[id] = entry
	}
	encoded, err := json.Marshal(sentDigestFor(state, 42))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("sent digest JSON for 4 inbounds and 300 credentials each: %d bytes", len(encoded))
}

func randomDigestTestState(rng *rand.Rand) *nodeState {
	state := &nodeState{in: make(map[string]*inboundState)}
	for inbound := 0; inbound < 7; inbound++ {
		if rng.Intn(4) == 0 {
			continue
		}
		id := fmt.Sprintf("inb_%d", inbound)
		version := rng.Intn(3)
		entry := &inboundState{
			spec: plugin.InboundSpec{ID: id, Protocol: "fakehy", ProfileID: fmt.Sprintf("profile-%d", inbound), Version: uint64(version), Enabled: true,
				Listen: plugin.Listen{Network: "udp", Port: uint16(4000 + inbound)}, Settings: json.RawMessage(fmt.Sprintf(`{"version":%d}`, version))},
			specHash: fmt.Sprintf("spec-%d", version),
		}
		for cred := 0; cred < 7; cred++ {
			if rng.Intn(3) == 0 {
				continue
			}
			data := json.RawMessage(fmt.Sprintf(`{"v":%d}`, rng.Intn(5)))
			switch rng.Intn(3) {
			case 0:
				data = nil
			case 1:
				data = json.RawMessage{}
			}
			validUntil := time.Time{}
			if rng.Intn(3) != 0 {
				seconds := int64(rng.Intn(1_000_000))
				validUntil = time.Unix(seconds, int64(rng.Intn(1_000_000_000))).In(time.FixedZone("test", (rng.Intn(25)-12)*3600))
			}
			entry.creds = append(entry.creds, plugin.UserCred{
				CredID: fmt.Sprintf("cred-%d", cred), UserID: fmt.Sprintf("user-%d", rng.Intn(5)), DeviceID: fmt.Sprintf("device-%d", rng.Intn(5)),
				Data: data, RateLimitBps: uint64(rng.Intn(3_000_000)), ValidUntil: validUntil,
			})
		}
		sort.Slice(entry.creds, func(i, j int) bool { return entry.creds[i].CredID < entry.creds[j].CredID })
		state.in[id] = entry
	}
	return state
}

// legacyDiffState is the pre-digest implementation retained as the property test oracle.
func legacyDiffState(old, next *nodeState) (changed []*agentv1.InboundState, removed []string) {
	for _, id := range next.ids() {
		n := next.in[id]
		o, ok := old.in[id]
		if !ok || o.specHash != n.specHash {
			changed = append(changed, &agentv1.InboundState{InboundId: id, Spec: specProto(n.spec), CredsReplace: true, Creds: credsProto(n.creds)})
			continue
		}
		oldByID := make(map[string]plugin.UserCred, len(o.creds))
		for _, c := range o.creds {
			oldByID[c.CredID] = c
		}
		var up []*agentv1.Credential
		seen := make(map[string]bool, len(n.creds))
		for _, c := range n.creds {
			seen[c.CredID] = true
			if oc, ok := oldByID[c.CredID]; !ok || !legacySameCred(oc, c) {
				up = append(up, credProto(c))
			}
		}
		var rm []string
		for _, c := range o.creds {
			if !seen[c.CredID] {
				rm = append(rm, c.CredID)
			}
		}
		if len(up) > 0 || len(rm) > 0 {
			changed = append(changed, &agentv1.InboundState{InboundId: id, Creds: up, RemovedCredIds: rm})
		}
	}
	for _, id := range old.ids() {
		if _, ok := next.in[id]; !ok {
			removed = append(removed, id)
		}
	}
	return changed, removed
}

func legacySameCred(a, b plugin.UserCred) bool {
	return a.CredID == b.CredID && a.UserID == b.UserID && a.DeviceID == b.DeviceID &&
		bytes.Equal(a.Data, b.Data) && a.RateLimitBps == b.RateLimitBps && a.ValidUntil.Equal(b.ValidUntil)
}

// Self is the default target of a new VLESS profile, and an agent of v0.1.33/v0.1.34 (vless/1 only) rejects it with the
// whole state: it is withheld from that agent like an awg inbound from one without awg/1 (the inbound row says
// agent_too_old), while a site-target inbound still goes out.
func TestVLESSSelfInboundIsWithheldFromAnAgentWithoutTheCapability(t *testing.T) {
	site := plugin.InboundSpec{ID: "inb_site", Protocol: "vless", Enabled: true, Settings: []byte(`{"reality":{"target":"www.example.org:443"}}`)}
	self := plugin.InboundSpec{ID: "inb_self", Protocol: "vless", Enabled: true, Settings: []byte(`{"reality":{"target":"self"}}`)}
	tls := plugin.InboundSpec{ID: "inb_tls", Protocol: "vless", Enabled: true, Settings: []byte(`{"security":"tls"}`)}
	e := newEnv(t)
	e.f.cfg.Desired = func(context.Context, string) ([]statehash.Inbound, error) {
		return []statehash.Inbound{{Spec: site}, {Spec: self}, {Spec: tls}}, nil
	}
	node := store.NodeRow{ID: "nod_1", State: "active"}
	for _, tc := range []struct {
		name     string
		caps     []string
		held     []string
		withheld []string
	}{
		{"agent v0.1.34: vless/1 only", []string{"vless/1"}, []string{"inb_site"}, []string{"inb_self", "inb_tls"}},
		{"agent with VLESS self only", []string{"vless/1", "vless-self/1"}, []string{"inb_self", "inb_site"}, []string{"inb_tls"}},
		{"agent with the TLS capability", []string{"vless/1", "vless-self/1", "vless-tls/1"}, []string{"inb_self", "inb_site", "inb_tls"}, nil},
		{"no VLESS at all", nil, nil, []string{"inb_self", "inb_site", "inb_tls"}},
	} {
		st, err := e.f.buildState(context.Background(), node, tc.caps)
		if err != nil {
			t.Fatal(err)
		}
		var held []string
		for id := range st.in {
			held = append(held, id)
		}
		sort.Strings(held)
		if !slices.Equal(held, tc.held) || !slices.Equal(st.withheld, tc.withheld) {
			t.Errorf("%s: held %v withheld %v, want %v and %v", tc.name, held, st.withheld, tc.held, tc.withheld)
		}
	}
}

// A REALITY target chosen on the node has its name in the TLS block, which an agent without vless-target/1 rejects: the inbound is
// withheld from it (agent_too_old on its row) and a site of the profile still goes out.
func TestVLESSTargetOfTheNodeIsWithheldFromAnAgentWithoutTheCapability(t *testing.T) {
	site := plugin.InboundSpec{ID: "inb_site", Protocol: "vless", Enabled: true, Settings: []byte(`{"reality":{"target":"www.example.org:443"}}`)}
	chosen := plugin.InboundSpec{ID: "inb_chosen", Protocol: "vless", Enabled: true, TLS: plugin.TLS{ServerName: "shop.example.com"},
		Settings: []byte(`{"reality":{"target":"shop.example.com:443","server_names":["shop.example.com"]}}`)}
	e := newEnv(t)
	e.f.cfg.Desired = func(context.Context, string) ([]statehash.Inbound, error) {
		return []statehash.Inbound{{Spec: site}, {Spec: chosen}}, nil
	}
	node := store.NodeRow{ID: "nod_1", State: "active"}
	for _, tc := range []struct {
		name     string
		caps     []string
		withheld []string
	}{
		{"agent with VLESS self", []string{"vless/1", "vless-self/1", "vless-tls/1"}, []string{"inb_chosen"}},
		{"agent with the target capability", []string{"vless/1", "vless-target/1"}, nil},
	} {
		st, err := e.f.buildState(context.Background(), node, tc.caps)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(st.withheld, tc.withheld) || st.in["inb_site"] == nil {
			t.Errorf("%s: withheld %v, site held %v, want withheld %v and the site held", tc.name, st.withheld, st.in["inb_site"] != nil, tc.withheld)
		}
	}
}

// An agent of v0.1.68 has no MTProto engine and rejects a state with an mtproto inbound whole, so every other change to
// the node stalls: the inbound is withheld from it (agent_too_old on its row) while the rest goes out. An agent with the
// engine gets it.
func TestMTProtoInboundGoesOnlyToAnAgentWithTheEngine(t *testing.T) {
	hy2 := plugin.InboundSpec{ID: "inb_hy2", Protocol: "hysteria2", Enabled: true}
	mt := plugin.InboundSpec{ID: "inb_mt", Protocol: "mtproto", Enabled: true}
	e := newEnv(t)
	e.f.cfg.Desired = func(context.Context, string) ([]statehash.Inbound, error) {
		return []statehash.Inbound{{Spec: hy2}, {Spec: mt}}, nil
	}
	node := store.NodeRow{ID: "nod_1", State: "active"}
	v68 := capabilities(&agentv1.Hello{Capabilities: []string{"doctor/1"}, Engines: []*agentv1.EngineInfo{{Protocol: "hysteria2"}}})
	v69 := capabilities(&agentv1.Hello{Capabilities: []string{"doctor/1"}, Engines: []*agentv1.EngineInfo{{Protocol: "hysteria2"}, {Protocol: "mtproto"}}})
	for _, tc := range []struct {
		name     string
		caps     []string
		held     []string
		withheld []string
	}{
		{"agent v0.1.68", v68, []string{"inb_hy2"}, []string{"inb_mt"}},
		{"agent with the MTProto engine", v69, []string{"inb_hy2", "inb_mt"}, nil},
	} {
		st, err := e.f.buildState(context.Background(), node, tc.caps)
		if err != nil {
			t.Fatal(err)
		}
		var held []string
		for id := range st.in {
			held = append(held, id)
		}
		sort.Strings(held)
		if !slices.Equal(held, tc.held) || !slices.Equal(st.withheld, tc.withheld) {
			t.Errorf("%s: held %v withheld %v, want %v and %v", tc.name, held, st.withheld, tc.held, tc.withheld)
		}
	}
	listed := capabilities(&agentv1.Hello{Capabilities: []string{agentcap.MTProto}, Engines: []*agentv1.EngineInfo{{Protocol: "mtproto"}}})
	if !slices.Equal(listed, []string{agentcap.MTProto}) {
		t.Errorf("an agent that lists mtproto/1 itself: %v", listed)
	}
}

// The public key of the node's static key reaches the store only when it is a key: a malformed one, or one on an inbound the batch
// does not name, is dropped before it can get into what every device is given.
func TestKeyStats(t *testing.T) {
	const good = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
	st := &agentv1.StatsBatch{Health: []*agentv1.InboundHealth{
		{InboundId: "inb_a", ServerPublicKey: good},
		{InboundId: "inb_b"},
		{InboundId: "inb_c", ServerPublicKey: good[:42]},
		{InboundId: "inb_d", ServerPublicKey: good + "="},
		nil,
		{InboundId: "inb_e", ServerPublicKey: "AQECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"},
	}}
	got := keyStats(st)
	if len(got) != 2 || got[0] != (store.FleetInboundKey{InboundID: "inb_a", Key: good}) || got[1].InboundID != "inb_e" {
		t.Fatalf("keyStats = %+v", got)
	}
	if got := keyStats(&agentv1.StatsBatch{}); len(got) != 0 {
		t.Fatalf("keyStats of nothing = %+v", got)
	}
}

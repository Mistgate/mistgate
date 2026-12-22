package dns

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// Who gets the node's resolver (Preset.ForNodes), and the built-in preset that asks for it.

const (
	newAgent   = "node-resolver/1 node-resolver/2 resolver-block/1"
	selfReport = `{"mode":"RESOLVER_MODE_SELF"}`
	listReport = `{"mode":"RESOLVER_MODE_SELF","blockNames":5}`
	stoodBy    = `{"mode":"RESOLVER_MODE_STANDBY","addressGiven":true}`
)

func ruleNode(id, caps string, on, marked bool, report string) ResolverNode {
	return ResolverNode{ID: id, Caps: strings.Fields(caps), On: on, Marked: marked, Report: store.NodeResolverReport{JSON: report}}
}

func TestForNodes(t *testing.T) {
	ready := ruleNode("a", newAgent, true, true, selfReport)
	listed := ruleNode("a", newAgent, true, true, listReport)
	unmarked := ruleNode("b", newAgent, true, false, selfReport)
	silent := ruleNode("b", newAgent, true, false, "")
	offNew := ruleNode("c", newAgent, false, false, "")
	offStanding := ruleNode("c", newAgent, false, true, stoodBy)
	old := ruleNode("d", "node-resolver/1", true, false, selfReport)
	offStale := ruleNode("c", newAgent, false, false, selfReport) // switched off before the mark, its report still says SELF
	deaf := ruleNode("a", newAgent, true, true, `{"mode":"RESOLVER_MODE_SELF","errorCode":"listen_failed"}`)
	walled := ruleNode("a", newAgent, true, true, `{"mode":"RESOLVER_MODE_SELF","errorCode":"firewall_failed"}`)
	deafKey, walledKey, fineKey := deaf, walled, ready
	deafKey.Tunnel, walledKey.Tunnel, fineKey.Tunnel = true, true, true
	for _, c := range []struct {
		name     string
		nodes    []ResolverNode
		blockAds bool
		want     string   // the address, "" = the servers
		all      bool     // AllNodesBlock
		mark     []string // what is marked
	}{
		{name: "no node", nodes: nil},
		{name: "ready", nodes: []ResolverNode{ready}, want: "192.0.2.53"},
		{name: "ready, not marked", nodes: []ResolverNode{unmarked}, want: "192.0.2.53", mark: []string{"b"}},
		{name: "not reported yet", nodes: []ResolverNode{silent}, mark: []string{"b"}},
		{name: "one of two not ready", nodes: []ResolverNode{ready, silent}, mark: []string{"a", "b"}},
		{name: "one off and never marked", nodes: []ResolverNode{ready, offNew}, mark: []string{"a", "c"}},
		{name: "one off after it was given", nodes: []ResolverNode{ready, offStanding}, want: "192.0.2.53"},
		{name: "all off", nodes: []ResolverNode{offStanding}},
		{name: "off and never marked", nodes: []ResolverNode{offNew}},
		{name: "off, never marked, an old report", nodes: []ResolverNode{offStale}},
		{name: "off, never marked, an old report, among ready ones", nodes: []ResolverNode{ready, offStale}, mark: []string{"a", "c"}},
		{name: "no socket, a link", nodes: []ResolverNode{deaf}, want: "192.0.2.53"},
		{name: "no redirect, a link", nodes: []ResolverNode{walled}, want: "192.0.2.53"},
		{name: "no socket, an AmneziaWG config", nodes: []ResolverNode{deafKey}},
		{name: "no redirect, an AmneziaWG config", nodes: []ResolverNode{walledKey}},
		{name: "a working tunnel", nodes: []ResolverNode{fineKey}, want: "192.0.2.53"},
		{name: "old agent", nodes: []ResolverNode{old}},
		{name: "old agent among ready ones", nodes: []ResolverNode{ready, old}},
		{name: "block, no list yet", nodes: []ResolverNode{ready}, blockAds: true, want: "192.0.2.54"},
		{name: "block, a list", nodes: []ResolverNode{listed}, blockAds: true, want: "192.0.2.54", all: true},
		{name: "block, a list on one of two", nodes: []ResolverNode{listed, offStanding}, blockAds: true, want: "192.0.2.54"},
		{name: "a list, no block_ads", nodes: []ResolverNode{listed}, want: "192.0.2.53", all: true},
	} {
		p := nodePreset("")
		p.ID, p.BlockAds, p.AllNodesBlock = NodeResolverPresetID, c.blockAds, false
		var marked []string
		give := func(_ context.Context, ids []string) error { marked = ids; return nil }
		got := p.ForNodes(context.Background(), c.nodes, time.Now(), give)
		if got.NodeResolver != c.want || got.AllNodesBlock != c.all || !slices.Equal(marked, c.mark) {
			t.Errorf("%s: resolver %q all %v marked %v, want %q %v %v", c.name, got.NodeResolver, got.AllNodesBlock, marked, c.want, c.all, c.mark)
		}
		// a mark that cannot be stored, and a view, which stores none: the servers wherever something had to be written
		failed := p.ForNodes(context.Background(), c.nodes, time.Now(), func(context.Context, []string) error { return errors.New("no database") })
		view := p.ForNodes(context.Background(), c.nodes, time.Now(), nil)
		preview := p.ForNodes(context.Background(), c.nodes, time.Now(), PreviewMark)
		want := c.want
		if c.mark != nil {
			want = ""
		}
		if failed.NodeResolver != want || view.NodeResolver != want || preview.NodeResolver != c.want {
			t.Errorf("%s: failed mark %q, view %q, preview %q", c.name, failed.NodeResolver, view.NodeResolver, preview.NodeResolver)
		}
		// another preset is never touched, and nothing is marked for it
		p.ID = "dns_builtin_quad9"
		other := p.ForNodes(context.Background(), c.nodes, time.Now(), func(context.Context, []string) error {
			t.Errorf("%s: a mark for another preset", c.name)
			return nil
		})
		if other.NodeResolver != "" || other.AllNodesBlock {
			t.Errorf("%s: another preset got %q", c.name, other.NodeResolver)
		}
	}
}

// The built-in preset: listed first, the one preset with node_resolver, edited but not deleted.
func TestNodeResolverPreset(t *testing.T) {
	e := newEnv(t)
	list := func() []*adminv1.DnsPreset {
		t.Helper()
		r, err := e.s.ListDnsPresets(e.ctx, connect.NewRequest(&adminv1.ListDnsPresetsRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return r.Msg.Presets
	}
	p := list()[0]
	if p.Id != NodeResolverPresetID || p.Name != "Резолвер Mistgate" || !p.Builtin || !p.NodeResolver || p.BlockAds || p.SplitDirect || len(p.Split) != 0 ||
		len(p.Servers) != 2 || p.Servers[0].ProviderVariant != "quad9/standard" || p.Servers[1].ProviderVariant != "cloudflare/standard" ||
		p.Description != "Нода сама находит адреса сайтов. Quad9 и Cloudflare остаются в запасе\nThe node finds the addresses of sites itself. Quad9 and Cloudflare stay as a backup" {
		t.Fatalf("preset = %v", p)
	}
	for _, other := range list()[1:] {
		if other.NodeResolver {
			t.Errorf("%s says node_resolver", other.Id)
		}
	}
	on := true
	r, err := e.s.UpdateDnsPreset(e.ctx, connect.NewRequest(&adminv1.UpdateDnsPresetRequest{Id: p.Id, Name: p.Name, Description: p.Description, Servers: p.Servers, BlockAds: &on}))
	if err != nil {
		t.Fatal(err)
	}
	up := r.Msg.Preset
	if !up.NodeResolver || !up.BlockAds || !up.Builtin {
		t.Errorf("after an edit: %v", up)
	}
	_, err = e.s.DeleteDnsPreset(e.ctx, connect.NewRequest(&adminv1.DeleteDnsPresetRequest{Id: p.Id}))
	wantMsg(t, err, "failed_precondition: preset_builtin")
}

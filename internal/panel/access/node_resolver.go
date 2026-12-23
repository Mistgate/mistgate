package access

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/mistgate/mistgate/internal/panel/dns"
	"github.com/mistgate/mistgate/internal/panel/store"
)

// The DNS preset with the node's resolver (dns.NodeResolverPresetID) in what access renders: dns.Preset.ForNodes decides, from
// the node facts that come with the read of the inbounds, so it costs a person without that preset nothing. This file says
// which nodes an answer uses and whether it may store their mark: an app's fetch, a key that is handed out and a TrustTunnel
// link that is shown do, the rest of the page and a preview do not.

// resolverMarkTimeout bounds the one write of an answer that hands the address out.
const resolverMarkTimeout = 5 * time.Second

// resolverNode is what the preset is decided by on one node; tunnel: for an AmneziaWG config (dns.ResolverNode.Tunnel).
func resolverNode(n store.AccessNode, tunnel bool) dns.ResolverNode {
	return dns.ResolverNode{ID: n.ID, Tunnel: tunnel, Caps: n.AgentCaps, On: n.ResolverOn, Marked: n.ResolverGiven,
		Report: store.NodeResolverReport{JSON: n.ResolverReport}}
}

// giveResolver is the dns.Mark of an answer that reaches the person.
func (s *Service) giveResolver(ctx context.Context, nodeIDs []string) error {
	if s.cfg.GiveResolver == nil {
		return errors.New("access: no way to mark a node")
	}
	// Not the request's context: an app that hangs up must not fail the mark, which the view may keep for the next fetch.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), resolverMarkTimeout)
	defer cancel()
	err := s.cfg.GiveResolver(ctx, nodeIDs)
	if err != nil {
		s.log.Warn("access: the answer goes out without the node resolver", "code", "resolver_mark_failed", "err", err)
	}
	return err
}

// viewMark is the dns.Mark of a view (subView): touch = an app's fetch, or TrustTunnel links that are shown.
func (s *Service) viewMark(touch bool, opt SubOptions) dns.Mark {
	switch {
	case touch:
		return s.giveResolver
	case opt.preview:
		return dns.PreviewMark
	}
	return nil
}

// linkResolver is SubView.OnNodes: the nodes of the view's servers (a relayed server is its exit's), their mark stored at most
// once for the view, so that the answer rendered again for the mirrors writes nothing. nil without servers.
func (s *Service) linkResolver(full []store.AccessInboundFull, servers []SubServer, mark dns.Mark) func(context.Context, dns.Preset) dns.Preset {
	var nodes []dns.ResolverNode
	for _, f := range full {
		if slices.ContainsFunc(servers, func(srv SubServer) bool { return srv.NodeID == f.Node.ID }) &&
			!slices.ContainsFunc(nodes, func(n dns.ResolverNode) bool { return n.ID == f.Node.ID }) {
			nodes = append(nodes, resolverNode(f.Node, false))
		}
	}
	if len(nodes) == 0 {
		return nil
	}
	if once := mark; once != nil {
		var done sync.Once
		var err error
		mark = func(ctx context.Context, ids []string) error {
			done.Do(func() { err = once(ctx, ids) })
			return err
		}
	}
	return func(ctx context.Context, p dns.Preset) dns.Preset { return p.ForNodes(ctx, nodes, s.now(), mark) }
}

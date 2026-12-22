//go:build !js

package subs

import (
	"strings"

	"github.com/mistgate/mistgate/internal/panel/access"
)

func pageTrustTunnelOf(v access.SubView, lang string, showNames bool) *pageTrustTunnel {
	tt := &pageTrustTunnel{Links: []pageTrustTunnelLink{}}
	labels := serverLabels(v, lang)
	for _, srv := range v.TrustTunnel {
		if srv.URI == "" && srv.Note == "" {
			continue
		}
		link := pageTrustTunnelLink{
			Label: labels[srv.NodeID] + markText(srv.Mark, lang), NodeID: srv.NodeID, CountryCode: strings.ToUpper(strings.TrimSpace(srv.CountryCode)),
			Place: place(srv.Location), HasIPv6: srv.IPv6Egress, IPv6: srv.Mark == access.MarkIPv6, Note: srv.Note, URL: srv.URI, QR: pageQROf(srv.URI),
		}
		if cc, ok := strings.CutPrefix(srv.Mark, access.MarkVia); ok {
			link.Relay, link.Via = true, cc
		}
		if showNames {
			link.NodeName, link.Host = linkNode(srv)
		}
		tt.Links = append(tt.Links, link)
	}
	return tt
}

package access

import (
	"encoding/json"
	"strings"

	"github.com/mistgate/mistgate/internal/panel/protocols"
)

// dnsTunnelDomainErrors are the field errors of a DNS tunnel profile that only the panel can know: its base domain is the panel's own,
// or holds it. The zones of the nodes are delegated to the nodes with records the owner adds at the registrar, and the panel's own
// names are the last ones that should sit near such a delegation: a mistake there takes the panel off the air. The plan asks for a
// domain of its own, cheap and not the brand; this keeps the owner from the one that is least wanted. The pure checks (a domain, its
// length) are the plugin's.
func (s *Service) dnsTunnelDomainErrors(merged json.RawMessage) []protocols.FieldError {
	var st struct {
		BaseDomain string `json:"base_domain"`
	}
	if json.Unmarshal(merged, &st) != nil {
		return nil
	}
	base := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(st.BaseDomain), "."))
	if base == "" {
		return nil
	}
	own := ownHosts{}
	own.add(s.cfg.SubscriptionBaseURL)
	for _, h := range s.cfg.OwnHosts {
		own.add(h)
	}
	for host := range own {
		if host == base || strings.HasSuffix(host, "."+base) {
			return []protocols.FieldError{{Pointer: "/base_domain", Code: "panel_domain", Message: "the panel's own domain must not hold the zones of the nodes: use a domain of its own"}}
		}
	}
	return nil
}

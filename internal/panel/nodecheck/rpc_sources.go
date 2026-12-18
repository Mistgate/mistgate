//go:build !js

package nodecheck

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"connectrpc.com/connect"

	nodecheckv1 "github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1"
	"github.com/mistgate/mistgate/internal/panel/auth"
	"github.com/mistgate/mistgate/internal/panel/store"
)

var errUnknownSource = errors.New("no such source or site in that check")

func checkSourceView(it switchItem, enabled bool) *nodecheckv1.CheckSource {
	return &nodecheckv1.CheckSource{Id: it.id, Group: it.group, Host: it.host, Enabled: enabled, OptIn: it.optIn, V6: it.v6, Plain: it.plain, Canary: it.canary, Check: it.check}
}

// GetCheckSources lists every external service the checks call with the owner's switch as it stands. It holds names of public
// services only: no node, no address.
func (s *Service) GetCheckSources(ctx context.Context, _ *connect.Request[nodecheckv1.GetCheckSourcesRequest]) (*connect.Response[nodecheckv1.GetCheckSourcesResponse], error) {
	kv, err := s.switchValues(ctx)
	if err != nil {
		return nil, s.readFailed(ctx, "read the check source switches", err)
	}
	out := &nodecheckv1.GetCheckSourcesResponse{}
	for _, it := range switchItems() {
		out.Sources = append(out.Sources, checkSourceView(it, !it.off(kv)))
	}
	return connect.NewResponse(out), nil
}

// SetCheckSource switches one service on or off (the owner's; a token only through the approved plan of node_check_source). It
// writes one setting, so two switches made together do not undo each other, and nothing is sent to a node: a run in flight
// finishes with the list it was sent, and the next run is made from the new switches. A switch back on does not wait out the hour
// that a check which was off puts its nodes off for.
func (s *Service) SetCheckSource(ctx context.Context, req *connect.Request[nodecheckv1.SetCheckSourceRequest]) (*connect.Response[nodecheckv1.SetCheckSourceResponse], error) {
	check, id, on := req.Msg.GetCheck(), req.Msg.GetId(), req.Msg.GetEnabled()
	it, ok := findSwitch(check, id)
	if !ok {
		return nil, connect.NewError(connect.CodeInvalidArgument, errUnknownSource)
	}
	v := "0"
	if on {
		v = "1"
	}
	if err := s.st.SetSettingIfChanged(ctx, it.key(), v); err != nil {
		return nil, s.readFailed(ctx, "write the check source switch", err)
	}
	s.mu.Lock()
	for k := range s.retryAt {
		if strings.HasSuffix(k, "|"+check) {
			delete(s.retryAt, k)
		}
	}
	s.mu.Unlock()
	params, _ := json.Marshal(map[string]any{"check": check, "source": id, "enabled": on})
	if err := s.st.Audit(ctx, s.now(), store.AuditEntry{Actor: auth.ActorID(ctx), Action: "node.check_source", Params: string(params), Result: "ok"}); err != nil {
		s.log.Warn("node checks: audit failed", "code", "node_check_audit_failed", "err", err)
	}
	return connect.NewResponse(&nodecheckv1.SetCheckSourceResponse{Source: checkSourceView(it, on)}), nil
}

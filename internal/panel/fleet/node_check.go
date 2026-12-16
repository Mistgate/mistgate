package fleet

import (
	"context"
	"time"

	agentv1 "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"google.golang.org/protobuf/proto"
)

// NodeCheck sends a check to a capable, connected agent.
func (f *Fleet) NodeCheck(ctx context.Context, nodeID string, req *agentv1.NodeCheck, wait time.Duration) (*agentv1.CommandResult, error) {
	return f.command(ctx, nodeID, wait, func(id string) *agentv1.ConnectResponse {
		check := proto.Clone(req).(*agentv1.NodeCheck)
		check.RequestId = id
		return &agentv1.ConnectResponse{Message: &agentv1.ConnectResponse_NodeCheck{NodeCheck: check}}
	})
}

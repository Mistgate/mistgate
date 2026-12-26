package access

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/routerlink"
)

const (
	// routerOnline is longer than the slowest pace a router is given (10 minutes and a fifth).
	routerOnline = 15 * time.Minute
	// routerWatch is how long one look at the router's page asks it to report more often.
	routerWatch = 2 * time.Minute
)

// ClientOpaqueID is prefix_ and the first 12 bytes of a SHA-256 over the length-prefixed parts, in base64url: what the client API
// calls something of the panel's.
func ClientOpaqueID(prefix string, parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		_, _ = fmt.Fprintf(h, "%d:", len(part))
		_, _ = h.Write([]byte(part))
	}
	return prefix + "_" + base64.RawURLEncoding.EncodeToString(h.Sum(nil)[:12])
}

// ClientServerID is a node in the client API.
func ClientServerID(nodeID string) string { return ClientOpaqueID("srv", nodeID) }

// GetRouter is what a router with Mistgate said of itself last.
func (s *Service) GetRouter(ctx context.Context, req *connect.Request[adminv1.GetRouterRequest]) (*connect.Response[adminv1.GetRouterResponse], error) {
	r, err := s.st.Router(ctx, req.Msg.DeviceId)
	if errors.Is(err, store.ErrNotFound) || err == nil && !r.Live {
		return connect.NewResponse(&adminv1.GetRouterResponse{}), nil
	}
	if err != nil {
		return nil, err
	}
	now := s.now()
	if err := s.st.WatchRouter(ctx, r.DeviceID, now.Add(routerWatch)); err != nil {
		return nil, err
	}
	out := &adminv1.RouterStatus{SeenUnix: unixOrZero(r.SeenAt), Online: !r.SeenAt.IsZero() && now.Sub(r.SeenAt) < routerOnline,
		Trusted: r.Trusted, Level: r.Level, RemoteLogin: r.RemoteLogin, StateUnix: unixOrZero(r.StateAt)}
	if r.State != "" {
		if out.State, err = s.routerState(ctx, r); err != nil {
			return nil, err
		}
	}
	return connect.NewResponse(&adminv1.GetRouterResponse{Router: out}), nil
}

// routerState turns "so many seconds ago", as the router counts (its clock may be wrong), into times of the panel.
func (s *Service) routerState(ctx context.Context, r store.Router) (*adminv1.RouterState, error) {
	var in routerlink.State
	if err := json.Unmarshal([]byte(r.State), &in); err != nil {
		return nil, fmt.Errorf("the state of router %s: %w", r.DeviceID, err)
	}
	ago := func(seconds int64) int64 { return max(r.StateAt.Unix()-seconds, 1) }
	out := &adminv1.RouterState{Model: in.Model, Os: in.OS, App: in.App, Acts: in.Acts, MemMb: int32(in.MemMB), MemFreeMb: int32(in.MemFreeMB),
		Vpn: in.VPN, Protocol: in.Protocol, KillSwitch: in.KillSwitch, Via: in.Via}
	if in.UpS > 0 {
		out.StartedUnix = ago(in.UpS)
	}
	if in.CPU != nil {
		cpu := int32(*in.CPU)
		out.Cpu = &cpu
	}
	if in.RefreshedS != nil {
		out.RefreshedUnix = ago(*in.RefreshedS)
	}
	if in.Check != nil {
		out.Check = &adminv1.RouterCheck{Ok: in.Check.OK, Code: in.Check.Code, AtUnix: ago(in.Check.AgoS)}
	}
	if in.ServerID != "" {
		nodes, err := s.st.Nodes(ctx, false)
		if err != nil {
			return nil, err
		}
		for _, n := range nodes {
			if ClientServerID(n.ID) == in.ServerID {
				out.NodeId = n.ID
				break
			}
		}
	}
	return out, nil
}

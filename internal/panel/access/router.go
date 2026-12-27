package access

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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
	list, err := s.st.RouterCommands(ctx, r.DeviceID, 20, now)
	if err != nil {
		return nil, err
	}
	commands := make([]*adminv1.RouterCommand, len(list))
	for i, c := range list {
		commands[i] = routerCommandProto(c)
	}
	return connect.NewResponse(&adminv1.GetRouterResponse{Router: out, Commands: commands}), nil
}

func routerCommandProto(c store.RouterCommand) *adminv1.RouterCommand {
	return &adminv1.RouterCommand{Id: c.ID, Act: c.Act, State: c.State, Code: c.Code,
		CreatedUnix: unixOrZero(c.CreatedAt), TakenUnix: unixOrZero(c.TakenAt), ClosedUnix: unixOrZero(c.ClosedAt)}
}

// SendRouterCommand queues a command. The level, the key and the list of what the router knows are the ones it said last: refusing here
// saves the person minutes of waiting for the router's own refusal, which is the one that counts.
func (s *Service) SendRouterCommand(ctx context.Context, req *connect.Request[adminv1.SendRouterCommandRequest]) (*connect.Response[adminv1.SendRouterCommandResponse], error) {
	m := req.Msg
	if m.Act != routerlink.ActSubsRefresh {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("unknown router command"))
	}
	r, err := s.st.Router(ctx, m.DeviceId)
	if errors.Is(err, store.ErrNotFound) || err == nil && (!r.Live || r.SeenAt.IsZero()) { // before its first poll the level is not its word
		return nil, coded(connect.CodeFailedPrecondition, "router_not_linked")
	}
	if err != nil {
		return nil, err
	}
	var state routerlink.State
	if r.State != "" {
		if err := json.Unmarshal([]byte(r.State), &state); err != nil {
			return nil, fmt.Errorf("the state of router %s: %w", r.DeviceID, err)
		}
	}
	switch {
	case !r.Trusted:
		return nil, coded(connect.CodeFailedPrecondition, "router_untrusted")
	case r.Level != "full" && r.Level != "consent":
		return nil, coded(connect.CodeFailedPrecondition, "router_level")
	case len(state.Acts) > 0 && !slices.Contains(state.Acts, m.Act):
		return nil, coded(connect.CodeFailedPrecondition, "router_unsupported")
	}
	now := s.now()
	c := store.RouterCommand{ID: store.NewID("rcm_"), DeviceID: r.DeviceID, Act: m.Act, Args: "{}", Actor: actor(ctx), State: store.RouterQueued, CreatedAt: now}
	switch err := s.st.AddRouterCommand(ctx, c, now); {
	case errors.Is(err, store.ErrRouterCommandOpen):
		return nil, coded(connect.CodeFailedPrecondition, "router_command_open")
	case errors.Is(err, store.ErrNotFound):
		return nil, coded(connect.CodeFailedPrecondition, "router_not_linked")
	case err != nil:
		return nil, err
	}
	s.audit(ctx, c.Actor, "router_command_sent", map[string]any{"device": r.DeviceID, "id": c.ID, "act": c.Act})
	return connect.NewResponse(&adminv1.SendRouterCommandResponse{Command: routerCommandProto(c)}), nil
}

// CancelRouterCommand takes a command back while the router has not been given it.
func (s *Service) CancelRouterCommand(ctx context.Context, req *connect.Request[adminv1.CancelRouterCommandRequest]) (*connect.Response[adminv1.CancelRouterCommandResponse], error) {
	m := req.Msg
	ok, err := s.st.CancelRouterCommand(ctx, m.DeviceId, m.CommandId, s.now())
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, coded(connect.CodeFailedPrecondition, "router_command_given")
	}
	s.audit(ctx, actor(ctx), "router_command_cancelled", map[string]any{"device": m.DeviceId, "id": m.CommandId})
	return connect.NewResponse(&adminv1.CancelRouterCommandResponse{}), nil
}

// routerState turns "so many seconds ago", as the router counts (its clock may be wrong), into times of the panel.
func (s *Service) routerState(ctx context.Context, r store.Router) (*adminv1.RouterState, error) {
	var in routerlink.State
	if err := json.Unmarshal([]byte(r.State), &in); err != nil {
		return nil, fmt.Errorf("the state of router %s: %w", r.DeviceID, err)
	}
	ago := func(seconds int64) int64 { return max(r.StateAt.Unix()-seconds, 1) }
	out := &adminv1.RouterState{Model: in.Model, Os: in.OS, App: in.App, Acts: in.Acts, MemMb: int32(in.MemMB), MemFreeMb: int32(in.MemFreeMB),
		Vpn: in.VPN, Protocol: in.Protocol, KillSwitch: in.KillSwitch, NetClosed: in.NetClosed, Via: in.Via}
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

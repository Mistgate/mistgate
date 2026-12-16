//go:build !js

package nodecheck

import (
	"log/slog"
	"net/http"
	"time"

	"connectrpc.com/connect"
	"github.com/mistgate/mistgate/gen/mistgate/nodecheck/v1/nodecheckv1connect"
	"github.com/mistgate/mistgate/internal/panel/fleet"
	"github.com/mistgate/mistgate/internal/panel/store"
)

type Service struct {
	st  *store.Store
	fl  *fleet.Fleet
	log *slog.Logger
	now func() time.Time
	nodecheckv1connect.UnimplementedNodeCheckServiceHandler
}

func New(st *store.Store, fl *fleet.Fleet, log *slog.Logger, now func() time.Time) *Service {
	return &Service{st: st, fl: fl, log: log, now: now}
}

func (s *Service) Handler(opts ...connect.HandlerOption) (string, http.Handler) {
	return nodecheckv1connect.NewNodeCheckServiceHandler(s, append([]connect.HandlerOption{connect.WithReadMaxBytes(16 << 10)}, opts...)...)
}

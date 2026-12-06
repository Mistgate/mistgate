package agentlink

import "context"

type tunnelHostKey struct{}

// WithTunnelHost records the subscription domain that carried a verified agent request.
func WithTunnelHost(ctx context.Context, host string) context.Context {
	return context.WithValue(ctx, tunnelHostKey{}, host)
}

// TunnelHost returns the subscription domain that carried the agent request, or empty for a direct connection.
func TunnelHost(ctx context.Context) string {
	host, _ := ctx.Value(tunnelHostKey{}).(string)
	return host
}

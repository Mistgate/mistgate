//go:build !js

package httpserver

import "github.com/mistgate/mistgate/internal/panel/auth"

func init() {
	// SSH preparation, repair and cleanup can outlive the admin listener's write timeout.
	longUnary[auth.SubHostMoveProcedure] = true
	longUnary[auth.SubHostRecoverProcedure] = true
	longUnary[auth.SubHostCancelProcedure] = true
}

//go:build !js

package httpserver

import "github.com/mistgate/mistgate/internal/panel/auth"

func init() {
	// SSH preparation, repair and cleanup (and finish waiting for any of them) can outlive the write timeout.
	longUnary[auth.SubHostMoveProcedure] = true
	longUnary[auth.SubHostRecoverProcedure] = true
	longUnary[auth.SubHostCancelProcedure] = true
	longUnary[auth.SubHostFinishProcedure] = true
}

//go:build !js

package auth

// The NodeCheckService (proto/mistgate/nodecheck/v1) is a package of its own, VPS only, so the Cloudflare edition does not link its
// messages; its procedures are named here by path, and a test compares them with the generated names. The six Get procedures
// read what the checks stored: the read level and the direct token access of an API token or the MCP. Starting a check
// (RunNodeCheck) is the owner's in the admin UI and closed to API tokens (no tokenProcedures line): it sends traffic from a node
// and the owner reads the pause between runs.
const (
	NodeCheckGetIPRegionProcedure    = "/mistgate.nodecheck.v1.NodeCheckService/GetIpRegion"
	NodeCheckGetSiteAccessProcedure  = "/mistgate.nodecheck.v1.NodeCheckService/GetSiteAccess"
	NodeCheckGetTSPUMatrixProcedure  = "/mistgate.nodecheck.v1.NodeCheckService/GetTspuMatrix"
	NodeCheckGetLatencyMapProcedure  = "/mistgate.nodecheck.v1.NodeCheckService/GetLatencyMap"
	NodeCheckGetFleetChecksProcedure = "/mistgate.nodecheck.v1.NodeCheckService/GetFleetChecks"
	NodeCheckGetNodeSpeedProcedure   = "/mistgate.nodecheck.v1.NodeCheckService/GetNodeSpeed"
	NodeCheckRunProcedure            = "/mistgate.nodecheck.v1.NodeCheckService/RunNodeCheck"
)

func init() {
	for _, p := range []string{NodeCheckGetIPRegionProcedure, NodeCheckGetSiteAccessProcedure, NodeCheckGetTSPUMatrixProcedure, NodeCheckGetLatencyMapProcedure, NodeCheckGetFleetChecksProcedure, NodeCheckGetNodeSpeedProcedure} {
		procedureLevels[p] = levelRead
		tokenProcedures[p] = TokenAccessDirect
	}
	procedureLevels[NodeCheckRunProcedure] = levelOwner
}

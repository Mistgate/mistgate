//go:build !js

package auth

// The NodeCheckService (proto/mistgate/nodecheck/v1) is a package of its own, VPS only, so the Cloudflare edition does not link its
// messages; its procedures are named here by path, and a test compares them with the generated names. The six Get procedures
// read what the checks stored: the read level and the direct token access of an API token or the MCP. Starting a check
// (RunNodeCheck) is the owner's in the admin UI and closed to API tokens (no tokenProcedures line): it sends traffic from a node
// and the owner reads the pause between runs.
//
// The switches of the external services the checks call (GetCheckSources, SetCheckSource): reading them is the same as the other
// reads (the names of public services and the owner's switch, no address). Switching one is the owner's and changes what every node
// sends out, so a token reaches it only inside the approved plan of node_check_source (TokenAccessApproved and the grant below),
// never directly; there is no step-up, since it is undone with one more switch and sends nothing to a node by itself.
const (
	NodeCheckGetIPRegionProcedure    = "/mistgate.nodecheck.v1.NodeCheckService/GetIpRegion"
	NodeCheckGetSiteAccessProcedure  = "/mistgate.nodecheck.v1.NodeCheckService/GetSiteAccess"
	NodeCheckGetTSPUMatrixProcedure  = "/mistgate.nodecheck.v1.NodeCheckService/GetTspuMatrix"
	NodeCheckGetLatencyMapProcedure  = "/mistgate.nodecheck.v1.NodeCheckService/GetLatencyMap"
	NodeCheckGetFleetChecksProcedure = "/mistgate.nodecheck.v1.NodeCheckService/GetFleetChecks"
	NodeCheckGetNodeSpeedProcedure   = "/mistgate.nodecheck.v1.NodeCheckService/GetNodeSpeed"
	NodeCheckRunProcedure            = "/mistgate.nodecheck.v1.NodeCheckService/RunNodeCheck"
	NodeCheckGetSourcesProcedure     = "/mistgate.nodecheck.v1.NodeCheckService/GetCheckSources"
	NodeCheckSetSourceProcedure      = "/mistgate.nodecheck.v1.NodeCheckService/SetCheckSource"
)

func init() {
	for _, p := range []string{NodeCheckGetIPRegionProcedure, NodeCheckGetSiteAccessProcedure, NodeCheckGetTSPUMatrixProcedure, NodeCheckGetLatencyMapProcedure, NodeCheckGetFleetChecksProcedure, NodeCheckGetNodeSpeedProcedure, NodeCheckGetSourcesProcedure} {
		procedureLevels[p] = levelRead
		tokenProcedures[p] = TokenAccessDirect
	}
	procedureLevels[NodeCheckRunProcedure] = levelOwner
	procedureLevels[NodeCheckSetSourceProcedure] = levelOwner
	tokenProcedures[NodeCheckSetSourceProcedure] = TokenAccessApproved
	grantProcedures["node_check_source"] = []string{NodeCheckSetSourceProcedure}
}

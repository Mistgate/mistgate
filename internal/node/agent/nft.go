package agent

import (
	"context"
	"strings"

	pb "github.com/mistgate/mistgate/gen/mistgate/agent/v1"
	"github.com/mistgate/mistgate/internal/node/hostctl"
	"github.com/mistgate/mistgate/internal/node/nftmissing"
)

// A server without the nft command (a cloud image of Debian 13 ships without the nftables package) fails every firewall
// step of the agent at every sweep: the SSH guard, port hopping, WARP routing, the UDP delivery check. The agent says it
// once when it finds out, in the log and as the node event nft_missing, and once when nft works again (nft_restored).
// It needs no restart for that: every call looks the command up again, and the sweep retries the steps that failed.

// nftNote records the failure of a firewall step. It returns err without the missing-nft part: nil when that was all,
// and the whole of err when nft was not the cause, so the caller still logs what is left.
func (a *Agent) nftNote(err error) error {
	if !nftmissing.Is(err) {
		return err
	}
	if a.nft.Appeared() {
		a.log.Warn("nft is not installed on this server: the SSH guard, port hopping, WARP routing and the UDP delivery check do not work until the nftables package is installed",
			"code", "nft_missing")
		a.event(pb.Severity_SEVERITY_WARNING, "nft_missing", "", nil)
	}
	return nftmissing.Rest(err)
}

// restoreTables runs at the start of a sweep: a table that something else on the server removed (a reload of the host's own
// firewall starts with "flush ruleset") is put back by this sweep instead of being remembered as installed. A step that
// cannot be done again fails as it would the first time: a tunnel without its table is not run.
func (a *Agent) restoreTables(ctx context.Context) {
	r, ok := a.host.(hostctl.TableRestorer)
	if !ok {
		return
	}
	gone, err := r.RestoreTables(ctx)
	// said once while every look finds the same tables gone: something that removes them all the time, or nft refusing them
	if tables := strings.Join(gone, " "); tables != a.tablesGone {
		if a.tablesGone = tables; tables != "" {
			a.log.Warn("the agent's nftables tables were removed by something else on this server; putting them back",
				"code", "nft_tables_gone", "tables", tables)
		}
	}
	msg := ""
	if err = a.nftNote(err); err != nil {
		msg = shortMsg(err)
		if msg != a.restoreErr {
			a.log.Error("the agent's nftables tables could not be checked or put back", "code", "nft_tables_restore_failed", "err", err)
		}
	}
	a.restoreErr = msg
}

// nftOK is called when a firewall step went through: it ends a run of nft_missing.
func (a *Agent) nftOK() {
	if a.nft.Gone() {
		a.log.Info("nft is available again; the firewall steps that were waiting for it are done", "code", "nft_restored")
		a.event(pb.Severity_SEVERITY_INFO, "nft_restored", "", nil)
	}
}

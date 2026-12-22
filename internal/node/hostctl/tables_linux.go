//go:build linux

package hostctl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/mistgate/mistgate/internal/node/nftmissing"
)

var _ TableRestorer = (*linuxHost)(nil)

// RestoreTables implements TableRestorer. It lists the kernel's tables once and compares them with what this process has
// installed. The SSH guard and hop table is put back here; for the others the memory of having installed them is dropped, so
// the next SetTunnels, SetTunnelDNS and SetRelays install them again, and report it if they cannot. The WARP and torrent
// guard tables are checked by their own owners. With nothing installed, nft is not run at all.
func (h *linuxHost) RestoreTables(ctx context.Context) ([]string, error) {
	h.fw.Lock()
	fw := h.fwInstalled
	h.fw.Unlock()
	h.tun.mu.Lock()
	tun := h.tun.applied && len(h.tun.set) > 0
	dns := h.tun.dnsErr == nil && strings.Contains(h.tun.dns, "dnat")
	h.tun.mu.Unlock()
	h.rly.mu.Lock()
	rly := h.rly.applied && len(h.rly.set) > 0
	h.rly.mu.Unlock()
	if !fw && !tun && !dns && !rly {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, firewallCmdTimeout) // it runs in every sweep: a hung nft must not stall the worker
	defer cancel()
	out, err := h.run(ctx, "", "nft", "list", "tables")
	if err != nil {
		var ee *exec.Error
		if errors.As(err, &ee) {
			return nil, fmt.Errorf("%w: %w", nftmissing.ErrMissing, err)
		}
		return nil, fmt.Errorf("nft list tables: %w: %s", err, bytes.TrimSpace(out))
	}
	have := map[string]bool{}
	for line := range strings.SplitSeq(string(out), "\n") {
		if f := strings.Fields(line); len(f) == 3 && f[0] == "table" && f[1] == nftFamily {
			have[f[2]] = true
		}
	}
	var gone []string
	if tun && !have[NftTunnelTable] {
		gone = append(gone, NftTunnelTable)
		h.tun.mu.Lock()
		h.tun.applied = false
		h.tun.mu.Unlock()
	}
	if dns && !have[NftTunnelDNSTable] {
		gone = append(gone, NftTunnelDNSTable)
		h.tun.mu.Lock()
		h.tun.dns = ""
		h.tun.mu.Unlock()
	}
	if rly && !have[NftRelayTable] {
		gone = append(gone, NftRelayTable)
		h.rly.mu.Lock()
		h.rly.applied = false
		h.rly.mu.Unlock()
	}
	if fw && !have[NftTable] {
		gone = append(gone, NftTable)
		h.fw.Lock()
		err = h.applyFirewall(ctx)
		h.fw.Unlock()
		if err != nil {
			return gone, fmt.Errorf("put table %s back: %w", NftTable, err)
		}
	}
	return gone, nil
}

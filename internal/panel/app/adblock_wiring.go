//go:build !js

package app

import (
	"context"
	"path/filepath"
	"slices"

	"github.com/mistgate/mistgate/internal/agentcap"
	"github.com/mistgate/mistgate/internal/panel/adblock"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/update"
)

// addAdblock runs the ad block lists with the other background jobs: the panel downloads them while a node can use them,
// builds one list and serves it to the nodes, whose settings then name its digest.
func (k *core) addAdblock() {
	if k.c.DataDir == "" {
		return
	}
	cfg := adblockConfig(k.st, k.upd, k.fl)
	cfg.Dir = filepath.Join(k.c.DataDir, "adblock")
	cfg.OwnNames, cfg.Now, cfg.Log = k.acc.OwnHosts, k.c.Clock, k.log
	svc := adblock.New(cfg)
	k.c.BackgroundStarters = append(k.c.BackgroundStarters, BackgroundJob{Name: "adblock-lists", Run: svc.Run})
}

// adblockConfig is what ties the lists to the nodes: whether any can use them and where a built list goes.
func adblockConfig(st *store.Store, upd interface{ SetDataFile(string, []byte) }, fl interface{ StateChanged() }) adblock.Config {
	return adblock.Config{
		// A node uses the list with the resolver on and an agent that blocks: for older agents nothing is downloaded.
		Needed: func(ctx context.Context) (bool, error) {
			nodes, err := st.Nodes(ctx, false)
			return slices.ContainsFunc(nodes, func(n store.NodeRow) bool {
				return n.NodeResolver && store.CapabilityPresent(n.AgentCaps, agentcap.ResolverBlock)
			}), err
		},
		Publish: func(list []byte) {
			upd.SetDataFile(update.BlocklistFile, list) // the fleet reads the digest from here
			fl.StateChanged()
		},
	}
}

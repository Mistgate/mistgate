//go:build !js

package app

import (
	"context"
	"path/filepath"
	"slices"

	"github.com/mistgate/mistgate/internal/panel/adblock"
	"github.com/mistgate/mistgate/internal/panel/store"
	"github.com/mistgate/mistgate/internal/panel/update"
)

// addAdblock runs the ad block lists with the other background jobs: the panel downloads them while a node has the resolver
// on, builds one list and serves it to the nodes, whose settings then name its digest.
func (k *core) addAdblock() {
	if k.c.DataDir == "" {
		return
	}
	svc := adblock.New(adblock.Config{
		Dir: filepath.Join(k.c.DataDir, "adblock"),
		Needed: func(ctx context.Context) (bool, error) {
			nodes, err := k.st.Nodes(ctx, false)
			return slices.ContainsFunc(nodes, func(n store.NodeRow) bool { return n.NodeResolver }), err
		},
		OwnNames: k.acc.OwnHosts,
		Publish: func(list []byte) {
			k.upd.SetDataFile(update.BlocklistFile, list) // the fleet reads the digest from here
			k.fl.StateChanged()
		},
		Now: k.c.Clock,
		Log: k.log,
	})
	k.c.BackgroundStarters = append(k.c.BackgroundStarters, BackgroundJob{Name: "adblock-lists", Run: svc.Run})
}

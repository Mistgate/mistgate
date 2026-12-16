package app

import (
	"github.com/mistgate/mistgate/internal/buildinfo"
	"github.com/mistgate/mistgate/internal/panel/subs"
	"github.com/mistgate/mistgate/internal/panel/update"
)

// pageFeeds gives the user page what only the running panel knows: its release notes (up to the version it runs, as short text) and, on
// the VPS, what the node checks say of the nodes. The page never gets the checks' own service, only the neutral reader.
func (k *core) pageFeeds(cfg *subs.Config) {
	if k.panelNotes != nil {
		cfg.Releases = func() []subs.Release {
			var out []subs.Release
			for _, n := range update.NotesUpTo(k.panelNotes(), buildinfo.Version) {
				out = append(out, subs.Release{Version: n.Version, PublishedUnix: n.PublishedUnix, En: n.En, Ru: n.Ru, Zh: n.Zh})
			}
			return out
		}
	}
	if k.ncReach != nil {
		cfg.Reach = k.ncReach
	}
}

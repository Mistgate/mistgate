//go:build !js

package app

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mistgate/mistgate/internal/panel/mirror"
	"github.com/mistgate/mistgate/internal/subclient"
)

// The assembled panel, on the VPS and in the public Worker of the edge, trusts the pass of a node chosen as a mirror.
func TestAssembledPanelTrustsAMirrorPass(t *testing.T) {
	for name, c := range map[string]struct {
		edge  bool
		build func(Config) (*Panel, error)
	}{
		"vps":         {false, Build},
		"edge public": {true, BuildPublic},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := roleConfig(t, &edgeTickRemote{})
			if !c.edge {
				cfg.Remote = nil
			}
			whole, err := Build(cfg)
			if err != nil {
				t.Fatal(err)
			}
			nodeID := addSilentNodeA(t, whole, time.Now().UTC())
			if _, err := whole.Store.W.ExecContext(context.Background(), `INSERT INTO sub_mirror (node_id, created_at) VALUES (?, 7)`, nodeID); err != nil {
				t.Fatal(err)
			}
			if c.edge {
				cfg.Auth = nil
			}
			p, err := c.build(cfg)
			if err != nil {
				t.Fatal(err)
			}
			for createdAt, want := range map[int64]string{7: subclient.MirrorDecoy, 8: ""} {
				req := httptest.NewRequest("GET", "https://example.com"+roleSubPrefix+strings.Repeat("a", 43), nil)
				req.Header.Set(subclient.MirrorHeader, nodeID+" "+mirror.PassSecret(cfg.Vault.Derive(mirror.PassKeyLabel), nodeID, createdAt))
				req.Header.Set(subclient.MirrorClientHeader, "203.0.113.5")
				rec := httptest.NewRecorder()
				p.Handler.ServeHTTP(rec, req)
				if got := rec.Header().Get(subclient.MirrorHeader); rec.Code != 404 || got != want {
					t.Errorf("secret of %d: %d, mark %q, want %q", createdAt, rec.Code, got, want)
				}
			}
		})
	}
}

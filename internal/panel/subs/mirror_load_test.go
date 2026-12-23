package subs

import (
	"context"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/internal/panel/access"
	"github.com/mistgate/mistgate/internal/panel/mirror"
	"github.com/mistgate/mistgate/internal/panel/subsettings"
	"github.com/mistgate/mistgate/internal/plugin"
)

type mirrorBodies []string

func (m *mirrorBodies) Save(_ context.Context, v mirror.View) error {
	*m = append(*m, string(v.Answer.Body))
	return nil
}

// Happ shows the load of a node in its server's name. A snapshot has none: it would be a new one at every fetch.
func TestMirrorLeavesTheLoadOut(t *testing.T) {
	var kept mirrorBodies
	r := newRig(t, func(c *Config) {
		c.Mirror, c.MinInterval, c.MaxPerHour = &kept, -1, -1
		c.AfterResponse = func(work func()) { work() }
	})
	answers := map[string]bool{}
	for _, load := range []int{12, 64} {
		v := r.src.valid[tokA]
		v.Mirrored = true
		v.Servers = []access.SubServer{{URI: v.Lines[0], Node: "de1", Profile: "hy2", LoadPercent: &load}}
		r.src.valid[tokA] = v
		req := httptest.NewRequest("GET", "/"+tokA, nil)
		req.Header.Set("User-Agent", "Happ/3.0")
		rec := httptest.NewRecorder()
		r.h.ServeHTTP(rec, req)
		answers[rec.Body.String()] = true
		if v.Servers[0].LoadPercent == nil {
			t.Fatal("the shared view was changed")
		}
	}
	if len(answers) != 2 || len(kept) != 2 || kept[0] != kept[1] {
		t.Fatalf("%d different answers and the snapshots %q; want 2 answers and the same snapshot", len(answers), kept)
	}
}

// An answer that could not be rendered is no snapshot. The filter of the template runs out of its time on the second name only.
func TestMirrorKeepsNoError(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("regexp2 has no deadline in WebAssembly")
	}
	var kept mirrorBodies
	r := newRig(t, func(c *Config) {
		c.Mirror, c.AfterResponse = &kept, func(work func()) { work() }
	})
	h := r.h.(*handler)
	req := httptest.NewRequest("GET", "/"+tokA, nil)
	set := subsettings.Defaults()
	set.ServerNameTemplate = "{node}"
	set.MihomoTemplates = []*adminv1.MihomoTemplate{{Name: "ordered", GroupIds: []string{"grp"}, Yaml: `proxy-groups:
  - {name: Pick, type: select, mistgate-ordered-proxies: true, filter: '^(b|bb)+$'}
rules: ['MATCH,Pick']
`}}
	for _, node := range []string{"bb", strings.Repeat("b", 64) + "!"} {
		line := "- {name: x, type: hysteria2, server: de1.example.com, port: 443, password: x}"
		v := access.SubView{Status: access.StatusActive, Mirrored: true, GroupID: "grp", Lines: []string{line}, Servers: []access.SubServer{{URI: line, Node: node}}}
		h.keepForMirrors(req, tokA, v, set, adminv1.SubFormat_SUB_FORMAT_MIHOMO_YAML, plugin.FormatMihomo, access.DeviceHint{}, time.Now())
		if len(kept) != 1 || !strings.Contains(kept[0], "name: Pick") {
			t.Fatalf("%s: %d snapshots, want the first one only: %q", node, len(kept), kept)
		}
	}
}

package subs

import (
	"io/fs"
	"testing"

	"github.com/mistgate/mistgate/web"
)

// The page the web build produces (when it has been built) has the shape the server relies on: one marker,
// one inline module script, nothing external; and it stays inside the size budget. The budget is ours, no browser or
// server asks for it: 512000 bytes before gzip. It was 486491 (the first release's page and a quarter) until the
// person's own WireGuard keys came: 16 KB of code, styles and words in five languages, 4 KB of them after gzip.
func TestBuiltUserPageHasTheExpectedShape(t *testing.T) {
	raw, err := fs.ReadFile(web.Dist(), pageFile)
	if err != nil {
		t.Skip("web/dist/sub.html is not built (cd web && pnpm build)")
	}
	p, err := loadPage(web.Dist())
	if err != nil {
		t.Fatalf("the built page is not usable: %v", err)
	}
	if p.hash == "" || len(raw) == 0 {
		t.Fatal("empty hash or page")
	}
	if len(raw) > 512000 {
		t.Errorf("sub.html is %d bytes before gzip", len(raw))
	}
}

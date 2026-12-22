package vendorcheck

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"
)

const (
	connectPath = "connectrpc.com/connect"
	connectDir  = "../../third_party/connect"
)

// requiredVersion is the version of a module that go.mod requires.
func requiredVersion(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	mod, err := modfile.Parse("go.mod", data, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range mod.Require {
		if r.Mod.Path == path {
			return r.Mod.Version
		}
	}
	t.Fatal(path + " is not required by go.mod")
	return ""
}

// The go.mod `replace` sends these modules to their copy in third_party whatever version is required, so a bump would go on
// building the old copy (and the panel would show the new number of Hysteria, see internal/enginever).
func TestVendoredVersionMatchesGoMod(t *testing.T) {
	for path, dir := range map[string]string{connectPath: connectDir, "github.com/apernet/hysteria/core/v2": "../../third_party/hysteria-core"} {
		doc, err := os.ReadFile(filepath.Join(dir, "MISTGATE.md"))
		if err != nil {
			t.Fatal(err)
		}
		m := regexp.MustCompile(`\*\*(v[0-9][^*]*)\*\*`).FindSubmatch(doc)
		if m == nil {
			t.Fatalf("%s/MISTGATE.md does not name the version it is a copy of (**vX.Y.Z**)", dir)
		}
		if got, want := string(m[1]), requiredVersion(t, path); got != want {
			t.Errorf("go.mod requires %s %s, but %s is a copy of %s: re-vendor it (its MISTGATE.md says how)", path, want, dir, got)
		}
	}
}

// The parts of a patched file that MISTGATE.md says are ours: from the first marker up to the second (or to the end of the file).
// Everything outside them, and the "Modified by" line under the licence header, must be upstream's.
var connectPatched = map[string]struct{ from, to string }{
	"handler.go": {"func NewUnaryHandler[Req, Res any](", "// NewUnaryHandlerSimple constructs"},
	"connect.go": {"func receiveUnaryResponse[T any](", ""},
}

const connectModifiedLine = "// Modified by Mistgate: see MISTGATE.md in this directory (the marked parts of this file).\n\n"

func cutConnect(t *testing.T, name, text string, ours bool) string {
	t.Helper()
	if ours {
		if strings.Count(text, connectModifiedLine) != 1 {
			t.Errorf("%s does not carry the \"Modified by Mistgate\" line exactly once", name)
		}
		text = strings.Replace(text, connectModifiedLine, "", 1)
	}
	r := connectPatched[name]
	a := strings.Index(text, r.from)
	if a < 0 {
		t.Fatalf("%s: the start of the patched part (%q) is missing", name, r.from)
	}
	b := len(text)
	if r.to != "" {
		if b = strings.Index(text, r.to); b < a {
			t.Fatalf("%s: the end of the patched part (%q) is missing", name, r.to)
		}
	}
	return text[:a] + text[b:]
}

// The copy differs from upstream in the Go module cache by the two patched parts and its own MISTGATE.md, and holds every
// root file of upstream (a file added by a new version must not go missing).
func TestVendoredConnectIsUpstreamPlusThePatch(t *testing.T) {
	version := requiredVersion(t, connectPath)
	out, err := exec.Command("go", "mod", "download", "-json", connectPath+"@"+version).Output()
	if err != nil {
		t.Skipf("the upstream module %s@%s is not in the module cache and could not be downloaded: %v", connectPath, version, err)
	}
	var info struct{ Dir string }
	if err := json.Unmarshal(out, &info); err != nil || info.Dir == "" {
		t.Skipf("go mod download printed no directory for %s@%s", connectPath, version)
	}
	err = filepath.WalkDir(connectDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(connectDir, path)
		rel = filepath.ToSlash(rel)
		if rel == "MISTGATE.md" {
			return nil
		}
		got, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		want, err := os.ReadFile(filepath.Join(info.Dir, filepath.FromSlash(rel)))
		if err != nil {
			t.Errorf("%s is not in upstream %s: %v", rel, version, err)
			return nil
		}
		g, w := string(got), string(want)
		if _, patched := connectPatched[rel]; patched {
			g, w = cutConnect(t, rel, g, true), cutConnect(t, rel, w, false)
		}
		if g != w {
			t.Errorf("%s differs from upstream %s beyond the declared patch", rel, version)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(info.Dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if _, err := os.Stat(filepath.Join(connectDir, name)); err != nil {
			t.Errorf("upstream file %s is missing from third_party/connect", name)
		}
	}
}

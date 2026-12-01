package vendorcheck

import (
	"os"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"

	mgdns "masterdnsvpn-go"
)

const (
	masterDNSPath     = "masterdnsvpn-go"
	masterDNSForkPath = "github.com/Mistgate/MasterDnsVPN"
)

// MasterDnsVPN is built from our public fork (upstream plus the commits of its branch mistgate) through a `replace`, which holds
// whatever version `require` names, so raising the require alone would go on building the old fork without a word. The fork's base
// is named twice: in the comment above the replace, and in mgdns.Version, which the fork sets to the upstream commit it is based
// on. Both must be the commit the required pseudo-version ends with. The pseudo-version of the replace must name a commit of the
// fork (a version of its branch mistgate), never a branch or a tag that moves.
func TestMasterDNSForkIsBasedOnRequiredVersion(t *testing.T) {
	data, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	mod, err := modfile.Parse("go.mod", data, nil)
	if err != nil {
		t.Fatal(err)
	}

	var required string
	for _, r := range mod.Require {
		if r.Mod.Path == masterDNSPath {
			required = r.Mod.Version
		}
	}
	if required == "" {
		t.Fatal(masterDNSPath + " is not required by go.mod")
	}
	rev, err := module.PseudoVersionRev(required)
	if err != nil {
		t.Fatalf("go.mod requires %s %s, which is not a pseudo-version, so it names no upstream commit to compare the fork with: %v", masterDNSPath, required, err)
	}

	var rep *modfile.Replace
	for _, r := range mod.Replace {
		if r.Old.Path == masterDNSPath {
			rep = r
		}
	}
	if rep == nil {
		t.Fatalf("go.mod has no replace for %s: the dnstunnel engine needs the facade of the fork %s", masterDNSPath, masterDNSForkPath)
	}
	if rep.New.Path != masterDNSForkPath || !module.IsPseudoVersion(rep.New.Version) {
		t.Fatalf("go.mod replaces %s with %s %s, want a pseudo-version (a commit of its branch mistgate) of %s", masterDNSPath, rep.New.Path, rep.New.Version, masterDNSForkPath)
	}

	var comment []string
	for _, c := range rep.Syntax.Comments.Before {
		comment = append(comment, c.Token)
	}
	if !strings.Contains(strings.Join(comment, "\n"), rev) {
		t.Fatalf("go.mod requires %s %s (upstream commit %s), but the comment above the replace does not name that commit as the base of the fork. "+
			"If you raised the require: merge the new upstream version into the fork, point the replace at the new fork commit and name the new upstream commit in the comment "+
			"(see \"Merging newer upstream revisions\" in MISTGATE.md of https://%s). If the comment is only out of date, fix the comment", masterDNSPath, required, rev, masterDNSForkPath)
	}
	if !strings.HasPrefix(mgdns.Version, rev) {
		t.Fatalf("the fork the replace points at is based on upstream commit %s (mgdns.Version), but go.mod requires %s (commit %s): "+
			"the require and the fork must name the same upstream commit", mgdns.Version, required, rev)
	}
}

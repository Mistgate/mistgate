#!/usr/bin/env bash
# govulncheck knows a module by its path and version. A module that go.mod replaces with a directory or a fork has neither
# in the built binary, so "govulncheck ./..." says nothing of it. This asks about the upstream path and version that the
# require line names, by module: any known finding there fails, called or not. Usage: govulncheck-replaced.sh [go.mod]
set -euo pipefail

gomod=${1:-go.mod}
govulncheck=golang.org/x/vuln/cmd/govulncheck@v1.8.0

# "path@version" of every replaced module that can be required by its path. A path without a dot in its first element
# (masterdnsvpn-go) cannot be fetched, and the database has no name for it: it is only announced.
mods=$(go mod edit -json "$gomod" | jq -r '(.Require | map({(.Path): .Version}) | add) as $v | .Replace[] | .Old.Path | "\(.)@\($v[.])"')
goversion=$(go mod edit -json "$gomod" | jq -r .Go | tr -d '\r')
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
requires=()
asked=()
while IFS= read -r mod; do
  mod=${mod%$'\r'}
  path=${mod%@*}
  if [[ "${path%%/*}" != *.* ]]; then
    echo "not checked: $mod (no module path the database could name)"
    continue
  fi
  requires+=("-require=$mod")
  asked+=("$mod")
done <<<"$mods"
[[ ${#requires[@]} -gt 0 ]] || { echo "no replaced module to check"; exit 0; }

GOBIN="$work" go install "$govulncheck"
cd "$work"
go mod init replaced-modules >/dev/null 2>&1
go mod edit -go="$goversion" "${requires[@]}"
# govulncheck lists the modules of the packages it loads, so one package of each is imported; which one does not matter to
# a scan by module
printf 'package replaced\n' >replaced.go
for mod in "${asked[@]}"; do
  pkg=$(GOFLAGS=-mod=mod go list -e -f '{{if and .GoFiles (ne .Name "main")}}{{.ImportPath}}{{end}}' "${mod%@*}/..." |
    tr -d '\r' | grep -v -e '^$' -e /internal | head -n 1 || true)
  [[ -n "$pkg" ]] || { echo "no package to import from $mod" >&2; exit 1; }
  printf 'import _ "%s"\n' "$pkg" >>replaced.go
done
go mod tidy
"$work/govulncheck" -scan module -format json >vuln.json

# a module the scan did not list at its version was not asked about
for mod in "${asked[@]}"; do
  jq -es --arg mod "$mod" '[.[] | .SBOM? // empty | .modules[] | "\(.path)@\(.version)"] | index($mod)' vuln.json >/dev/null ||
    { echo "govulncheck did not scan $mod" >&2; exit 1; }
done
found=$(jq -rs '($ARGS.positional | map(split("@")[0])) as $asked
  | [.[] | .finding? // empty | .trace[0] as $t | select($asked | index($t.module))
     | "\(.osv) \($t.module) \($t.version), fixed in \(.fixed_version // "no version yet")"] | unique[]' vuln.json --args "${asked[@]}")
if [[ -n "$found" ]]; then
  echo "$found" >&2
  exit 1
fi
echo "no known finding in: ${asked[*]}"

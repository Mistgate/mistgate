#!/usr/bin/env bash
# ci-code-changed.sh <base> <head>: "false" when nothing but documentation, pictures and the videos' sources differs, else "true"
# (ci.yml skips the Go, web and edge jobs then). A file moved out of the code counts at both of its places. A Go test that starts
# to read docs/ has to be named in the job `docs` of ci.yml, or a pull request of docs alone would not run it.
set -euo pipefail
files=$(git -c core.quotePath=false diff --name-only --no-renames "$1" "$2")
[ -n "$files" ] || { echo true; exit 0; } # nothing to judge by: run everything
if grep -qvE '^(docs/|design/|video/|\.github/assets/|\.github/ISSUE_TEMPLATE/|[^/]+\.md$|llms\.txt$)' <<<"$files"; then echo true; else echo false; fi

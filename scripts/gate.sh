#!/usr/bin/env bash
# The module's gate. It stops at the first check that fails, and names it.
set -euo pipefail

cd "$(dirname "$0")/.."

step() { printf '== %s\n' "$1"; }

# gofmt reads both modules; the other checks run in each.
step "gofmt"
unformatted=$(gofmt -l .)
if [ -n "$unformatted" ]; then
	echo "gofmt lists files that are not formatted:"
	echo "$unformatted"
	exit 1
fi

step "go vet"
go vet ./...

step "staticcheck"
go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...

step "go test -race"
go test -race ./...

# With nothing required, nothing outside the standard library can be imported.
step "go.mod requires and replaces nothing"
mod=$(go mod edit -json)
if grep -Eq '"(Require|Replace)":' <<<"$mod"; then
	echo "go.mod requires or replaces a module, and this module is the standard library only:"
	echo "$mod"
	exit 1
fi

cd analyzers

step "analyzers: go vet"
go vet ./...

step "analyzers: staticcheck"
go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...

step "analyzers: go test -race"
go test -race ./...

step "analyzers: go.mod requires golang.org/x/tools alone, and replaces nothing"
direct=$(go list -m -f '{{if and (not .Main) (not .Indirect)}}{{.Path}}{{end}}' all)
replaced=$(go list -m -f '{{if .Replace}}{{.Path}}{{end}}' all)
if [ "$direct" != "golang.org/x/tools" ] || [ -n "$replaced" ]; then
	echo "analyzers/go.mod must require golang.org/x/tools alone and replace nothing. It requires:"
	echo "$direct"
	[ -z "$replaced" ] || echo "and replaces: $replaced"
	exit 1
fi

# An allow-list, so no HTTP framework or any other module enters the rules unreviewed.
step "analyzers: nothing is imported from outside golang.org/x/tools, x/mod and x/sync"
listed=$(go list -deps -test -f '{{if not .Standard}}{{with .Module}}{{.Path}}{{end}}{{end}}' ./...)
modules=$(awk 'NF' <<<"$listed" | sort -u)
if [ -z "$modules" ]; then
	echo "go list named no module at all, so this check would judge nothing"
	exit 1
fi
outside=$(grep -vxE 'github\.com/script-development/go-packages/analyzers|golang\.org/x/(tools|mod|sync)' <<<"$modules" || true)
if [ -n "$outside" ]; then
	echo "the analyzers import packages from modules outside golang.org/x/tools, x/mod and x/sync:"
	echo "$outside"
	exit 1
fi

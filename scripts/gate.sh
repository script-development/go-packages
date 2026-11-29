#!/usr/bin/env bash
# The module's gate. It stops at the first check that fails, and names it.
set -euo pipefail

cd "$(dirname "$0")/.."

step() { printf '== %s\n' "$1"; }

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
if go mod edit -json | grep -Eq '"(Require|Replace)":'; then
	echo "go.mod requires or replaces a module, and this module is the standard library only:"
	go mod edit -json
	exit 1
fi

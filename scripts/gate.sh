#!/usr/bin/env bash
# The module's gate. It stops at the first check that fails, and names it.
set -euo pipefail

cd "$(dirname "$0")/.."
repo=$PWD

step() { printf '== %s\n' "$1"; }

golangci_lint=v2.15.0

root() {
	cd "$repo"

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

	# Every go test runs with -count=1: CI restores the build cache, and a result replayed from it
	# is not a run.
	step "go test -race"
	go test -race -count=1 ./...

	# With nothing required, nothing outside the standard library can be imported.
	step "go.mod requires and replaces nothing"
	mod=$(go mod edit -json)
	if grep -Eq '"(Require|Replace)":' <<<"$mod"; then
		echo "go.mod requires or replaces a module, and this module is the standard library only:"
		echo "$mod"
		exit 1
	fi
}

mysqltest() {
	cd "$repo/internal/mysqltest"

	step "mysqltest: go vet"
	go vet ./...

	step "mysqltest: staticcheck"
	go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...

	step "mysqltest: go test -race"
	go test -race -count=1 ./...

	step "mysqltest: go.mod requires the root module and github.com/go-sql-driver/mysql alone, and replaces only the root module, with ../.."
	direct=$(go list -m -f '{{if and (not .Main) (not .Indirect)}}{{.Path}}{{end}}' all)
	replaced=$(go list -m -f '{{if .Replace}}{{.Path}} => {{.Replace.Path}}{{end}}' all)
	if [ "$direct" != $'github.com/go-sql-driver/mysql\ngithub.com/script-development/go-packages' ] || [ "$replaced" != "github.com/script-development/go-packages => ../.." ]; then
		echo "internal/mysqltest/go.mod must require the root module and github.com/go-sql-driver/mysql alone, and replace only the root module, with ../.. It requires:"
		echo "$direct"
		echo "and replaces: ${replaced:-nothing}"
		exit 1
	fi

	step "mysqltest: nothing is imported from outside the root module, github.com/go-sql-driver/mysql and filippo.io/edwards25519"
	listed=$(go list -deps -test -f '{{if not .Standard}}{{with .Module}}{{.Path}}{{end}}{{end}}' ./...)
	modules=$(awk 'NF' <<<"$listed" | sort -u)
	if [ -z "$modules" ]; then
		echo "go list named no module at all, so this check would judge nothing"
		exit 1
	fi
	outside=$(grep -vxE 'github\.com/script-development/go-packages(/internal/mysqltest)?|github\.com/go-sql-driver/mysql|filippo\.io/edwards25519' <<<"$modules" || true)
	if [ -n "$outside" ]; then
		echo "the MySQL tests import packages from modules outside the root module, github.com/go-sql-driver/mysql and filippo.io/edwards25519:"
		echo "$outside"
		exit 1
	fi
}

analyzers() {
	cd "$repo/analyzers"

	step "analyzers: go vet"
	go vet -tags parity ./...

	step "analyzers: staticcheck"
	go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 -tags parity ./...

	step "analyzers: go test -race"
	go test -race -count=1 ./...

	step "analyzers: go.mod requires golang.org/x/tools and github.com/golangci/plugin-module-register alone, and replaces nothing"
	direct=$(go list -m -f '{{if and (not .Main) (not .Indirect)}}{{.Path}}{{end}}' all)
	replaced=$(go list -m -f '{{if .Replace}}{{.Path}}{{end}}' all)
	if [ "$direct" != $'github.com/golangci/plugin-module-register\ngolang.org/x/tools' ] || [ -n "$replaced" ]; then
		echo "analyzers/go.mod must require golang.org/x/tools and github.com/golangci/plugin-module-register alone, and replace nothing. It requires:"
		echo "$direct"
		[ -z "$replaced" ] || echo "and replaces: $replaced"
		exit 1
	fi

	# An allow-list, so no HTTP framework or any other module enters the rules unreviewed.
	step "analyzers: nothing is imported from outside golang.org/x/tools, x/mod, x/sync and github.com/golangci/plugin-module-register"
	listed=$(go list -deps -test -f '{{if not .Standard}}{{with .Module}}{{.Path}}{{end}}{{end}}' ./...)
	modules=$(awk 'NF' <<<"$listed" | sort -u)
	if [ -z "$modules" ]; then
		echo "go list named no module at all, so this check would judge nothing"
		exit 1
	fi
	outside=$(grep -vxE 'github\.com/script-development/go-packages/analyzers|golang\.org/x/(tools|mod|sync)|github\.com/golangci/plugin-module-register' <<<"$modules" || true)
	if [ -n "$outside" ]; then
		echo "the analyzers import packages from modules outside golang.org/x/tools, x/mod, x/sync and github.com/golangci/plugin-module-register:"
		echo "$outside"
		exit 1
	fi

	step "analyzers: only the golangci package links github.com/golangci/plugin-module-register"
	linking=$(go list -f '{{.ImportPath}}{{range .Deps}} {{.}}{{end}}' ./... | awk '/ github\.com\/golangci\/plugin-module-register\/register( |$)/ {print $1}')
	if [ "$linking" != "github.com/script-development/go-packages/analyzers/golangci" ]; then
		echo "only analyzers/golangci may link github.com/golangci/plugin-module-register, so containment and the rules build without it. It is linked by:"
		echo "${linking:-no package at all}"
		exit 1
	fi
}

plugins() {
	cd "$repo/analyzers"

	step "analyzers: the plugins report through golangci-lint $golangci_lint what containment reports"
	gcl=$(mktemp -d)
	trap 'rm -rf "$gcl"' EXIT
	cat >"$gcl/.custom-gcl.yml" <<-EOF
	version: $golangci_lint
	destination: $gcl
	plugins:
	  - module: github.com/script-development/go-packages/analyzers
	    import: github.com/script-development/go-packages/analyzers/golangci
	    path: $PWD
	EOF
	(cd "$gcl" && go run "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$golangci_lint" custom)
	CUSTOM_GCL="$gcl/custom-gcl" go test -tags parity -count=1 ./golangci
}

if [ $# -eq 0 ]; then
	root
	mysqltest
	analyzers
	plugins
elif [ $# -eq 1 ] && [[ $1 =~ ^(root|mysqltest|analyzers|plugins)$ ]]; then
	"$1"
else
	echo "usage: scripts/gate.sh [root|mysqltest|analyzers|plugins]" >&2
	exit 2
fi

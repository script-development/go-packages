// Command containment runs the six rules on the packages it is given. Each rule's settings are its
// flags: -layers.table names the layer table, and -environment.allow and -transactions.allow list
// packages. A run fails when a path in a setting names no package of the main module of the
// directory it runs in. An app runs it from its gate, as a tool or with go run, or as go vet -vettool.
package main

import (
	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/multichecker"

	"github.com/script-development/go-packages/analyzers/environment"
	"github.com/script-development/go-packages/analyzers/httptimeouts"
	"github.com/script-development/go-packages/analyzers/layers"
	"github.com/script-development/go-packages/analyzers/printing"
	"github.com/script-development/go-packages/analyzers/subtests"
	"github.com/script-development/go-packages/analyzers/transactions"
)

func main() {
	analyzers := []*analysis.Analyzer{
		layers.Analyzer,
		environment.Analyzer,
		httptimeouts.Analyzer,
		transactions.Analyzer,
		printing.Analyzer,
		subtests.Analyzer,
	}
	guard(analyzers, goList)
	multichecker.Main(analyzers...)
}

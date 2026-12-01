// Command containment runs the rules on the packages it is given. Each rule's settings are its
// flags, as -layers.table or -txonly.package, and a rule whose required setting is empty fails the
// run. A rule an app doesn't use is turned off by its name, as -txonly=false. An app runs it from
// its gate, as a tool or with go run, or as go vet -vettool.
package main

import (
	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/multichecker"

	"github.com/script-development/go-packages/analyzers/actionshape"
	"github.com/script-development/go-packages/analyzers/dtoshape"
	"github.com/script-development/go-packages/analyzers/environment"
	"github.com/script-development/go-packages/analyzers/httptimeouts"
	"github.com/script-development/go-packages/analyzers/intenum"
	"github.com/script-development/go-packages/analyzers/layers"
	"github.com/script-development/go-packages/analyzers/printing"
	"github.com/script-development/go-packages/analyzers/rawsql"
	"github.com/script-development/go-packages/analyzers/subtests"
	"github.com/script-development/go-packages/analyzers/transactions"
	"github.com/script-development/go-packages/analyzers/txonly"
)

func main() {
	analyzers := []*analysis.Analyzer{
		layers.Analyzer,
		environment.Analyzer,
		httptimeouts.Analyzer,
		transactions.Analyzer,
		printing.Analyzer,
		subtests.Analyzer,
		actionshape.Analyzer,
		dtoshape.Analyzer,
		intenum.Analyzer,
		rawsql.Analyzer,
		txonly.Analyzer,
	}
	guard(analyzers, goList)
	multichecker.Main(analyzers...)
}

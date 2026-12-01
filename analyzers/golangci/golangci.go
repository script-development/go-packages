// Package golangci registers actionshape, dtoshape, intenum, rawsql and txonly as golangci-lint
// module plugins. A linter's settings in golangci-lint's config are its rule's Settings, keyed by
// the names of its containment flags.
package golangci

import (
	"github.com/golangci/plugin-module-register/register"
	"golang.org/x/tools/go/analysis"

	"github.com/script-development/go-packages/analyzers/actionshape"
	"github.com/script-development/go-packages/analyzers/dtoshape"
	"github.com/script-development/go-packages/analyzers/intenum"
	"github.com/script-development/go-packages/analyzers/rawsql"
	"github.com/script-development/go-packages/analyzers/txonly"
)

func init() {
	add(actionshape.Analyzer.Name, actionshape.New)
	add(dtoshape.Analyzer.Name, dtoshape.New)
	add(intenum.Analyzer.Name, intenum.New)
	add(rawsql.Analyzer.Name, rawsql.New)
	add(txonly.Analyzer.Name, txonly.New)
}

type plugin struct{ analyzer *analysis.Analyzer }

func (p plugin) BuildAnalyzers() ([]*analysis.Analyzer, error) {
	return []*analysis.Analyzer{p.analyzer}, nil
}

func (plugin) GetLoadMode() string { return register.LoadModeTypesInfo }

func add[S any](name string, build func(S) (*analysis.Analyzer, error)) {
	register.Plugin(name, func(conf any) (register.LinterPlugin, error) {
		settings, err := register.DecodeSettings[S](conf)
		if err != nil {
			return nil, err
		}
		analyzer, err := build(settings)
		if err != nil {
			return nil, err
		}

		return plugin{analyzer}, nil
	})
}

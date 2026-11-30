// Package environment reports os.Getenv and os.LookupEnv outside the packages a module names, so
// every setting has one place to look. Test files may read the environment.
package environment

import (
	"go/ast"
	"go/types"

	"golang.org/x/tools/go/analysis"

	"github.com/script-development/go-packages/analyzers/internal/scope"
)

var Analyzer = &analysis.Analyzer{
	Name: "environment",
	Doc:  "reports os.Getenv and os.LookupEnv outside the packages that may read the environment",
	Run:  run,
}

var allowed scope.Packages

func init() {
	Analyzer.Flags.Var(&allowed, "allow", "comma-separated import paths of the packages that may read the environment")
}

func run(pass *analysis.Pass) (any, error) {
	path := scope.Path(pass)
	if path == "" || allowed.Contains(path) {
		return nil, nil
	}
	for _, f := range pass.Files {
		if scope.IsTest(pass, f) {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok {
				return true
			}
			fn, ok := pass.TypesInfo.Uses[id].(*types.Func)
			if ok && fn.Pkg() != nil && fn.Pkg().Path() == "os" && (fn.Name() == "Getenv" || fn.Name() == "LookupEnv") {
				pass.Reportf(id.Pos(), "os.%s outside the packages that may read the environment", fn.Name())
			}

			return true
		})
	}

	return nil, nil
}

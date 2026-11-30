// Package transactions reports a database/sql transaction begun outside the packages a module names,
// so that one layer owns them. Test files may begin their own.
package transactions

import (
	"go/ast"
	"go/types"

	"golang.org/x/tools/go/analysis"

	"github.com/script-development/go-packages/analyzers/internal/scope"
)

var Analyzer = &analysis.Analyzer{
	Name: "transactions",
	Doc:  "reports database/sql's Begin and BeginTx outside the packages that own transactions",
	Run:  run,
}

var allowed scope.Packages

func init() {
	Analyzer.Flags.Var(&allowed, "allow", "comma-separated import paths of the packages that may begin a transaction")
}

func begins(fn *types.Func) bool {
	if fn.Pkg() == nil || fn.Pkg().Path() != "database/sql" || (fn.Name() != "Begin" && fn.Name() != "BeginTx") {
		return false
	}
	recv := fn.Signature().Recv()
	if recv == nil {
		return false
	}
	ptr, ok := recv.Type().(*types.Pointer)
	if !ok {
		return false
	}
	named, ok := ptr.Elem().(*types.Named)

	return ok && (named.Obj().Name() == "DB" || named.Obj().Name() == "Conn")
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
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if fn, ok := pass.TypesInfo.Uses[sel.Sel].(*types.Func); ok && begins(fn) {
				pass.Reportf(sel.Pos(), "%s outside the packages that own transactions", fn.Name())
			}

			return true
		})
	}

	return nil, nil
}

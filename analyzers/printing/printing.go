// Package printing reports a program writing to its terminal from anywhere but package main:
// everything else logs through the logger it is given. Test files may print.
package printing

import (
	"go/ast"
	"go/types"
	"strings"

	"golang.org/x/tools/go/analysis"

	"github.com/script-development/go-packages/analyzers/internal/scope"
)

var Analyzer = &analysis.Analyzer{
	Name: "printing",
	Doc:  "reports print, println, fmt.Print*, log.Print*, log.Fatal*, log.Panic* and fmt.Fprint* to os.Stdout or os.Stderr outside package main",
	Run:  run,
}

func prints(obj types.Object) bool {
	switch obj := obj.(type) {
	case *types.Builtin:
		return obj.Name() == "print" || obj.Name() == "println"
	case *types.Func:
		if obj.Pkg() == nil || obj.Signature().Recv() != nil {
			return false
		}
		switch obj.Pkg().Path() {
		case "fmt":
			return strings.HasPrefix(obj.Name(), "Print")
		case "log":
			return strings.HasPrefix(obj.Name(), "Print") || strings.HasPrefix(obj.Name(), "Fatal") || strings.HasPrefix(obj.Name(), "Panic")
		}
	}

	return false
}

func name(obj types.Object) string {
	if obj.Pkg() == nil {
		return obj.Name()
	}

	return obj.Pkg().Name() + "." + obj.Name()
}

func terminal(pass *analysis.Pass, e ast.Expr) (string, bool) {
	for {
		conv, ok := ast.Unparen(e).(*ast.CallExpr)
		if !ok || len(conv.Args) != 1 || !pass.TypesInfo.Types[conv.Fun].IsType() {
			break
		}
		e = conv.Args[0]
	}
	var id *ast.Ident
	switch e := ast.Unparen(e).(type) {
	case *ast.Ident:
		id = e
	case *ast.SelectorExpr:
		id = e.Sel
	default:
		return "", false
	}
	v, ok := pass.TypesInfo.Uses[id].(*types.Var)
	if !ok || v.Pkg() == nil || v.Pkg().Path() != "os" || (v.Name() != "Stdout" && v.Name() != "Stderr") {
		return "", false
	}

	return "os." + v.Name(), true
}

func run(pass *analysis.Pass) (any, error) {
	if scope.Path(pass) == "" || pass.Pkg.Name() == "main" {
		return nil, nil
	}
	for _, f := range pass.Files {
		if scope.IsTest(pass, f) {
			continue
		}
		called := map[*ast.Ident]bool{}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.Ident:
				obj := pass.TypesInfo.Uses[n]
				if obj != nil && prints(obj) {
					pass.Reportf(n.Pos(), "%s outside package main", name(obj))
				}
				if fn, ok := obj.(*types.Func); ok && !called[n] && fn.Pkg() != nil && fn.Pkg().Path() == "fmt" && strings.HasPrefix(fn.Name(), "Fprint") {
					pass.Reportf(n.Pos(), "fmt.%s as a value outside package main: call it, so its writer can be read", fn.Name())
				}
			case *ast.CallExpr:
				fun := ast.Unparen(n.Fun)
				if sel, ok := fun.(*ast.SelectorExpr); ok {
					fun = sel.Sel
				}
				id, ok := fun.(*ast.Ident)
				if ok {
					called[id] = true
				}
				if !ok || len(n.Args) == 0 {
					break
				}
				fn, ok := pass.TypesInfo.Uses[id].(*types.Func)
				if !ok || fn.Pkg() == nil || fn.Pkg().Path() != "fmt" || !strings.HasPrefix(fn.Name(), "Fprint") {
					break
				}
				if to, ok := terminal(pass, n.Args[0]); ok {
					pass.Reportf(n.Pos(), "fmt.%s to %s outside package main", fn.Name(), to)
				}
			}

			return true
		})
	}

	return nil, nil
}

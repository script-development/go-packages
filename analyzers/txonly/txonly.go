// Package txonly reports a write query given anything but a *sql.Tx, and a write query called
// outside the packages a module names. Write queries are the functions of one package, generated
// by sqlc, that take its DBTX: its New among them.
package txonly

import (
	"errors"
	"fmt"
	"go/ast"
	"go/types"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"
	"golang.org/x/tools/go/types/typeutil"

	"github.com/script-development/go-packages/analyzers/internal/scope"
)

type Settings struct {
	Package scope.Package  `json:"package"`
	Allow   scope.Packages `json:"allow"`
	DBTX    string         `json:"dbtx"`
	Queries string         `json:"queries"`
	New     string         `json:"new"`
}

var Analyzer = &analysis.Analyzer{
	Name:     "txonly",
	Doc:      "reports a write query given anything but a *sql.Tx, or called outside the packages that may run write queries",
	Requires: []*analysis.Analyzer{inspect.Analyzer},
	Run: func(pass *analysis.Pass) (any, error) {
		if err := flagged.check(); err != nil {
			return nil, unset.Report(pass, err)
		}

		return flagged.run(pass)
	},
}

var (
	flagged Settings
	unset   = new(scope.Unset)
)

func init() {
	Analyzer.Flags.Var(&flagged.Package, "package", "the import path of the package of write queries; its subpackages aren't")
	Analyzer.Flags.Var(&flagged.Allow, "allow", "comma-separated import paths of the packages that may run write queries")
	Analyzer.Flags.StringVar(&flagged.DBTX, "dbtx", "DBTX", "the name of the interface write queries take")
	Analyzer.Flags.StringVar(&flagged.Queries, "queries", "Queries", "the name of the type holding the write queries")
	Analyzer.Flags.StringVar(&flagged.New, "new", "New", "the name of the function that builds that type")
}

func New(s Settings) (*analysis.Analyzer, error) {
	if err := scope.Reset(&s.Package); err != nil {
		return nil, fmt.Errorf("txonly: package: %w", err)
	}
	if err := scope.Reset(&s.Allow); err != nil {
		return nil, fmt.Errorf("txonly: allow: %w", err)
	}
	if err := s.check(); err != nil {
		return nil, err
	}

	return &analysis.Analyzer{Name: Analyzer.Name, Doc: Analyzer.Doc, Requires: Analyzer.Requires, Run: s.run}, nil
}

func (s Settings) check() error {
	if s.Package == "" {
		return errors.New(`txonly: "package" is empty: name the import path of the package of write queries`)
	}
	if len(s.Allow) == 0 {
		return errors.New(`txonly: "allow" is empty: name the import paths of the packages that may run write queries`)
	}

	return nil
}

func or(name, sqlc string) string {
	if name == "" {
		return sqlc
	}

	return name
}

func (s Settings) run(pass *analysis.Pass) (any, error) {
	s.DBTX, s.Queries, s.New = or(s.DBTX, "DBTX"), or(s.Queries, "Queries"), or(s.New, "New")
	path := scope.Path(pass)
	if path == "" || path == string(s.Package) {
		return nil, nil
	}
	ins := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)
	called := map[*ast.Ident]bool{}
	ins.Preorder([]ast.Node{(*ast.CallExpr)(nil), (*ast.CompositeLit)(nil)}, func(n ast.Node) {
		switch n := n.(type) {
		case *ast.CompositeLit:
			if named := s.queries(pass.TypesInfo.TypeOf(n)); named != nil {
				s.reportBuilt(pass, n, named)
			}
		case *ast.CallExpr:
			if id := calledIdent(n); id != nil {
				called[id] = true
			}
			s.checkCall(pass, path, n)
		}
	})
	for id, obj := range pass.TypesInfo.Uses {
		if fn, ok := obj.(*types.Func); ok && !called[id] && s.takesDBTX(fn) {
			pass.Reportf(id.Pos(), "%s.%s held as a value, so the handle it gets goes unchecked: call it", fn.Pkg().Name(), fn.Name())
		}
	}

	return nil, nil
}

func (s Settings) reportBuilt(pass *analysis.Pass, n ast.Node, named *types.Named) {
	pkg := named.Obj().Pkg().Name()
	pass.Reportf(n.Pos(), "%s.%s built without %s.%s, so no transaction is behind it", pkg, s.Queries, pkg, s.New)
}

func calledIdent(call *ast.CallExpr) *ast.Ident {
	switch fun := ast.Unparen(call.Fun).(type) {
	case *ast.Ident:
		return fun
	case *ast.SelectorExpr:
		return fun.Sel
	}

	return nil
}

func (s Settings) takesDBTX(fn *types.Func) bool {
	if fn.Pkg() == nil || fn.Pkg().Path() != string(s.Package) {
		return false
	}
	params := fn.Signature().Params()
	for i := range params.Len() {
		if s.isDBTX(params.At(i).Type()) {
			return true
		}
	}

	return false
}

func (s Settings) checkCall(pass *analysis.Pass, path string, call *ast.CallExpr) {
	if id, ok := ast.Unparen(call.Fun).(*ast.Ident); ok && id.Name == "new" && len(call.Args) == 1 {
		if _, builtin := pass.TypesInfo.Uses[id].(*types.Builtin); builtin {
			if named := s.queries(pass.TypesInfo.TypeOf(call.Args[0])); named != nil {
				s.reportBuilt(pass, call, named)
			}
		}

		return
	}
	fn, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Pkg().Path() != string(s.Package) {
		return
	}
	if !s.takesDBTX(fn) {
		return
	}
	params, args := fn.Signature().Params(), argTypes(pass, call)
	for i := 0; i < params.Len() && i < len(args); i++ {
		if !s.isDBTX(params.At(i).Type()) {
			continue
		}
		if got := args[i]; !isTx(got) {
			pass.Reportf(argPos(call, i).Pos(), "%s.%s gets %s, not a *sql.Tx: a write query runs only inside a transaction",
				fn.Pkg().Name(), fn.Name(), types.TypeString(got, types.RelativeTo(pass.Pkg)))
		}
	}
	if !s.Allow.Contains(path) {
		pass.Reportf(call.Pos(), "%s.%s called outside the packages that may run write queries", fn.Pkg().Name(), fn.Name())
	}
}

// argTypes are the types of the values a call passes, with f(g()) passing each of g's results.
func argTypes(pass *analysis.Pass, call *ast.CallExpr) []types.Type {
	if len(call.Args) == 1 {
		if tuple, ok := pass.TypesInfo.TypeOf(call.Args[0]).(*types.Tuple); ok {
			args := make([]types.Type, tuple.Len())
			for i := range tuple.Len() {
				args[i] = tuple.At(i).Type()
			}

			return args
		}
	}
	args := make([]types.Type, len(call.Args))
	for i, arg := range call.Args {
		args[i] = pass.TypesInfo.TypeOf(arg)
	}

	return args
}

func argPos(call *ast.CallExpr, i int) ast.Expr {
	if i < len(call.Args) {
		return call.Args[i]
	}

	return call.Args[0]
}

func (s Settings) queries(t types.Type) *types.Named { return s.named(t, s.Queries) }

func (s Settings) isDBTX(t types.Type) bool { return s.named(t, s.DBTX) != nil }

func isTx(t types.Type) bool {
	ptr, ok := types.Unalias(t).(*types.Pointer)
	if !ok {
		return false
	}
	named, ok := types.Unalias(ptr.Elem()).(*types.Named)

	return ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == "database/sql" && named.Obj().Name() == "Tx"
}

func (s Settings) named(t types.Type, name string) *types.Named {
	named, ok := types.Unalias(t).(*types.Named)
	if !ok || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != string(s.Package) || named.Obj().Name() != name {
		return nil
	}

	return named
}

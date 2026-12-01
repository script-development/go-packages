// Package rawsql reports SQL run on a database/sql handle, or through an interface a handle
// satisfies, outside the packages a module names. Generated files and test files may run it.
package rawsql

import (
	"errors"
	"fmt"
	"go/ast"
	"go/types"

	"golang.org/x/tools/go/analysis"

	"github.com/script-development/go-packages/analyzers/internal/scope"
)

type Settings struct {
	Allow scope.Packages `json:"allow"`
}

var Analyzer = &analysis.Analyzer{
	Name: "rawsql",
	Doc:  "reports SQL run on a database/sql handle, or through an interface one satisfies, outside the packages that may run it",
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
	Analyzer.Flags.Var(&flagged.Allow, "allow", "comma-separated import paths of the packages that may run SQL on a database/sql handle")
}

// New builds the rule from settings decoded elsewhere than its flags.
func New(s Settings) (*analysis.Analyzer, error) {
	if err := scope.Reset(&s.Allow); err != nil {
		return nil, fmt.Errorf("rawsql: allow: %w", err)
	}
	if err := s.check(); err != nil {
		return nil, err
	}

	return &analysis.Analyzer{Name: Analyzer.Name, Doc: Analyzer.Doc, Run: s.run}, nil
}

func (s Settings) check() error {
	if len(s.Allow) == 0 {
		return errors.New(`rawsql: "allow" is empty: name the import paths of the packages that may run SQL`)
	}

	return nil
}

var runsSQL = map[string]bool{
	"Exec": true, "ExecContext": true,
	"Query": true, "QueryContext": true,
	"QueryRow": true, "QueryRowContext": true,
	"Prepare": true, "PrepareContext": true,
	"Begin": true, "BeginTx": true,
	"Raw": true, "Driver": true,
}

var handles = []string{"DB", "Tx", "Conn", "Stmt"}

func (s Settings) run(pass *analysis.Pass) (any, error) {
	path := scope.Path(pass)
	if path == "" || s.Allow.Contains(path) {
		return nil, nil
	}
	for _, f := range pass.Files {
		if ast.IsGenerated(f) || scope.IsTest(pass, f) {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				check(pass, sel)
			}

			return true
		})
	}

	return nil, nil
}

func check(pass *analysis.Pass, sel *ast.SelectorExpr) {
	fn, ok := pass.TypesInfo.Uses[sel.Sel].(*types.Func)
	if !ok || !runsSQL[fn.Name()] || fn.Signature().Recv() == nil {
		return
	}
	recv := fn.Signature().Recv().Type()
	if h := handle(recv); h != "" {
		// The transactions rule reports a handle's Begin and BeginTx; it can't see an interface's.
		if fn.Name() != "Begin" && fn.Name() != "BeginTx" {
			pass.Reportf(sel.Sel.Pos(), "(*sql.%s).%s runs SQL outside the packages that may", h, fn.Name())
		}
	} else if types.IsInterface(recv) {
		if h := satisfiedBy(fn); h != "" {
			pass.Reportf(sel.Sel.Pos(), "%s.%s can run SQL on a *sql.%s outside the packages that may",
				types.TypeString(recv, (*types.Package).Name), fn.Name(), h)
		}
	}
}

func handle(t types.Type) string {
	if ptr, ok := types.Unalias(t).(*types.Pointer); ok {
		t = ptr.Elem()
	}
	named, ok := types.Unalias(t).(*types.Named)
	if !ok || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != "database/sql" {
		return ""
	}
	for _, h := range handles {
		if named.Obj().Name() == h {
			return h
		}
	}

	return ""
}

func satisfiedBy(fn *types.Func) string {
	switch fn.Name() {
	case "Raw":
		if types.Identical(fn.Signature(), rawSig) {
			return "Conn"
		}

		return ""
	case "Driver":
		if returnsDriver(fn.Signature()) {
			return "DB"
		}

		return ""
	}
	sql := sqlPackage(fn.Signature())
	if sql == nil {
		return ""
	}
	for _, h := range handles {
		obj, ok := sql.Scope().Lookup(h).(*types.TypeName)
		if !ok {
			continue
		}
		m, _, _ := types.LookupFieldOrMethod(types.NewPointer(obj.Type()), true, sql, fn.Name())
		if m, ok := m.(*types.Func); ok && types.Identical(m.Signature(), fn.Signature()) {
			return h
		}
	}

	return ""
}

func sqlPackage(sig *types.Signature) *types.Package {
	for i := range sig.Results().Len() {
		t := sig.Results().At(i).Type()
		if ptr, ok := types.Unalias(t).(*types.Pointer); ok {
			t = ptr.Elem()
		}
		if named, ok := types.Unalias(t).(*types.Named); ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == "database/sql" {
			return named.Obj().Pkg()
		}
	}

	return nil
}

func returnsDriver(sig *types.Signature) bool {
	if sig.Params().Len() != 0 || sig.Results().Len() != 1 {
		return false
	}
	named, ok := types.Unalias(sig.Results().At(0).Type()).(*types.Named)

	return ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == "database/sql/driver" && named.Obj().Name() == "Driver"
}

var rawSig = func() *types.Signature {
	errType, anyType := types.Universe.Lookup("error").Type(), types.Universe.Lookup("any").Type()
	param := func(t types.Type) *types.Tuple { return types.NewTuple(types.NewParam(0, nil, "", t)) }
	inner := types.NewSignatureType(nil, nil, nil, param(anyType), param(errType), false)

	return types.NewSignatureType(nil, nil, nil, param(inner), param(errType), false)
}()

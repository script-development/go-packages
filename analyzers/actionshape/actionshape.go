// Package actionshape reports an exported struct in the packages a module names, and their
// subpackages, that isn't an action: one exported method, Execute(ctx, in), and a NewX function
// returning it. Test files may hold other types.
package actionshape

import (
	"errors"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/analysis"

	"github.com/script-development/go-packages/analyzers/internal/scope"
)

type Settings struct {
	Packages scope.Tree `json:"packages"`
}

var Analyzer = &analysis.Analyzer{
	Name: "actionshape",
	Doc:  "reports an exported struct in the action packages without one exported method, Execute(ctx, in), and a NewX function returning it",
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
	Analyzer.Flags.Var(&flagged.Packages, "packages", "comma-separated import paths of the packages that hold actions; each covers its subpackages too")
}

// New builds the rule from settings decoded elsewhere than its flags.
func New(s Settings) (*analysis.Analyzer, error) {
	if err := scope.Reset(&s.Packages); err != nil {
		return nil, fmt.Errorf("actionshape: packages: %w", err)
	}
	if err := s.check(); err != nil {
		return nil, err
	}

	return &analysis.Analyzer{Name: Analyzer.Name, Doc: Analyzer.Doc, Run: s.run}, nil
}

func (s Settings) check() error {
	if len(s.Packages) == 0 {
		return errors.New(`actionshape: "packages" is empty: name the import paths of the packages that hold actions`)
	}

	return nil
}

func (s Settings) run(pass *analysis.Pass) (any, error) {
	path := scope.Path(pass)
	if path == "" || !s.Packages.Covers(path) {
		return nil, nil
	}
	for _, f := range pass.Files {
		if scope.IsTest(pass, f) {
			continue
		}
		for _, decl := range f.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.TYPE {
				continue
			}
			for _, spec := range gen.Specs {
				ts := spec.(*ast.TypeSpec)
				if !ts.Name.IsExported() {
					continue
				}
				named, ok := pass.TypesInfo.Defs[ts.Name].Type().(*types.Named)
				if !ok {
					continue
				}
				if _, isStruct := named.Underlying().(*types.Struct); isStruct {
					check(pass, ts.Name, named)
				}
			}
		}
	}

	return nil, nil
}

func check(pass *analysis.Pass, name *ast.Ident, named *types.Named) {
	var execute *types.Func
	methods := types.NewMethodSet(types.NewPointer(named))
	for i := range methods.Len() {
		m := methods.At(i).Obj().(*types.Func)
		switch {
		case !m.Exported():
		case m.Name() == "Execute":
			execute = m
		default:
			pass.Reportf(name.Pos(), "action %s exports %s, and an action exports only Execute", name.Name, m.Name())
		}
	}
	if execute == nil {
		pass.Reportf(name.Pos(), "action %s has no Execute method", name.Name)
	} else if params := execute.Signature().Params(); params.Len() != 2 || !isContext(params.At(0).Type()) {
		pass.Reportf(name.Pos(), "%s.Execute's parameters must be (context.Context, input)", name.Name)
	}
	if !hasConstructor(pass, named) {
		pass.Reportf(name.Pos(), "action %s has no function New%s returning it", name.Name, name.Name)
	}
}

func isContext(t types.Type) bool {
	named, ok := types.Unalias(t).(*types.Named)

	return ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == "context" && named.Obj().Name() == "Context"
}

func hasConstructor(pass *analysis.Pass, named *types.Named) bool {
	fn, ok := pass.Pkg.Scope().Lookup("New" + named.Obj().Name()).(*types.Func)
	if !ok || fn.Signature().Results().Len() == 0 {
		return false
	}
	t := types.Unalias(fn.Signature().Results().At(0).Type())
	if ptr, ok := t.(*types.Pointer); ok {
		t = types.Unalias(ptr.Elem())
	}

	return types.Identical(t, named)
}
